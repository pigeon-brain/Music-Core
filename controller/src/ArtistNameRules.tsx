import {useEffect, useRef, useState} from 'react';
import ListPagination from './ListPagination';
import {SplitCredits} from './ArtistSplit';
import type {Api} from './playback/types';

type Policy = {literal_names: string[]; version: number};
type Credit = {name: string; role: string; musicbrainz_id?: string | null};
type Preview = {
  total: number; page_size: number; preview_revision: string;
  items: {id: string; title: string; before: Credit[]; after: Credit[]}[];
};
const errorText = (error: unknown) => error instanceof Error ? error.message : String(error);

export default function ArtistNameRules({api, id}: {api: Api; id: string}) {
  const [expanded, setExpanded] = useState(false);
  const [policy, setPolicy] = useState<Policy | null>(null);
  const [draft, setDraft] = useState('');
  const [preview, setPreview] = useState<Preview | null>(null);
  const [offset, setOffset] = useState(0);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState('');
  const [error, setError] = useState('');
  const [reload, setReload] = useState(0);
  const pending = useRef<AbortController | null>(null);
  const revision = useRef(0);
  const path = `/libraries/${encodeURIComponent(id)}/artist-rules`;

  useEffect(() => {
    if (!expanded) return;
    const abort = new AbortController();
    const current = ++revision.current;
    pending.current = abort;
    setBusy(true);
    setPolicy(null);
    setPreview(null);
    setMessage('');
    setError('');
    void api<Policy>(path, 'GET', undefined, {signal: abort.signal}).then(value => {
      if (revision.current !== current) return;
      setPolicy(value);
      setDraft(value.literal_names.join('\n'));
    }).catch(reason => {
      if (revision.current === current && !abort.signal.aborted) setError(errorText(reason));
    }).finally(() => {
      if (revision.current === current) setBusy(false);
    });
    return () => { revision.current++; pending.current?.abort(); };
  }, [api, expanded, path, reload]);

  function input() {
    if (!policy) return null;
    return {
      literal_names: draft.split('\n').map(name => name.trim()).filter(Boolean),
      expected_version: policy.version,
      ...(preview ? {preview_revision: preview.preview_revision} : {}),
    };
  }

  async function review(page: number) {
    const body = input();
    if (!body || busy) return;
    const abort = new AbortController();
    pending.current?.abort();
    pending.current = abort;
    const current = revision.current;
    setBusy(true);
    setError('');
    setMessage('');
    try {
      const result = await api<Preview>(`${path}/preview?offset=${page}`, 'POST', body, {signal: abort.signal});
      if (current === revision.current) {
        setPreview(result);
        setOffset(page);
      }
    } catch (reason) {
      if (current === revision.current && !abort.signal.aborted) {
        setError(errorText(reason));
        setPreview(null);
      }
    } finally {
      if (current === revision.current) setBusy(false);
    }
  }

  async function apply() {
    const body = input();
    if (!body || !preview || busy) return;
    const current = revision.current;
    setBusy(true);
    setError('');
    try {
      const result = await api<Policy & {changed: number}>(path, 'PUT', body);
      if (current === revision.current) {
        setPolicy(result);
        setDraft(result.literal_names.join('\n'));
        setPreview(null);
        setMessage(`이름 예외를 저장했습니다. 참여자 색인 ${result.changed.toLocaleString()}곡을 갱신했습니다.`);
      }
    } catch (reason) {
      if (current === revision.current) {
        setError(errorText(reason));
        setPreview(null);
      }
    } finally {
      if (current === revision.current) setBusy(false);
    }
  }

  return <details className="storage-scan-report artist-name-rules" onToggle={e => setExpanded(e.currentTarget.open)}>
    <summary>아티스트 이름 예외</summary>
    {expanded && <div className="artist-split-preview">
      <p className="small muted">자동으로 분리하지 않을 이름을 한 줄에 하나씩 입력하세요. 이 폴더에만 적용되며 이름 전체가 일치할 때 적용됩니다.</p>
      {policy && <>
        <label>그대로 둘 이름
          <textarea rows={5} value={draft} disabled={busy} onChange={e => {
            setDraft(e.target.value);
            setPreview(null);
            setMessage('');
            setError('');
          }}/>
        </label>
        <div className="row">
          <button disabled={busy} onClick={() => void review(0)}>변경 미리보기</button>
          <button className="primary" disabled={busy || !preview} onClick={() => void apply()}>이름 예외 저장</button>
        </div>
      </>}
      {busy && <p role="status">처리 중…</p>}
      {message && <p role="status">{message}</p>}
      {error && <>
        <p className="notice error" role="alert">{error}</p>
        <button disabled={busy} onClick={() => setReload(value => value + 1)}>저장된 예외 다시 읽기</button>
      </>}
      {preview && <>
        <p>색인 변경 {preview.total.toLocaleString()}곡</p>
        {preview.items.map(item => <article key={item.id}>
          <h4>{item.title || '제목 없음'}</h4>
          <SplitCredits label="변경 전" credits={item.before}/>
          <SplitCredits label="변경 후" credits={item.after}/>
        </article>)}
        {preview.total > preview.page_size && <ListPagination offset={offset} total={preview.total}
          size={preview.page_size} change={page => void review(page)} disabled={busy} label="이름 예외 미리보기 페이지"/>}
      </>}
    </div>}
  </details>;
}
