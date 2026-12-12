import type {Api} from './playback/types';
import type {Album} from './AlbumBrowser';
import type {ArtistRef} from './ArtistBrowser';
import type {Track} from './types';

export type SearchArtist=ArtistRef & {tracks:number;albums:number;cover_id?:string;homonym?:boolean};
export type SearchPage<T>={items:T[];total:number};
export type SearchSection<T>={state:'loading'|'ready'|'failed';page:SearchPage<T>;error?:string};
export type SearchResults={tracks:SearchSection<Track>;albums:SearchSection<Album>;artists:SearchSection<SearchArtist>};
export type SearchKind=keyof SearchResults;
const empty=<T>(state:SearchSection<T>['state']):SearchSection<T>=>({state,page:{items:[],total:0}});
export const emptySearch=(state:SearchSection<Track>['state']='ready'):SearchResults=>({tracks:empty(state),albums:empty(state),artists:empty(state)});

/** Each section settles independently. A slow source cannot hide other results. */
export async function searchMusic(api:Api,query:string,signal:AbortSignal,changed:(results:SearchResults)=>void):Promise<void>{
  const text=query.trim();
  if(signal.aborted)return;
  if(!text){changed(emptySearch());return;}
  let result=emptySearch('loading');
  changed(result);
  const params=new URLSearchParams({query:text,offset:'0',limit:'6'});
  async function fetchSection<K extends SearchKind>(kind:K,request:()=>Promise<SearchResults[K]['page']>){
    let section:SearchResults[K];
    try{
      const page=await request();
      section={state:'ready',page} as SearchResults[K];
    }catch(error){
      const status=(error as {status?:number}|null)?.status;
      section={...empty('failed'),error:status===401?'다시 로그인해 주세요.':status===403?'이 결과를 볼 권한이 없습니다.':'검색 결과를 불러오지 못했습니다. 다시 시도해 주세요.'} as SearchResults[K];
    }
    if(signal.aborted)return;
    result={...result,[kind]:section};changed(result);
  }
  await Promise.all([
    fetchSection('tracks',()=>api<SearchPage<Track>>('/catalog/query','POST',{query:text,sort_by:'title',descending:false,offset:0,limit:6,include_unavailable:true},{signal})),
    fetchSection('albums',()=>api<SearchPage<Album>>(`/browse/albums?${params}`,'GET',undefined,{signal})),
    fetchSection('artists',()=>api<SearchPage<SearchArtist>>(`/browse/artists?${params}`,'GET',undefined,{signal})),
  ]);
}
