import {useEffect,useRef,useState} from 'react';
import type {KeyboardEvent} from 'react';
import {Search,Play,SkipForward,ArrowRight} from 'lucide-react';
import Artwork from './Artwork';
import type {Api} from './playback/types';
import type {Album} from './AlbumBrowser';
import type {ArtistRef} from './ArtistBrowser';
import {display,type Track} from './types';
import {emptySearch,searchMusic,type SearchKind} from './unifiedSearchQuery';
import './unifiedSearch.css';

type Props={api:Api;reload:number;query:string;changed:(value:string)=>void;ready:()=>void;openAlbum:(album:Album)=>void;openArtist:(artist:ArtistRef)=>void;more:(kind:SearchKind)=>void;play:(track:Track)=>void;next:(track:Track)=>void;busy:boolean};
export default function UnifiedSearch({api,reload,query,changed,ready,openAlbum,openArtist,more,play,next,busy}:Props){
 const [result,setResult]=useState(emptySearch),[retry,setRetry]=useState(0);
 const region=useRef<HTMLElement>(null),input=useRef<HTMLInputElement>(null);
 const [resolvedQuery,setResolvedQuery]=useState<string|null>(null);
 useEffect(()=>{input.current?.focus({preventScroll:true});},[]);
 useEffect(()=>{
  const abort=new AbortController();setResolvedQuery(null);setResult(emptySearch(query.trim()?'loading':'ready'));
  const timer=setTimeout(()=>{void searchMusic(api,query,abort.signal,value=>{setResult(value);if(Object.values(value).every(section=>section.state!=='loading'))setResolvedQuery(query);});},180);
  return()=>{clearTimeout(timer);abort.abort();};
 },[api,query,retry,reload]);
 useEffect(()=>{if(resolvedQuery===query)ready();},[resolvedQuery,query,ready]);
 const stale=resolvedQuery!==query;
 function keys(event:KeyboardEvent<HTMLElement>){
  if(event.nativeEvent.isComposing||!['ArrowDown','ArrowUp'].includes(event.key)||event.altKey||event.metaKey||event.ctrlKey)return;
  const nodes=Array.from(region.current?.querySelectorAll<HTMLButtonElement>('button[data-search-result]:not(:disabled)')||[]);
  if(!nodes.length)return;
  const index=nodes.indexOf(document.activeElement as HTMLButtonElement);
  if(document.activeElement!==input.current&&index<0)return;
  event.preventDefault();const target=index+(event.key==='ArrowDown'?1:-1);
  if(target<0){input.current?.focus();return;}
  nodes[Math.min(target,nodes.length-1)].focus();
 }
 return <section className="unified-search" ref={region} onKeyDown={keys} aria-label="통합 검색">
  <div className="unified-search-field"><Search size={21}/><input ref={input} id="music-search" type="search" aria-label="곡, 앨범, 아티스트 검색" placeholder="곡, 앨범, 아티스트 검색" value={query} onChange={e=>changed(e.target.value)}/><kbd>↓</kbd></div>
  {!query.trim()?<p className="search-empty">찾고 싶은 음악을 입력하세요.</p>:<div className="unified-search-sections">
   {(['tracks','albums','artists'] as const).map(kind=>{
    const section=result[kind],label={tracks:'곡',albums:'앨범',artists:'아티스트'}[kind];
    return <section className="search-section" key={kind} aria-label={`${label} 검색 결과`} aria-busy={section.state==='loading'}>
     <header><h2>{label} {section.state==='ready'&&<small>{section.page.total.toLocaleString()}</small>}</h2>{section.state==='ready'&&section.page.total>0&&<button onClick={()=>more(kind)} aria-label={`${label} 검색 결과 더 보기`}>더 보기 <ArrowRight size={15}/></button>}</header>
     {section.state==='loading'?<p role="status">검색 중…</p>:section.state==='failed'?<div role="alert"><p>{section.error}</p><button onClick={()=>setRetry(v=>v+1)}>검색 다시 시도</button></div>:!section.page.items.length?<p className="muted">검색 결과가 없습니다.</p>:<ul>
      {kind==='tracks'&&result.tracks.page.items.map(track=><li key={track.id}><Artwork assetId={track.id}/><button data-search-result className="search-result-label" disabled={!track.available||busy} onClick={()=>play(track)}><strong>{display(track.metadata.title)}</strong><span>{display(track.metadata.artist)}{!track.available?' · 재생할 수 없음':''}</span></button><button className="icon-button" disabled={!track.available||busy} onClick={()=>next(track)} aria-label={`${display(track.metadata.title)} 다음 재생에 추가`}><SkipForward size={18}/></button><Play size={15} aria-hidden="true"/></li>)}
      {kind==='albums'&&result.albums.page.items.map(album=><li key={album.id}><Artwork assetId={album.cover_id}/><button data-search-result className="search-result-label" onClick={()=>openAlbum(album)}><strong>{album.title}</strong><span>{display(album.artists)} · {album.year||'연도 미상'} · {album.count}곡</span></button></li>)}
      {kind==='artists'&&result.artists.page.items.map(artist=><li key={artist.id||artist.name}><Artwork assetId={artist.cover_id}/><button data-search-result className="search-result-label" onClick={()=>openArtist(artist)}><strong>{artist.name}</strong><span>{artist.albums}개 앨범 · {artist.tracks}곡{artist.homonym?' · 동명 아티스트':''}</span></button></li>)}
     </ul>}
    </section>;
   })}
  </div>}
  <span className="search-announcement" role="status">{!stale&&query.trim()?'검색이 끝났습니다.':''}</span>
 </section>;
}
