import type {Api} from './playback/types';
import type {Album} from './AlbumBrowser';
import type {Rule,Track} from './types';
import {smartStarters} from './smartPreview';
import {readPlaybackPreferences} from './playback/preferences';

export type Taste = 'new-unheard'|'rediscover'|'favorite'|'rated'|'favorite-albums'|'rated-albums';
export const tasteRule=(taste:Taste):Rule=>taste==='new-unheard'?smartStarters[0].rule:taste==='rediscover'?smartStarters[1].rule:({kind:'condition',field:taste==='favorite'?'favorite':'rating',op:taste==='favorite'?'eq':'gte',value:taste==='favorite'?true:4});
export const tasteSort=(taste:Taste)=>taste==='new-unheard'?'added_at':'total_play_count';
export const decadeRule=(year:number):Rule=>({kind:'all',children:[{kind:'condition',field:'year',op:'gte',value:year},{kind:'condition',field:'year',op:'lte',value:year+9}]});
export function decades(years:number[]){return [...new Set(years.filter(y=>Number.isInteger(y)&&y>0).map(y=>Math.floor(y/10)*10))].sort((a,b)=>b-a);}
export const albumTaste=(taste:Taste):Record<string,string>=>taste==='favorite-albums'?{favorite:'true'}:{min_rating:'4'};

/** Resolve before touching playback. No empty selection may clear a user's queue. */
export async function homeTrackMix(api:Api,direct:boolean,rule?:Rule,count=readPlaybackPreferences().mixCount):Promise<Track[]>{
  const items=direct?(await api<{items:Track[]}>('/player/mix-tracks','POST',{rule,count})).items:
    (await api<{items:{track:Track}[]}>('/discovery/preview','POST',{recipe:{sources:[{name:'라이브러리',kind:'library',weight:100}],count,artist_gap:0,album_gap:0,exclude_recent:0,rule}})).items.map(v=>v.track);
  const playable=[...new Map(items.filter(t=>t.available).map(t=>[t.id,t])).values()];
  if(!playable.length)throw Error('재생할 수 있는 곡이 없습니다.');
  return playable;
}
export async function homeAlbumMix(api:Api,filters:Record<string,string>={},options:{count?:number;rule?:Rule}={}):Promise<Track[]>{
  const count=options.count??3;
  if(!Number.isInteger(count)||count<1||count>12)throw Error('앨범 수는 1~12개로 지정하세요.');
  const result=await api<{items:Album[]}>('/browse/albums?'+new URLSearchParams({...filters,sort:'random',seed:crypto.randomUUID(),limit:String(count)}));
  const groups:Track[][]=[];
  // Bound concurrent album reads, while retaining album/disc/track order.
  for(let offset=0;offset<result.items.length;offset+=3)groups.push(...await Promise.all(result.items.slice(offset,offset+3).map(async album=>{
    const r=await api<{items:Track[];total:number}>('/catalog/query','POST',{release_id:album.id,rule:options.rule,limit:5000,include_unavailable:false});
    if(r.total>5000)throw Error('앨범이 5,000곡을 넘습니다. 앨범 화면에서 재생 범위를 선택하세요.');
    return r.items.filter(t=>t.available).map(t=>({...t,release_id:album.id})).sort((a,b)=>(Number(a.metadata.disc_number)||1)-(Number(b.metadata.disc_number)||1)||(Number(a.metadata.track_number)||0)-(Number(b.metadata.track_number)||0)||a.id.localeCompare(b.id));
  })));
  const tracks=[...new Map(groups.flat().map(t=>[t.id,t])).values()];
  if(!tracks.length)throw Error('재생할 수 있는 앨범이 없습니다.');
  if(tracks.length>5000)throw Error('선택된 앨범이 5,000곡을 넘습니다. 앨범별로 재생하세요.');
  return tracks;
}
