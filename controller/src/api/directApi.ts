import {CoreApiError} from './client';
import type {SubsonicProvider} from './musicProvider';
import {songTrack} from './musicProvider';
import {LocalQueue} from '../playback/localQueue';
import type {Track} from '../types';
import type {Action} from '../playback/types';
import type {PlaybackState} from '../playback/types';
import type {PendingWrite} from './playerStore';
import type {StreamPreferences,StreamContext,StreamDecision} from '../playback/streamQuality';
import {NativeEndpoint,nativeRequest} from '../playback/NativeEndpoint';
import {ruleError} from '../ruleValidation';
import type {Playlist} from '../types';
import {connectionRequest} from '../connectionBridge';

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
    const convert=provider.capabilities.transcoding&&!!limit&&(!bitrate||bitrate>limit)&&blobAsset!==queue.state.current?.asset_id;
    return {mode:p.mode,source:{codec:String(m.codec||''),sample_rate:Number(m.sample_rate)||null,bit_depth:Number(m.bit_depth)||null,kbps:bitrate},
      profile:convert?{codec:'mp3',kbps:limit,sample_rate:Math.min(Number(m.sample_rate)||44100,48000)}:null,start:convert?Math.floor(start):0,limit_kbps:limit||null,reasons:convert?['전송 상한']:[],lossy:convert};
  }
  async function media(id:string){
    if(window.MusicCoreHost&&provider.kind!=='files'){const saved=await connectionRequest<{url:string|null}>('media-ticket',{id});if(saved.url){blobAsset=id;return saved.url;}blobAsset=null;}
    if(blobAsset!==id){if(blobURL)URL.revokeObjectURL(blobURL);blobURL=null;blobAsset=null;const blob=await store.media(id);if(blob){blobURL=URL.createObjectURL(blob);blobAsset=id;}}
    return blobURL;
  }
  async function source(value:any):Promise<Track[]>{
    if(value?.asset_ids)return (await provider.tracks({asset_ids:value.asset_ids,limit:5000})).items;
    if(value?.playlist_id)return (await provider.playlist(value.playlist_id)).items;
    if(value?.collection?.kind==='album')return (await provider.tracks({release_id:value.collection.id,limit:5000})).items;
    if(value?.catalog?.kind==='album')return (await provider.tracks({release_id:value.catalog.album_id,limit:5000})).items;
    if(value?.catalog?.kind==='artist')return (await provider.tracks({artist_id:value.catalog.artist_id,limit:5000})).items;
    const tracks:Track[]=[];
    for(let offset=0;offset<5000;offset+=500){const result=await provider.tracks({...value?.catalog_query,offset,limit:500});tracks.push(...result.items);if(result.total>5000)throw Error('한 번에 재생할 수 있는 큐는 5,000곡입니다. 앨범이나 목록을 선택하세요.');if(result.items.length<500)break;}
    return tracks;
  }
  async function writeOffline(body:any,signal?:AbortSignal){
    signal?.throwIfAborted();
    if(body.action==='remove')await store.removePlan(body.id);
    else if(body.action==='trim')await store.trim();
    else if(body.action==='limit')await store.set('offline-limit',body.bytes);
    else if(body.action==='sync'){await flush();if(NativeEndpoint.present()&&provider.kind==='subsonic')await nativeRequest('direct-history-sync');}
    else if(body.action==='save'){
      const tracks=body.source?.asset_ids?.length===0?[]:await source(body.source);
      if(!tracks.length)throw Error('저장할 곡을 선택하세요.');
      const maxBytes=await store.get<number>('offline-limit')||2*1024**3;
      await navigator.storage?.persist?.();
      const sizes=new Map<string,number>();
      let done=0;
      const progress=async(error:string|null=null)=>{
        await store.set('download-state',{name:body.name,total:tracks.length,done,error});
        window.dispatchEvent(new Event('music-core-offline-changed'));
      };
      await progress();
      try{
        for(const track of tracks){
          signal?.throwIfAborted();
          if(!sizes.has(track.id)){
            const bytes=await saveOriginal(track,maxBytes,signal);
            sizes.set(track.id,bytes);
          }
          done++;
          await progress();
        }
        const bytes=[...sizes.values()].reduce((sum,size)=>sum+size,0);
        await store.savePlan({id:body.id||crypto.randomUUID(),name:body.name,trackIds:tracks.map(t=>t.id),bytes,updated:Date.now()});
        await store.set('download-state',null);
        window.dispatchEvent(new Event('music-core-offline-changed'));
      }catch(error){
        await progress(error instanceof Error?error.message:'다운로드 실패');
        throw error;
      }
    }
    if(NativeEndpoint.present()&&['remove','trim'].includes(body.action))await nativeRequest('direct-trim',{retained:(await store.mediaInfo()).map(t=>t.id)});
    if(window.MusicCoreHost&&['remove','trim'].includes(body.action))await connectionRequest('media-trim',{retained:(await store.mediaInfo()).map(t=>t.id)});
  }
  async function saveOriginal(track:Track,maxBytes:number,signal?:AbortSignal){
    if(provider.kind==='files'){
      await store.saveNativeMedia(track,0);
      return 0;
    }
    if(window.MusicCoreHost||NativeEndpoint.present()){
      const spec={id:track.id,max_bytes:maxBytes,spec:track.metadata.provider_media};
      const value=window.MusicCoreHost
        ?await connectionRequest<{bytes:number}>('media-download',spec)
        :await nativeRequest<{bytes:number}>('direct-download',spec,signal,120000);
      await store.saveNativeMedia(track,value.bytes);
      return value.bytes;
    }
    const existing=await store.media(track.id);
    if(existing)return existing.size;
    const response=await fetch(provider.stream(track.id,true),{redirect:'error',signal});
    if(!response.ok)throw Error('원본 다운로드 실패 ('+response.status+').');
    const saved=await response.blob();
    await store.saveMedia(track,saved,maxBytes);
    return saved.size;
  }
  return async function request<T>(input:string,method='GET',body?:any,options?:{signal?:AbortSignal}):Promise<T>{
    if(options?.signal?.aborted)throw new DOMException('Aborted','AbortError');
    const url=new URL(input,'https://player.invalid'),path=url.pathname,p=url.searchParams;
    if(path==='/browse/folders'){
      if(method!=='GET')throw new CoreApiError('폴더 탐색은 조회만 지원합니다.',405);
      return await provider.folders(p,options?.signal) as T;
    }
    await ready;
    if(needsSync&&Date.now()-lastSync>30000)void flush().catch(()=>{});
    if(options?.signal?.aborted)throw new DOMException('Aborted','AbortError');
    let result:any;
    if(path==='/status'){result=await provider.status();void flush().catch(()=>{});}
    else if(path.startsWith('/stream-settings/')){
      if(method==='PUT'){if(body.expected_version!==quality.version)throw new CoreApiError('전송 설정이 변경됐습니다.',409);quality={version:quality.version+1,preferences:body.preferences};await store.set('quality',quality);}result=quality;
    }
    else if(path==='/player/offline'){
      if(method==='POST'){
        // Cleanup must wait until a download has committed its plan.
        const operation=storageWrites.then(()=>writeOffline(body,options?.signal));
        storageWrites=operation.catch(()=>{});
        await operation;
      }
      result={plans:await store.plans(),used_bytes:(await store.mediaInfo()).reduce((sum,t)=>sum+t.bytes,0),max_bytes:await store.get<number>('offline-limit')||2*1024**3,
        pending:(await store.scoped<PendingWrite>('outbox')).length+nativePending,download:await store.get('download-state')};
    }
    else if(path==='/libraries')result=[{id:'remote',name:'음악 소스',kind:provider.kind,status:'complete',path:null,last_scan:null,scan_report:{}}];
    else if(path==='/playlists'){
      if(method==='POST'&&(body.kind==='SMART'||provider.kind!=='subsonic')){
        if(!body.name?.trim()||!['SMART','STATIC'].includes(body.kind)||body.rule&&ruleError(body.rule))throw new CoreApiError('목록 이름과 조건을 확인하세요.',422);
        const list={id:'player:'+crypto.randomUUID(),name:body.name.trim(),kind:body.kind,rule:body.rule||null,entries:body.entries||[],sort_by:body.sort_by||'title',limit:Math.max(1,Math.min(5000,body.limit||5000)),version:1} as Playlist;
        await store.set('local-playlists',[...(await store.get<Playlist[]>('local-playlists')||[]),list]);result=list;
      }else if(method==='POST'){if(body.kind!=='STATIC')throw new CoreApiError('목록 종류를 확인하세요.',422);const response=await provider.request('createPlaylist',{name:body.name,songId:body.entries||[]});result=(await provider.playlist(response.data.playlist.id)).playlist;}
      else result=await provider.playlists();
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
    else if(path==='/catalog/query')result=await provider.tracks(body||{},options?.signal);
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
      const [base,extra]=await Promise.all([provider.cached('getArtist',{id}),provider.kind==='files'?Promise.resolve({data:{},total:null}):provider.cached('getArtistInfo2',{id,count:8}).catch(()=>({data:{},total:null}))]);
      const a=base.data.artist,info=(extra.data as Record<string,any>).artistInfo2||{},albums=a.album||[];
      const years=albums.map((v:any)=>Number(v.year)).filter((v:number)=>v>0);
      const genres=[...new Set<string>(albums.flatMap((v:any)=>v.genres?.map((g:any)=>g.name)||[v.genre].filter(Boolean)))];
      const name=a.name||albums[0]?.artist||'';
      const musicbrainzId=info.musicBrainzId||a.musicBrainzId;
      const links=[...(info.lastFmUrl?[{label:'Last.fm',url:info.lastFmUrl}]:[]),...(/^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/i.test(musicbrainzId||'')?[{label:'MusicBrainz',url:`https://musicbrainz.org/artist/${musicbrainzId}`}]:[])];
      result={id,name,aliases:[name],tracks:a.songCount||albums.reduce((n:number,v:any)=>n+(v.songCount||0),0),albums:a.albumCount||albums.length,duration:albums.reduce((n:number,v:any)=>n+(v.duration||0),0),cover_id:a.coverArt||albums[0]?.coverArt||id,
        genres,years:years.length?[Math.min(...years),Math.max(...years)]:[],formats:[],roles:{},collaborators:[],musicbrainz_id:musicbrainzId,
        info:{biography:info.biography||'',image_url:info.largeImageUrl||info.mediumImageUrl||null,links}};
    }else if(path==='/browse/artists'){
      let values=(await provider.cached('getArtists')).data.artists.index.flatMap((i:any)=>i.artist||[]);
      if(p.get('query'))values=values.filter((a:any)=>a.name.toLocaleLowerCase().includes(p.get('query')!.toLocaleLowerCase()));
      const offset=Number(p.get('offset'))||0,limit=Number(p.get('limit'))||48;
      result={total:values.length,items:values.slice(offset,offset+limit).map((a:any)=>({id:a.id,name:a.name,albums:a.albumCount||0,tracks:a.songCount||0,cover_id:a.coverArt||a.id}))};
    }else if(path.startsWith('/browse/collections/album/')){
      const id=path.split('/').pop()!,value=await provider.tracks({release_id:id,limit:5000});
      const disc=(t:Track)=>Math.max(1,Math.trunc(Number(t.metadata.disc_number))||1);
      const rows=value.items.sort((a,b)=>disc(a)-disc(b)||(Number(a.metadata.track_number)||0)-(Number(b.metadata.track_number)||0));
      const offset=Number(p.get('offset'))||0,limit=Number(p.get('limit'))||100;
      result={id,kind:'album',name:rows[0]?.metadata.album||'',version:1,revision:'direct',offset,total:rows.length,unavailable_count:0,items:rows.slice(offset,offset+limit)};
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
        if(!preferences.has(id)){const saved=await store.get<any>('preferences:'+id);if(saved)preferences.set(id,saved);else{const t=await provider.track(id);preferences.set(id,{version:1,favorite:!!t.metadata.favorite,rating:Number(t.metadata.rating)||0,overrides:{}});}}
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
        if(receipts.has(body.command_id))return {session:queue.state,receipt:receipts.get(body.command_id),duplicate:true} as T;
        if(body.expected_version!==s.version)throw new CoreApiError('큐가 변경됐습니다.',409);
        const tracks=body.source?await source(body.source):[];
        // Source loading can outlive cancellation or a newer transport/queue edit.
        // Recheck immediately before the synchronous mutation, as Core's CAS does.
        if(options?.signal?.aborted)throw new DOMException('Aborted','AbortError');
        if(receipts.has(body.command_id))return {session:queue.state,receipt:receipts.get(body.command_id),duplicate:true} as T;
        if(body.expected_version!==queue.state.version)throw new CoreApiError('큐가 변경됐습니다.',409);
        result={session:queue.command(body.action as Action,body,tracks),receipt,duplicate:false};receipt.applied_version=queue.state.version;
        // Publish the receipt before yielding to storage so an in-flight retry
        // cannot apply the same batch twice.
        receipts.set(body.command_id,receipt);while(receipts.size>128)receipts.delete(receipts.keys().next().value!);await saveQueue();
      }else if(path.endsWith('/output/claim')){
        s.output={id:body.client_id,label:'이 기기',generation:s.output.generation+1,connected:true,expires_at:null};
        queue.command('play');await nativeState();result={session:queue.state,receipt,duplicate:false,lease_token:'local',lease_seconds:86400};await saveQueue();
      }else if(path.endsWith('/output/ticket')){
        if(!s.current)throw Error('재생할 곡이 없습니다.');const saved=await media(s.current.asset_id),stream=decision(body.context,body.start||0);
        await provider.track(s.current.asset_id);
        const url=new URL(provider.stream(s.current.asset_id),'https://player.invalid');if(stream.profile){url.searchParams.set('maxBitRate',String(stream.profile.kbps));url.searchParams.set('format','mp3');url.searchParams.set('timeOffset',String(stream.start));}
        queue.state.output={...s.output,quality:{...quality,context:body.context,stream}};
        result={url:saved||url.pathname+url.search,entry_id:s.current.id,playback_id:s.playback_id,quality_version:quality.version,stream};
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
