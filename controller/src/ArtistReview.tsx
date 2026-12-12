import {useEffect, useState} from 'react';
import {ArrowLeft, ArrowUpRight, Check, RefreshCw, Search, Users, X} from 'lucide-react';
import './artistReview.css';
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
 const filtered = !!(query || reason);
 const reset = () => {setQuery(''); setReason(''); setOffset(0);};
 return <section className="artist-review" aria-labelledby="artist-review-title">
  <button className="review-back" onClick={close}><ArrowLeft size={16}/>전체 아티스트</button>
  <header className="review-heading">
   <div><span className="review-eyebrow">라이브러리 정리</span><h2 id="artist-review-title">아티스트 확인하기</h2><p>함께 적힌 이름과 동명이인을 살펴보세요.<br/>참여 곡과 원본 태그를 확인한 뒤, 변경할 내용을 미리 볼 수 있습니다.</p></div>
   <div className="review-total" role="status"><strong>{loading ? '—' : error ? '—' : result.total.toLocaleString()}</strong><span>{filtered ? '조건에 맞는 후보' : '확인할 후보'}</span></div>
  </header>
  <div className="review-guidance"><Users size={19} aria-hidden="true"/><p>검토 후보에는 실제 그룹명도 포함됩니다. <strong>이름에 구분자가 있다는 이유만으로 분리하지 마세요.</strong></p></div>
  <div className="review-controls">
   <div className="review-search"><Search size={18} aria-hidden="true"/><input aria-label="검토할 아티스트 검색" placeholder="이름으로 후보 찾기" maxLength={500} value={query} onChange={e => {setQuery(e.target.value); setOffset(0);}}/>{query && <button aria-label="검색어 지우기" onClick={() => {setQuery(''); setOffset(0);}}><X size={16}/></button>}</div>
   <button className="review-refresh" disabled={loading} onClick={() => setRetry(v => v + 1)}><RefreshCw size={16}/>새로고침</button>
  </div>
  <div className="review-filters" role="group" aria-label="검토 사유">
   {[['', '전체'], ...Object.entries(reasons)].map(([key, label]) => <button key={key} aria-pressed={reason === key} onClick={() => {setReason(key); setOffset(0);}}>{label}</button>)}
  </div>
  <div className="review-list-heading"><h3>검토 목록</h3><span>현재 접근 가능한 곡 기준 · 자동 변경 없음</span></div>
  {error && <div className="notice error review-error" role="alert"><strong>후보를 불러오지 못했습니다</strong><p>{error}</p><button onClick={() => setRetry(v => v + 1)}>다시 시도</button></div>}
  {loading && <p className="review-loading" role="status">검토 후보를 불러오는 중…</p>}
  <div className="artist-review-items" aria-busy={loading}>{result.items.map(artist => <article className="review-candidate" key={artist.id}>
   <div className="review-candidate-main">
    <div className="review-reasons">{artist.reasons.map(key => <span key={key}>{reasons[key] || key}</span>)}</div>
    <h4><button onClick={() => open({id: artist.id, name: artist.name})}>{artist.name}<ArrowUpRight size={17} aria-hidden="true"/></button></h4>
    <div className="review-facts"><span><strong>{artist.tracks.toLocaleString()}</strong>곡</span><span><strong>{artist.albums.toLocaleString()}</strong>앨범</span>{artist.manual_tracks > 0 && <span className="review-manual">수동 지정 {artist.manual_tracks.toLocaleString()}곡</span>}</div>
    <details className="review-evidence"><summary>표기와 연결 근거 보기</summary><dl>
     <div><dt>기록된 표기</dt><dd>{artist.names.length ? artist.names.join(' · ') : artist.name}</dd></div>
     <div><dt>MusicBrainz ID</dt><dd>{artist.musicbrainz_id || '연결 없음'}</dd></div>
     <div><dt>참여 정보 근거</dt><dd>수동 지정 {artist.manual_tracks.toLocaleString()}곡 · 구조화 태그 {artist.structured_tracks.toLocaleString()}곡 · 온라인 근거 {artist.evidence_tracks.toLocaleString()}곡</dd></div>
    </dl></details>
   </div>
   <button className="review-open" onClick={() => open({id: artist.id, name: artist.name})} aria-label={`${artist.name} 참여 곡 확인`}>참여 곡 확인<ArrowUpRight size={16}/></button>
  </article>)}</div>
  {!loading && !error && !result.items.length && <div className="review-empty"><Check size={26} aria-hidden="true"/><h3>{filtered ? '조건에 맞는 후보가 없습니다' : '현재 검토할 후보가 없습니다'}</h3><p>{filtered ? '다른 이름이나 검토 사유로 찾아보세요.' : '아티스트 목록에서 개별 참여 정보도 확인할 수 있습니다.'}</p>{filtered && <button onClick={reset}>검색 조건 지우기</button>}</div>}
  <ListPagination size={size} resize={n => {setSize(n); setOffset(0);}} offset={offset} total={result.total} change={setOffset} disabled={loading} label="아티스트 검토 페이지"/>
 </section>;
}
