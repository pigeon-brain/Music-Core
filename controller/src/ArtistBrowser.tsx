import ListPagination, {usePageSize} from './ListPagination';
import { useEffect, useRef, useState } from 'react';
import { Search } from 'lucide-react';
import Artwork from './Artwork';
import type { Api } from './playback/types';

export type ArtistRef = {id?: string; name: string};
type Artist = ArtistRef & { musicbrainz_id?: string | null; tracks: number; albums: number; cover_id: string };
export default function ArtistBrowser({ api, open, browse, changed, ready }: { api: Api; open: (artist: ArtistRef) => void; browse: {query: string; sort: string; offset: number}; changed: (value: {query: string; sort: string; offset: number}) => void; ready: () => void }) {
  const [pageSize, setPageSize] = usePageSize();
  const changePage = (offset: number) => { changed({...browse, offset}); window.scrollTo({top: 0, behavior: 'instant'}); };
  const {query, offset: requestedOffset} = browse;
  const offset = Math.floor(requestedOffset / pageSize) * pageSize;
  const [loading, setLoading] = useState(true), [error, setError] = useState('');
  const [result, setResult] = useState<{ items: Artist[]; total: number }>({ items: [], total: 0 });
  const previousQuery = useRef(query);
  useEffect(() => {
    const delay = previousQuery.current === query ? 0 : 180;
    previousQuery.current = query;
    const abort = new AbortController();
    setLoading(true); setError('');
    const timer = setTimeout(() => { void api<typeof result>(`/browse/artists?${new URLSearchParams({ query, offset: String(offset), limit: String(pageSize) })}`, 'GET', undefined, {signal: abort.signal})
      .then(v => { if (!abort.signal.aborted) setResult(v); }).catch(e => { if (!abort.signal.aborted) { setError(e.message); setResult({items: [], total: 0}); } })
      .finally(() => { if (!abort.signal.aborted) setLoading(false); }); }, delay);
    return () => { abort.abort(); clearTimeout(timer); };
  }, [api, query, offset, pageSize]);
  useEffect(() => { if (!loading) ready(); }, [loading, result, ready]);
  return <section><div className="browse-toolbar"><div className="search"><Search size={18}/><input aria-label="아티스트 검색" placeholder="아티스트 검색" value={query}
    onChange={e => { changed({...browse, query: e.target.value, offset: 0}); }}/></div><span role="status">{loading ? '불러오는 중…' : `${result.total}명`}</span></div>
    {error && <p className="notice error" role="alert">{error}</p>}
    <ListPagination size={pageSize} resize={n => {setPageSize(n); changePage(0);}} offset={offset} total={result.total} change={changePage} disabled={loading} label="아티스트 위 페이지" />
    <div className="album-grid" aria-busy={loading}>{result.items.map(artist => <button className="album-card" key={artist.id || artist.name} disabled={loading} onClick={() => open({id: artist.id, name: artist.name})}>
      <Artwork assetId={artist.cover_id} label={`${artist.name}의 앨범 커버`} /><strong>{artist.name}</strong><span>앨범 {artist.albums}개 · {artist.tracks}곡</span>
    </button>)}</div>
    {!loading && !result.items.length && !error && <p className="empty">일치하는 아티스트 없음</p>}
    <ListPagination size={pageSize} resize={n => {setPageSize(n); changePage(0);}} offset={offset} total={result.total} change={changePage} disabled={loading} label="아티스트 아래 페이지" />
  </section>;
}
