import ArtistReview from './ArtistReview';
import ListPagination, {usePageSize} from './ListPagination';
import {pageOffset} from './listPage';
import { useEffect, useRef, useState } from 'react';
import { Search } from 'lucide-react';
import Artwork from './Artwork';
import {useDisplayPreferences} from './displayPreferences';
import useAlbumGridZoom from './useAlbumGridZoom';
import './artistBrowser.css';
import type { Api } from './playback/types';
import {artistBadge, artistNameKey} from './trackArtistCredits';

export type ArtistRef = {id?: string; name: string; musicbrainz_id?: string | null};
type Artist = ArtistRef & { tracks: number; albums: number; cover_id: string; homonym?: boolean };
export default function ArtistBrowser({ api, open, browse, changed, ready, admin = false }: { admin?: boolean; api: Api; open: (artist: ArtistRef) => void; browse: {query: string; sort: string; offset: number}; changed: (value: {query: string; sort: string; offset: number}) => void; ready: () => void }) {
  const [review, setReview] = useState(false);
  const reviewing = admin && review;
  const {artistView: view} = useDisplayPreferences();
  const gridZoom = useAlbumGridZoom(view !== 'list' && !reviewing);
  const [pageSize, setPageSize] = usePageSize();
  const changePage = (offset: number) => { changed({...browse, offset}); window.scrollTo({top: 0, behavior: 'instant'}); };
  const {query, offset: requestedOffset} = browse;
  const offset = Math.floor(requestedOffset / pageSize) * pageSize;
  const [loading, setLoading] = useState(true), [error, setError] = useState('');
  const [result, setResult] = useState<{ items: Artist[]; total: number }>({ items: [], total: 0 });
  const previousQuery = useRef(query);
  useEffect(() => {
    if (reviewing) return;
    const delay = previousQuery.current === query ? 0 : 180;
    previousQuery.current = query;
    const abort = new AbortController();
    let correctedOffset = false;
    setLoading(true); setError('');
    const timer = setTimeout(() => { void api<typeof result>(`/browse/artists?${new URLSearchParams({ query, offset: String(offset), limit: String(pageSize) })}`, 'GET', undefined, {signal: abort.signal})
      .then(value => {
        if (abort.signal.aborted) return;
        const validOffset = pageOffset(offset, value.total, pageSize);
        if (validOffset !== offset) {
          correctedOffset = true;
          changed({...browse, offset: validOffset});
        } else setResult(value);
      }).catch(e => { if (!abort.signal.aborted) { setError(e.message); setResult({items: [], total: 0}); } })
      .finally(() => { if (!abort.signal.aborted && !correctedOffset) setLoading(false); }); }, delay);
    return () => { abort.abort(); clearTimeout(timer); };
  }, [api, browse, changed, query, offset, pageSize, reviewing]);
  useEffect(() => { if (!loading && !reviewing) ready(); }, [loading, result, ready, reviewing]);
  if (reviewing) return <ArtistReview api={api} open={open} close={() => setReview(false)}/>;
  const byName=new Map<string,Artist[]>();
  for(const artist of result.items){
    const key=artistNameKey(artist.name),same=byName.get(key);
    if(same)same.push(artist);
    else byName.set(key,[artist]);
  }
  const identity=(artist:Artist)=>artistBadge(artist,byName.get(artistNameKey(artist.name))||[]);
  const openArtist=(artist:Artist)=>open({id:artist.id,name:artist.name,musicbrainz_id:artist.musicbrainz_id});
  return <section className="artist-browser"><div className="browse-toolbar"><div className="search"><Search size={18}/><input aria-label="아티스트 검색" placeholder="아티스트 검색" value={query}
    onChange={e => { changed({...browse, query: e.target.value, offset: 0}); }}/></div>{admin && <button onClick={() => setReview(true)}>정리 검토</button>}<span role="status">{loading ? '불러오는 중…' : `${result.total}명`}</span></div>
    {error && <p className="notice error" role="alert">{error}</p>}
    <ListPagination size={pageSize} resize={n => {setPageSize(n); changePage(0);}} offset={offset} total={result.total} change={changePage} disabled={loading} label="아티스트 위 페이지" />
    {view === 'list' ? <div className="artist-table-scroll" aria-busy={loading}><table className="artist-table"><thead><tr><th aria-label="커버"/><th>아티스트</th><th>앨범</th><th>곡 수</th></tr></thead><tbody>{result.items.map(artist => {
      const badge=identity(artist);
      return <tr key={artist.id || artist.name}>
        <td><button className="artist-table-cover" disabled={loading} aria-label={`${artist.name} 아티스트 열기${badge?' · '+badge:''}`} onClick={() => openArtist(artist)}><Artwork assetId={artist.cover_id} label={`${artist.name}의 앨범 커버`}/></button></td>
        <td><button className="artist-table-name" disabled={loading} title={artist.name} onClick={() => openArtist(artist)}>{artist.name}{badge&&<small className="artist-identity">{badge}</small>}</button></td><td>{artist.albums.toLocaleString()}</td><td>{artist.tracks.toLocaleString()}</td>
      </tr>;
    })}</tbody></table></div> : <div ref={gridZoom.ref} style={gridZoom.style} className="album-grid" aria-busy={loading}>{result.items.map(artist => {
      const badge=identity(artist);
      return <button className="album-card" key={artist.id || artist.name} disabled={loading} onClick={() => openArtist(artist)}>
        <Artwork assetId={artist.cover_id} label={`${artist.name}의 앨범 커버`} /><strong>{artist.name}</strong><span>앨범 {artist.albums}개 · {artist.tracks}곡</span>
        {badge&&<small className="artist-identity">{badge}</small>}
      </button>;
    })}</div>}
    {!loading && !result.items.length && !error && <p className="empty">일치하는 아티스트 없음</p>}
    <ListPagination size={pageSize} resize={n => {setPageSize(n); changePage(0);}} offset={offset} total={result.total} change={changePage} disabled={loading} label="아티스트 아래 페이지" />
  </section>;
}
