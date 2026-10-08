import {useEffect, useRef, useState} from 'react';
import {ChevronLeft, ChevronRight, Undo2, ListMusic, LocateFixed, Trash2, X} from 'lucide-react';
import {pageOffset} from '../listPage';
import {useBackAction} from '../useBackAction';
import type {PlaybackClient} from './usePlayback';
import QueueList from './QueueList';
import AutomaticRecommendation from './AutomaticRecommendation';
import './queuePanel.css';

const PAGE_SIZE = 100;
export default function QueuePanel({client, close, run}: {
  client: PlaybackClient; close: () => void; run: (work: () => Promise<unknown>) => void;
}) {
  const panel = useRef<HTMLElement>(null), scroll = useRef<HTMLDivElement>(null);
  const state = client.state, entries = state?.queue || [];
  const currentIndex = entries.findIndex(entry => entry.id === state?.current_entry_id);
  const [page, setPage] = useState<{session: string; offset: number} | null>(null);
  const offset = pageOffset(page?.session === state?.id ? page?.offset || 0 : Math.max(0, currentIndex), entries.length, PAGE_SIZE);
  useBackAction(true, close, true);
  useEffect(() => {
    if (state) setPage(previous => previous?.session === state.id && previous.offset === offset
      ? previous : {session: state.id, offset});
  }, [state?.id, offset]);
  const dismiss = useRef(close); dismiss.current = close;
  useEffect(() => {
    const previous = document.activeElement as HTMLElement | null, region = panel.current;
    region?.querySelector<HTMLButtonElement>('[aria-label="재생목록 닫기"]')?.focus({preventScroll: true});
    const escape = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !event.defaultPrevented) {event.preventDefault(); dismiss.current();}
    };
    document.addEventListener('keydown', escape);
    return () => {
      document.removeEventListener('keydown', escape);
      if (document.activeElement === document.body || region?.contains(document.activeElement)) previous?.focus({preventScroll: true});
    };
  }, []);
  function changePage(next: number) {
    if (state) setPage({session: state.id, offset: next});
    scroll.current?.scrollTo({top: 0, behavior: 'instant'});
  }
  function locateCurrent() {
    if (currentIndex < 0) return;
    changePage(pageOffset(currentIndex, entries.length, PAGE_SIZE));
    requestAnimationFrame(() => {
      const row = scroll.current?.querySelector<HTMLElement>('[aria-current="true"]');
      if (row && scroll.current) scroll.current.scrollTo({top: scroll.current.scrollTop + row.getBoundingClientRect().top - scroll.current.getBoundingClientRect().top - 8, behavior: 'instant'});
    });
  }
  return <aside id="playback-queue-panel" className="queue-panel" aria-labelledby="queue-panel-title" ref={panel}>
    <header className="queue-panel-header"><div><h2 id="queue-panel-title">재생목록 <span>{entries.length.toLocaleString()}곡</span></h2></div>
      <button className="icon-button" aria-label="재생목록 닫기" onClick={close}><X size={20}/></button></header>
    <AutomaticRecommendation client={client} run={run}/>
    <div className="queue-panel-tools"><span>끌어서 순서 변경</span><div>
      <button className="icon-button" aria-label="재생목록 한 단계 되돌리기" title="마지막 편집 되돌리기" disabled={client.busy||!client.canUndo} onClick={()=>run(client.undo)}><Undo2 size={17}/></button>
      <button className="icon-button" aria-label="현재 곡 위치" title="현재 곡 위치" disabled={currentIndex < 0} onClick={locateCurrent}><LocateFixed size={17}/></button>
      <button className="icon-button" aria-label="재생목록 비우기" title="재생목록 비우기" disabled={client.busy || !entries.length} onClick={() => run(() => client.act('clear'))}><Trash2 size={17}/></button>
    </div></div>
    <div className="queue-panel-scroll" ref={scroll}>
      {!state ? <p role="status" className="queue-panel-empty">재생목록을 불러오는 중입니다…</p> : !entries.length ? <div className="queue-panel-empty"><ListMusic size={30}/><p>재생목록이 비어 있습니다</p><small>곡이나 앨범에서 ‘큐에 추가’를 누르세요.</small></div>
        : <QueueList client={client} offset={offset} size={PAGE_SIZE} changePage={changePage} compact/>}
    </div>
    {entries.length > PAGE_SIZE && <nav className="queue-panel-pages" aria-label="재생목록 페이지">
      <button className="icon-button" aria-label="이전 재생목록 페이지" disabled={client.busy || offset === 0} onClick={() => changePage(offset - PAGE_SIZE)}><ChevronLeft size={18}/></button>
      <span className="tabular">{offset + 1}–{Math.min(offset + PAGE_SIZE, entries.length)} / {entries.length.toLocaleString()}</span>
      <button className="icon-button" aria-label="다음 재생목록 페이지" disabled={client.busy || offset + PAGE_SIZE >= entries.length} onClick={() => changePage(offset + PAGE_SIZE)}><ChevronRight size={18}/></button>
    </nav>}
  </aside>;
}
