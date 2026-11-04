import {useEffect, useState} from 'react';
import ListPagination, {usePageSize} from './ListPagination';
import type {Api} from './playback/types';
import type {ArtistRef} from './ArtistBrowser';

type ReviewArtist = ArtistRef & {
 id: string; musicbrainz_id: string | null; names: string[]; reasons: string[];
 tracks: number; albums: number; manual_tracks: number; structured_tracks: number; evidence_tracks: number;
};
const reasons: Record<string, string> = {
 separator: '구분자 포함', different_ids: '같은 표기 · 서로 다른 ID', unresolved: '같은 표기 · ID 연결 미확정',
};
export default function ArtistReview({api, open, close}: {api: Api; open: (artist: ArtistRef) => void; close: () => void}) {
 const [query, setQuery] = useState(''), [reason, setReason] = useState('');
 const [offset, setOffset] = useState(0), [size, setSize] = usePageSize();
 const [result, setResult] = useState<{items: ReviewArtist[]; total: number}>({items: [], total: 0});
 const [loading, setLoading] = useState(true), [error, setError] = useState(''), [retry, setRetry] = useState(0);
 useEffect(() => {
  const abort = new AbortController();
  setLoading(true); setError(''); setResult({items: [], total: 0});
  const timer = setTimeout(() => {
   void api<typeof result>(`/browse/artists/review?${new URLSearchParams({query, reason, offset: String(offset), limit: String(size)})}`, 'GET', undefined, {signal: abort.signal})
    .then(value => {if (!abort.signal.aborted) setResult(value);})
    .catch(e => {if (!abort.signal.aborted) setError(e.message);})
    .finally(() => {if (!abort.signal.aborted) setLoading(false);});
  }, 180);
  return () => {abort.abort(); clearTimeout(timer);};
 }, [api, query, reason, offset, size, retry]);
 return <section className="artist-review" aria-label="아티스트 정리 검토">
  <div className="row"><h2>아티스트 정리 검토</h2><button onClick={close}>전체 아티스트</button></div>
  <p>이름 표기와 ID를 확인할 후보입니다. 실제 그룹명·동명이인도 포함될 수 있습니다. 상세 화면에서 참여 곡과 원본 태그를 확인한 뒤 분리 여부를 결정하세요.</p>
  <div className="browse-toolbar">
   <input aria-label="검토할 아티스트 검색" placeholder="아티스트 검색" maxLength={500} value={query} onChange={e => {setQuery(e.target.value); setOffset(0);}}/>
   <select aria-label="검토 사유" value={reason} onChange={e => {setReason(e.target.value); setOffset(0);}}>
    <option value="">모든 사유</option>{Object.entries(reasons).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
   </select>
   <span role="status">{loading ? '불러오는 중…' : error ? '조회 실패' : `${result.total}명`}</span>
   <button disabled={loading} onClick={() => setRetry(v => v + 1)}>새로고침</button>
  </div>
  <p className="small muted">곡·앨범 수는 현재 볼 수 있는 가용 음악 기준입니다. 여러 사유에 동시에 해당할 수 있으며 이 목록을 여는 것만으로 데이터가 변경되지는 않습니다.</p>
  {error && <p className="notice error" role="alert">{error}</p>}
  <div className="artist-review-items" aria-busy={loading}>{result.items.map(artist => <article key={artist.id}>
   <button className="artist-table-name" disabled={loading} onClick={() => open({id: artist.id, name: artist.name})}>{artist.name} · 상세 보기</button>
   <p className="small">{artist.reasons.map(key => reasons[key] || key).join(' / ')} · {artist.tracks.toLocaleString()}곡 · {artist.albums.toLocaleString()}앨범</p>
   {artist.names.length > 1 && <p className="small muted">기록된 표기: {artist.names.join(' · ')}</p>}
   <p className="small muted">MusicBrainz ID: {artist.musicbrainz_id || '연결 없음'}</p>
   {!!(artist.manual_tracks + artist.structured_tracks + artist.evidence_tracks) && <p className="small muted">수동 지정 {artist.manual_tracks}곡 · 구조화 태그 {artist.structured_tracks}곡 · 온라인 근거 {artist.evidence_tracks}곡</p>}
  </article>)}</div>
  {!loading && !error && !result.items.length && <p className="empty">현재 조건에 해당하는 검토 후보가 없습니다.</p>}
  <ListPagination size={size} resize={n => {setSize(n); setOffset(0);}} offset={offset} total={result.total} change={setOffset} disabled={loading} label="아티스트 검토 페이지"/>
 </section>;
}
