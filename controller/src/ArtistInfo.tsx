import {useEffect,useState,useMemo,useRef} from 'react';
import {ExternalLink,RefreshCw,Users,Search,Link2,X} from 'lucide-react';
import Artwork from './Artwork';
import type {Api} from './playback/types';
import type {ArtistRef} from './ArtistBrowser';
import {artistRoleNames as roles,duration,type ArtistRole} from './types';
import './artistInfo.css';

type Detail={id:string;name:string;aliases:string[];tracks:number;albums:number;duration:number;cover_id:string;genres:string[];years:number[];formats:string[];roles:Record<string,number>;musicbrainz_id?:string;
 collaborators:{artist_id:string;name:string;tracks?:number}[];info?:{musicbrainz_id?:string;biography?:string;image_url?:string;type?:string;country?:string;area?:string;disambiguation?:string;warning?:string;links?:{label:string;url:string}[]}|null};
type Candidate={id:string;name:string;disambiguation?:string;type?:string;country?:string};
function isArtistRole(role:string):role is ArtistRole{return Object.prototype.hasOwnProperty.call(roles,role);}
const safeLink=(url:string)=>{try{const value=new URL(url);return value.protocol==='https:'&&!value.username&&!value.password;}catch{return false;}};
const message=(e:unknown)=>e instanceof Error?e.message:String(e);
export default function ArtistInfo({api,artist,admin,open,reload,activeRole,selectRole,filterAlbums=false}:{api:Api;artist:ArtistRef;admin:boolean;open:(value:ArtistRef)=>void;reload:number;activeRole?:ArtistRole|null;selectRole?:(role:ArtistRole|null)=>void;filterAlbums?:boolean}){
 const [detail,setDetail]=useState<Detail|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState(''),[imageFailed,setImageFailed]=useState(false);
 const [editing,setEditing]=useState(false),[query,setQuery]=useState(''),[candidates,setCandidates]=useState<Candidate[]|null>(null),[selected,setSelected]=useState(''),[searching,setSearching]=useState(false),[searchError,setSearchError]=useState('');
 const scope=useRef(0),requests=useRef<{detail?:AbortController;search?:AbortController;save?:AbortController}>({}),queryInput=useRef<HTMLInputElement>(null);
 const endpoint=`/browse/artists/${encodeURIComponent(artist.id||'')}`;
 useEffect(()=>{
  if(!artist.id)return;
  Object.values(requests.current).forEach(value=>value?.abort());const current=++scope.current,abort=new AbortController();requests.current={detail:abort};
  setDetail(null);setError('');setImageFailed(false);setBusy(false);setEditing(false);setQuery('');setCandidates(null);setSelected('');setSearching(false);setSearchError('');
  void api<Detail>(endpoint,'GET',undefined,{signal:abort.signal}).then(value=>{if(current===scope.current&&!abort.signal.aborted)setDetail(value);})
   .catch(e=>{if(current===scope.current&&!abort.signal.aborted)setError(message(e));});
  return()=>{scope.current++;Object.values(requests.current).forEach(value=>value?.abort());};
 },[api,artist.id,reload]);
 useEffect(()=>{if(editing)queryInput.current?.focus();},[editing]);
 async function refresh(musicbrainzId?:string){
  if(!artist.id||!admin||busy)return;requests.current.save?.abort();const abort=new AbortController(),current=scope.current;requests.current.save=abort;setBusy(true);setError('');
  try{const value=await api<Detail>(`${endpoint}/info`,'POST',musicbrainzId?{musicbrainz_id:musicbrainzId}:{},{signal:abort.signal});if(current===scope.current&&!abort.signal.aborted){setDetail(value);setImageFailed(false);setEditing(false);setCandidates(null);setSelected('');}}
  catch(e){if(current===scope.current&&!abort.signal.aborted)setError(message(e));}
  finally{if(current===scope.current&&!abort.signal.aborted)setBusy(false);}
 }
 function edit(){requests.current.search?.abort();setEditing(true);setQuery(artist.name.length<=200?artist.name:'');setCandidates(null);setSelected('');setSearchError('');setSearching(false);}
 function closeEditor(){requests.current.search?.abort();setEditing(false);setSearching(false);setCandidates(null);setSelected('');setSearchError('');}
 async function search(){
  const text=query.trim();if(!admin||busy||!text||text.length>200)return;
  requests.current.search?.abort();const abort=new AbortController(),current=scope.current;requests.current.search=abort;setSearching(true);setSearchError('');setCandidates(null);setSelected('');
  try{const result=await api<{candidates:Candidate[]}>(`${endpoint}/info/search`,'POST',{query:text},{signal:abort.signal});if(current===scope.current&&!abort.signal.aborted)setCandidates(result.candidates.slice(0,20));}
  catch(e){if(current===scope.current&&!abort.signal.aborted)setSearchError(message(e));}
  finally{if(current===scope.current&&!abort.signal.aborted)setSearching(false);}
 }
 // External server biographies may have markup. Render inert text only.
 const biography=useMemo(()=>detail?.info?.biography?new DOMParser().parseFromString(detail.info.biography,'text/html').body.textContent||'':'',[detail?.info?.biography]);
 if(!artist.id)return null;
 if(!detail)return error?<p className="notice error" role="alert">{error}</p>:<p className="small muted" role="status">아티스트 정보 불러오는 중…</p>;
 const info=detail.info,linkedId=info?.musicbrainz_id||detail.musicbrainz_id,photo=info?.image_url&&safeLink(info.image_url)&&!imageFailed?info.image_url:null;
 return <section className="artist-info" aria-label="아티스트 정보">
  <div className="artist-portrait">{photo?<img src={photo} alt={`${artist.name} 아티스트 사진`} decoding="async" referrerPolicy="no-referrer" onError={()=>setImageFailed(true)}/>:<Artwork assetId={detail.cover_id} label={`${artist.name}의 앨범 커버`}/>}</div>
  <div className="artist-info-body">
   <div className="artist-facts"><span>{detail.albums.toLocaleString()}앨범</span><span>{detail.tracks.toLocaleString()}곡</span>{detail.duration>0&&<span>{duration(detail.duration)}</span>}
    {!!detail.years.length&&<span>{detail.years[0]}{detail.years[0]!==detail.years[1]?`–${detail.years[1]}`:''}</span>}
    {[info?.type,info?.country,info?.area].filter(Boolean).map((v,i)=><span key={i}>{v}</span>)}
   </div>
   <div className="artist-role-facts" role={selectRole?'group':undefined} aria-label={selectRole?(filterAlbums?'참여 역할로 앨범 찾기':'참여 역할로 곡 찾기'):undefined}>
    {selectRole&&<button type="button" aria-pressed={activeRole===null} onClick={()=>selectRole(null)}>{filterAlbums?'모든 참여 앨범':'모든 참여 곡'}</button>}
    {Object.entries(detail.roles).map(([role,count])=>{
     const label=`${isArtistRole(role)?roles[role]:role} ${count}곡`;
     return selectRole&&isArtistRole(role)?<button key={role} type="button" aria-pressed={activeRole===role} onClick={()=>selectRole(role)}>{label}</button>:<span key={role}>{label}</span>;
    })}
   </div>
   {!!detail.genres.length&&<p className="small muted">{detail.genres.join(' · ')}{detail.formats.length?` · ${detail.formats.join(' / ')}`:''}</p>}
   {detail.aliases.length>1&&<p className="small muted">다른 표기: {detail.aliases.filter(n=>n!==detail.name).join(' · ')}</p>}
   {info?.disambiguation&&<p className="small muted">{info.disambiguation}</p>}
   {biography&&<details className="artist-biography" open><summary>소개</summary><p>{biography}</p></details>}
   <div className="artist-source-links">{(info?.links||[]).filter(v=>safeLink(v.url)).map(link=><a key={link.url} href={link.url} target="_blank" rel="noopener noreferrer"><ExternalLink size={14}/>{link.label}</a>)}
    {!info&&linkedId&&<a href={`https://musicbrainz.org/artist/${encodeURIComponent(linkedId)}`} target="_blank" rel="noopener noreferrer"><ExternalLink size={14}/>MusicBrainz</a>}
    {admin&&linkedId&&<button disabled={busy||searching} onClick={()=>void refresh()}><RefreshCw size={14}/>{busy?'정보 가져오는 중…':info?'소개·사진 갱신':'소개·사진 가져오기'}</button>}
    {admin&&<button disabled={busy} aria-expanded={editing} onClick={edit}><Link2 size={14}/>{linkedId?'소개·사진 연결 변경':'소개·사진 연결'}</button>}
   </div>
   {admin&&editing&&<section className="artist-info-picker" aria-label="소개·사진 연결">
    <header className="row"><h3>소개·사진 연결</h3><button className="icon-button" aria-label="연결 후보 닫기" disabled={busy} onClick={closeEditor}><X size={18}/></button></header>
    <p className="small muted">검색한 후보를 선택하면 소개·사진만 연결합니다. 곡에 기록된 아티스트 이름과 성우 표기는 유지됩니다.</p>
    <form className="artist-info-search" onSubmit={e=>{e.preventDefault();void search();}}>
     <label>검색할 아티스트 이름<input ref={queryInput} value={query} maxLength={200} disabled={busy} onChange={e=>{requests.current.search?.abort();setSearching(false);setQuery(e.target.value);setCandidates(null);setSelected('');setSearchError('');}}/></label>
     <button type="submit" disabled={busy||searching||!query.trim()}><Search size={15}/>{searching?'검색 중…':'후보 검색'}</button>
    </form>
    {searching&&<p className="small muted" role="status">연결할 아티스트 후보를 검색하는 중…</p>}
    {searchError&&<p className="notice error" role="alert">{searchError}</p>}
    {candidates&&<>{!candidates.length?<p role="status">검색 결과가 없습니다. 이름을 바꿔 검색하세요.</p>:<fieldset className="artist-info-candidates"><legend>연결할 아티스트 선택</legend>{candidates.map(candidate=><label key={candidate.id} className="artist-info-candidate"><input type="radio" name={`artist-info-${artist.id}`} checked={selected===candidate.id} disabled={busy} onChange={()=>setSelected(candidate.id)}/><span><strong title={candidate.name}>{candidate.name}</strong>{[candidate.disambiguation,candidate.type,candidate.country].filter(Boolean).length>0&&<small>{[candidate.disambiguation,candidate.type,candidate.country].filter(Boolean).join(' · ')}</small>}<a href={`https://musicbrainz.org/artist/${encodeURIComponent(candidate.id)}`} target="_blank" rel="noopener noreferrer">MusicBrainz에서 확인<ExternalLink size={12}/></a></span></label>)}</fieldset>}
    <div className="row"><button disabled={busy} onClick={closeEditor}>취소</button><button className="primary" disabled={busy||!selected} onClick={()=>void refresh(selected)}>{busy?'연결 중…':'선택한 아티스트 연결'}</button></div></>}
   </section>}
   {info?.warning&&<p className="small muted">{info.warning}</p>}{error&&<p className="notice error" role="alert">{error}</p>}
   {!!detail.collaborators.length&&<div className="artist-collaborators"><span><Users size={15}/>함께 참여</span>{detail.collaborators.map(peer=><button key={peer.artist_id} title={peer.name} onClick={()=>open({id:peer.artist_id,name:peer.name})}>{peer.name}{peer.tracks?` · ${peer.tracks}곡`:''}</button>)}</div>}
  </div>
 </section>;
}
