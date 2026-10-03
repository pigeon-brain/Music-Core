import {useEffect, useRef, useState} from 'react';
import {Play} from 'lucide-react';
import {CoreApiError} from '../api/client';
import {display, duration, type Track} from '../types';
import ListPagination from '../ListPagination';
import type {Api} from './types';
import type {PlaybackClient} from './usePlayback';

type Album = {id: string; name: string; revision: string; total: number; unavailable_count: number; items: Track[]; offset: number};
export default function AlbumTracks({api, client, run, refresh, resolved}: {api: Api; client: PlaybackClient; run: (work: () => Promise<unknown>) => void;
  refresh: number; resolved: (value: {asset: string; id: string; total: number}) => void}) {
  const assetId = client.state?.current?.asset_id;
  const known = useRef(new Map<string, string>());
  const [release, setRelease] = useState<{asset: string; id: string} | null>(null);
  const [album, setAlbum] = useState<Album | null>(null), [error, setError] = useState(''), [loading, setLoading] = useState(false);
  const size = 100;
  const [page, setPage] = useState({id: '', offset: 0}), [reload, setReload] = useState(0);
  const list = useRef<HTMLDivElement>(null);
  useEffect(() => {known.current.clear();}, [refresh]);
  useEffect(() => {
    const abort = new AbortController();
    setError('');
    if (!assetId) {setRelease(null); return;}
    const cached = known.current.get(assetId);
    if (cached) {setRelease({asset: assetId, id: cached}); return;}
    void api<{items: (Track & {release_id: string})[]}>('/catalog/query', 'POST', {asset_ids: [assetId], limit: 1}, {signal: abort.signal})
      .then(value => {
        if (abort.signal.aborted) return;
        const id = value.items[0]?.release_id;
        if (!id) throw Error('이 곡의 앨범 정보를 찾을 수 없습니다.');
        if (known.current.size > 5000) known.current.clear();
        known.current.set(assetId, id); setRelease({asset: assetId, id});
      }).catch(e => {if (!abort.signal.aborted) {setRelease(null); setError(e.message);}});
    return () => abort.abort();
  }, [api, assetId, reload, refresh]);
  const id = (assetId && known.current.get(assetId)) || (release && release.asset === assetId ? release.id : null);
  const offset = page.id === id ? page.offset : 0;
  useEffect(() => {
    if (!id) return;
    const abort = new AbortController(); setLoading(true); setError('');
    void api<Album>(`/browse/collections/album/${id}?offset=${offset}&limit=${size}`, 'GET', undefined, {signal: abort.signal})
      .then(value => {
        if (abort.signal.aborted) return;
        // Every row came from this release; advancing within the album needs no extra metadata lookup.
        for (const track of value.items) known.current.set(track.id, id);
        if (offset && offset >= value.total) {setPage({id, offset: 0}); return;}
        setAlbum(value);
      }).catch(e => {if (!abort.signal.aborted) setError(e.message);})
      .finally(() => {if (!abort.signal.aborted) setLoading(false);});
    return () => abort.abort();
  }, [api, id, offset, size, reload, refresh]);
  useEffect(() => {if (assetId && id && album?.id === id) resolved({asset: assetId, id, total: album.total});}, [assetId, id, album, resolved]);
  const ready = album?.id === id && album.offset === offset && !loading && !error;
  function change(next: number) {if (id) setPage({id, offset: next}); list.current?.closest('.playing-album')?.scrollIntoView({block:'start'});}
  async function choose(index: number) {
    if (!ready || !album) return;
    try {await client.replace({collection: {kind: 'album', id: album.id, expected_revision: album.revision}}, offset + index);}
    catch (e) {
      if (e instanceof CoreApiError && e.status === 409) {setReload(n => n + 1); throw Error('앨범이 변경되어 목록을 새로 불러왔습니다. 곡을 다시 선택하세요.');}
      throw e;
    }
  }
  return <section className="playing-album" aria-label="현재 앨범 곡 목록">
    {error ? <p className="error" role="alert">{error}</p> : !assetId ? <p>선택된 곡 없음</p> : !ready ? <p role="status">앨범 불러오는 중…</p> : <>
      {!!album.unavailable_count && <p className="muted small">파일이 연결되지 않은 {album.unavailable_count}곡 제외</p>}
      {album.total > size && <ListPagination offset={offset} total={album.total} size={size} change={change} label="앨범 곡 페이지"/>}
      <div className="playing-album-list" ref={list}><ol start={offset + 1}>{album.items.map((track, index) => <li key={track.id}>
        <button className={track.id === assetId ? 'is-current' : ''} aria-current={track.id === assetId ? 'true' : undefined}
          disabled={client.busy} onClick={() => run(() => choose(index))} aria-label={`${display(track.metadata.title)} 재생`}>
          <span className="album-track-number">{track.id === assetId ? <Play size={14} fill="currentColor"/> : `${Number(track.metadata.disc_number) > 1 ? `${track.metadata.disc_number}·` : ''}${track.metadata.track_number || offset + index + 1}`}</span>
          <span className="album-track-title"><strong>{display(track.metadata.title)}</strong><small>{display(track.metadata.artist)}</small></span>
          <span className="tabular">{duration(track.metadata.duration)}</span>
        </button></li>)}</ol></div>
      {album.total > size && <ListPagination offset={offset} total={album.total} size={size} change={change} label="앨범 곡 아래 페이지"/>}
    </>}
  </section>;
}
