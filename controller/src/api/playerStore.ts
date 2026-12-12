import {openDB, type IDBPDatabase} from 'idb';
import type {ArtistRole,Track} from '../types';
import {rulePredicate} from './localRules';
import {withDirectMedia} from './directOriginal';
import {trackRetention, type MediaBinding, type RetentionFileProbe} from './offlineTrackRetention';

export type PendingWrite={id:string;endpoint:string;params:Record<string,unknown>;created:number;revision?:string;error?:string};
export type OfflineAutoMode='unmetered'|'online';
export type OfflineAutoFailure='storage'|'source'|'auth'|'connection'|'unknown';
export type OfflineAutoRefresh={mode:OfflineAutoMode;next:number;last?:number;failed?:boolean;failure?:OfflineAutoFailure};
export type ArtistOfflineSource={artist_id:string;artist_role?:ArtistRole};
export type OfflineSource={asset_ids:string[]}|{playlist_id:string}|ArtistOfflineSource|{genre:string}|{favorites:true};
export type OfflinePlan={id:string;name:string;trackIds:string[];bytes:number;updated:number;coreAssetIds?:string[];playlistId?:string;artistSource?:ArtistOfflineSource;genre?:string;favorites?:true;autoRefresh?:OfflineAutoRefresh;redownloadId?:string};
export const planRefreshSource=(plan?:OfflinePlan)=>plan?.artistSource??(plan?.genre?{genre:plan.genre}:
  plan?.playlistId?{playlist_id:plan.playlistId}:plan?.favorites?{favorites:true as const}:undefined);
export const sameArtistOfflineSource=(a?:ArtistOfflineSource,b?:ArtistOfflineSource)=>a?.artist_id===b?.artist_id&&a?.artist_role===b?.artist_role;
export type SavedMediaInfo={id:string;bytes:number;native?:boolean;assetId?:string;sourceTag?:string};
export type PendingSaveRequest={action:'save'|'refresh';id?:unknown;name?:unknown;source?:unknown};
export type PendingSave={id:string;name:string;request:PendingSaveRequest;total:number;keys:string[];
  signature?:string;target?:[string,number]|null;bindings?:MediaBinding[]};
export type PendingSaveStatus='pending'|'partial'|'error'|'auth_required';
type PendingSaveProgress={id:string;done:number;error:string|null;failure?:'auth_required'};
const pendingSaveKey='offline-pending-save';
const pendingSaveProgressKey='offline-pending-save-progress';
export type OfflinePlanStorage={id:string;stored_bytes:number;shared_bytes:number;reclaimable_bytes:number};
type OfflineSettings={get(key:string):Promise<unknown>;put(value:unknown,key:string):Promise<unknown>;delete(key:string):Promise<void>};
type PlanPointers=[string,unknown][];
export function samePlanOrder(a:string[],b:string[]){return a.length===b.length&&a.every((id,index)=>id===b[index]);}
let database:Promise<IDBPDatabase>|undefined;
function db(){
  return database??=openDB('music-core.player',2,{upgrade(value){
    for(const name of ['settings','tracks','media','mediaInfo','plans','outbox'])if(!value.objectStoreNames.contains(name))value.createObjectStore(name);
    if(!value.objectStoreNames.contains('catalog')){const catalog=value.createObjectStore('catalog');for(const field of ['title','artist','album','year','total_play_count'])catalog.createIndex(field,['generation',field]);}
  },blocking(){void database?.then(value=>value.close());database=undefined;},terminated(){database=undefined;}});
}
/** Stable origin + connection ID keeps accounts isolated across app updates.
 * idb owns transaction completion/version-change handling; network awaits never
 * occur inside a write transaction. Binary media is never read for list views.
 */
export class PlayerStore {
  constructor(readonly scope:string){}
  key(id:string){return `${this.scope}:${id}`;}
  async offlineLock<T>(lane:'write'|'playback',run:()=>Promise<T>):Promise<T>{
    const locks=globalThis.navigator?.locks;
    return locks?locks.request(this.key('offline:'+lane),run):run();
  }
  async get<T>(id:string):Promise<T|undefined>{return (await db()).get('settings',this.key(id));}
  async getMany<T>(ids:string[]):Promise<Array<T|undefined>>{
    const tx=(await db()).transaction('settings','readonly');
    const values=await Promise.all(ids.map(id=>tx.store.get(this.key(id))));
    await tx.done;return values;
  }
  async set(id:string,value:unknown){return (await db()).put('settings',value,this.key(id));}
  async setMany(values:[string,unknown][]){
    const tx=(await db()).transaction('settings','readwrite');
    for(const [id,value] of values)void tx.store.put(value,this.key(id));
    await tx.done;
  }
  async albumPreference(id:string,base:{version:number;favorite:boolean;rating:number},expected:number,patch:Record<string,unknown>){
    const tx=(await db()).transaction('settings','readwrite'),key=this.key('album-preferences');
    const all=await tx.store.get(key)||{},old=all[id]||base;
    if(old.version!==expected){tx.abort();await tx.done.catch(()=>{});throw Error('앨범 평가가 변경됐습니다.');}
    const next={...old,...patch,version:old.version+1};await tx.store.put({...all,[id]:next},key);await tx.done;return next;
  }
  async removeSetting(id:string){return (await db()).delete('settings',this.key(id));}
  async discard(id:string){return (await db()).delete('outbox',this.key(id));}
  async tracks(items:Track[]){const tx=(await db()).transaction('tracks','readwrite');for(const item of items)void tx.store.put(item,this.key(item.id));await tx.done;}
  async indexTracks(generation:string,items:Track[]){
    const tx=(await db()).transaction('catalog','readwrite');
    for(const track of items){const m=track.metadata,normalize=(v:unknown)=>String(Array.isArray(v)?v.join(', '):v||'').normalize('NFKC').toLocaleLowerCase();
      void tx.store.put({generation,track,title:normalize(m.title),artist:normalize(m.artist),album:normalize(m.album),year:Number(m.year)||0,total_play_count:Number(m.total_play_count)||0},`${generation}:${track.id}`);
    }await tx.done;
  }
  async catalogYears(generation:string,signal?:AbortSignal){
    const index=(await db()).transaction('catalog').store.index('year');
    let cursor=await index.openCursor(IDBKeyRange.bound([generation,1],[generation,Infinity]),'nextunique');const years:number[]=[];
    while(cursor){if(signal?.aborted)throw new DOMException('Aborted','AbortError');years.push(Number((cursor.key as IDBValidKey[])[1]));cursor=await cursor.continue();}return years;
  }
  async catalogSample(generation:string,rule:import('../types').Rule|undefined,count:number,signal?:AbortSignal){
    const matches=rulePredicate(rule),items:Track[]=[];let seen=0;
    let cursor=await (await db()).transaction('catalog').store.openCursor(IDBKeyRange.bound(`${generation}:`,`${generation}:\uffff`));
    // Reservoir sampling retains count tracks, never the entire catalog array.
    while(cursor){if(signal?.aborted)throw new DOMException('Aborted','AbortError');const t:Track=cursor.value.track;
      if(t.available&&matches(t)){seen++;if(items.length<count)items.push(t);else{const n=Math.floor(crypto.getRandomValues(new Uint32Array(1))[0]/2**32*seen);if(n<count)items[n]=t;}}
      cursor=await cursor.continue();
    }return {items,total:seen};
  }
  async catalogPage(generation:string,query:Record<string,any>,options?:{signal?:AbortSignal;filter?:(track:Track)=>boolean}){
    options?.signal?.throwIfAborted();
    const sort=['title','artist','album','year','total_play_count'].includes(query.sort_by)?query.sort_by:'title';
    const min=sort==='year'||sort==='total_play_count'?-Infinity:'',max=sort==='year'||sort==='total_play_count'?Infinity:'\uffff';
    const frequent=sort==='total_play_count'&&query.rule?.kind==='condition'&&query.rule.field==='total_play_count'&&query.rule.op==='gt'&&query.rule.value===0;
    const bounds=IDBKeyRange.bound([generation,frequent?Number.MIN_VALUE:min],[generation,max]);
    const index=(await db()).transaction('catalog').store.index(sort),offset=query.offset||0;
    let cursor=await index.openCursor(bounds,query.descending?'prev':'next');const items:Track[]=[];
    const selectionLimit=query.selection_limit;
    if(selectionLimit==null&&!options?.filter&&query.include_unavailable!==false&&(!query.rule||frequent)){const total=await index.count(bounds);if(cursor&&offset)cursor=await cursor.advance(offset);while(cursor&&items.length<(query.limit||100)){items.push(cursor.value.track);cursor=await cursor.continue();}return {total,items};}
    const matches=rulePredicate(query.rule);let total=0,knownBytes=0n,unknownCount=0;
    // Iterate the durable index. Retain only the requested page, never an array
    // containing the complete library or decoded media.
    while(cursor){
      options?.signal?.throwIfAborted();
      const track=cursor.value.track;
      if((query.include_unavailable!==false||track.available)&&matches(track)&&(!options?.filter||options.filter(track))){
        if(total>=offset&&items.length<(query.limit||100))items.push(track);
        if(selectionLimit!=null&&total<selectionLimit){
          const raw=track.metadata.size_bytes;
          const size=typeof raw==='string'&&/^[0-9]{1,30}$/.test(raw)?BigInt(raw):
            typeof raw==='number'&&Number.isSafeInteger(raw)?BigInt(raw):0n;
          if(size>0n)knownBytes+=size;
          else unknownCount++;
        }
        total++;
      }
      cursor=await cursor.continue();
    }
    return {total,items,...(selectionLimit==null?{}:{selection_storage:{
      selected_count:Math.min(total,selectionLimit),known_bytes:knownBytes.toString(),unknown_count:unknownCount,
    }})};
  }
  async clearIndex(generation:string){const tx=(await db()).transaction('catalog','readwrite');let cursor=await tx.store.openCursor(IDBKeyRange.bound(`${generation}:`,`${generation}:\uffff`));while(cursor){void cursor.delete();cursor=await cursor.continue();}await tx.done;}
  async track(id:string):Promise<Track|undefined>{return (await db()).get('tracks',this.key(id));}
  async updateMetadata(id:string,changes:Record<string,unknown>){
    const saved=await this.get<{generation:string}>('catalog-index');
    const tx=(await db()).transaction(['tracks','catalog'],'readwrite');
    const track=await tx.objectStore('tracks').get(this.key(id));
    if(track)void tx.objectStore('tracks').put({...track,metadata:{...track.metadata,...changes}},this.key(id));
    if(saved){const key=`${saved.generation}:${id}`,row=await tx.objectStore('catalog').get(key);if(row)void tx.objectStore('catalog').put({...row,total_play_count:changes.total_play_count??row.total_play_count,track:{...row.track,metadata:{...row.track.metadata,...changes}}},key);}
    await tx.done;
  }
  async scoped<T>(store:string):Promise<T[]>{const tx=(await db()).transaction(store);return tx.store.getAll(IDBKeyRange.bound(this.key(''),this.key('\uffff')));}
  async enqueue(value:PendingWrite){return (await db()).put('outbox',{...value,revision:value.revision||crypto.randomUUID()},this.key(value.id));}
  async hasPendingSongFavorites(){
    const range=IDBKeyRange.bound(this.key('favorite:'),this.key('favorite;'),false,true);
    return (await db()).count('outbox',range).then(count=>count>0);
  }
  async flush(send:(endpoint:string,params:Record<string,unknown>)=>Promise<unknown>){
    // Sequential delivery preserves favorite/rating edits. Each scrobble retains
    // its original timestamp, making transport retries idempotent on the server.
    for(const item of (await this.scoped<PendingWrite>('outbox')).sort((a,b)=>a.created-b.created)){
      try{await send(item.endpoint,item.params);const tx=(await db()).transaction('outbox','readwrite');const current=await tx.store.get(this.key(item.id));if(current?.revision===item.revision)void tx.store.delete(this.key(item.id));await tx.done;}
      catch(e){const tx=(await db()).transaction('outbox','readwrite');const current=await tx.store.get(this.key(item.id));if(current?.revision===item.revision)void tx.store.put({...item,error:e instanceof Error?e.message:'전송 실패'},this.key(item.id));await tx.done;break;}
    }
  }
  async media(id:string):Promise<Blob|undefined>{return (await db()).get('media',this.key(id));}
  async mediaInfo(){return this.scoped<SavedMediaInfo>('mediaInfo');}
  async nativeMediaInfo(id:string):Promise<SavedMediaInfo|undefined>{
    return (await db()).get('mediaInfo',this.key(id));
  }
  async hasPlanMedia(ids:string[]){
    const tx=(await db()).transaction('mediaInfo');
    const keys=await Promise.all([...new Set(ids)].map(id=>tx.store.getKey(this.key(id))));
    return keys.every(key=>key!==undefined);
  }
  async plans(){return this.scoped<OfflinePlan>('plans');}
  async offlineStorage(pinned:string[]){
    const tx=(await db()).transaction(['plans','mediaInfo','settings'],'readonly');
    const range=IDBKeyRange.bound(this.key(''),this.key('\uffff'));
    const [plans,files]:[OfflinePlan[],SavedMediaInfo[]]=await Promise.all([
      tx.objectStore('plans').getAll(range),tx.objectStore('mediaInfo').getAll(range),
    ]);
    const staged=await this.readStagedMediaKeys(tx.objectStore('settings'),plans);
    await tx.done;
    const protectedKeys=new Set([...pinned,...staged]);
    const owners=new Map<string,string|null>();
    for(const plan of plans)for(const id of plan.trackIds){
      if(!owners.has(id))owners.set(id,plan.id);
      else if(owners.get(id)!==plan.id)owners.set(id,null);
    }
    const sizes=new Map(files.map(file=>[file.id,file.bytes]));
    const plan_storage=plans.map(plan=>{
      const usage:OfflinePlanStorage={id:plan.id,stored_bytes:0,shared_bytes:0,reclaimable_bytes:0};
      for(const id of new Set(plan.trackIds)){
        const bytes=sizes.get(id)??0;
        usage.stored_bytes+=bytes;
        if(owners.get(id)===null)usage.shared_bytes+=bytes;
        else if(!protectedKeys.has(id))usage.reclaimable_bytes+=bytes;
      }
      return usage;
    });
    let used_bytes=0,trim_bytes=0;
    for(const file of files){
      used_bytes+=file.bytes;
      if(!owners.has(file.id)&&!protectedKeys.has(file.id))trim_bytes+=file.bytes;
    }
    return {plans,used_bytes,trim_bytes,plan_storage};
  }
  async trackRetention(asset:string,planId:string|undefined,queues:{current:MediaBinding[];saved:MediaBinding[]},sourceReference=false,probe?:RetentionFileProbe){
    const tx=(await db()).transaction(['plans','mediaInfo','settings'],'readonly');
    const range=IDBKeyRange.bound(this.key(''),this.key('￿'));
    const [plans,files,pending]:[OfflinePlan[],SavedMediaInfo[],PendingSave|undefined]=await Promise.all([
      tx.objectStore('plans').getAll(range),tx.objectStore('mediaInfo').getAll(range),
      tx.objectStore('settings').get(this.key(pendingSaveKey)),
    ]);
    const indexed=new Map(files.map(file=>[file.id,file]));
    const plansWithDraft=plans.filter(plan=>plan.redownloadId);
    const settings=tx.objectStore('settings');
    const stages=await Promise.all(plansWithDraft.map(plan=>Promise.all([
      settings.get(this.stageKey(plan.redownloadId!)) as Promise<string[]|undefined>,
      settings.get(this.stageBindingKey(plan.redownloadId!)) as Promise<MediaBinding[]|undefined>,
    ])));
    await tx.done;
    const references:Parameters<typeof trackRetention>[3]=plans.map(plan=>({
      kind:'published_plan',plan,bindings:plan.trackIds.map((key,index)=>[plan.coreAssetIds?.[index]??indexed.get(key)?.assetId??key,key]),
    }));
    for(const [index,[keys,bindings]] of stages.entries())if(keys)references.push({
      kind:'partial_download',plan:plansWithDraft[index],bindings:bindings??keys.map(key=>[indexed.get(key)?.assetId??key,key]),
    });
    if(pending?.signature)references.push({kind:'partial_download',
      plan:plans.find(plan=>plan.id===pending.target?.[0]),bindings:pending.bindings??pending.keys.map(key=>[indexed.get(key)?.assetId??key,key])});
    references.push({kind:'current_queue',bindings:queues.current},{kind:'saved_queue',bindings:queues.saved});
    return trackRetention(asset,planId,files,references,sourceReference,probe);
  }
  async plan(id:string):Promise<OfflinePlan|undefined>{return (await db()).get('plans',this.key(id));}
  async savedTracks(id:string,requireMedia=true):Promise<Track[]>{
    const tx=(await db()).transaction(['plans','tracks','mediaInfo'],'readonly');
    const plan:OfflinePlan|undefined=await tx.objectStore('plans').get(this.key(id));
    if(!plan?.trackIds.length)throw Error('재생할 보관 목록을 찾을 수 없습니다.');
    const tracks=new Map<string,Track>();
    await Promise.all([...new Set(plan.trackIds)].map(async asset=>{
      const key=this.key(asset);
      const [track,media]=await Promise.all([tx.objectStore('tracks').get(key),requireMedia?tx.objectStore('mediaInfo').get(key):true]);
      if(track&&media)tracks.set(asset,track);
    }));
    await tx.done;
    return plan.trackIds.map(asset=>{
      const track=tracks.get(asset);
      if(!track)throw Error('보관 목록에서 저장된 곡을 찾을 수 없습니다.');
      return withDirectMedia(track,{key:asset,required:true});
    });
  }
  async saveMedia(track:Track,blob:Blob,maxBytes:number,key=track.id,sourceTag?:string){
    const tx=(await db()).transaction(['media','mediaInfo','tracks'],'readwrite');
    const info=tx.objectStore('mediaInfo');
    const rows: {id:string;bytes:number}[]=await info.getAll(IDBKeyRange.bound(this.key(''),this.key('\uffff')));
    const used=rows.reduce((sum,item)=>sum+(item.id===key?0:item.bytes),0);
    if(used+blob.size>maxBytes){tx.abort();await tx.done.catch(()=>{});throw Error('오프라인 저장 한도를 넘었습니다. 보관 목록을 정리하거나 한도를 늘리세요.');}
    void tx.objectStore('media').put(blob,this.key(key));void info.put({id:key,bytes:blob.size,assetId:track.id,sourceTag},this.key(key));
    void tx.objectStore('tracks').put(track,this.key(key));await tx.done;
  }
  async saveNativeMedia(track:Track,bytes:number,key=track.id,original?:{assetId:string;sourceTag?:string}){
    const tx=(await db()).transaction(['mediaInfo','tracks'],'readwrite');
    void tx.objectStore('mediaInfo').put({id:key,bytes,native:true,...original},this.key(key));
    void tx.objectStore('tracks').put(track,this.key(key));await tx.done;
  }
  async savePlan(value:OfflinePlan,pointers:PlanPointers=[],pendingId?:string){
    const tx=(await db()).transaction(['plans','settings','mediaInfo'],'readwrite');
    const settings=tx.objectStore('settings'),plans=tx.objectStore('plans'),key=this.key(value.id);
    if(pendingId){
      const info=tx.objectStore('mediaInfo');
      const [current,files]=await Promise.all([plans.get(key),
        Promise.all([...new Set(value.trackIds)].map(id=>info.getKey(this.key(id))))]);
      if(files.some(file=>file===undefined)){await tx.done;throw Error('일부 저장 파일을 확인할 수 없습니다.');}
      await this.clearPublishedSave(settings,pendingId,current??null);
      if(current)value={...value,updated:Math.max(value.updated,current.updated+1)};
    }
    await plans.put(value,key);
    await this.publishPlanMedia(settings,value.trackIds,pointers);
    await tx.done;
  }
  async setPlanAutoRefresh(id:string,mode:OfflineAutoMode|null){
    const tx=(await db()).transaction('plans','readwrite'),key=this.key(id);
    const plan:OfflinePlan|undefined=await tx.store.get(key);
    if(!plan||!planRefreshSource(plan)){await tx.done;throw Error('자동 갱신할 보관 목록을 찾을 수 없습니다.');}
    if(plan.autoRefresh?.mode!==mode){
      if(mode)plan.autoRefresh={mode,next:0};
      else delete plan.autoRefresh;
      await tx.store.put(plan,key);
    }
    await tx.done;
  }
  async claimPlanAutoRefresh(network:string,now:number,reservedUntil:number){
    const tx=(await db()).transaction('plans','readwrite');
    const plans:OfflinePlan[]=await tx.store.getAll(IDBKeyRange.bound(this.key(''),this.key('\uffff')));
    const plan=plans.filter(p=>planRefreshSource(p)&&!p.redownloadId&&p.autoRefresh&&p.autoRefresh.next<=now&&
      (p.autoRefresh.mode==='online'||network==='unmetered')).sort((a,b)=>a.autoRefresh!.next-b.autoRefresh!.next)[0];
    if(plan?.autoRefresh){
      plan.autoRefresh.next=reservedUntil;
      await tx.store.put(plan,this.key(plan.id));
    }
    await tx.done;
    return plan;
  }
  async finishPlanAutoRefresh(id:string,reservation:number,next:number,result?:{last:number;failure?:OfflineAutoFailure}){
    const tx=(await db()).transaction('plans','readwrite'),key=this.key(id);
    const plan:OfflinePlan|undefined=await tx.store.get(key);
    if(plan?.autoRefresh?.next===reservation){
      plan.autoRefresh=result
        ?{mode:plan.autoRefresh.mode,next,last:result.last,failed:!!result.failure,...(result.failure?{failure:result.failure}:{})}
        :{...plan.autoRefresh,next};
      await tx.store.put(plan,key);
    }
    await tx.done;
  }
  private stageSetting(id:string){return 'offline-redownload:'+id;}
  private stageKey(id:string){return this.key(this.stageSetting(id));}
  private stageBindingKey(id:string){return this.key('offline-redownload-bindings:'+id);}
  async stagedMediaKeys(plans?:OfflinePlan[]){
    const rows=plans??await this.plans();
    const tx=(await db()).transaction('settings','readonly');
    const keys=await this.readStagedMediaKeys(tx.store,rows);
    await tx.done;
    return keys;
  }
  async pendingSave(){return this.get<PendingSave>(pendingSaveKey);}
  async pendingSaveSummary(){
    const [meta,state]=await this.getMany<PendingSave|PendingSaveProgress>([pendingSaveKey,pendingSaveProgressKey]);
    const pending=meta as PendingSave|undefined,progress=state as PendingSaveProgress|undefined;
    if(!pending)return null;
    const {id,name,total}=pending;
    const current=progress?.id===id?progress:undefined;
    const done=current?.done??0,error=current?.error??null;
    const status:PendingSaveStatus=current?.failure==='auth_required'?'auth_required':
      error?(done?'partial':'error'):'pending';
    return {id,name,total,done,error,status};
  }
  async beginPendingSave(request:PendingSaveRequest){
    const pending:PendingSave={id:crypto.randomUUID(),request,name:typeof request.name==='string'?request.name:'보관 목록',
      total:0,keys:[]};
    const tx=(await db()).transaction('settings','readwrite'),key=this.key(pendingSaveKey);
    if(await tx.store.getKey(key)!==undefined){
      await tx.done;
      throw Error('기존 보관 다운로드를 계속하거나 취소한 뒤 새로 요청하세요.');
    }
    await tx.store.put(pending,key);
    await tx.store.put({id:pending.id,done:0,error:null},this.key(pendingSaveProgressKey));
    await tx.done;
    return pending;
  }
  private async editPendingSave<T>(id:string,edit:(current:PendingSave)=>T){
    const tx=(await db()).transaction('settings','readwrite'), key=this.key(pendingSaveKey);
    const current:PendingSave|undefined=await tx.store.get(key);
    if(!current||current.id!==id){await tx.done;throw Error('보관 다운로드가 변경됐습니다. 목록을 다시 확인하세요.');}
    const result=edit(current);
    await tx.store.put(current,key);
    await tx.done;
    return result;
  }
  async bindPendingSaveTarget(id:string,plan?:OfflinePlan){
    await this.editPendingSave(id,current=>{
      const target:[string,number]|null=plan?[plan.id,plan.updated]:null;
      if(current.target!==undefined&&(current.target?.[0]!==target?.[0]||current.target?.[1]!==target?.[1]))
        throw Error('보관 목록이 변경됐습니다. 새 보관을 요청하세요.');
      current.target=target;
    });
  }
  async preparePendingSave(id:string,name:string,total:number,keys:string[],signature:string,bindings?:MediaBinding[]){
    await this.editPendingSave(id,current=>{
      if(current.signature!==undefined&&current.signature!==signature)
        throw Error('원본 또는 보관 목록이 변경됐습니다. 새 보관을 요청하세요.');
      Object.assign(current,{name,total,keys,signature,bindings});
    });
    const progress=await this.get<PendingSaveProgress>(pendingSaveProgressKey);
    return progress?.id===id?progress.done:0;
  }
  async updatePendingSave(id:string,error:string|null,done?:number,failure?:PendingSaveProgress['failure']){
    const tx=(await db()).transaction('settings','readwrite'),key=this.key(pendingSaveProgressKey);
    const current:PendingSaveProgress|undefined=await tx.store.get(key);
    if(current?.id!==id){await tx.done;throw Error('보관 다운로드가 변경됐습니다. 목록을 다시 확인하세요.');}
    // Writes are sequential. Keep a compact verified prefix across crashes even
    // if a retry is interrupted while rechecking its already downloaded files.
    await tx.store.put({id,error,done:Math.max(current.done,done??0),...(failure?{failure}:{})},key);
    await tx.done;
  }
  async cancelPendingSave(id:string){
    const tx=(await db()).transaction('settings','readwrite'),key=this.key(pendingSaveKey);
    const current:PendingSave|undefined=await tx.store.get(key);
    if(current?.id!==id){await tx.done;throw Error('보관 다운로드가 변경됐습니다. 목록을 다시 확인하세요.');}
    await tx.store.delete(key);
    await tx.store.delete(this.key(pendingSaveProgressKey));
    const progressKey=this.key('download-state'),progress=await tx.store.get(progressKey);
    if(progress?.name===current.name&&progress.total===current.total&&!progress.planId)await tx.store.delete(progressKey);
    await tx.done;
  }
  private async clearPublishedSave(settings:OfflineSettings,id?:string,existing?:OfflinePlan|null){
    if(!id)return;
    const key=this.key(pendingSaveKey),current=await settings.get(key) as PendingSave|undefined;
    if(current?.id!==id||existing!==undefined&&(current.target?.[0]!==existing?.id||current.target?.[1]!==existing?.updated))
      throw Error('보관 다운로드가 변경됐습니다. 목록을 다시 확인하세요.');
    await settings.delete(key);
    await settings.delete(this.key(pendingSaveProgressKey));
  }
  private async readStagedMediaKeys(settings:Pick<OfflineSettings,'get'>,plans:OfflinePlan[]){
    const [pending,...stages]=await Promise.all([
      settings.get(this.key(pendingSaveKey)) as Promise<PendingSave|undefined>,
      ...plans.flatMap(plan=>plan.redownloadId?[settings.get(this.stageKey(plan.redownloadId)) as Promise<string[]|undefined>]:[]),
    ]);
    return [...(pending?.keys??[]),...stages.flatMap(keys=>keys??[])];
  }
  private async retireMedia(settings:OfflineSettings,ids:string[]){
    if(!ids.length)return;
    const key=this.key('offline-retired'),pending=await settings.get(key) as string[]|undefined;
    await settings.put([...new Set([...(pending??[]),...ids])],key);
  }
  async stagePlanMedia(ids:string[]){
    if(!globalThis.navigator?.locks)return;
    const tx=(await db()).transaction(['mediaInfo','settings'],'readwrite'),media=tx.objectStore('mediaInfo');
    const unique=[...new Set(ids)];
    const stored=await Promise.all(unique.map(id=>media.getKey(this.key(id))));
    // Record new keys before either the browser or native writer can persist bytes.
    await this.retireMedia(tx.objectStore('settings'),unique.filter((_,index)=>stored[index]===undefined));
    await tx.done;
  }
  private async publishPlanMedia(settings:OfflineSettings,ids:string[],pointers:PlanPointers){
    const key=this.key('offline-retired'),pending=await settings.get(key) as string[]|undefined;
    if(pending?.length){
      const kept=new Set(ids),remaining=pending.filter(id=>!kept.has(id));
      if(remaining.length===0)await settings.delete(key);
      else if(remaining.length!==pending.length)await settings.put(remaining,key);
    }
    await Promise.all(pointers.map(([id,value])=>settings.put(value,this.key(id))));
  }
  async stageRedownload(previous:OfflinePlan,generation:string,keys:string[],bindings?:MediaBinding[]){
    const tx=(await db()).transaction(['plans','settings'],'readwrite');
    const plans=tx.objectStore('plans'),settings=tx.objectStore('settings'),key=this.key(previous.id);
    const current:OfflinePlan|undefined=await plans.get(key);
    if(!current||current.updated!==previous.updated||current.redownloadId!==previous.redownloadId){
      await tx.done;throw Error('보관 목록이 변경됐습니다. 목록을 다시 확인하세요.');
    }
    const stage=this.stageKey(generation),old:string[]=await settings.get(stage)||[],wanted=new Set(keys);
    await this.retireMedia(settings,old.filter(id=>!wanted.has(id)));
    await settings.put(keys,stage);
    if(bindings)await settings.put(bindings,this.stageBindingKey(generation));
    await plans.put({...current,redownloadId:generation},key);
    await tx.done;
  }
  async discardRedownload(id:string,expected?:string){
    const tx=(await db()).transaction(['plans','settings'],'readwrite');
    const plans=tx.objectStore('plans'),settings=tx.objectStore('settings'),key=this.key(id);
    const current:OfflinePlan|undefined=await plans.get(key);
    if(expected!==undefined&&current?.redownloadId!==expected){
      await tx.done;throw Error('원본 받기 상태가 바뀌었습니다. 목록을 다시 확인하세요.');
    }
    if(current?.redownloadId){
      const stage=this.stageKey(current.redownloadId);
      await this.retireMedia(settings,await settings.get(stage)||[]);
      await settings.delete(stage);
      await settings.delete(this.stageBindingKey(current.redownloadId));
      delete current.redownloadId;
      await plans.put(current,key);
      const progress=this.key('download-state');
      if((await settings.get(progress))?.planId===id)await settings.delete(progress);
    }
    await tx.done;
  }
  async replacePlan(value:OfflinePlan,previous:OfflinePlan,{automatic=false,manualRefresh,redownloadId,pointers=[],pendingId}:
    {automatic?:boolean;manualRefresh?:{last:number;next:number;enable?:OfflineAutoMode};redownloadId?:string;pointers?:PlanPointers;pendingId?:string}={}){
    const tx=(await db()).transaction(['plans','mediaInfo','settings'],'readwrite');
    const plans=tx.objectStore('plans'),settings=tx.objectStore('settings'),key=this.key(previous.id);
    const [current,files]=await Promise.all([
      plans.get(key),
      Promise.all([...new Set(value.trackIds)].map(id=>tx.objectStore('mediaInfo').get(this.key(id)))),
    ]);
    if(current?.updated!==previous.updated||current.playlistId!==previous.playlistId||current.genre!==previous.genre||
      current.favorites!==previous.favorites||!sameArtistOfflineSource(current.artistSource,previous.artistSource)||
      current.redownloadId!==redownloadId||files.some(file=>!file)||
      (automatic&&current.autoRefresh?.next!==previous.autoRefresh?.next)){
      await tx.done;
      throw Error('보관 목록 또는 저장 파일이 변경됐습니다. 목록을 다시 확인하세요.');
    }
    await this.clearPublishedSave(settings,pendingId);
    const mode=current.autoRefresh?.mode??(previous.autoRefresh?undefined:manualRefresh?.enable);
    const autoRefresh=mode&&manualRefresh
      ?{mode,last:manualRefresh.last,next:manualRefresh.next,failed:false}:current.autoRefresh;
    await plans.put({...value,id:previous.id,updated:Math.max(Date.now(),previous.updated+1),
      ...(autoRefresh?{autoRefresh}:{})},key);
    await this.publishPlanMedia(settings,value.trackIds,pointers);
    const retained=new Set(value.trackIds);
    await this.retireMedia(settings,(current as OfflinePlan).trackIds.filter(id=>!retained.has(id)));
    if(redownloadId){
      await settings.delete(this.stageKey(redownloadId));
      await settings.delete(this.stageBindingKey(redownloadId));
      const progress=this.key('download-state');
      if((await settings.get(progress))?.planId===previous.id)await settings.put(null,progress);
    }
    await tx.done;
  }
  async reclaimableMedia(pins:()=>Promise<string[]>){
    const pending=await this.get<string[]>('offline-retired');
    if(!pending?.length)return [];
    const plans=await this.plans();
    const kept=new Set([...plans.flatMap(p=>p.trackIds),...await this.stagedMediaKeys(plans)]);
    const candidates=pending.filter(id=>!kept.has(id));
    if(!candidates.length)return [];
    const live=new Set(await pins());
    return candidates.filter(id=>!live.has(id));
  }
  async completeMediaReclaim(ids:string[]){
    const tx=(await db()).transaction(['media','mediaInfo','settings'],'readwrite');
    const settings=tx.objectStore('settings'),key=this.key('offline-retired'),done=new Set(ids);
    const pending:string[]=await settings.get(key)||[];
    for(const id of done){
      void tx.objectStore('media').delete(this.key(id));
      void tx.objectStore('mediaInfo').delete(this.key(id));
    }
    const remaining=pending.filter(id=>!done.has(id));
    if(remaining.length)await settings.put(remaining,key);
    else await settings.delete(key);
    await tx.done;
  }
  async removePlan(id:string,pinned:string[]=[],expectedUpdated?:unknown){
    const tx=(await db()).transaction(['plans','media','mediaInfo','settings'],'readwrite');
    const plans=tx.objectStore('plans');
    const rows:OfflinePlan[]=await plans.getAll(IDBKeyRange.bound(this.key(''),this.key('\uffff')));
    const value=rows.find(p=>p.id===id);
    if(expectedUpdated!==undefined&&value?.updated!==expectedUpdated){
      await tx.done;throw Error('보관 목록이 변경됐습니다. 삭제하기 전에 다시 확인하세요.');
    }
    if(!value){await tx.done;return;}
    const otherPlans=rows.filter(p=>p.id!==id);
    const retained=new Set([...pinned,...otherPlans.flatMap(p=>p.trackIds),...await this.readStagedMediaKeys(tx.objectStore('settings'),otherPlans)]);
    if(value.redownloadId){
      const settings=tx.objectStore('settings'),stage=this.stageKey(value.redownloadId);
      await this.retireMedia(settings,await settings.get(stage)||[]);
      await settings.delete(stage);
      await settings.delete(this.stageBindingKey(value.redownloadId));
      const progress=this.key('download-state');
      if((await settings.get(progress))?.planId===id)await settings.delete(progress);
    }
    void plans.delete(this.key(id));
    for(const track of value.trackIds)if(!retained.has(track)){void tx.objectStore('media').delete(this.key(track));void tx.objectStore('mediaInfo').delete(this.key(track));}
    await tx.done;
  }
  async trim(pinned:string[]=[]){
    const tx=(await db()).transaction(['plans','media','mediaInfo','settings'],'readwrite');
    const range=IDBKeyRange.bound(this.key(''),this.key('\uffff'));
    const [plans,files]:[OfflinePlan[],{id:string}[]]=await Promise.all([tx.objectStore('plans').getAll(range),tx.objectStore('mediaInfo').getAll(range)]);
    const staged=await this.readStagedMediaKeys(tx.objectStore('settings'),plans);
    const retained=new Set([...pinned,...plans.flatMap(p=>p.trackIds),...staged]);
    const unused=files.filter(t=>!retained.has(t.id));
    for(const item of unused){void tx.objectStore('media').delete(this.key(item.id));void tx.objectStore('mediaInfo').delete(this.key(item.id));}await tx.done;
  }
}
