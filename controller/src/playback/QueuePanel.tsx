import {useEffect, useMemo, useRef, useState} from 'react';
import {Undo2, ListMusic, LocateFixed, Search, Trash2, X} from 'lucide-react';
import {useBackAction} from '../useBackAction';
import type {PlaybackClient} from './usePlayback';
import QueueList from './QueueList';
import {createQueueSearch} from './queueSearch';
import AutomaticRecommendation from './AutomaticRecommendation';
import './queuePanel.css';

export default function QueuePanel({client, close, run}: {
  client: PlaybackClient; close: () => void; run: (work: () => Promise<unknown>) => void;
}) {
  const panel = useRef<HTMLElement>(null), scroll = useRef<HTMLDivElement>(null);
  const searchButton=useRef<HTMLButtonElement>(null), searchInput=useRef<HTMLInputElement>(null);
  const [searchOpen,setSearchOpen]=useState(false), [query,setQuery]=useState('');
  const state = client.state, entries = state?.queue || [];
  const search=useMemo(()=>searchOpen?createQueueSearch(entries):null,[entries,searchOpen]);
  const matches=useMemo(()=>query.trim()?search?.(query):undefined,[search,query]);
  const total=matches?.length??entries.length;
  const currentId=state?.current_entry_id;
  const currentIndex=useMemo(()=>matches?matches.findIndex(row=>row.entry.id===currentId):
    entries.findIndex(entry=>entry.id===currentId),[entries,matches,currentId]);
  const [reveal,setReveal]=useState({session:state?.id,index:0,revision:0});
  useEffect(()=>{if(searchOpen)searchInput.current?.focus({preventScroll:true});},[searchOpen]);
  useBackAction(true, close, true);
  const dismiss = useRef(close); dismiss.current = close;
  useEffect(() => {
    const previous = document.activeElement as HTMLElement | null, region = panel.current;
    region?.querySelector<HTMLButtonElement>('[aria-label="재생목록 닫기"]')?.focus({preventScroll: true});
    const escape = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !event.defaultPrevented) {event.preventDefault(); dismiss.current();}
    };
    let frame=0;
    const revealFocus = (event: FocusEvent) => {
      cancelAnimationFrame(frame);
      const target=event.target;
      if (!(target instanceof HTMLElement) || region?.contains(target)) return;
      frame=requestAnimationFrame(()=>{
        if (target!==document.activeElement) return;
        const bounds=target.getBoundingClientRect();
        const x=Math.max(0,Math.min(innerWidth-1,bounds.left+bounds.width/2));
        const y=Math.max(0,Math.min(innerHeight-1,bounds.top+bounds.height/2));
        // The panel is non-modal. Leave visible controls available, and
        // dismiss it when keyboard focus moves to a covered control.
        if (region?.contains(document.elementFromPoint(x,y))) dismiss.current();
      });
    };
    document.addEventListener('keydown', escape);
    document.addEventListener('focusin', revealFocus);
    return () => {
      cancelAnimationFrame(frame);
      document.removeEventListener('keydown', escape);
      document.removeEventListener('focusin', revealFocus);
      if (document.activeElement === document.body || region?.contains(document.activeElement)) previous?.focus({preventScroll: true});
    };
  }, []);
  function changePage(index:number){setReveal(value=>({session:state?.id,index,revision:value.revision+1}));}
  function changeQuery(value:string) {
    setQuery(value);
    changePage(0);
  }
  function toggleSearch() {
    if(searchOpen){
      if(query)changeQuery('');
      searchButton.current?.focus({preventScroll:true});
    }
    setSearchOpen(!searchOpen);
  }
  function locateCurrent() {if(currentIndex>=0)changePage(currentIndex);}
  return <aside id="playback-queue-panel" className="queue-panel" aria-labelledby="queue-panel-title" ref={panel}>
    <header className="queue-panel-header"><div><h2 id="queue-panel-title">재생목록 <span>{entries.length.toLocaleString()}곡</span></h2></div>
      <div className="queue-panel-header-actions">
        <button className="icon-button" ref={searchButton} aria-label="재생목록 검색" title="재생목록 검색" aria-expanded={searchOpen}
          aria-controls="queue-panel-search" disabled={!entries.length&&!searchOpen} onClick={toggleSearch}><Search size={19}/></button>
        <button className="icon-button" aria-label="재생목록 닫기" onClick={close}><X size={20}/></button>
      </div></header>
    <div id="queue-panel-search" className="queue-panel-search" hidden={!searchOpen}>
      <input type="search" aria-label="재생목록 검색어" placeholder="곡·아티스트·앨범 검색" ref={searchInput} value={query}
        onChange={event=>changeQuery(event.target.value)} onKeyDown={event=>{
          if(event.key==='Escape'){event.preventDefault();event.stopPropagation();toggleSearch();}
        }}/>
    </div>
    <div className="queue-panel-body">
      {!searchOpen&&<AutomaticRecommendation client={client} run={run}/>}
      <div className="queue-panel-tools"><span role={searchOpen?'status':undefined}>{matches?`검색 결과 ${total.toLocaleString()}곡`:'끌어서 순서 변경'}</span><div>
        <button className="icon-button" aria-label="재생목록 한 단계 되돌리기" title="마지막 편집 되돌리기" disabled={client.busy||!client.canUndo} onClick={()=>run(client.undo)}><Undo2 size={17}/></button>
        <button className="icon-button" aria-label="현재 곡 위치" title="현재 곡 위치" disabled={currentIndex < 0} onClick={locateCurrent}><LocateFixed size={17}/></button>
        <button className="icon-button" aria-label="재생목록 비우기" title="재생목록 비우기" disabled={client.busy || !entries.length || !!matches} onClick={() => run(() => client.act('clear'))}><Trash2 size={17}/></button>
      </div></div>
      <div className="queue-panel-scroll" ref={scroll}>
        {!state ? <p role="status" className="queue-panel-empty">재생목록을 불러오는 중입니다…</p> : !entries.length ? <div className="queue-panel-empty"><ListMusic size={30}/><p>재생목록이 비어 있습니다</p><small>곡이나 앨범에서 ‘큐에 추가’를 누르세요.</small></div>
          : matches&&!total?<p className="queue-panel-empty">일치하는 곡이 없습니다.</p>
          : <QueueList client={client} offset={0} size={total} virtual={{scroll,revealIndex:reveal.revision&&reveal.session===state?.id?reveal.index:Math.max(0,currentIndex),revision:reveal.revision}} changePage={changePage} matches={matches} compact/>}
      </div>
    </div>
    {total>100&&<p className="queue-panel-continuous-hint">스크롤하여 {total.toLocaleString()}곡 계속 탐색</p>}
  </aside>;
}
