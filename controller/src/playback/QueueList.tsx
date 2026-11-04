import {useMemo, useRef, useState} from 'react';
import {DndContext, DragOverlay, KeyboardSensor, PointerSensor, closestCenter, pointerWithin, useDroppable, useSensor, useSensors} from '@dnd-kit/core';
import type {CollisionDetection, DragEndEvent} from '@dnd-kit/core';
import {SortableContext, sortableKeyboardCoordinates, useSortable, verticalListSortingStrategy} from '@dnd-kit/sortable';
import {CSS} from '@dnd-kit/utilities';
import {GripVertical, X} from 'lucide-react';
import Artwork from '../Artwork';
import {display, duration} from '../types';
import type {PlaybackClient} from './usePlayback';
import type {QueueEntry} from './types';
import {queueMove, type QueueGuard} from './queueMove';
import type {IndexedQueueEntry} from './queueSearch';

type Props = {client: PlaybackClient; offset: number; size: number; changePage: (next: number) => void; compact?: boolean; matches?:IndexedQueueEntry[]};
const collision: CollisionDetection = args => args.pointerCoordinates ? pointerWithin(args) : closestCenter(args);

function PageDrop({id, children}: {id: string; children: React.ReactNode}) {
  const {setNodeRef, isOver} = useDroppable({id});
  return <div ref={setNodeRef} className={`queue-page-drop ${isOver ? 'over' : ''}`}>{children}</div>;
}

function QueueRow({entry, index, client, run, searching=false}: {entry: QueueEntry; index: number; client: PlaybackClient; run: (work: () => Promise<unknown>) => void;searching?:boolean}) {
  const {attributes, listeners, setNodeRef, setActivatorNodeRef, transform, transition, isDragging} = useSortable({id: entry.id, disabled: client.busy||searching});
  const current = entry.id === client.state?.current_entry_id;
  return <li ref={setNodeRef} data-entry-id={entry.id} className={`${current ? 'current' : ''} ${isDragging ? 'drag-source' : ''}`}
    style={{transform: CSS.Transform.toString(transform), transition}} aria-current={current ? 'true' : undefined}>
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

export default function QueueList({client, offset, size, changePage, compact = false,matches}: Props) {
  const entries = client.state?.queue || [];
  const visible = useMemo(() => matches?matches.slice(offset,offset+size):entries.slice(offset, offset + size).map((entry,row)=>({entry,index:offset+row})), [entries, offset, size,matches]);
  const ids = useMemo(() => visible.map(e => e.entry.id), [visible]);
  const [active, setActive] = useState<QueueEntry | null>(null), [error, setError] = useState(''), [epoch, setEpoch] = useState(0);
  const guard = useRef<QueueGuard | null>(null);
  const sensors = useSensors(useSensor(PointerSensor, {activationConstraint: {distance: 6}}),
    useSensor(KeyboardSensor, {coordinateGetter: sortableKeyboardCoordinates}));
  const run = (work: () => Promise<unknown>) => { setError(''); void work().catch(e => setError(e instanceof Error ? e.message : '큐 변경 실패')); };
  function drop({active: from, over}: DragEndEvent) {
    setActive(null);
    const stamp = guard.current; guard.current = null;
    if (matches||!over || !stamp) return;
    const id = String(from.id), target = String(over.id);
    const nextPage = target === 'queue-previous-page' ? Math.max(0, offset - size) : target === 'queue-next-page' ? offset + size : null;
    const move = nextPage === null ? queueMove(entries.map(e => e.id), id, target)
      : {entry_id: id, before_entry_id: entries[target === 'queue-previous-page' ? nextPage : Math.min(entries.length, nextPage + size)]?.id ?? null};
    if (move) run(async () => { await client.move(move, stamp); if (nextPage !== null) changePage(nextPage); });
  }
  return <div className="queue-sortable" data-dragging={!!active} onKeyDownCapture={e => {
    if (active && e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); setActive(null); guard.current = null; setEpoch(n => n + 1); }
  }}>
    {!compact && <p className="small muted queue-help">{matches?'검색 결과에서는 원래 큐의 순서를 유지합니다. 순서를 바꾸려면 검색을 지우세요.':'손잡이를 끌어 순서를 바꿉니다. 키보드: Space로 잡기 · 방향키로 이동 · Space로 놓기 · Esc로 취소'}</p>}
    {error && <p role="alert" className="error">{error}</p>}
    <DndContext key={`${client.state?.id}-${epoch}`} sensors={sensors} collisionDetection={collision}
      accessibility={{screenReaderInstructions: {draggable: 'Space로 항목을 잡고 방향키로 이동합니다. Space로 놓거나 Escape로 취소합니다.'},
        announcements: {
          onDragStart: () => '큐 항목을 잡았습니다.', onDragOver: ({over}) => over ? '놓을 위치로 이동했습니다.' : '큐 바깥입니다. 놓으면 취소됩니다.',
          onDragEnd: ({over}) => over ? '큐 순서 변경을 요청했습니다.' : '이동을 취소했습니다.', onDragCancel: () => '이동을 취소했습니다.'}}}
      onDragStart={({active: item}) => {setError(''); setActive(entries.find(e => e.id === item.id) || null); guard.current = client.state ? {session: client.state.id, version: client.state.version} : null;}}
      onDragCancel={() => {setActive(null); guard.current = null;}} onDragEnd={drop}>
      {!matches&&offset > 0 && <PageDrop id="queue-previous-page">여기에 놓아 이전 페이지 처음으로 이동</PageDrop>}
      <SortableContext items={ids} strategy={verticalListSortingStrategy}>
        <ol className="queue-entries" start={offset + 1}>{visible.map(({entry,index}) => <QueueRow key={entry.id} entry={entry} index={index} client={client} run={run} searching={!!matches}/>)}</ol>
      </SortableContext>
      {!matches&&offset + size < entries.length && <PageDrop id="queue-next-page">여기에 놓아 다음 페이지 끝으로 이동</PageDrop>}
      <DragOverlay dropAnimation={null}>{active && <div className="queue-drag-preview"><GripVertical size={20}/><Artwork assetId={active.asset_id}/><div><strong>{display(active.track.metadata.title)}</strong><span>{display(active.track.metadata.artist)}</span></div></div>}</DragOverlay>
    </DndContext>
  </div>;
}
