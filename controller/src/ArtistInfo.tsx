import {useEffect,useState,useMemo} from 'react';
import {ExternalLink,RefreshCw,Users} from 'lucide-react';
import Artwork from './Artwork';
import type {Api} from './playback/types';
import type {ArtistRef} from './ArtistBrowser';
import {duration} from './types';
import './artistInfo.css';

type Detail={id:string;name:string;aliases:string[];tracks:number;albums:number;duration:number;cover_id:string;genres:string[];years:number[];formats:string[];roles:Record<string,number>;musicbrainz_id?:string;
 collaborators:{artist_id:string;name:string;tracks?:number}[];info?:{biography?:string;image_url?:string;type?:string;country?:string;area?:string;disambiguation?:string;warning?:string;links?:{label:string;url:string}[]}|null};
const roles:Record<string,string>={primary:'곡 아티스트',featured:'피처링',album:'앨범 아티스트',composer:'작곡'};
const safeLink=(url:string)=>/^https:\/\//.test(url);
export default function ArtistInfo({api,artist,admin,open,reload}:{api:Api;artist:ArtistRef;admin:boolean;open:(value:ArtistRef)=>void;reload:number}){
 const [detail,setDetail]=useState<Detail|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState(''),[imageFailed,setImageFailed]=useState(false);
 useEffect(()=>{
  if(!artist.id)return;
  const abort=new AbortController();setDetail(null);setError('');setImageFailed(false);
  void api<Detail>(`/browse/artists/${encodeURIComponent(artist.id)}`,'GET',undefined,{signal:abort.signal}).then(value=>{if(!abort.signal.aborted)setDetail(value);})
   .catch(e=>{if(!abort.signal.aborted)setError(e.message);});
  return()=>abort.abort();
 },[api,artist.id,reload]);
 async function refresh(){
  if(!artist.id)return;setBusy(true);setError('');
  try{setDetail(await api<Detail>(`/browse/artists/${encodeURIComponent(artist.id)}/info`,'POST',{}));setImageFailed(false);}
  catch(e){setError(e instanceof Error?e.message:String(e));}finally{setBusy(false);}
 }
 // External server biographies may have markup. Render inert text only.
 const biography=useMemo(()=>detail?.info?.biography?new DOMParser().parseFromString(detail.info.biography,'text/html').body.textContent||'':'',[detail?.info?.biography]);
 if(!artist.id)return null;
 if(!detail)return error?<p className="notice error" role="alert">{error}</p>:<p className="small muted" role="status">아티스트 정보 불러오는 중…</p>;
 const info=detail.info,photo=info?.image_url&&safeLink(info.image_url)&&!imageFailed?info.image_url:null;
 return <section className="artist-info" aria-label="아티스트 정보">
  <div className="artist-portrait">{photo?<img src={photo} alt={`${artist.name} 아티스트 사진`} decoding="async" referrerPolicy="no-referrer" onError={()=>setImageFailed(true)}/>:<Artwork assetId={detail.cover_id} label={`${artist.name}의 앨범 커버`}/>}</div>
  <div className="artist-info-body">
   <div className="artist-facts"><span>{detail.albums.toLocaleString()}앨범</span><span>{detail.tracks.toLocaleString()}곡</span>{detail.duration>0&&<span>{duration(detail.duration)}</span>}
    {!!detail.years.length&&<span>{detail.years[0]}{detail.years[0]!==detail.years[1]?`–${detail.years[1]}`:''}</span>}
    {[info?.type,info?.country,info?.area].filter(Boolean).map((v,i)=><span key={i}>{v}</span>)}
   </div>
   <div className="artist-role-facts">{Object.entries(detail.roles).map(([role,count])=><span key={role}>{roles[role]||role} {count}곡</span>)}</div>
   {!!detail.genres.length&&<p className="small muted">{detail.genres.join(' · ')}{detail.formats.length?` · ${detail.formats.join(' / ')}`:''}</p>}
   {detail.aliases.length>1&&<p className="small muted">다른 표기: {detail.aliases.filter(n=>n!==detail.name).join(' · ')}</p>}
   {info?.disambiguation&&<p className="small muted">{info.disambiguation}</p>}
   {biography&&<details className="artist-biography" open><summary>소개</summary><p>{biography}</p></details>}
   <div className="artist-source-links">{(info?.links||[]).filter(v=>safeLink(v.url)).map(link=><a key={link.url} href={link.url} target="_blank" rel="noopener noreferrer"><ExternalLink size={14}/>{link.label}</a>)}
    {!info&&detail.musicbrainz_id&&<a href={`https://musicbrainz.org/artist/${detail.musicbrainz_id}`} target="_blank" rel="noopener noreferrer"><ExternalLink size={14}/>MusicBrainz</a>}
    {admin&&detail.musicbrainz_id&&<button disabled={busy} onClick={()=>void refresh()}><RefreshCw size={14}/>{busy?'정보 가져오는 중…':info?'소개·사진 갱신':'소개·사진 가져오기'}</button>}
   </div>
   {info?.warning&&<p className="small muted">{info.warning}</p>}{error&&<p className="notice error" role="alert">{error}</p>}
   {!!detail.collaborators.length&&<div className="artist-collaborators"><span><Users size={15}/>함께 참여</span>{detail.collaborators.map(peer=><button key={peer.artist_id} onClick={()=>open({id:peer.artist_id,name:peer.name})}>{peer.name}{peer.tracks?` · ${peer.tracks}곡`:''}</button>)}</div>}
  </div>
 </section>;
}
