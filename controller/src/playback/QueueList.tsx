import {useEffect,useLayoutEffect,useMemo, useRef, useState} from 'react';
import {DndContext, DragOverlay, KeyboardSensor, PointerSensor, closestCenter, pointerWithin, useDroppable, useSensor, useSensors} from '@dnd-kit/core';
import type {CollisionDetection, DragEndEvent, Modifier} from '@dnd-kit/core';
import {SortableContext, sortableKeyboardCoordinates, useSortable, verticalListSortingStrategy} from '@dnd-kit/sortable';
import {CSS} from '@dnd-kit/utilities';
import {GripVertical, X} from 'lucide-react';
import Artwork from '../Artwork';
import {display, duration} from '../types';
import type {PlaybackClient} from './usePlayback';
import type {QueueEntry} from './types';
import {queueMove, type QueueGuard} from './queueMove';
import {queueWindow} from './queueWindow';
import type {RefObject} from 'react';
import type {IndexedQueueEntry} from './queueSearch';

type Props = {client: PlaybackClient; offset: number; size: number; changePage: (next: number) => void; compact?: boolean; matches?:IndexedQueueEntry[];virtual?:{scroll:RefObject<HTMLDivElement|null>;revealIndex:number;revision:number}};
const queueRowHeight = 72;
const virtualSortingStrategy=()=>null;
const virtualKeyboardCoordinates=()=>undefined;
const collision: CollisionDetection = args => args.pointerCoordinates ? pointerWithin(args) : closestCenter(args);

function PageDrop({id, children}: {id: string; children: React.ReactNode}) {
  const {setNodeRef, isOver} = useDroppable({id});
  return <div ref={setNodeRef} className={`queue-page-drop ${isOver ? 'over' : ''}`}>{children}</div>;
}

function QueueRow({entry, index, client, run, searching=false,top}: {top?:number;entry: QueueEntry; index: number; client: PlaybackClient; run: (work: () => Promise<unknown>) => void;searching?:boolean}) {
  const {attributes, listeners, setNodeRef, setActivatorNodeRef, transform, transition, isDragging} = useSortable({id: entry.id, disabled: client.busy||searching});
  const current = entry.id === client.state?.current_entry_id;
  return <li ref={setNodeRef} data-entry-id={entry.id} className={`${current ? 'current' : ''} ${isDragging ? 'drag-source' : ''}`}
    style={{position:top===undefined?undefined:'absolute',top,height:top===undefined?undefined:queueRowHeight,left:top===undefined?undefined:0,right:top===undefined?undefined:0,transform: CSS.Transform.toString(transform), transition}} aria-posinset={index+1} aria-setsize={client.state?.queue_count} aria-current={current ? 'true' : undefined}>
    <button ref={setActivatorNodeRef} {...attributes} {...listeners} className="icon-button queue-grip" disabled={client.busy||searching}
      aria-label={`${index + 1}번 ${display(entry.track.metadata.title)} 순서 이동`} title="드래그해서 순서 이동"><GripVertical size={20}/></button>
    <span className="queue-number tabular">{current ? <span className="playing-mark">▮▮▮</span> : index + 1}</span>
    <Artwork assetId={entry.asset_id}/>
    <button className="track-name" disabled={client.busy || !entry.track.available} aria-label={`${index + 1}번 큐 항목 재생`}
      onClick={() => run(() => client.act('select', {entry_id: entry.id}))}>
      <strong>{display(entry.track.metadata.title)}</strong><span>{display(entry.track.metadata.artist)}{!entry.track.available ? ' · 파일 연결 안 됨' : ''}</span>
      {entry.origin.kind === 'autodj' && <span className="small muted">AutoDJ · {entry.origin.reason}</span>}
    </button>
    <span className="queue-duration tabular muted">{duration(entry.track.metadata.duration)}</span>
    <button className="icon-button queue-remove" aria-label={`${index + 1}번 큐 항목 제거`} disabled={client.busy}
      onClick={() => run(() => client.act('remove', {entry_id: entry.id}))}><X size={17}/></button>
  </li>;
}

export default function QueueList({client, offset, size, changePage, compact = false,matches,virtual}: Props) {
  const entries = client.state?.queue || [];
  const [viewport,setViewport]=useState({top:0,height:600});
  const [active, setActive] = useState<QueueEntry | null>(null), [error, setError] = useState('');
  const root=useRef<HTMLDivElement>(null);
  const keyboardTarget=useRef<{id:string;index:number}|null>(null);
  const pendingFocus=useRef<{id:string;selector:string}|null>(null);
  const [focused,setFocused]=useState<string|null>(null);
  const guard = useRef<QueueGuard | null>(null);
  const session = client.state?.id;
  useLayoutEffect(()=>{
    keyboardTarget.current = null;
    guard.current = null;
    setActive(null);
  }, [session]);
  const total=matches?.length??entries.length;
  const windowed=queueWindow({count:total,rowHeight:queueRowHeight,viewportHeight:viewport.height,scrollTop:viewport.top});
  const first=virtual?windowed.start:offset,last=virtual?windowed.end:offset+size;
  const visible=useMemo(()=>{
    const result=matches?matches.slice(first,last):entries.slice(first,last).map((entry,row)=>({entry,index:first+row}));
    if(virtual)for(const id of [active?.id,focused]){
      if(!id||result.some(row=>row.entry.id===id))continue;
      const row=matches?.find(row=>row.entry.id===id);
      const index=entries.findIndex(entry=>entry.id===id);
      if(row)result.push(row);else if(!matches&&index>=0)result.push({entry:entries[index],index});
    }
    return result.sort((a,b)=>a.index-b.index);
  },[entries,matches,first,last,!!virtual,active?.id,focused]);
  const ids=useMemo(()=>visible.map(row=>row.entry.id),[visible]);
  useEffect(()=>{
    const region=virtual?.scroll.current;if(!region)return;
    const read=()=>setViewport({top:region.scrollTop,height:region.clientHeight});
    read();let frame=0;const update=()=>{cancelAnimationFrame(frame);frame=requestAnimationFrame(read);};
    region.addEventListener('scroll',update,{passive:true});const observer=new ResizeObserver(update);observer.observe(region);
    return()=>{cancelAnimationFrame(frame);region.removeEventListener('scroll',update);observer.disconnect();};
  },[virtual?.scroll]);
  useEffect(()=>{
    const region=virtual?.scroll.current;if(!region)return;
    const index=Math.max(0,Math.min(total-1,virtual.revealIndex));
    region.scrollTop=index*queueRowHeight;setViewport({top:region.scrollTop,height:region.clientHeight});
  },[virtual?.revision,virtual?.scroll,client.state?.id]);
  useLayoutEffect(()=>{
    const pending=pendingFocus.current;if(!pending)return;
    const row=Array.from(root.current?.querySelectorAll<HTMLElement>('[data-entry-id]')||[]).find(row=>row.dataset.entryId===pending.id);
    const target=row?.querySelector<HTMLButtonElement>(pending.selector+':not(:disabled)')||row?.querySelector<HTMLButtonElement>('button:not(:disabled)');
    if(target){pendingFocus.current=null;target.focus({preventScroll:true});}
  });
  const sensors = useSensors(useSensor(PointerSensor, {activationConstraint: {distance: 6}}),
    useSensor(KeyboardSensor, {coordinateGetter: virtual?virtualKeyboardCoordinates:sortableKeyboardCoordinates}));
  const run = (work: () => Promise<unknown>) => { setError(''); void work().catch(e => setError(e instanceof Error ? e.message : '큐 변경 실패')); };
  const virtualCollision: CollisionDetection = args => {
    const keyboard = keyboardTarget.current;
    return keyboard ? [{id: keyboard.id}] : collision(args);
  };
  const keyboardOffset: Modifier = ({draggingNodeRect, transform}) => {
    const keyboard = keyboardTarget.current;
    const list = root.current?.querySelector('.virtual-queue-entries');
    return keyboard && list && draggingNodeRect
      ? {...transform, y: list.getBoundingClientRect().top + keyboard.index * queueRowHeight - draggingNodeRect.top}
      : transform;
  };
  function drop({active: from, over}: DragEndEvent) {
    const target = keyboardTarget.current?.id ?? (over ? String(over.id) : null);
    keyboardTarget.current = null;
    setActive(null);
    const stamp = guard.current; guard.current = null;
    if (matches||!target || !stamp) return;
    const id = String(from.id);
    const nextPage = target === 'queue-previous-page' ? Math.max(0, offset - size) : target === 'queue-next-page' ? offset + size : null;
    const move = nextPage === null ? queueMove(entries.map(e => e.id), id, target)
      : {entry_id: id, before_entry_id: entries[target === 'queue-previous-page' ? nextPage : Math.min(entries.length, nextPage + size)]?.id ?? null};
    if (move) run(async () => { await client.move(move, stamp); if (nextPage !== null) changePage(nextPage); });
  }
  return <div ref={root} className="queue-sortable" data-dragging={!!active} onFocusCapture={event=>setFocused((event.target as HTMLElement).closest<HTMLElement>('[data-entry-id]')?.dataset.entryId||null)} onBlurCapture={event=>{if(!event.currentTarget.contains(event.relatedTarget as Node|null))setFocused(null);}} onKeyDownCapture={e => {
    // Leave cancellation to the drag sensor and keep the queue panel open.
    if (active && e.key === 'Escape') e.preventDefault();
    const keyboard = keyboardTarget.current;
    if (virtual && keyboard && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
      // The native sensor registers its key listener on a later tick and can
      // measure the overlay instead of the row. Navigate the occurrence order
      // here, including targets that have not mounted yet.
      e.preventDefault();
      const index = Math.max(0, Math.min(entries.length - 1, keyboard.index + (e.key === 'ArrowDown' ? 1 : -1)));
      const entry = entries[index], region = virtual.scroll.current;
      if (!entry || !region) return;
      keyboardTarget.current = {id: entry.id, index};
      const top = index * queueRowHeight, bottom = top + queueRowHeight;
      if (top < region.scrollTop) region.scrollTop = top;
      else if (bottom > region.scrollTop + region.clientHeight) region.scrollTop = bottom - region.clientHeight;
      setViewport({top: region.scrollTop, height: region.clientHeight});
      return;
    }
    if(virtual&&!active&&!e.altKey&&!e.ctrlKey&&!e.metaKey&&['ArrowDown','ArrowUp','Home','End'].includes(e.key)){
      const target=e.target as HTMLElement,id=target.closest<HTMLElement>('[data-entry-id]')?.dataset.entryId;
      if(!id)return;
      const index=matches?matches.findIndex(row=>row.entry.id===id):entries.findIndex(row=>row.id===id);
      const next=e.key==='Home'?0:e.key==='End'?total-1:Math.max(0,Math.min(total-1,index+(e.key==='ArrowDown'?1:-1)));
      const entry=matches?matches[next]?.entry:entries[next];const region=virtual.scroll.current;
      if(!entry||!region)return;e.preventDefault();
      pendingFocus.current={id:entry.id,selector:target.closest('.queue-grip')?'.queue-grip':target.closest('.queue-remove')?'.queue-remove':'.track-name'};
      const top=next*queueRowHeight,bottom=top+queueRowHeight;
      if(top<region.scrollTop)region.scrollTop=top;else if(bottom>region.scrollTop+region.clientHeight)region.scrollTop=bottom-region.clientHeight;
      setViewport({top:region.scrollTop,height:region.clientHeight});
    }

  }}>
    {!compact && <p className="small muted queue-help">{matches?'검색 결과에서는 원래 큐의 순서를 유지합니다. 순서를 바꾸려면 검색을 지우세요.':'손잡이를 끌어 순서를 바꿉니다. 키보드: Space로 잡기 · 방향키로 이동 · Space로 놓기 · Esc로 취소'}</p>}
    {error && <p role="alert" className="error">{error}</p>}
    <DndContext key={client.state?.id} sensors={sensors} collisionDetection={virtual?virtualCollision:collision} modifiers={virtual?[keyboardOffset]:undefined}
      accessibility={{screenReaderInstructions: {draggable: 'Space로 항목을 잡고 방향키로 이동합니다. Space로 놓거나 Escape로 취소합니다.'},
        announcements: {
          onDragStart: () => '큐 항목을 잡았습니다.', onDragOver: ({over}) => over ? '놓을 위치로 이동했습니다.' : '큐 바깥입니다. 놓으면 취소됩니다.',
          onDragEnd: ({over}) => over ? '큐 순서 변경을 요청했습니다.' : '이동을 취소했습니다.', onDragCancel: () => '이동을 취소했습니다.'}}}
      onDragStart={({active: item, activatorEvent}) => {
        setError('');
        const index = entries.findIndex(entry => entry.id === item.id);
        setActive(entries[index] || null);
        keyboardTarget.current = virtual && activatorEvent instanceof KeyboardEvent && index >= 0
          ? {id: entries[index].id, index} : null;
        guard.current = client.state ? {session: client.state.id, version: client.state.version} : null;
      }}
      onDragCancel={() => {keyboardTarget.current = null; setActive(null); guard.current = null;}} onDragEnd={drop}>
      {!virtual&&!matches&&offset > 0 && <PageDrop id="queue-previous-page">여기에 놓아 이전 페이지 처음으로 이동</PageDrop>}
      <SortableContext items={ids} strategy={virtual?virtualSortingStrategy:verticalListSortingStrategy}>
        <ol className={`queue-entries${virtual?' virtual-queue-entries':''}`} style={virtual?{height:windowed.totalHeight,position:'relative'}:undefined} start={first + 1}>{visible.map(({entry,index}) => <QueueRow key={entry.id} entry={entry} index={index} client={client} run={run} searching={!!matches} top={virtual?(matches?matches.findIndex(row=>row.entry.id===entry.id):index)*queueRowHeight:undefined}/>)}</ol>
      </SortableContext>
      {!virtual&&!matches&&offset + size < entries.length && <PageDrop id="queue-next-page">여기에 놓아 다음 페이지 끝으로 이동</PageDrop>}
      <DragOverlay dropAnimation={null}>{active && <div className="queue-drag-preview"><GripVertical size={20}/><Artwork assetId={active.asset_id}/><div><strong>{display(active.track.metadata.title)}</strong><span>{display(active.track.metadata.artist)}</span></div></div>}</DragOverlay>
    </DndContext>
  </div>;
}
