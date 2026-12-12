import {useDisplayPreferences} from './displayPreferences';
import AlbumDiscStack, {albumDiscs} from './AlbumDiscStack';
import useAlbumGridZoom from './useAlbumGridZoom';
import AlbumFilters from './AlbumFilters';
import ListPagination, {usePageSize} from './ListPagination';
import { useCallback,useEffect, useId, useRef, useState } from 'react';
import { Search, SlidersHorizontal, Disc3, Music2, ListMusic, ChevronRight, Shuffle, MoreHorizontal } from 'lucide-react';
import Artwork from './Artwork';
import {AlbumActions} from './AlbumActions';
import AlbumCard from './AlbumCard';
import AlbumTrackPreview from './AlbumTrackPreview';
import type {PlaybackClient} from './playback/usePlayback';
import type {ArtistRef} from './ArtistBrowser';
import { display, duration, type ArtistRole } from './types';
import InlinePreferences from './InlinePreferences';
import SortHeading from './SortHeading';
import './albumTable.css';
import './albumBrowseControls.css';
import type { createCoreApi } from './api/client';
import type {MouseEvent, ReactNode} from 'react';

export type AlbumDisc = {number: number; label: string; count: number; cover_id: string};
export type Album = { id: string; title: string; artists: string[]; artist_refs?: ArtistRef[]; genres: string[]; year: number | null; count: number; duration: number; cover_id: string; disc_count?: number; discs?: AlbumDisc[]; added?: string; size_bytes?: number|null; formats?:string[]; play_count?:number; favorite?:boolean; rating?:number; preference_version?:number };

const noFilters:Record<string,string>={};
type Browse={query:string;sort:string;offset:number;seed?:string;filters?:Record<string,string>};
export default function AlbumBrowser({ api, playback, open, smart, reload, home, artist, artistRole, browse, changed, ready, random=false,homeContent,toolbarContent,beforeResults,onAlbums,previewApi }: {
  api: ReturnType<typeof createCoreApi>; playback: PlaybackClient; open: (album: Album) => void; smart: () => void; reload: number;
  home?: { tracks: number; playlists: number; albums: () => void; songs: () => void; lists: () => void };
  artist?: ArtistRef; artistRole?: ArtistRole; browse: Browse; changed: (value: Browse) => void; ready: () => void;random?:boolean;
  homeContent?:ReactNode;
  toolbarContent?:ReactNode; beforeResults?:ReactNode; onAlbums?:(albums:Album[],loading:boolean)=>void;
  previewApi?:ReturnType<typeof createCoreApi>;
}) {
  const displayPreferences = useDisplayPreferences();
  const gridZoom = useAlbumGridZoom(displayPreferences.view !== 'list');
  const controlsID=useId();
  const [controlsOpen,setControlsOpen]=useState(false);
  const [stackAlbum,setStackAlbum]=useState<string|null>(null);
  const closeStack=useCallback(()=>setStackAlbum(null),[]);
  const [menu,setMenu]=useState<{album:Album;x:number;y:number}|null>(null);
  const closeMenu=useCallback(()=>setMenu(null),[]);
  const [preview,setPreview]=useState<{album:Album;anchor:HTMLElement}|null>(null);
  const closePreview=useCallback(()=>setPreview(null),[]);
  function showPreview(album:Album,anchor:HTMLElement){closeStack();closeMenu();setPreview({album,anchor});}
  function showMenu(album:Album,event:MouseEvent<HTMLElement>){
    event.preventDefault();closeStack();closePreview();
    const box=event.currentTarget.getBoundingClientRect();
    setMenu({album,x:event.type==='contextmenu'?event.clientX:box.left,y:event.type==='contextmenu'?event.clientY:box.bottom+4});
  }
  const [pageSize, setPageSize] = usePageSize();
  const changePage = (offset: number) => { changed({...browse, offset}); window.scrollTo({top: 0, behavior: 'instant'}); };
  const {query, sort, offset: requestedOffset} = browse;
  const sortKey=sort.split(':')[0],descending=sort.includes(':')?sort.endsWith(':desc'):sortKey==='added';
  const sortBy=(field:string,descending:boolean)=>changed({...browse,sort:`${field}:${descending?'desc':'asc'}`,offset:0});
  const filters=browse.filters||noFilters;
  const offset = Math.floor(requestedOffset / pageSize) * pageSize;
  const [result, setResult] = useState<{ items: Album[]; total: number }>({ items: [], total: 0 });
  const [loading, setLoading] = useState(true), [error, setError] = useState('');
  useEffect(()=>{setStackAlbum(null);setPreview(null);setMenu(null);},[loading,displayPreferences.view]);
  const [preferenceRevision,setPreferenceRevision]=useState(0);
  useEffect(()=>{const update=()=>setPreferenceRevision(n=>n+1);window.addEventListener('music-core-album-preferences-changed',update);return()=>window.removeEventListener('music-core-album-preferences-changed',update);},[]);
  const previousQuery = useRef(query);
  useEffect(() => {
    const delay = previousQuery.current === query ? 0 : 180;
    previousQuery.current = query;
    const abort = new AbortController();
    setLoading(true); setError('');
    const timer = setTimeout(() => {
      void api<typeof result>(`/browse/albums?${new URLSearchParams({ query, sort:sortKey, descending:String(descending), seed:browse.seed||'', offset: String(offset), limit: home ? '10' : String(pageSize), ...Object.fromEntries(Object.entries(filters).filter(([,v])=>v)), ...(artist ? artist.id ? {artist_id: artist.id} : {artist: artist.name} : {}), ...(artist?.id && artistRole ? {artist_role:artistRole} : {}) })}`, 'GET', undefined, {signal: abort.signal})
        .then(data => { if (!abort.signal.aborted) setResult(data); })
        .catch(e => { if (!abort.signal.aborted) { setError(e.message); setResult({ items: [], total: 0 }); } })
        .finally(() => { if (!abort.signal.aborted) setLoading(false); });
    }, delay);
    return () => { abort.abort(); clearTimeout(timer); };
  }, [api, query, sort, offset, reload, artist, artistRole, pageSize, random, browse.seed, filters,preferenceRevision]);
  useEffect(() => { if (!loading) ready(); }, [loading, result, ready]);
  useEffect(()=>{onAlbums?.(result.items,loading);},[result,loading,onAlbums]);
  return <section className="album-browser">
    {home&&homeContent}
    {!home && <div className="browse-toolbar">
      <div className="search"><Search size={18} /><input aria-label="앨범 검색" placeholder="앨범, 아티스트, 장르 검색" value={query}
        onChange={e => { changed({...browse, query: e.target.value, offset: 0}); }} /></div>
      {toolbarContent}
      {random&&!toolbarContent&&<button onClick={()=>changed({...browse,sort:'random',seed:crypto.randomUUID(),offset:0})}><Shuffle size={16}/>다시 섞기</button>}
      {!random&&<select aria-label="앨범 정렬" value={sortKey} onChange={e => { changed({...browse, sort: e.target.value, offset: 0}); }}>
        <option value="added">최근 추가순</option><option value="title">앨범 이름순</option><option value="artist">아티스트순</option>
        <option value="count">곡 수순</option><option value="play_count">들은 횟수순</option><option value="year">연도순</option><option value="duration">재생 시간순</option><option value="size_bytes">크기순</option><option value="rating">별점순</option><option value="favorite">좋아요순</option>
      </select>}
    </div>}
    {!home&&<div className="album-controls-heading">
      <span className="album-result-count" role="status">{loading ? '불러오는 중…' : `${result.total.toLocaleString()}개 앨범`}</span>
      <button className="album-controls-toggle" aria-expanded={controlsOpen} aria-controls={controlsID} onClick={()=>setControlsOpen(v=>!v)}><SlidersHorizontal size={16}/>필터·페이지{Object.values(filters).filter(Boolean).length>0&&` · ${Object.values(filters).filter(Boolean).length}개 적용`}</button>
    </div>}
    {!home&&<div id={controlsID} className={`album-browse-controls${controlsOpen?' expanded':''}`}>
      <AlbumFilters api={api} values={filters} change={filters=>changed({...browse,filters,offset:0})} reload={reload}/>
      <ListPagination size={pageSize} resize={n => {setPageSize(n); changePage(0);}} offset={offset} total={result.total} change={changePage} disabled={loading} label="앨범 위 페이지" />
    </div>}
    {beforeResults}
    <div className={home ? `recent-albums${displayPreferences.view==='list'?' recent-albums-list':''}` : ''}>
    {home && <div className="section-caption"><h2>최근 추가한 앨범</h2>
      <button onClick={home.albums}>모두 보기 <ChevronRight size={15} /></button></div>}
    {error && <p className="notice error" role="alert">{error}</p>}
    {displayPreferences.view==='list'?<div className="album-table-scroll" aria-busy={loading}><table className="album-table"><thead><tr><th aria-label="커버"/>
      {[['title','앨범 이름'],['artist','앨범 아티스트'],['count','곡 수'],['play_count','들은 횟수'],['year','연도'],['duration','시간'],['size_bytes','크기'],['added','추가일'],['rating','별점 · 좋아요']].map(([field,label])=><SortHeading key={field} field={field} label={label} sort={sortKey} descending={descending} change={sortBy}/>)}
    </tr></thead><tbody>{result.items.map(album=><tr key={album.id} onContextMenu={event=>showMenu(album,event)}>
      <td><button className="album-table-cover" aria-label={`${album.title} 앨범 열기`} disabled={loading} onClick={()=>open(album)}><Artwork assetId={album.cover_id} label={`${album.title} 커버`}/></button></td>
      <td><div className="album-table-actions"><button className="album-table-name" disabled={loading} onClick={()=>open(album)} title={album.title}>{album.title}</button><button className="album-table-menu" disabled={loading} aria-label={`${album.title} 앨범 메뉴`} title="앨범 메뉴" onClick={event=>showMenu(album,event)}><MoreHorizontal size={18}/></button></div></td>
      <td><span title={display(album.artists)}>{display(album.artists)}</span><small title={album.genres?.join(' · ')}>{album.genres?.join(' · ')||album.formats?.join(' · ')}</small></td>
      <td className="tabular">{album.count.toLocaleString()}</td><td className="tabular">{(album.play_count||0).toLocaleString()}</td><td className="tabular">{album.year||'—'}</td>
      <td className="tabular">{duration(album.duration)}</td><td className="tabular">{album.size_bytes?`${(album.size_bytes/1024**2).toLocaleString(undefined,{maximumFractionDigits:1})} MB`:'—'}</td>
      <td className="album-added">{album.added&&Number.isFinite(Date.parse(album.added))?<time dateTime={album.added} title={new Date(album.added).toLocaleString()}>{new Date(album.added).toLocaleDateString()}</time>:'—'}</td>
      <td><InlinePreferences api={api} path={`/browse/albums/${encodeURIComponent(album.id)}/preferences`} label={album.title} value={{favorite:!!album.favorite,rating:album.rating||0,version:album.preference_version}}
        changed={value=>setResult(old=>({...old,items:old.items.map(item=>item.id===album.id?{...item,favorite:value.favorite,rating:value.rating,preference_version:value.version}:item)}))}/></td>
    </tr>)}</tbody></table></div>:<div ref={gridZoom.ref} style={gridZoom.style} className={`album-grid album-view-${displayPreferences.view} ${loading ? 'is-loading' : ''}`} aria-busy={loading}>
      {result.items.map(album => displayPreferences.view==='stack' && albumDiscs(album).length > 1 ?
        <AlbumDiscStack key={album.id} album={album} api={api} playback={playback} disabled={loading} expanded={stackAlbum===album.id}
          toggle={()=>{closePreview();closeMenu();setStackAlbum(value=>value===album.id?null:album.id);}} dismiss={closeStack} open={open}
          preview={anchor=>showPreview(album,anchor)} contextMenu={event=>showMenu(album,event)}/> :
        <AlbumCard key={album.id} album={album} api={api} playback={playback} disabled={loading} open={()=>open(album)}
          menu={event=>showMenu(album,event)} preview={anchor=>showPreview(album,anchor)}/>)}
    </div>}
    </div>
    {!loading && !result.items.length && !error && <div className="empty"><h3>일치하는 앨범이 없습니다</h3><p>다른 이름이나 장르로 검색해 보세요.</p></div>}
    {!home && <ListPagination size={pageSize} resize={n => {setPageSize(n); changePage(0);}} offset={offset} total={result.total} change={changePage} disabled={loading} label="앨범 아래 페이지" />}
    {home && <div className="collection-stats">
      <button onClick={home.albums}><Disc3 size={27} strokeWidth={1.3} /><span><strong>{loading ? '…' : result.total.toLocaleString()}</strong><small>앨범</small></span></button>
      <button onClick={home.songs}><Music2 size={27} strokeWidth={1.3} /><span><strong>{home.tracks.toLocaleString()}</strong><small>곡</small></span></button>
      <button onClick={home.lists}><ListMusic size={27} strokeWidth={1.3} /><span><strong>{home.playlists}</strong><small>재생목록</small></span></button>
    </div>}
    {home &&<button className="smart-invitation" onClick={smart}><SlidersHorizontal size={23} /><span><strong>스마트 재생목록 만들기</strong><small>장르·연도·사용자 태그 등으로 조건 설정</small></span><ChevronRight size={19} /></button>}
    {menu&&<AlbumActions assetId={menu.album.cover_id} albumId={menu.album.id} playback={playback} label={menu.album.title} api={api} point={menu} close={closeMenu}/>}
    {preview&&<AlbumTrackPreview key={preview.album.id} api={previewApi||api} album={preview.album} playback={playback} anchor={preview.anchor} close={closePreview} open={open}/>}
  </section>;
}
