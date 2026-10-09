import {connectionRequest,playerConnection} from '../connectionBridge';
import type {Track,Playlist} from '../types';
import type {Album} from '../AlbumBrowser';
import {PlayerStore} from './playerStore';
import {FolderBrowser,checkFolderAbort,withFolderAbort,type FolderPage} from './folderBrowser';
import type {SourceKind} from './sourceProtocol';
type DirectKind=SourceKind|'subsonic'|'files';

export type SubsonicResult={data:Record<string,any>;total:number|null};
export type ProviderRequest=(endpoint:string,params?:Record<string,unknown>,signal?:AbortSignal)=>Promise<SubsonicResult>;
export interface MusicProvider {
  id:string; kind:'core'|DirectKind;
  capabilities:{sharedQueue:boolean;advancedLists:boolean;offline:boolean;transcoding:boolean;localFiles:boolean};
  tracks(query:Record<string,any>,signal?:AbortSignal):Promise<{total:number;items:Track[]}>;
  albums(query:URLSearchParams,signal?:AbortSignal):Promise<{total:number;items:Album[]}>;
  folders?(query:URLSearchParams,signal?:AbortSignal):Promise<FolderPage>;
  stream(id:string,download?:boolean):string;
}
export function songTrack(s:Record<string,any>):Track & {release_id:string} {
  const refs=s.artists?.length?s.artists:s.artistId?[{id:s.artistId,name:s.artist}]:[];
  return {id:s.id,release_id:s.albumId||s.parent,library_id:'remote',path:s.path||s.title,available:true,user_tags:{},user_tags_version:0,
    metadata:{title:s.title,album:s.album,artist:refs.length?refs.map((a:any)=>a.name):[s.artist||''],artist_ids:refs.map((a:any)=>a.id),
      album_artist:s.albumArtists?.map((a:any)=>a.name)||[s.artist||''],album_artist_ids:s.albumArtists?.map((a:any)=>a.id)||[s.artistId].filter(Boolean),
      codec:String(s.suffix||'').toUpperCase(),duration:s.duration,year:s.year,track_number:s.track,disc_number:s.discNumber,
      sample_rate:s.samplingRate,bit_depth:s.bitDepth,bitrate:s.bitRate?Number(s.bitRate)*1000:undefined,channels:s.channelCount,size_bytes:s.size,favorite:!!s.starred,rating:s.userRating||0,total_play_count:s.playCount||0,
      genre:s.genres?.map((g:any)=>g.name)||[s.genre].filter(Boolean),composer:s.composer||[],added_at:s.created,last_played:s.played,total_last_played:s.played,
      replaygain_track_gain:s.replayGain?.trackGain,replaygain_album_gain:s.replayGain?.albumGain,replaygain_track_peak:s.replayGain?.trackPeak,replaygain_album_peak:s.replayGain?.albumPeak,
      cover_id:s.coverArt||s.id,provider_media:s.provider_media}};
}
export function albumValue(a:Record<string,any>):Album {
  const refs=a.artists?.length?a.artists:a.artistId?[{id:a.artistId,name:a.artist}]:[];
  // Only consume metadata already present in this album response. A remote
  // listing without disc details stays unknown until the album is opened.
  const discs=Array.isArray(a.discs)?a.discs.filter((d:any)=>Number.isInteger(d.number)&&d.number>0&&Number.isInteger(d.count)&&d.count>0)
    .map((d:any)=>({number:d.number,label:String(d.label||`CD ${d.number}`),count:d.count,cover_id:String(d.cover_id||a.coverArt||a.id)}))
    .sort((a:any,b:any)=>a.number-b.number):[];
  return {id:a.id,title:a.name||a.title,artists:refs.length?refs.map((r:any)=>r.name):[a.artist||''],artist_refs:refs,
    genres:a.genres?.map((g:any)=>g.name)||[a.genre].filter(Boolean),year:a.year,count:a.songCount||0,duration:a.duration||0,cover_id:a.coverArt||a.id,added:a.created||'',
    size_bytes:a.size??null,play_count:a.playCount||0,rating:a.userRating||0,favorite:!!a.starred,formats:a.suffix?[String(a.suffix).toUpperCase()]:[],
    ...(discs.length>1?{disc_count:discs.length,discs}: {})} as Album;
}
export class SubsonicProvider implements MusicProvider {
  readonly capabilities;
  readonly kind:DirectKind;
  private songs=new Map<string,Track>();
  private count:number|null=null;
  private revision:string|undefined;
  private indexing:Promise<string>|null=null;
  private folderBrowser:FolderBrowser;
  readonly store:PlayerStore;
  constructor(readonly id:string,readonly request:ProviderRequest,kind:DirectKind='subsonic'){this.store=new PlayerStore(id);this.kind=kind;this.capabilities={sharedQueue:false,advancedLists:true,offline:true,transcoding:kind==='subsonic',localFiles:kind==='files'};this.folderBrowser=new FolderBrowser(request,songTrack,kind==='files'?'files':'subsonic');}
  async folders(query:URLSearchParams,signal?:AbortSignal):Promise<FolderPage>{
    const page=await this.folderBrowser.browse(query,signal);
    checkFolderAbort(signal);
    if(!page.items.length)return page;
    const items=await withFolderAbort(this.overlay(page.items),signal);checkFolderAbort(signal);
    await withFolderAbort(this.store.tracks(items),signal);checkFolderAbort(signal);
    return {...page,items:this.remember(items)};
  }
  async overlay(items:Track[]){
    const values=await this.store.getMany<any>(items.flatMap(t=>['preferences:'+t.id,'tags:'+t.id,'history:'+t.id]));
    return items.map((t,i)=>{const [p,tags,history]=values.slice(i*3,i*3+3);return {...t,provider_id:this.id,metadata:{...t.metadata,...(p?{favorite:p.favorite,rating:p.rating}:{}),...(history?{total_play_count:Math.max(Number(t.metadata.total_play_count)||0,history.count),total_last_played:history.last}:{} )},...(tags?{user_tags:tags.tags,user_tags_version:tags.version}:{})};});
  }
  async catalogIndex(){
    const saved=await this.store.get<{generation:string;count:number;created:number;revision?:string}>('catalog-index');
    if(saved&&Date.now()-saved.created<86400000&&(!this.count||saved.count===this.count)&&(!this.revision||this.revision===saved.revision))return saved.generation;
    if(this.indexing)return this.indexing;
    this.indexing=(async()=>{
      const generation=`${this.id}:${crypto.randomUUID()}`;let count=0;const seen=new Set<string>();
      try{
        for(let offset=0;offset<1000000;offset+=500){
          const r=await this.request('search3',{query:'',artistCount:0,albumCount:0,songCount:500,songOffset:offset});const items=await this.overlay((r.data.searchResult3.song||[]).map(songTrack));
          const fresh=items.filter((t:Track)=>!seen.has(t.id));if(items.length&&!fresh.length)throw Error('서버가 같은 페이지를 반복 반환했습니다.');for(const t of fresh)seen.add(t.id);
          await this.store.indexTracks(generation,fresh);count+=fresh.length;if(items.length<500)break;if(offset===999500)throw Error('서버 목록 한도를 초과했습니다.');
        }
        await this.store.set('catalog-index',{generation,count,created:Date.now(),revision:this.revision});if(saved)await this.store.clearIndex(saved.generation);return generation;
      }catch(error){await this.store.clearIndex(generation);if(saved)return saved.generation;throw error;}
    })().finally(()=>{this.indexing=null;});return this.indexing;
  }
  async cached(endpoint:string,params:Record<string,unknown>={}){
    const key=`response:${endpoint}:${JSON.stringify(params)}`;
    try{const value=await this.request(endpoint,params);
      if(JSON.stringify(value).length<=1024*1024){await this.store.set(key,value);const keys=(await this.store.get<string[]>('response-keys')||[]).filter(k=>k!==key);keys.push(key);while(keys.length>128)await this.store.removeSetting(keys.shift()!);await this.store.set('response-keys',keys);}
      return value;}
    catch(error){if([401,403].includes((error as {status?:number}).status||0))throw error;const saved=await this.store.get<SubsonicResult>(key);if(saved)return saved;throw error;}
  }
  stream(id:string,download=false){
    if(this.kind==='subsonic'||this.kind==='files')return `/subsonic-stream?id=${encodeURIComponent(id)}${download?'&download=1':''}`;
    const spec=this.songs.get(id)?.metadata.provider_media;
    if(!spec)throw Error('재생할 곡의 소스 정보를 먼저 불러와야 합니다.');
    return `/source-media?spec=${encodeURIComponent(JSON.stringify(spec))}&id=${encodeURIComponent(id)}${download?'&download=1':''}`;
  }
  remember(items:Track[]){for(const t of items){this.songs.delete(t.id);this.songs.set(t.id,t);}while(this.songs.size>512)this.songs.delete(this.songs.keys().next().value!);return items;}
  async track(id:string){const saved=this.songs.get(id);if(saved)return saved;try{const value=(await this.overlay([songTrack((await this.request('getSong',{id})).data.song)]))[0];await this.store.tracks([value]);return this.remember([value])[0];}catch(error){if([401,403].includes((error as {status?:number}).status||0))throw error;const old=await this.store.track(id);if(old)return this.remember([old])[0];throw error;}}
  async status(){let stat:any;
    try{stat=(await this.cached('getScanStatus')).data.scanStatus;}catch(error){if([401,403].includes((error as {status?:number}).status||0))throw error;await this.cached('ping');}
    this.revision=stat?.revision;this.count=stat?.count!==undefined?Number(stat.count):(await this.store.get<{count:number}>('catalog-index'))?.count||0;return {user_id:this.id,admin:false,file_count:this.count,library_count:1,auth_mode:'token',navidrome_configured:false,
      provider:this.kind,capabilities:this.capabilities,scan:stat};}
  async updateMetadata(id:string,changes:Record<string,unknown>){await this.store.updateMetadata(id,changes);const old=this.songs.get(id);if(old)this.songs.set(id,{...old,metadata:{...old.metadata,...changes}});}
  async updateTags(id:string,tags:Record<string,string[]>,version:number){const t=await this.track(id),next={...t,user_tags:tags,user_tags_version:version};this.remember([next]);await this.store.tracks([next]);const saved=await this.store.get<{generation:string}>('catalog-index');if(saved)await this.store.indexTracks(saved.generation,[next]);}
  async tracks(query:Record<string,any>,signal?:AbortSignal){
    const offset=query.offset||0,limit=query.limit||100;let items:Track[]=[],total=0;
    if(signal?.aborted)throw new DOMException('Aborted','AbortError');
    if(query.asset_ids?.length){
      const input:string[]=query.asset_ids;
      // Bounded concurrency; no one-request-per-entire-library expansion.
      for(let n=0;n<input.length;n+=4){if(signal?.aborted)throw new DOMException('Aborted','AbortError');items.push(...await Promise.all(input.slice(n,n+4).map(id=>this.track(id))));}
      total=items.length;
    }else if(query.release_id){items=((await this.cached('getAlbum',{id:query.release_id})).data.album.song||[]).map(songTrack);total=items.length;}
    else if(query.artist_id){
      const albums=(await this.cached('getArtist',{id:query.artist_id})).data.artist.album||[];
      for(let n=0;n<albums.length;n+=4){if(signal?.aborted)throw new DOMException('Aborted','AbortError');const rows=await Promise.all(albums.slice(n,n+4).map((a:any)=>this.cached('getAlbum',{id:a.id})));for(const row of rows)items.push(...(row.data.album.song||[]).map(songTrack));}
      items=items.filter(t=>(t.metadata.artist_ids as string[]).includes(query.artist_id)||(t.metadata.album_artist_ids as string[]).includes(query.artist_id));total=items.length;
    }else{
      if(query.rule&&query.query){const combined={kind:'all',children:[query.rule,{kind:'any',children:['title','artist','album'].map(field=>({kind:'condition',field,op:'contains',value:query.query}))}]};return this.store.catalogPage(await this.catalogIndex(),{...query,rule:combined});}
      if(!query.query){
        const saved=await this.store.get<{generation:string}>('catalog-index');
        if(!saved&&(!query.sort_by||query.sort_by==='title')&&!query.descending&&!query.rule){
          // Show one server page immediately. A durable local index is built in
          // the background for global sorting, without retaining all tracks.
          if(this.kind==='subsonic'||this.kind==='files')void this.catalogIndex().catch(()=>{});
        }else{const indexed=await this.store.catalogPage(await this.catalogIndex(),query);this.remember(indexed.items);return indexed;}
      }
      const response=await this.cached('search3',{query:query.query||'',artistCount:0,albumCount:0,songCount:Math.min(limit,500),songOffset:offset});
      items=await this.overlay((response.data.searchResult3.song||[]).map(songTrack));total=query.query?(response.total??offset+items.length+(items.length===limit?1:0)):(response.total??this.count??offset+items.length+(items.length===limit?1:0));
      await this.store.tracks(items);this.remember(items);return {total,items};
    }
    items=await this.overlay(items);await this.store.tracks(items);this.remember(items);return {total,items:items.slice(offset,offset+limit)};
  }
  async albums(params:URLSearchParams,signal?:AbortSignal){
    if(signal?.aborted)throw new DOMException('Aborted','AbortError');
    const offset=Number(params.get('offset'))||0,limit=Number(params.get('limit'))||48;
    const key=params.get('sort')||'added',descending=params.has('descending')?params.get('descending')==='true':key==='added';
    const overrides=await this.store.get<Record<string,{favorite:boolean;rating:number;version:number}>>('album-preferences')||{};
    const hydrate=(raw:any[])=>raw.map(albumValue).map(a=>({...a,...(overrides[a.id]?{...overrides[a.id],preference_version:overrides[a.id].version}:{preference_version:0})}));
    const summaryPage=async(items:Album[])=>{
      if(this.kind!=='files'||!items.length)return items;
      if(signal?.aborted)throw new DOMException('Aborted','AbortError');
      const summaries=(await this.request('getAlbumDiscSummaries',{ids:items.map(a=>a.id)})).data.albumDiscSummaries||{};
      return items.map(a=>({...a,...(summaries[a.id]||{})}));
    };
    if(!params.get('artist_id')&&!params.get('query')&&!params.has('favorite')&&!params.get('min_rating')&&!params.get('year')&&!params.get('genre')&&
      (key==='title'&&!descending||key==='artist'&&!descending||key==='added'&&descending)){
      const response=await this.cached('getAlbumList2',{type:params.get('genre')?'byGenre':key==='title'?'alphabeticalByName':key==='artist'?'alphabeticalByArtist':'newest',
        size:limit,offset,genre:params.get('genre'),musicFolderId:params.get('library_id')});
      const rows=response.data.albumList2.album||[];return {total:response.total??offset+rows.length+(rows.length===limit?1:0),items:await summaryPage(hydrate(rows))};
    }
    let raw:any[]=[];
    if(params.get('artist_id'))raw=(await this.cached('getArtist',{id:params.get('artist_id')})).data.artist.album||[];
    else {
      // OpenSubsonic cannot reverse arbitrary album columns. Fetch compact album
      // summaries (not tracks) to order the whole result before cutting a page.
      for(let at=0;at<20000;at+=500){
        if(signal?.aborted)throw new DOMException('Aborted','AbortError');
        const response=params.get('query')?await this.cached('search3',{query:params.get('query'),artistCount:0,songCount:0,albumCount:500,albumOffset:at})
          :await this.cached('getAlbumList2',{type:params.get('genre')?'byGenre':'alphabeticalByName',size:500,offset:at,genre:params.get('genre'),musicFolderId:params.get('library_id')});
        const rows=params.get('query')?response.data.searchResult3.album||[]:response.data.albumList2.album||[];
        raw.push(...rows);if(rows.length<500||response.total!==null&&raw.length>=response.total)break;
        if(at===19500)throw Error('앨범이 20,000개를 넘습니다. 아티스트나 장르로 범위를 좁혀 주세요.');
      }
    }
    let items=hydrate(raw);
    if(params.has('favorite'))items=items.filter(a=>a.favorite===(params.get('favorite')==='true'));
    if(params.get('min_rating'))items=items.filter(a=>(a.rating||0)>=Number(params.get('min_rating')));
    if(params.get('year'))items=items.filter(a=>String(a.year)===params.get('year'));
    if(key==='random'){
      let seed=2166136261;for(const c of params.get('seed')||'default')seed=Math.imul(seed^c.charCodeAt(0),16777619);
      const random=()=>{let t=seed+=0x6D2B79F5;t=Math.imul(t^t>>>15,t|1);t^=t+Math.imul(t^t>>>7,t|61);return ((t^t>>>14)>>>0)/4294967296;};
      for(let i=items.length-1;i>0;i--){const j=Math.floor(random()*(i+1));[items[i],items[j]]=[items[j],items[i]];}
    }else items.sort((a,b)=>{const value=(a:Album)=>key==='artist'?a.artists.join(' · '):a[key as keyof Album];const av=value(a),bv=value(b);const cmp=typeof av==='string'||typeof bv==='string'?String(av||'').localeCompare(String(bv||'')):Number(av||0)-Number(bv||0);return (descending?-1:1)*(cmp||a.id.localeCompare(b.id));});
    return {total:items.length,items:await summaryPage(items.slice(offset,offset+limit))};
  }
  async playlists():Promise<Playlist[]>{return [...((await this.cached('getPlaylists')).data.playlists?.playlist||[]).map((p:any)=>({id:p.id,name:p.name,kind:'STATIC',rule:null,entries:[],sort_by:'title',limit:5000,version:1})),...(await this.store.get<Playlist[]>('local-playlists')||[])];}
  async playlist(id:string){const local=(await this.store.get<Playlist[]>('local-playlists')||[]).find(p=>p.id===id);if(local){const value=await this.tracks(local.kind==='SMART'?{rule:local.rule,sort_by:local.sort_by,descending:local.sort_by==='total_play_count',limit:local.limit}:{asset_ids:local.entries,limit:5000});return {playlist:local,items:value.items};}const result=(await this.cached('getPlaylist',{id})).data.playlist;const tracks=this.remember(await this.overlay((result.entry||[]).map(songTrack)));await this.store.tracks(tracks);return {playlist:{id,name:result.name,kind:'STATIC' as const,rule:null,entries:tracks.map(t=>t.id),sort_by:'title',limit:5000,version:1},items:tracks};}
}
export function directProvider(){
  const connection=playerConnection,kind=connection?.kind;
  if(!connection||!kind||kind==='core'||kind==='local')return null;
  if(kind==='subsonic'||kind==='files')return new SubsonicProvider(connection.id,
    (endpoint,params,signal)=>connectionRequest<SubsonicResult>(kind==='files'?'files-request':'subsonic-request',{endpoint,params},signal),kind);
  // Keep protocol adapters out of the Core/Subsonic startup bundle.
  let adapter:Promise<ProviderRequest>|undefined;
  return new SubsonicProvider(connection.id,(endpoint,params,signal)=>{
    adapter??=import('./sourceProtocol').then(({createSourceRequest})=>createSourceRequest(kind,{...connection.source,url:connection.url,name:connection.name},(spec,abort)=>connectionRequest('source-request',spec,abort)));
    return adapter.then(request=>request(endpoint,params,signal));
  },kind);
}
