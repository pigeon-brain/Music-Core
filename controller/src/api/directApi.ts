import {CoreApiError} from './client';
import type {SubsonicProvider} from './musicProvider';
import {songTrack} from './musicProvider';
import {LocalQueue} from '../playback/localQueue';
import type {Track} from '../types';
import type {Action} from '../playback/types';
import type {PlaybackState} from '../playback/types';
import type {ArtistOfflineSource,PendingSave,PendingWrite} from './playerStore';
import {sameArtistOfflineSource,samePlanOrder} from './playerStore';
import {directMediaCatalog,directMediaRef,originalHint,originalKey,withDirectMedia} from './directOriginal';
import {offlineAutoMode,offlineRefreshSchedule,OfflineRefreshSourceError,refreshNextOfflinePlan,type AutoRefreshJob} from '../playback/offlineAutoRefresh';
import {pendingSaveError,pendingSaveSignature,withPendingSave} from '../playback/offlinePendingSave';
import {retentionQuery,type MediaBinding} from './offlineTrackRetention';
import {reclaimRetiredMedia} from '../playback/offlineRetention';
import type {StreamPreferences,StreamContext,StreamDecision} from '../playback/streamQuality';
import {NativeEndpoint,nativeRequest} from '../playback/NativeEndpoint';
import {ruleError} from '../ruleValidation';
import type {Playlist} from '../types';
import {connectionRequest} from '../connectionBridge';
import {artistNameKey,artistRefKey} from '../trackArtistCredits';
import {defaultRollingLimit,fitRollingCache,rollingLimitKey,rollingPlanId,rollingSelection,supportsRollingCache,validRollingLimit} from './rollingCache';

/** Compatibility facade while views migrate to the provider's domain methods.
 * Core sessions stay remote. This facade is entirely inside the common player.
 */
export function createDirectApi(provider:SubsonicProvider){
  const queue=new LocalQueue(provider.id);
  const store=provider.store;
  const preferences=new Map<string,{version:number;favorite:boolean;rating:number;overrides:Record<string,unknown>}>();
  const rememberPreference=(id:string,value:NonNullable<ReturnType<typeof preferences.get>>)=>{
    // Read-only playback must obey the same cache bound as edits. The durable
    // account-scoped store owns saved values; eviction drops only this reference.
    preferences.delete(id);preferences.set(id,value);
    while(preferences.size>512)preferences.delete(preferences.keys().next().value!);
    return value;
  };
  const receipts=new Map<string,unknown>();
  let flushing:Promise<void>|null=null;
  let needsSync=false,lastSync=0;
  let storageWrites:Promise<unknown>=Promise.resolve();
  const flush=()=>provider.kind!=='subsonic'?Promise.resolve():flushing??=(store.flush(provider.request).then(async()=>{needsSync=(await store.scoped('outbox')).length>0;}).finally(()=>{flushing=null;lastSync=Date.now();}));
  let quality={version:1,preferences:{mode:'auto',network_mode:'auto',metered_kbps:192,unmetered_kbps:0,bluetooth_kbps:256,custom_kbps:320} as StreamPreferences};
  let blobURL:string|null=null,blobAsset:string|null=null,lastReportSave=0,nativePending=0,savedTransport=0;
  function playbackMediaKey(entry:NonNullable<PlaybackState['current']>){
    const ref=directMediaRef(entry.track);
    return ref?ref.key:entry.asset_id;
  }
  const ready=(async()=>{let saved=await store.get<PlaybackState>('queue');let position=await store.get<number>('position');if(NativeEndpoint.present()){const native=await nativeRequest<any>('direct-status');if(native.saved&&native.saved.id===provider.id&&(!saved||native.saved.transport_revision>=saved.transport_revision)){saved=native.saved;position=native.saved.position;}}
    queue.restore(saved,await store.get<string[]>('queue-order'));if(position!==undefined){queue.state.position=position;queue.state.desired_position=position;}quality=await store.get<typeof quality>('quality')||quality;needsSync=(await store.scoped('outbox')).length>0;})();
  async function saveQueue(){const snapshot=queue.state;await store.set('queue',snapshot);await store.set('queue-order',queue.originalOrder);await store.set('position',snapshot.position);savedTransport=snapshot.transport_revision;}
  async function nativeState(){
    if(!NativeEndpoint.present())return;
    const observed=await nativeRequest<any>('direct-status',{include_saved:false});
    nativePending=observed.pending||0;
    const acknowledgements:string[]=[];
    for(const event of observed.history||[]){const old=await store.get<any>('history:'+event.asset),count=Math.max(old?.count||0,event.count);await store.set('history:'+event.asset,{count,last:new Date(event.time).toISOString()});await provider.updateMetadata(event.asset,{total_play_count:count,total_last_played:new Date(event.time).toISOString()});acknowledgements.push(event.id);}
    if(acknowledgements.length)await nativeRequest('direct-history-ack',{ids:acknowledgements});
    const context=observed.context||{network:'unknown'};
    const stream=decision(context),limit=stream.limit_kbps||0;
    Object.assign(queue.state,{native_limit_kbps:limit});
    queue.state.output={...queue.state.output,quality:{...quality,context,stream}};
    if(!observed.active)return;
    if(observed.revision<queue.state.transport_revision)return;
    if(observed.entry_id&&observed.entry_id!==queue.state.current_entry_id&&(queue.state.queue||[]).some(t=>t.id===observed.entry_id))queue.command('select',{entry_id:observed.entry_id});
    // Do not let an older native snapshot undo a just-issued Controller command.
    if(observed.output_id)queue.state.output={...queue.state.output,id:observed.output_id,connected:true};
    if(observed.repeat_mode!==queue.state.repeat_mode)queue.command('repeat',{repeat_mode:observed.repeat_mode});
    queue.state.desired_state=observed.state==='playing'?'playing':observed.state==='stopped'?'stopped':'paused';
    queue.report({state:observed.state,position:observed.position});
    if(observed.error)queue.state.reported_error=observed.error;
    if(savedTransport!==queue.state.transport_revision)await saveQueue();
    else if(Date.now()-lastReportSave>10000){lastReportSave=Date.now();await store.set('position',queue.state.position);}
  }
  const syncLater=async(endpoint:string,params:Record<string,unknown>,id:string)=>{if(provider.kind!=='subsonic')return;await store.enqueue({id,endpoint,params,created:Date.now()});needsSync=true;void flush().catch(()=>{});};
  function decision(context:StreamContext,start=0):StreamDecision{
    const m=queue.state.current?.track.metadata||{},p=quality.preferences;
    const network=p.network_mode==='auto'?context.network:p.network_mode;
    let limit=p.mode==='original'?0:p.mode==='custom'?p.custom_kbps:network==='unmetered'?p.unmetered_kbps:p.metered_kbps;
    if(p.mode==='auto'&&context.route==='bluetooth'&&context.route_verified&&p.bluetooth_kbps)limit=limit?Math.min(limit,p.bluetooth_kbps):p.bluetooth_kbps;
    const bitrate=Number(m.bitrate)||null;
    const current=queue.state.current;
    const cached=blobAsset!==null&&current&&blobAsset===playbackMediaKey(current);
    const convert=provider.capabilities.transcoding&&!!limit&&(!bitrate||bitrate>limit)&&!cached;
    return {mode:p.mode,source:{codec:String(m.codec||''),sample_rate:Number(m.sample_rate)||null,bit_depth:Number(m.bit_depth)||null,kbps:bitrate},
      profile:convert?{codec:'mp3',kbps:limit,sample_rate:Math.min(Number(m.sample_rate)||44100,48000)}:null,start:convert?Math.floor(start):0,limit_kbps:limit||null,reasons:convert?['전송 상한']:[],lossy:convert};
  }
  async function media(id:string|null){
    if(id&&window.MusicCoreHost&&provider.kind!=='files'){const saved=await connectionRequest<{url:string|null}>('media-ticket',{id,connection_id:provider.id});if(saved.url){blobAsset=id;return saved.url;}blobAsset=null;}
    if(!id||blobAsset!==id){if(blobURL)URL.revokeObjectURL(blobURL);blobURL=null;blobAsset=null;const blob=id&&await store.media(id);if(blob){blobURL=URL.createObjectURL(blob);blobAsset=id;}}
    return blobURL;
  }
  async function source(value:any):Promise<Track[]>{
    if(value?.offline_plan_id)return store.savedTracks(value.offline_plan_id);
    if(value?.asset_ids)return (await provider.tracks({asset_ids:value.asset_ids,limit:5000})).items;
    if(value?.playlist_id)return (await provider.playlist(value.playlist_id)).items;
    if(value?.collection?.kind==='album')return (await provider.tracks({release_id:value.collection.id,limit:5000})).items;
    if(value?.catalog?.kind==='album')return (await provider.tracks({release_id:value.catalog.album_id,limit:5000})).items;
    if(value?.catalog?.kind==='artist')return (await provider.tracks({artist_id:value.catalog.artist_id,limit:5000})).items;
    const tracks:Track[]=[];
    for(let offset=0;offset<5000;offset+=500){const result=await provider.tracks({...value?.catalog_query,offset,limit:500});tracks.push(...result.items);if(result.total>5000)throw Error('한 번에 재생할 수 있는 큐는 5,000곡입니다. 앨범이나 목록을 선택하세요.');if(result.items.length<500)break;}
    return tracks;
  }
  async function retentionQueues(){
    const saved=await store.get<PlaybackState>('queue');
    const bindings=(entries:PlaybackState['queue']):MediaBinding[]=>(entries??[]).flatMap(entry=>{
      const key=playbackMediaKey(entry);
      return key?[[entry.asset_id,key]]:[];
    });
    return {current:bindings(queue.state.queue),saved:bindings(saved?.queue??null)};
  }
  async function pinnedMedia(){
    const {current,saved}=await retentionQueues();
    return [...current,...saved].map(([,key])=>key);
  }
  async function bindCachedMedia(tracks:Track[]){
    if(provider.kind==='files'||!tracks.length)return tracks;
    const files=await store.mediaInfo();
    if(!files.length)return tracks;
    const catalog=directMediaCatalog(files,await store.plans());
    return tracks.map(track=>{
      const hint=originalHint(track),saved=catalog.find(track.id,hint);
      if(saved)return withDirectMedia(track,{key:saved.id});
      if(catalog.legacy(track.id))return withDirectMedia(track,{key:null});
      return track;
    });
  }
  const reclaim=()=>reclaimRetiredMedia(store,pinnedMedia,async ids=>{
    if(window.MusicCoreHost)return (await connectionRequest<{removed:string[]}>('media-prune',{ids,connection_id:provider.id})).removed;
    if(NativeEndpoint.present())return (await nativeRequest<{removed:string[]}>('direct-prune',{ids,connection_id:provider.id})).removed;
    return ids;
  });
  const rollingLimit=async()=>await store.get<number>(rollingLimitKey)??defaultRollingLimit;
  async function writeOffline(body:any,signal?:AbortSignal,job?:AutoRefreshJob,pending?:PendingSave,retrying=false):Promise<void>{
    if(!job&&!pending&&['save','refresh','retry-save'].includes(body.action)){
      return withPendingSave(store,body,(request,next,retry)=>writeOffline(request,signal,undefined,next,retry));
    }
    if(body.action==='discard-save'){
      await store.cancelPendingSave(body.id);
      await reclaim();
      return;
    }
    signal?.throwIfAborted();
    const rolling=body.action==='rolling-save';
    if((rolling||body.action==='rolling-limit')&&!supportsRollingCache(provider.kind))
      throw new CoreApiError('이 음악 소스에서는 순환 보관을 사용할 수 없습니다.',422);
    if(body.action==='auto-refresh'){
      await reclaim();
      await refreshNextOfflinePlan(store,provider.id,signal,next=>writeOffline({action:'refresh',id:next.plan.id},signal,next));
    }
    else if(body.action==='redownload-cancel'){
      await store.discardRedownload(body.id,body.expected_redownload_id);
      await reclaim();
      window.dispatchEvent(new Event('music-core-offline-changed'));
    }
    else if(body.action==='remove')await store.removePlan(body.id,await pinnedMedia(),body.expected_updated);
    else if(body.action==='trim')await store.trim(await pinnedMedia());
    else if(body.action==='limit')await store.set('offline-limit',body.bytes);
    else if(body.action==='rolling-limit'){
      const limit=body.bytes;
      if(!validRollingLimit(limit))throw new CoreApiError('순환 보관 한도를 확인하세요.',422);
      const previous=await store.plan(rollingPlanId);
      if(previous){
        const retained=fitRollingCache(previous.trackIds,await store.mediaInfo(),limit);
        await store.replacePlan({...previous,...retained},previous,{pointers:[[rollingLimitKey,limit]]});
        await reclaim();
      }else await store.set(rollingLimitKey,limit);
    }
    else if(body.action==='sync'){await flush();if(NativeEndpoint.present()&&provider.kind==='subsonic')await nativeRequest('direct-history-sync');}
    else if(['save','rolling-save','refresh','redownload'].includes(body.action)){
      const redownloading=body.action==='redownload',refreshing=body.action==='refresh'||redownloading;
      const selection=!refreshing&&body.source&&typeof body.source==='object'?body.source:undefined;
      if(!rolling&&body.id===rollingPlanId)throw new CoreApiError('순환 보관 목록을 확인하세요.',422);
      if(rolling&&!rollingSelection(selection))
        throw new CoreApiError('순환 보관할 곡이나 재생목록을 선택하세요.',422);
      const requestedFavorites=selection&&'favorites' in selection;
      if(requestedFavorites&&(provider.kind!=='subsonic'||selection.favorites!==true||Object.keys(selection).length!==1))
        throw Error('좋아요 보관 범위를 확인하세요.');
      let requestedGenre:string|undefined;
      if(selection&&'genre' in selection){
        const value=selection.genre;
        if(provider.kind!=='subsonic'||Object.keys(selection).length!==1||typeof value!=='string'||!value.trim()||
          Array.from(value).length>500||value.includes('\u0000'))throw Error('장르 보관 범위를 확인하세요.');
        requestedGenre=value;
      }
      let requestedArtist:ArtistOfflineSource|undefined;
      if(selection&&'artist_id' in selection){
        const value=selection.artist_id;
        if(provider.kind!=='subsonic'||Object.keys(selection).length!==1||typeof value!=='string'||!value.trim()||
          Array.from(value).length>500||value.includes('\u0000'))throw Error('아티스트 보관 범위를 확인하세요.');
        requestedArtist={artist_id:value};
      }
      let previous=rolling?await store.plan(rollingPlanId):job?.plan;
      if(!previous&&refreshing)previous=await store.plan(body.id);
      if(requestedGenre)previous=(await store.plans()).find(plan=>plan.genre===requestedGenre);
      if(requestedArtist)previous=(await store.plans()).find(plan=>sameArtistOfflineSource(plan.artistSource,requestedArtist));
      if(requestedFavorites)previous=(await store.plans()).find(plan=>plan.favorites);
      const favorites=refreshing?previous?.favorites:requestedFavorites;
      const genre=refreshing?previous?.genre:requestedGenre;
      const artistSource=refreshing?previous?.artistSource:requestedArtist;
      const playlistId=refreshing?previous?.playlistId:body.source?.asset_ids?undefined:body.source?.playlist_id;
      if(artistSource&&(provider.kind!=='subsonic'||artistSource.artist_role!==undefined))throw Error('아티스트 보관 범위를 확인하세요.');
      if(redownloading&&(!previous||provider.kind==='files'))throw Error('원본을 다시 받을 서버 보관 목록을 찾을 수 없습니다.');
      if(redownloading&&((body.expected_updated!==undefined&&previous?.updated!==body.expected_updated)||
        (body.expected_redownload_id!==undefined&&(previous?.redownloadId??null)!==body.expected_redownload_id)))
        throw Error('원본 받기 상태가 바뀌었습니다. 목록을 다시 확인하세요.');
      if(body.action==='refresh'&&!playlistId&&!genre&&!artistSource&&!favorites)throw new OfflineRefreshSourceError('갱신할 서버 보관 목록을 찾을 수 없습니다.');
      if(!redownloading&&previous?.redownloadId)throw Error('진행 중인 원본 받기를 계속하거나 취소하세요.');
      const target = previous ?? (typeof body.id==='string'?await store.plan(body.id):undefined);
      if(pending)await store.bindPendingSaveTarget(pending.id,target);
      if(!job&&!redownloading)await reclaim();
      if(retrying&&provider.kind==='files'&&!pending?.signature)
        throw Error('원래 로컬 파일 버전이 확인되지 않았습니다. 취소한 뒤 새로 요청하세요.');
      let tracks:Track[];
      const readOptions={signal,check:job?()=>job.check(true):undefined};
      const checkFavoriteWrites=async()=>{
        if(await store.hasPendingSongFavorites())
          throw new OfflineRefreshSourceError('좋아요 변경을 서버에 전송한 뒤 보관 목록을 갱신하세요.');
      };
      if(favorites&&!redownloading){
        await checkFavoriteWrites();
        tracks=await provider.favoriteTracks(readOptions);
        await checkFavoriteWrites();
      }
      else if(genre)tracks=await provider.genreTracks(genre,readOptions);
      else if(artistSource)tracks=await provider.artistTracks(artistSource.artist_id,readOptions);
      else if(refreshing&&playlistId)tracks=(await provider.playlist(playlistId,readOptions)).items;
      else if(redownloading&&previous)tracks=await provider.freshOriginals((await store.savedTracks(previous.id,false)).map(track=>track.id),signal);
      else if((rolling||retrying)&&playlistId&&!playlistId.startsWith('player:'))tracks=(await provider.playlist(playlistId,readOptions)).items;
      else tracks=body.source?.asset_ids?.length===0?[]:await source(body.source);
      if(retrying&&provider.kind==='subsonic'&&!favorites&&!genre&&!artistSource&&(!playlistId||playlistId.startsWith('player:')))
        tracks=await provider.freshOriginals(tracks.map(track=>track.id),signal);
      if(rolling&&selection.asset_ids&&!samePlanOrder(tracks.map(track=>track.id),selection.asset_ids))
        throw new OfflineRefreshSourceError('선택한 곡을 모두 확인하지 못했습니다. 기존 순환 보관 목록을 유지했습니다.');
      if(!tracks.length&&(!favorites||redownloading)){
        const empty=genre?'장르에 보관할 곡이 없습니다.':artistSource?'서버가 반환한 앨범에 보관할 곡이 없습니다.':'저장할 곡을 선택하세요.';
        if(refreshing||previous)throw new OfflineRefreshSourceError(`서버 ${genre?'장르가':artistSource?'아티스트 목록이':'재생목록이'} 비어 있어 기존 보관 목록을 유지했습니다.`);
        throw Error(empty);
      }
      const catalog=redownloading?null:directMediaCatalog(await store.mediaInfo(),await store.plans(),previous);
      const redownloadId=redownloading?previous?.redownloadId??crypto.randomUUID():undefined;
      const originals=new Map<string,{key:string;hint:ReturnType<typeof originalHint>}>();
      for(const track of tracks)if(!originals.has(track.id)){
        const hint=provider.kind==='files'?{}:originalHint(track);
        const saved=catalog?.find(track.id,hint);
        const key=saved?.id??await originalKey(track.id,hint,redownloadId);
        originals.set(track.id,{key,hint});
      }
      const localRevisions=pending&&provider.kind==='files'?await localOfflineFileRevisions(tracks,signal):null;
      const trackIds=tracks.map(t=>originals.get(t.id)!.key);
      if(previous&&redownloadId){
        await store.stageRedownload(previous,redownloadId,[...new Set(trackIds)],tracks.map(track=>[track.id,originals.get(track.id)!.key]));
        await reclaim();
      }
      if(job&&samePlanOrder(job.plan.trackIds,trackIds)&&await store.hasPlanMedia(trackIds))return;
      const name=rolling?'순환 보관':previous?.name??body.name;
      const verifiedPrefix=pending?await store.preparePendingSave(pending.id,name,tracks.length,[...new Set(trackIds)],
        await pendingSaveSignature(tracks.map(track=>{
          const {key,hint}=originals.get(track.id)!;
          const identity=[track.id,key,hint.bytes,hint.tag];
          return localRevisions?[...identity,localRevisions.get(track.id)]:identity;
        })),tracks.map(track=>[track.id,originals.get(track.id)!.key])):0;
      if(!redownloadId&&provider.kind!=='files')await store.stagePlanMedia(trackIds);
      const maxBytes=await store.get<number>('offline-limit')||2*1024**3;
      const rollingBudget=rolling?await rollingLimit():null;
      const rollingFull=()=>new CoreApiError('선택한 음악이 순환 보관 한도를 넘습니다. 곡을 줄이거나 한도를 늘리세요.',422);
      if(!refreshing)void navigator.storage?.persist?.().catch(()=>{});
      const savedIds=new Set<string>();
      let done=0;
      const progress=async(error:string|null=null)=>{
        if(pending&&!error)await store.updatePendingSave(pending.id,null,done);
        await store.set('download-state',{name,total:tracks.length,done,error,...(redownloadId?{planId:previous?.id}:{})});
        window.dispatchEvent(new Event('music-core-offline-changed'));
      };
      await progress();
      try{
        let downloadedBytes=0;
        if(rollingBudget!==null&&[...originals.values()].reduce((sum,original)=>sum+(original.hint.bytes??0),0)>rollingBudget)
          throw rollingFull();
        for(const track of tracks){
          signal?.throwIfAborted();
          if(!savedIds.has(track.id)){
            await job?.check();
            const original=originals.get(track.id)!;
            const bytes=done<verifiedPrefix
              ?await retryOriginal(track,original,maxBytes,signal)
              :await saveOriginal(track,original,maxBytes,signal,job?.plan.autoRefresh?.mode);
            savedIds.add(track.id);
            downloadedBytes+=bytes;
            if(rollingBudget!==null&&downloadedBytes>rollingBudget)throw rollingFull();
          }
          done++;
          await progress();
        }
        signal?.throwIfAborted();
        await job?.check(true);
        if(favorites&&!redownloading)await checkFavoriteWrites();
        const retained=rollingBudget===null?{trackIds,bytes:downloadedBytes}:
          fitRollingCache([...trackIds,...(previous?.trackIds??[])],await store.mediaInfo(),rollingBudget);
        signal?.throwIfAborted();
        const plan={id:rolling?rollingPlanId:previous?.id||body.id||crypto.randomUUID(),name,...retained,updated:Date.now(),
          ...(!rolling&&typeof playlistId==='string'&&playlistId&&!playlistId.startsWith('player:')?{playlistId}:{}),...(genre?{genre}:{}),
          ...(artistSource?{artistSource}:{}),...(favorites?{favorites:true as const}:{})};
        if(previous)await store.replacePlan(plan,previous,{automatic:!!job,
          manualRefresh:!job&&(body.action==='refresh'||requestedFavorites)
            ?offlineRefreshSchedule(requestedFavorites?'unmetered':undefined):undefined,redownloadId,pendingId:pending?.id});
        else await store.savePlan(favorites?{...plan,autoRefresh:{mode:'unmetered',...offlineRefreshSchedule()}}:plan,[],pending?.id);
        if(!redownloadId)await store.set('download-state',null);
        window.dispatchEvent(new Event('music-core-offline-changed'));
      }catch(error){
        if(job)await store.set('download-state',null);
        else await progress(redownloadId&&signal?.aborted?'원본 받기 일시 중단':
          pending?pendingSaveError(error,'다운로드 실패'):error instanceof Error?error.message:'다운로드 실패');
        if(!redownloadId)await reclaim();
        throw error;
      }
      if(previous&&!signal?.aborted)await reclaim();
    }
    if(['remove','trim'].includes(body.action)){
      const retained=[...(await store.mediaInfo()).map(t=>t.id),...await store.stagedMediaKeys()];
      if(NativeEndpoint.present())await nativeRequest('direct-trim',{retained,connection_id:provider.id});
      if(window.MusicCoreHost)await connectionRequest('media-trim',{retained,connection_id:provider.id});
      if(body.action==='trim')await store.set('offline-reclaim-error',null);
    }
  }
  async function localOfflineFileRevisions(tracks:Track[],signal?:AbortSignal){
    const ids=[...new Set(tracks.map(track=>track.id))];
    const {data}=await provider.request('verifyOfflineFiles',{ids},signal);
    const values=data.revisions;
    if(!Array.isArray(values)||values.length!==ids.length)throw Error('원본 파일을 확인할 수 없습니다. 음악 폴더를 확인하세요.');
    const revisions=new Map<string,[number,number]>();
    for(const row of values){
      if(typeof row?.id!=='string'||!Number.isSafeInteger(row.size)||row.size<=0||!Number.isFinite(row.mtime))
        throw Error('원본 파일 버전을 확인할 수 없습니다.');
      revisions.set(row.id,[row.size,row.mtime]);
    }
    if(ids.some(id=>!revisions.has(id)))throw Error('원본 파일 목록이 변경됐습니다.');
    return revisions;
  }
  async function retryOriginal(track:Track,original:{key:string;hint:ReturnType<typeof originalHint>},maxBytes:number,signal?:AbortSignal){
    const saved=await store.nativeMediaInfo(original.key);
    const expected=original.hint.bytes??(saved&&saved.bytes>0?saved.bytes:undefined);
    if(provider.kind==='files')return saveOriginal(track,original,maxBytes,signal);
    if(window.MusicCoreHost&&saved&&expected!==undefined){
      const {url}=await connectionRequest<{url:string|null}>('media-ticket',{id:original.key,connection_id:provider.id,expected_bytes:expected},signal);
      if(url)return expected;
    }
    // Passing the prior size also lets native download detect and repair a
    // truncated local file when the provider supplies no expected size.
    return saveOriginal(track,{...original,hint:{...original.hint,bytes:expected}},maxBytes,signal);
  }
  async function saveOriginal(track:Track,original:{key:string;hint:ReturnType<typeof originalHint>},maxBytes:number,signal?:AbortSignal,automatic?:'unmetered'|'online'){
    const {key,hint}=original;
    if(provider.kind==='files'){
      await store.saveNativeMedia(track,0);
      return 0;
    }
    if(window.MusicCoreHost||NativeEndpoint.present()){
      const spec={id:track.id,max_bytes:maxBytes,spec:track.metadata.provider_media,
        ...(key!==track.id?{cache_key:key}:{}),...(hint.bytes?{expected_bytes:hint.bytes}:{}),
        connection_id:provider.id,...(automatic?{unmetered:automatic==='unmetered'}:{})};
      signal?.throwIfAborted();
      // The Android writer may finish after cancellation. Wait for its reply
      // before releasing the write lock and pruning unpublished files.
      const value=window.MusicCoreHost
        ?await connectionRequest<{bytes:number}>('media-download',spec,signal)
        :await nativeRequest<{bytes:number}>('direct-download',spec,undefined,120000);
      signal?.throwIfAborted();
      if(hint.bytes!==undefined&&value.bytes!==hint.bytes)throw Error('서버가 알려 준 원본 크기와 받은 파일이 다릅니다.');
      await store.saveNativeMedia(track,value.bytes,key,{assetId:track.id,sourceTag:hint.tag});
      return value.bytes;
    }
    const existing=await store.media(key);
    if(existing&&(hint.bytes===undefined||existing.size===hint.bytes))return existing.size;
    const response=await fetch(provider.stream(track.id,true),{redirect:'error',cache:'no-store',signal});
    const errorDocument=/^(?:text\/(?:html|xml)|application\/(?:json|xml))(?:;|$)/i.test(response.headers.get('content-type')||'');
    if(response.status!==200||errorDocument){
      await response.body?.cancel();
      throw new CoreApiError(response.status===200?'서버가 원본 대신 오류 문서를 보냈습니다.':'원본 다운로드 실패 ('+response.status+').',
        response.status===200?502:response.status);
    }
    const saved=await response.blob();
    if(!saved.size||(hint.bytes!==undefined&&saved.size!==hint.bytes))throw Error('서버가 알려 준 원본 크기와 받은 파일이 다릅니다.');
    await store.saveMedia(track,saved,maxBytes,key,hint.tag);
    return saved.size;
  }
  return async function request<T>(input:string,method='GET',body?:any,options?:{signal?:AbortSignal}):Promise<T>{
    if(options?.signal?.aborted)throw new DOMException('Aborted','AbortError');
    const url=new URL(input,'https://player.invalid'),path=url.pathname,p=url.searchParams;
    if(path==='/connection-scope'&&provider.kind==='subsonic'){
      if(method!=='GET')throw new CoreApiError('접근 범위는 조회만 지원합니다.',405);
      const signal=options?.signal;
      const [folderReply,accountReply]=await Promise.allSettled([
        provider.folders(new URLSearchParams({refresh:crypto.randomUUID()}),signal),
        provider.request('tokenInfo',{},signal),
      ]);
      signal?.throwIfAborted();
      if(folderReply.status==='rejected')throw folderReply.reason;
      const username=accountReply.status==='fulfilled'?accountReply.value.data.tokenInfo?.username:undefined;
      return {username:typeof username==='string'&&username.trim()?username:null,
        folders:folderReply.value.folders.map(({id,name})=>({id,name})),total:folderReply.value.folder_total} as T;
    }
    if(path==='/browse/folders'){
      if(method!=='GET')throw new CoreApiError('폴더 탐색은 조회만 지원합니다.',405);
      return await provider.folders(p,options?.signal) as T;
    }
    await ready;
    if(path!=='/status'&&!(path==='/player/offline'&&body?.action==='track-retention')&&needsSync&&Date.now()-lastSync>30000)void flush().catch(()=>{});
    if(options?.signal?.aborted)throw new DOMException('Aborted','AbortError');
    let result:any;
    if(path==='/status'){
      result=await provider.status(options?.signal);
      if(result.direct_connection==='live')void flush().catch(()=>{});
    }
    else if(path.startsWith('/stream-settings/')){
      if(method==='PUT'){if(body.expected_version!==quality.version)throw new CoreApiError('전송 설정이 변경됐습니다.',409);quality={version:quality.version+1,preferences:body.preferences};await store.set('quality',quality);}result=quality;
    }
    else if(path==='/player/offline'){
      if(method==='POST'&&body.action==='track-retention'){
        const query=retentionQuery(body);
        return await store.trackRetention(query.asset,query.plan,await retentionQueues(),provider.kind==='files',async(key,file)=>{
          if(window.MusicCoreHost&&file.native){
            const {url}=await connectionRequest<{url:string|null}>('media-ticket',{id:key,connection_id:provider.id,expected_bytes:file.bytes},options?.signal);
            return !!url;
          }
          if(file.native&&NativeEndpoint.present()){
            const {available}=await nativeRequest<{available:boolean}>('direct-media-available',
              {id:key,bytes:file.bytes,connection_id:provider.id},options?.signal);
            return available;
          }
          return (await store.media(key))?.size===file.bytes;
        }) as T;
      }
      if(method==='POST'&&body.action==='auto-setting'){
        await store.setPlanAutoRefresh(body.id,offlineAutoMode(body.mode));
        window.dispatchEvent(new Event('music-core-offline-auto-configured'));
      }else if(method==='POST'){
        // Cleanup must wait until a download has committed its plan.
        const operation=storageWrites.then(()=>store.offlineLock('write',async()=>{
          const write=()=>writeOffline(body,options?.signal);
          if(['remove','trim'].includes(body.action))await store.offlineLock('playback',write);
          else await write();
          if(body.action==='remove')await reclaim();
        }));
        storageWrites=operation.catch(()=>{});
        await operation;
        if(body.action==='auto-refresh')return null as T;
      }
      result={...await store.offlineStorage(await pinnedMedia()),capabilities:{offline_track_retention:true},max_bytes:await store.get<number>('offline-limit')||2*1024**3,
        ...(supportsRollingCache(provider.kind)?{rolling_limit:await rollingLimit()}:{}),
        pending:(await store.scoped<PendingWrite>('outbox')).length+nativePending,download:await store.get('download-state'),
        reclaim_error:await store.get<boolean>('offline-reclaim-error'),pending_save:await store.pendingSaveSummary()};
    }
    else if(path==='/libraries')result=[{id:'remote',name:'음악 소스',kind:provider.kind,status:'complete',path:null,last_scan:null,scan_report:{}}];
    else if(path==='/playlists'){
      if(method==='POST'&&(body.kind==='SMART'||provider.kind!=='subsonic')){
        if(!body.name?.trim()||!['SMART','STATIC'].includes(body.kind)||body.rule&&ruleError(body.rule))throw new CoreApiError('목록 이름과 조건을 확인하세요.',422);
        const list={id:'player:'+crypto.randomUUID(),name:body.name.trim(),kind:body.kind,rule:body.rule||null,entries:body.entries||[],sort_by:body.sort_by||'title',limit:Math.max(1,Math.min(5000,body.limit||5000)),version:1} as Playlist;
        await store.set('local-playlists',[...(await store.get<Playlist[]>('local-playlists')||[]),list]);result=list;
      }else if(method==='POST'){if(body.kind!=='STATIC')throw new CoreApiError('목록 종류를 확인하세요.',422);const response=await provider.request('createPlaylist',{name:body.name,songId:body.entries||[]});result=(await provider.playlist(response.data.playlist.id)).playlist;}
      else result=await provider.playlists(options?.signal);
    }
    else if(path.startsWith('/playlists/')){const id=decodeURIComponent(path.split('/')[2]);
      if(id.startsWith('player:')){const lists=await store.get<Playlist[]>('local-playlists')||[],old=lists.find(p=>p.id===id);if(!old)throw new CoreApiError('목록을 찾을 수 없습니다.',404);
        if(method==='PUT'||method==='DELETE'){if(body?.expected_version!==undefined&&body.expected_version!==old.version)throw new CoreApiError('목록이 변경됐습니다.',409);if(method==='DELETE'){await store.set('local-playlists',lists.filter(p=>p.id!==id));result={};}
          else{if(!body.name?.trim()||!['SMART','STATIC'].includes(body.kind)||body.rule&&ruleError(body.rule))throw new CoreApiError('목록 이름과 조건을 확인하세요.',422);result={...old,...body,id,version:old.version+1,limit:Math.max(1,Math.min(5000,body.limit||old.limit))};await store.set('local-playlists',lists.map(p=>p.id===id?result:p));}}
        else{const value=await provider.playlist(id);result=path.endsWith('/items')?{total:value.items.length,items:value.items}:value.playlist;}
      }else if(method==='DELETE'){await provider.request('deletePlaylist',{id});result={};}
      else {if(method==='PUT'){if(body.kind!=='STATIC')throw new CoreApiError('이 서버는 표준 일반 목록을 지원합니다.',501);await provider.request('createPlaylist',{playlistId:id,songId:body.entries||[]});await provider.request('updatePlaylist',{playlistId:id,name:body.name});}
      const value=await provider.playlist(id);result=path.endsWith('/items')?{total:value.items.length,items:value.items}:value.playlist;}
    }
    else if(path.startsWith('/filter-presets')){
      const key='local-filters',all=await store.get<any[]>(key)||[],id=decodeURIComponent(path.split('/')[2]||'');
      if(!id){const q=(p.get('q')||'').toLocaleLowerCase(),rows=all.filter(v=>v.name.toLocaleLowerCase().includes(q)),offset=Number(p.get('offset'))||0;result={items:rows.slice(offset,offset+Math.min(100,Number(p.get('limit'))||50)).map(({id,name,version})=>({id,name,version})),total:rows.length,offset};}
      else{const old=all.find(v=>v.id===id);if(method==='GET'){if(!old)throw new CoreApiError('필터를 찾을 수 없습니다.',404);result=old;}
        else{const operation='filter-operation:'+body.operation_id,previous=await store.get(operation);if(previous)return previous as T;
          if(body.user_id!==provider.id)throw new CoreApiError('연결 계정이 변경됐습니다.',403);
          if((old?.version||0)!==body.expected_version)throw new CoreApiError('필터가 변경됐습니다.',409);
          if(method==='DELETE'){await store.set(key,all.filter(v=>v.id!==id));result={};}
          else{if(!body.name?.trim()||ruleError(body.rule))throw new CoreApiError('필터 이름과 규칙을 확인하세요.',422);result={id,name:body.name.trim(),rule:body.rule,version:(old?.version||0)+1};await store.set(key,[...all.filter(v=>v.id!==id),result]);}
          await store.set(operation,result);const operations=await store.get<string[]>('filter-operations')||[];operations.push(operation);while(operations.length>128)await store.removeSetting(operations.shift()!);await store.set('filter-operations',operations);
        }}
    }
    else if(path==='/player/mix-tracks'){
      const count=Math.max(1,Math.min(100,Number(body?.count)||30));
      result=await store.catalogSample(await provider.catalogIndex(),body?.rule,count,options?.signal);
      provider.remember(result.items);await store.tracks(result.items);
    }
    else if(path==='/catalog/query'){
      if(body?.selection_limit!=null){
        if(!Number.isInteger(body.selection_limit)||body.selection_limit<1||body.selection_limit>5000)
          throw new CoreApiError('최대 곡 수는 1~5,000 사이의 정수로 입력하세요.',422);
        if(body.library_ids?.some((id:string)=>id!=='remote'))
          throw new CoreApiError('이 라이브러리에 접근할 권한이 없습니다.',403);
      }
      result=await provider.tracks(body||{},options?.signal);
    }
    else if(path==='/browse/albums')result=await provider.albums(p,options?.signal);
    else if(/^\/browse\/albums\/[^/]+\/preferences$/.test(path)){
      const id=decodeURIComponent(path.split('/')[3]),all=await store.get<Record<string,any>>('album-preferences')||{};
      let old=all[id];
      if(!old){const a=(await provider.cached('getAlbum',{id})).data.album;old={version:0,favorite:!!a.starred,rating:a.userRating||0};}
      if(method==='PATCH'){
        if(body.expected_version!==old.version)throw new CoreApiError('앨범 평가가 변경됐습니다.',409);
        result=await store.albumPreference(id,old,body.expected_version,{...(body.favorite!==undefined?{favorite:body.favorite}:{}),...(body.rating!==undefined?{rating:body.rating}:{})});
        if(provider.kind==='subsonic'){
          if(body.favorite!==undefined)await syncLater(body.favorite?'star':'unstar',{albumId:id},'album-favorite:'+id);
          if(body.rating!==undefined&&Number.isInteger(body.rating))await syncLater('setRating',{id,rating:body.rating},'album-rating:'+id);
          else if(body.rating!==undefined)await store.discard('album-rating:'+id);
        }
      }else result=old;
    }
    else if(path==='/browse/album-facets'){
      if(p.get('years_only')==='true')return {years:await store.catalogYears(await provider.catalogIndex(),options?.signal)} as T;
      const [artist,genre]=await Promise.all([provider.cached('getArtists'),provider.cached('getGenres').catch(()=>({data:{genres:{genre:[]}},total:null}))]);
      result={supported:['artist_id','genre','favorite','min_rating'],artists:(artist.data.artists.index||[]).flatMap((i:any)=>i.artist||[]).map((a:any)=>({id:a.id,name:a.name})),genres:(genre.data.genres.genre||[]).map((g:any)=>g.value),years:[],formats:[],libraries:[]};
    }else if(/^\/browse\/artists\/[^/]+$/.test(path)){
      const id=decodeURIComponent(path.split('/').pop()!);
      const scope=provider.kind==='files'?{id,includeSongs:false}:{id};
      const [base,extra]=await Promise.all([provider.cached('getArtist',scope,options?.signal),provider.kind==='files'?Promise.resolve({data:{},total:null}):provider.cached('getArtistInfo2',{id,count:8}).catch(()=>({data:{},total:null}))]);
      const a=base.data.artist,info=(extra.data as Record<string,any>).artistInfo2||{},albums=a.album||[];
      const years=albums.map((v:any)=>Number(v.year)).filter((v:number)=>v>0);
      const genres=[...new Set<string>(albums.flatMap((v:any)=>v.genres?.map((g:any)=>g.name)||[v.genre].filter(Boolean)))];
      const name=a.name||albums[0]?.artist||'';
      const musicbrainzId=info.musicBrainzId||a.musicBrainzId;
      const links=[...(info.lastFmUrl?[{label:'Last.fm',url:info.lastFmUrl}]:[]),...(/^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/i.test(musicbrainzId||'')?[{label:'MusicBrainz',url:`https://musicbrainz.org/artist/${musicbrainzId}`}]:[])];
      result={id,name,aliases:[name],tracks:a.songCount||albums.reduce((n:number,v:any)=>n+(v.songCount||0),0),albums:a.albumCount||albums.length,duration:albums.reduce((n:number,v:any)=>n+(v.duration||0),0),cover_id:a.coverArt||albums[0]?.coverArt||id,
        genres,years:years.length?[Math.min(...years),Math.max(...years)]:[],formats:[],roles:provider.kind==='files'?a.roles||{}:{},collaborators:[],musicbrainz_id:musicbrainzId,
        info:{biography:info.biography||'',image_url:info.largeImageUrl||info.mediumImageUrl||null,links}};
    }else if(path==='/browse/artists'){
      const query=p.get('query')||'';
      const offset=Number(p.get('offset'))||0,limit=Number(p.get('limit'))||48;
      let values,total;
      const identityByName=new Map<string,string|null>();
      if(provider.kind==='files'){
        const page=await provider.cached('getArtistPage',{query,offset,count:limit},options?.signal);
        values=page.data.artists;total=page.total;
      }else{
        values=(await provider.cached('getArtists',{},options?.signal)).data.artists.index.flatMap((i:any)=>i.artist||[]);
        if(query)values=values.filter((a:any)=>a.name.toLocaleLowerCase().includes(query.toLocaleLowerCase()));
        total=values.length;
        const page=values.slice(offset,offset+limit);
        const pageNames=new Set(page.map((artist:any)=>artistNameKey(artist.name)));
        for(const artist of values){
          const name=artistNameKey(artist.name);
          if(!pageNames.has(name))continue;
          const identity=artistRefKey({id:artist.id,name:artist.name,musicbrainz_id:artist.musicBrainzId});
          if(!identityByName.has(name))identityByName.set(name,identity);
          else if(identityByName.get(name)!==identity)identityByName.set(name,null);
        }
        values=page;
      }
      result={total,items:values.map((a:any)=>({id:a.id,name:a.name,albums:a.albumCount||0,tracks:a.songCount||0,
        cover_id:a.coverArt||a.id,musicbrainz_id:a.musicBrainzId,
        ...(a.homonym===true||identityByName.get(artistNameKey(a.name))===null?{homonym:true}:{})}))};
    }else if(path.startsWith('/browse/collections/album/')){
      const id=path.split('/').pop()!,value=await provider.tracks({release_id:id,limit:5000});
      const disc=(t:Track)=>Math.max(1,Math.trunc(Number(t.metadata.disc_number))||1);
      const ordered=value.items.sort((a,b)=>disc(a)-disc(b)||(Number(a.metadata.track_number)||0)-(Number(b.metadata.track_number)||0));
      const discNumber=Number(p.get('disc_number'));
      const rows=discNumber>0?ordered.filter(track=>disc(track)===discNumber):ordered;
      const offset=Number(p.get('offset'))||0,limit=Number(p.get('limit'))||100;
      result={id,kind:'album',name:ordered[0]?.metadata.album||'',version:1,revision:'direct',offset,total:rows.length,
        ...(discNumber>0?{disc_number:discNumber}:{}),unavailable_count:0,items:rows.slice(offset,offset+limit)};
    }else if(path.startsWith('/assets/')){
      const [, ,id,action]=path.split('/');
      if(action==='album-identity'||action==='properties'){
        let album:any,t:Track&{release_id?:string};
        try{t=await provider.track(id);album=(await provider.cached('getAlbum',{id:t.release_id})).data.album;}
        catch(error){if([401,403].includes((error as {status?:number}).status||0))throw error;album=(await provider.cached('getAlbum',{id:p.get('release_id')||id})).data.album;const first=album.song?.[0];if(!first)throw new CoreApiError('앨범 파일 정보를 제공하지 않는 서버입니다.',501);t=(await provider.overlay([songTrack(first)]))[0];provider.remember([t]);}
        const rid=t.release_id||album.id;
        if(action==='album-identity')result={release_id:rid};
        else result={asset_id:t.id,release_id:rid,metadata:t.metadata,file_tags:{},user_tags:t.user_tags,user_tags_version:t.user_tags_version,path:t.path,relative_path:t.path,size_bytes:t.metadata.size_bytes??null,added_at:t.metadata.added_at,library_name:provider.kind==='files'?'음악 폴더':'음악 서버',artwork_state:{hidden:false,version:1},custom_artwork:false,artwork_candidates:[],total_tracks:album.songCount||album.song?.length||1,album_size_bytes:album.song?.reduce((n:number,s:any)=>n+(Number(s.size)||0),0)||null,album_duration:album.duration,tracks:(album.song||[]).slice(0,100).map((s:any)=>({id:s.id,title:s.title,path:s.path||s.title}))};
      }
      else if(action==='file-location'){const t=await provider.track(id);result={asset_id:id,library_id:t.library_id,library_name:provider.kind==='files'?'음악 폴더':'음악 서버',relative_path:t.path};}
      else if(action==='user-tags'){const old=await store.get<any>('tags:'+id)||{tags:{},version:0};if(method==='PUT'){if(old.version!==body.expected_version)throw new CoreApiError('사용자 태그가 변경됐습니다.',409);result={tags:body.values,version:old.version+1};await store.set('tags:'+id,result);await provider.updateTags(id,result.tags,result.version);}else result=old;}
      else if(action==='artwork-state'){result={hidden:false,version:1};if(method!=='GET')throw new CoreApiError('외부 서버의 커버 변경은 해당 서버에서 처리하세요.',501);}
      else if(action==='preferences'){
        if(!preferences.has(id)){const saved=await store.get<any>('preferences:'+id);if(saved)preferences.set(id,saved);else{const current=queue.state.current;const t=current?.asset_id===id?current.track:await provider.track(id);preferences.set(id,{version:1,favorite:!!t.metadata.favorite,rating:Number(t.metadata.rating)||0,overrides:{}});}}
        const old=rememberPreference(id,preferences.get(id)!);
        result=old;
        if(method==='PATCH'){
          if(body.expected_version!==old.version)throw new CoreApiError('좋아요·평점이 변경됐습니다.',409);
          const next={...old,...body,version:old.version+1};await store.set('preferences:'+id,next);rememberPreference(id,next);
          await provider.updateMetadata(id,{favorite:next.favorite,rating:next.rating});
          if(body.favorite!==undefined)await syncLater(body.favorite?'star':'unstar',{id},'favorite:'+id);
          if(body.rating!==undefined&&Number.isInteger(body.rating))await syncLater('setRating',{id,rating:body.rating},'rating:'+id);
          else if(body.rating!==undefined)await store.discard('rating:'+id);
          // Another request may evict this cache entry during the awaited writes.
          // Return the value that was saved, without reading the cache again.
          result=next;
        }
      }else if(action==='lyrics'){
        const value=await provider.cached('getLyricsBySongId',{id}).catch(()=>({data:{},total:null}));
        const first=(value.data as Record<string,any>).lyricsList?.structuredLyrics?.[0];result={source:'서버 가사',synced:!!first?.synced,text:(first?.line||[]).map((l:any)=>l.value).join('\n'),lines:first?.synced?(first.line||[]).map((l:any)=>({time:l.start/1000,text:l.value})):[]};
      }else if(action==='playback-ticket'){await provider.track(id);result={url:provider.stream(id),expires_in:21600};}
      else if(action==='provenance')result={normalized:(await provider.track(id)).metadata,file_tags:{},identity:'provider',mappings:[]};
      else throw new CoreApiError('이 서버에서는 해당 기능을 지원하지 않습니다.',501);
    }else if(path.startsWith('/playback/')){
      const s=queue.state;
      const receipt={command_id:body?.command_id||'',action:body?.action||'',applied_version:s.version};
      if(path==='/playback/sessions')result=[{id:s.id,name:s.name,version:s.version}];
      else if(path==='/playback/current'||path===`/playback/sessions/${s.id}`){await nativeState();result=queue.state;}
      else if(path.endsWith('/commands')){
        const apply=async()=>{
          if(receipts.has(body.command_id))return {session:queue.state,receipt:receipts.get(body.command_id),duplicate:true};
          if(body.expected_version!==queue.state.version)throw new CoreApiError('큐가 변경됐습니다.',409);
          let tracks=body.source?await source(body.source):[];
          if(body.source&&!body.source.offline_plan_id)tracks=await bindCachedMedia(tracks);
          if(options?.signal?.aborted)throw new DOMException('Aborted','AbortError');
          if(receipts.has(body.command_id))return {session:queue.state,receipt:receipts.get(body.command_id),duplicate:true};
          if(body.expected_version!==queue.state.version)throw new CoreApiError('큐가 변경됐습니다.',409);
          const reply={session:queue.command(body.action as Action,body,tracks),receipt,duplicate:false};
          receipt.applied_version=queue.state.version;
          // Publish the receipt before yielding so a retry cannot repeat the batch.
          receipts.set(body.command_id,receipt);while(receipts.size>128)receipts.delete(receipts.keys().next().value!);await saveQueue();
          return reply;
        };
        result=body.source?await store.offlineLock('playback',apply):await apply();
      }else if(path.endsWith('/output/claim')){
        s.output={id:body.client_id,label:'이 기기',generation:s.output.generation+1,connected:true,expires_at:null};
        queue.command('play');await nativeState();result={session:queue.state,receipt,duplicate:false,lease_token:'local',lease_seconds:86400};await saveQueue();
      }else if(path.endsWith('/output/ticket')){
        if(!s.current)throw Error('재생할 곡이 없습니다.');
        const saved=await media(playbackMediaKey(s.current)),stream=decision(body.context,body.start||0);
        let address=saved;
        if(!address){
          if(provider.kind!=='files'&&directMediaRef(s.current.track)?.required)throw Error('저장 파일이 없습니다. 보관 목록을 다시 갱신하세요.');
          await provider.track(s.current.asset_id);
          const url=new URL(provider.stream(s.current.asset_id),'https://player.invalid');
          if(stream.profile){url.searchParams.set('maxBitRate',String(stream.profile.kbps));url.searchParams.set('format','mp3');url.searchParams.set('timeOffset',String(stream.start));}
          address=url.pathname+url.search;
        }
        queue.state.output={...s.output,quality:{...quality,context:body.context,stream}};
        result={url:address,entry_id:s.current.id,playback_id:s.playback_id,quality_version:quality.version,stream};
      }else if(path.endsWith('/output/quality'))result={playback_id:s.playback_id,quality_version:quality.version,stream:decision(body.context)};
      else if(path.endsWith('/output/report')){
        const current=s.current,playback=s.playback_id;
        if(!NativeEndpoint.present()&&body.state==='ended'&&current&&(!body.playback_id||body.playback_id===playback)&&body.entry_id===s.current_entry_id&&body.transport_revision===s.transport_revision&&!(await store.get('listen:'+playback))){
          const count=Number(current.track.metadata.total_play_count||0)+1;await provider.updateMetadata(current.asset_id,{total_play_count:count});
          current.track={...current.track,metadata:{...current.track.metadata,total_play_count:count}};
          const time=Date.now();await store.set('history:'+current.asset_id,{count,last:new Date(time).toISOString()});await store.set('listen:'+playback,true);const listens=await store.get<string[]>('listen-receipts')||[];listens.push(playback);while(listens.length>128)await store.removeSetting('listen:'+listens.shift());await store.set('listen-receipts',listens);await syncLater('scrobble',{id:current.asset_id,time},'scrobble:'+playback);
        }
        result={session:queue.report(body),accepted:true,lease_seconds:86400};
        if(body.state==='ended')await saveQueue();else if(Date.now()-lastReportSave>10000){lastReportSave=Date.now();await store.set('position',queue.state.position);}
      }else throw new CoreApiError('직접 연결에서는 기기 간 공유 세션을 지원하지 않습니다.',501);
    }else throw new CoreApiError('이 기능은 Music Core 서버 연결에서 사용할 수 있습니다.',501);
    if(options?.signal?.aborted)throw new DOMException('Aborted','AbortError');
    return result as T;
  };
}
