import {openDB, type IDBPDatabase} from 'idb';
import type {Track} from '../types';
import {rulePredicate} from './localRules';

export type PendingWrite={id:string;endpoint:string;params:Record<string,unknown>;created:number;revision?:string;error?:string};
export type OfflinePlan={id:string;name:string;trackIds:string[];bytes:number;updated:number;coreAssetIds?:string[]};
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
  async catalogPage(generation:string,query:Record<string,any>){
    const sort=['title','artist','album','year','total_play_count'].includes(query.sort_by)?query.sort_by:'title';
    const min=sort==='year'||sort==='total_play_count'?-Infinity:'',max=sort==='year'||sort==='total_play_count'?Infinity:'\uffff';
    const frequent=sort==='total_play_count'&&query.rule?.kind==='condition'&&query.rule.field==='total_play_count'&&query.rule.op==='gt'&&query.rule.value===0;
    const bounds=IDBKeyRange.bound([generation,frequent?Number.MIN_VALUE:min],[generation,max]);
    const index=(await db()).transaction('catalog').store.index(sort),offset=query.offset||0;
    let cursor=await index.openCursor(bounds,query.descending?'prev':'next');const items:Track[]=[];
    if(!query.rule||frequent){const total=await index.count(bounds);if(cursor&&offset)cursor=await cursor.advance(offset);while(cursor&&items.length<(query.limit||100)){items.push(cursor.value.track);cursor=await cursor.continue();}return {total,items};}
    const matches=rulePredicate(query.rule);let total=0;
    // Iterate the durable index. Retain only the requested page, never an array
    // containing the complete library or decoded media.
    while(cursor){if(matches(cursor.value.track)){if(total>=offset&&items.length<(query.limit||100))items.push(cursor.value.track);total++;}cursor=await cursor.continue();}
    return {total,items};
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
  async flush(send:(endpoint:string,params:Record<string,unknown>)=>Promise<unknown>){
    // Sequential delivery preserves favorite/rating edits. Each scrobble retains
    // its original timestamp, making transport retries idempotent on the server.
    for(const item of (await this.scoped<PendingWrite>('outbox')).sort((a,b)=>a.created-b.created)){
      try{await send(item.endpoint,item.params);const tx=(await db()).transaction('outbox','readwrite');const current=await tx.store.get(this.key(item.id));if(current?.revision===item.revision)void tx.store.delete(this.key(item.id));await tx.done;}
      catch(e){const tx=(await db()).transaction('outbox','readwrite');const current=await tx.store.get(this.key(item.id));if(current?.revision===item.revision)void tx.store.put({...item,error:e instanceof Error?e.message:'전송 실패'},this.key(item.id));await tx.done;break;}
    }
  }
  async media(id:string):Promise<Blob|undefined>{return (await db()).get('media',this.key(id));}
  async mediaInfo(){return this.scoped<{id:string;bytes:number}>('mediaInfo');}
  async nativeMediaInfo(id:string):Promise<{id:string;bytes:number;native?:boolean}|undefined>{
    return (await db()).get('mediaInfo',this.key(id));
  }
  async plans(){return this.scoped<OfflinePlan>('plans');}
  async saveMedia(track:Track,blob:Blob,maxBytes:number){
    const tx=(await db()).transaction(['media','mediaInfo','tracks'],'readwrite');
    const info=tx.objectStore('mediaInfo');
    const rows: {id:string;bytes:number}[]=await info.getAll(IDBKeyRange.bound(this.key(''),this.key('\uffff')));
    const used=rows.reduce((sum,item)=>sum+(item.id===track.id?0:item.bytes),0);
    if(used+blob.size>maxBytes){tx.abort();await tx.done.catch(()=>{});throw Error('오프라인 저장 한도를 넘었습니다. 보관 목록을 정리하거나 한도를 늘리세요.');}
    void tx.objectStore('media').put(blob,this.key(track.id));void info.put({id:track.id,bytes:blob.size},this.key(track.id));
    void tx.objectStore('tracks').put(track,this.key(track.id));await tx.done;
  }
  async saveNativeMedia(track:Track,bytes:number,key=track.id){
    const tx=(await db()).transaction(['mediaInfo','tracks'],'readwrite');
    void tx.objectStore('mediaInfo').put({id:key,bytes,native:true},this.key(key));
    void tx.objectStore('tracks').put(track,this.key(key));await tx.done;
  }
  async savePlan(value:OfflinePlan){return (await db()).put('plans',value,this.key(value.id));}
  async removePlan(id:string,pinned:string[]=[]){
    const value=await (await db()).get('plans',this.key(id)) as OfflinePlan|undefined;if(!value)return;
    const retained=new Set([...pinned,...(await this.plans()).filter(p=>p.id!==id).flatMap(p=>p.trackIds)]);
    const tx=(await db()).transaction(['plans','media','mediaInfo'],'readwrite');void tx.objectStore('plans').delete(this.key(id));
    for(const track of value.trackIds)if(!retained.has(track)){void tx.objectStore('media').delete(this.key(track));void tx.objectStore('mediaInfo').delete(this.key(track));}
    await tx.done;
  }
  async trim(pinned:string[]=[]){
    const retained=new Set([...pinned,...(await this.plans()).flatMap(p=>p.trackIds)]);
    const unused=(await this.mediaInfo()).filter(t=>!retained.has(t.id));
    const tx=(await db()).transaction(['media','mediaInfo'],'readwrite');
    for(const item of unused){void tx.objectStore('media').delete(this.key(item.id));void tx.objectStore('mediaInfo').delete(this.key(item.id));}await tx.done;
  }
}
