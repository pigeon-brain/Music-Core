import {useEffect, useState} from 'react';
import InlinePreferences, {type InlinePreference} from './InlinePreferences';
import type {Api} from './playback/types';

export default function AlbumPreferences({api, albumId, label}: {api: Api; albumId: string; label: string}) {
 const [value, setValue] = useState<InlinePreference|null>(null);
 const [error, setError] = useState(''), [revision, setRevision] = useState(0);
 const path = `/browse/albums/${encodeURIComponent(albumId)}/preferences`;
 useEffect(() => {
  const refresh = () => setRevision(n => n + 1);
  window.addEventListener('music-core-album-preferences-changed', refresh);
  return () => window.removeEventListener('music-core-album-preferences-changed', refresh);
 }, []);
 useEffect(() => {
  const abort = new AbortController();
  setError('');
  void api<InlinePreference>(path, 'GET', undefined, {signal: abort.signal})
   .then(next => {if (!abort.signal.aborted) setValue(next);})
   .catch(e => {if (!abort.signal.aborted) setError(e instanceof Error ? e.message : '평점을 불러오지 못했습니다.');});
  return () => abort.abort();
 }, [api, path, revision]);
 return <div className="album-heading-preferences" aria-label="앨범 평점 · 좋아요">
  {value && <InlinePreferences api={api} path={path} label={label} value={value} alwaysVisible
   changed={next => {setValue(next); window.dispatchEvent(new Event('music-core-album-preferences-changed'));}}/>}
  {!value && !error && <small role="status">평점 불러오는 중…</small>}
  {error && <><small role="alert">{error}</small><button onClick={() => setRevision(n => n + 1)}>다시 시도</button></>}
 </div>;
}
