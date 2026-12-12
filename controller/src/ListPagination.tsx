import { useEffect, useRef, useState } from 'react';
import { LIST_PAGE_SIZE, pageOffset } from './listPage';
export const PAGE_SIZES = [20, 50, 100];
const sizes = PAGE_SIZES;
const key = 'music-core-page-size';
const MAX_PAGE_OPTIONS = 20;
function savedSize() { try { const n = Number(localStorage.getItem(key)); return sizes.includes(n) ? n : LIST_PAGE_SIZE; } catch { return LIST_PAGE_SIZE; } }
export function usePageSize() {
  const [size, setSize] = useState(savedSize);
  useEffect(() => {
    const changed = () => setSize(savedSize());
    window.addEventListener('music-core-page-size', changed); window.addEventListener('storage', changed);
    return () => { window.removeEventListener('music-core-page-size', changed); window.removeEventListener('storage', changed); };
  }, []);
  return [size, (value: number) => {
    if (!sizes.includes(value)) return;
    setSize(value); try { localStorage.setItem(key, String(value)); } catch { /* Private storage can be unavailable. */ }
    window.dispatchEvent(new Event('music-core-page-size'));
  }] as const;
}

function PageJump({page, pages, label, disabled, change}: {
  page: number; pages: number; label: string; disabled: boolean; change: (page: number) => void;
}) {
  const [draft, setDraft] = useState(String(page));
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => setDraft(String(page)), [page, pages]);

  function jump() {
    const field = input.current;
    if (disabled || !field?.reportValidity()) return;
    const target = field.valueAsNumber;
    field.focus({preventScroll: true});
    setDraft(String(target));
    if (target !== page) change(target);
  }

  return <div className="pagination-jump">
    <input ref={input} type="number" inputMode="numeric" min={1} max={pages} step={1} required
      aria-label={`${label} 번호`} readOnly={disabled} value={draft} onChange={event => setDraft(event.target.value)}
      onKeyDown={event => {
        if (event.key !== 'Enter' || event.nativeEvent.isComposing) return;
        event.preventDefault();
        jump();
      }} />
    <span className="tabular">/ {pages.toLocaleString()}쪽</span>
    <button type="button" disabled={disabled} aria-label={`${label} 이동`} onClick={jump}>이동</button>
  </div>;
}

export default function ListPagination({offset, total, change, disabled = false, label = '곡 목록 페이지', size = LIST_PAGE_SIZE, resize}: {
  offset: number; total: number; change: (offset: number) => void; disabled?: boolean; label?: string;
  size?: number; resize?: (size: number) => void;
}) {
  const start = pageOffset(offset, total, size), pages = Math.max(1, Math.ceil(total / size));
  return <nav className="pagination" aria-label={label}>
    {resize && <label className="page-size">표시 개수<select aria-label={`${label} 표시 개수`} value={size} disabled={disabled}
      onChange={e => resize(Number(e.target.value))}>{sizes.map(n => <option key={n} value={n}>{n}개</option>)}</select></label>}
    <button type="button" disabled={disabled || start === 0} onClick={() => change(start - size)}>이전</button>
    {pages > MAX_PAGE_OPTIONS ? <PageJump page={start / size + 1} pages={pages} label={label} disabled={disabled}
      change={page => change((page - 1) * size)}/> : <select aria-label={label} value={start} disabled={disabled || pages === 1} onChange={e => change(Number(e.target.value))}>
      {Array.from({length: pages}, (_, i) => <option key={i} value={i * size}>{i + 1} / {pages}쪽</option>)}
    </select>}
    <span className="tabular">{total ? start + 1 : 0}–{Math.min(start + size, total)} / {total.toLocaleString()}</span>
    <button type="button" disabled={disabled || start + size >= total} onClick={() => change(start + size)}>다음</button>
  </nav>;
}
