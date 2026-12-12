import {useCallback, useEffect, useId, useLayoutEffect, useRef, useState} from 'react';
import type {CSSProperties, KeyboardEvent, MouseEvent} from 'react';
import {createPortal} from 'react-dom';
import {ChevronLeft, ChevronRight} from 'lucide-react';
import Artwork from './Artwork';
import AlbumCard from './AlbumCard';
import {AlbumPreviewHeading, AlbumPreviewOpen} from './AlbumPreviewChrome';
import type {PlaybackClient} from './playback/usePlayback';
import type {Album, AlbumDisc} from './AlbumBrowser';
import type {createCoreApi} from './api/client';
import {display, duration, type Track} from './types';
import './albumDiscStack.css';

type Api = ReturnType<typeof createCoreApi>;
type TrackPage = {items: Track[]; total: number; offset: number; disc_number?: number; unavailable_count?: number};
const pageSize = 100;

/** Only supplied disc metadata establishes a stack; album titles are never grouped. */
export function albumDiscs(album: Album): AlbumDisc[] {
  const found = new Map<number, AlbumDisc>();
  for (const disc of album.discs || []) {
    if (Number.isInteger(disc.number) && disc.number > 0 && Number.isFinite(disc.count) && disc.count >= 0)
      found.set(disc.number, disc);
  }
  return [...found.values()].sort((a, b) => a.number - b.number);
}

export default function AlbumDiscStack({album, api, playback, expanded, disabled, toggle, dismiss, open, contextMenu, preview}: {
  album: Album; api: Api; playback: PlaybackClient; expanded: boolean; disabled: boolean; toggle: () => void; dismiss: () => void;
  open: (album: Album) => void; contextMenu: (event: MouseEvent<HTMLElement>) => void; preview:(anchor:HTMLElement)=>void;
}) {
  const anchor = useRef<HTMLButtonElement>(null);
  const id = useId();
  const discs = albumDiscs(album);
  return <>
    <AlbumCard album={album} api={api} playback={playback} disabled={disabled} open={toggle} menu={contextMenu} preview={preview}
      anchorRef={anchor} expanded={expanded} controlsId={id} primaryLabel={`${album.title}, ${discs.length}개 디스크 보기`} footer={`${discs.length}개 디스크`}
      covers={<span className="album-stack-covers">
        {discs.length > 2 && <span className="album-stack-back album-stack-back-far" aria-hidden="true">
          <Artwork assetId={discs[2].cover_id || album.cover_id}/></span>}
        <span className="album-stack-back album-stack-back-near" aria-hidden="true">
          <Artwork assetId={discs[1].cover_id || album.cover_id}/></span>
        <Artwork assetId={discs[0].cover_id || album.cover_id} label={`${album.title} 커버`}/>
        <span className="album-stack-count">{discs.length} CD</span>
      </span>}/>
    {expanded && <DiscPopover key={album.id} id={id} album={album} discs={discs} api={api} anchor={anchor.current} dismiss={dismiss} open={open}/>}
  </>;
}

function DiscPopover({id, album, discs, api, anchor, dismiss, open}: {
  id: string; album: Album; discs: AlbumDisc[]; api: Api; anchor: HTMLButtonElement | null;
  dismiss: () => void; open: (album: Album) => void;
}) {
  const panel = useRef<HTMLDivElement>(null);
  const body = useRef<HTMLDivElement>(null);
  const firstTab = useRef<HTMLButtonElement>(null);
  // Retained only while this popover is open; at most four 100-track pages.
  const pages = useRef(new Map<string, TrackPage>());
  const hasDiscPages = useRef<boolean | undefined>(undefined);
  const [position, setPosition] = useState<CSSProperties>({visibility: 'hidden'});
  const [selected, setSelected] = useState(discs[0]?.number ?? 1);
  const [page, setPage] = useState(0);
  const [snapshot, setSnapshot] = useState<{result: TrackPage; number: number; page: number} | null>(null);
  const [loading, setLoading] = useState(true), [error, setError] = useState(''), [retry, setRetry] = useState(0);
  const selectedIndex = Math.max(0, discs.findIndex(disc => disc.number === selected));
  const disc = discs[selectedIndex];
  const start = discs.slice(0, selectedIndex).reduce((count, disc) => count + disc.count, 0);
  const pageKey = `${selected}:${page}`;
  const offset = page * pageSize;
  const close = useCallback(() => {dismiss(); anchor?.focus({preventScroll: true});}, [dismiss, anchor]);

  useLayoutEffect(() => {
    function place() {
      if (!anchor || !panel.current) return;
      const box = anchor.getBoundingClientRect();
      const width = Math.min(520, window.innerWidth - 24);
      const height = Math.min(panel.current.offsetHeight, window.innerHeight - 24);
      const below = box.bottom + 8;
      const top = below + height <= window.innerHeight - 12 ? below : Math.max(12, box.top - height - 8);
      setPosition({width, left: Math.max(12, Math.min(box.left, window.innerWidth - width - 12)), top,
        maxHeight: Math.min(520, window.innerHeight - 24)});
    }
    place();
    const observer = new ResizeObserver(place);
    if (panel.current) observer.observe(panel.current);
    let frame = 0;
    const update = () => {cancelAnimationFrame(frame); frame = requestAnimationFrame(place);};
    window.addEventListener('resize', update);
    window.addEventListener('scroll', update, true);
    return () => {observer.disconnect(); cancelAnimationFrame(frame); window.removeEventListener('resize', update); window.removeEventListener('scroll', update, true);};
  }, [anchor]);
  useEffect(() => {
    firstTab.current?.focus({preventScroll: true});
  }, [anchor]);
  useEffect(() => {
    function outside(event: PointerEvent) {
      if (event.target instanceof Node && !panel.current?.contains(event.target) && !anchor?.contains(event.target)) close();
    }
    function escape(event: globalThis.KeyboardEvent) {if (event.key === 'Escape') {event.preventDefault(); close();}}
    document.addEventListener('pointerdown', outside);
    document.addEventListener('keydown', escape);
    return () => {document.removeEventListener('pointerdown', outside); document.removeEventListener('keydown', escape);};
  }, [anchor, close]);
  useEffect(() => {
    const abort = new AbortController();
    const cached = pages.current.get(pageKey);
    setError('');
    if (cached) {
      setSnapshot({result: cached, number: selected, page}); setLoading(false);
      return () => abort.abort();
    }
    setLoading(true);
    const path = `/browse/collections/album/${encodeURIComponent(album.id)}`;
    const fetchPage = (rowOffset: number, discNumber?: number) => api<TrackPage>(`${path}?offset=${rowOffset}&limit=${pageSize}${discNumber === undefined ? '' : `&disc_number=${discNumber}`}`,
      'GET', undefined, {signal: abort.signal});
    const load = async () => {
      if (hasDiscPages.current !== false) {
        const value = await fetchPage(offset, selected);
        abort.signal.throwIfAborted();
        hasDiscPages.current = value.disc_number === selected;
        if (hasDiscPages.current) return value;
        if (start === 0) return value;
      }
      return fetchPage(start + offset);
    };
    void load().then(value => {
        if (abort.signal.aborted) return;
        pages.current.set(pageKey, value);
        if (pages.current.size > 4) pages.current.delete(pages.current.keys().next().value!);
        // Commit the disc identity and its rows together; never label old rows as the new CD.
        setSnapshot({result: value, number: selected, page});
      })
      .catch(cause => {if (!abort.signal.aborted) setError(cause instanceof Error ? cause.message : '곡을 불러오지 못했습니다.');})
      .finally(() => {if (!abort.signal.aborted) setLoading(false);});
    return () => abort.abort();
  }, [api, album.id, selected, page, pageKey, start, offset, retry]);
  useEffect(() => {body.current?.scrollTo({top: 0});}, [snapshot?.number, snapshot?.page]);

  function choose(number: number) {setSelected(number); setPage(0);}
  function moveTab(event: KeyboardEvent<HTMLButtonElement>, index: number) {
    let next: number;
    if (event.key === 'ArrowRight') next = (index + 1) % discs.length;
    else if (event.key === 'ArrowLeft') next = (index + discs.length - 1) % discs.length;
    else if (event.key === 'Home') next = 0;
    else if (event.key === 'End') next = discs.length - 1;
    else return;
    event.preventDefault(); choose(discs[next].number);
    panel.current?.querySelectorAll<HTMLButtonElement>('[role="tab"]')[next]?.focus();
  }
  const shownDisc = discs.find(item => item.number === snapshot?.number) || disc;
  const shownPage = snapshot?.page || 0;
  const pending = loading || !snapshot || snapshot.number !== selected || snapshot.page !== page;
  const result = snapshot?.result;
  const activeCount = result?.disc_number === selected ? result.total : disc.count;
  const shownCount = result?.disc_number === shownDisc.number ? result.total : shownDisc.count;
  const tracks = result?.disc_number === shownDisc.number ? result.items : result?.items.filter(track => {
    const number = Number(track.metadata.disc_number);
    return (Number.isInteger(number) && number > 0 ? number : 1) === shownDisc.number;
  }).slice(0, Math.min(pageSize, Math.max(0, shownDisc.count - shownPage * pageSize))) || [];

  const openAlbum = () => {close(); open(album);};
  return createPortal(<div ref={panel} id={id} className="album-disc-popover album-preview-panel" style={position} role="dialog" aria-labelledby={`${id}-title`}>
    <AlbumPreviewHeading album={album} id={`${id}-title`} coverId={shownDisc.cover_id || album.cover_id} close={close} open={openAlbum}/>
    <div className="album-disc-tabs" role="tablist" aria-label="디스크 선택">
      {discs.map((item, index) => <button ref={index === 0 ? firstTab : undefined} key={item.number} id={`${id}-disc-${item.number}`}
        type="button" role="tab" aria-selected={selected === item.number} aria-controls={`${id}-tracks`} tabIndex={selected === item.number ? 0 : -1}
        onClick={() => choose(item.number)} onKeyDown={event => moveTab(event, index)}>{item.label || `CD ${item.number}`}<small>{item.count}곡</small></button>)}
    </div>
    <div ref={body} className="album-disc-body" id={`${id}-tracks`} role="tabpanel" aria-labelledby={`${id}-disc-${snapshot?.number ?? selected}`} aria-busy={pending && !error} tabIndex={0}>
      <div className="album-disc-summary"><strong>{shownDisc.label || `CD ${shownDisc.number}`}</strong><small>{shownCount}곡</small></div>
      <div className="album-disc-loading" role="status">{pending && !error ? `${disc.label || `CD ${disc.number}`} 곡을 불러오는 중…` : ''}</div>
      {error && <div className="album-disc-status error" role="alert"><p>{error}</p><button onClick={() => {pages.current.delete(pageKey); setRetry(value => value + 1);}}>다시 시도</button></div>}
      {snapshot && <>
        {!!result?.unavailable_count && <p className="album-disc-status">연결되지 않은 {result.unavailable_count}곡 제외</p>}
        {tracks.length ? <ol className="album-disc-tracks">{tracks.map((track, index) => <li key={track.id}>
          <span className="album-disc-track-number">{display(track.metadata.track_number || shownPage * pageSize + index + 1)}</span>
          <span className="album-disc-track-name" title={display(track.metadata.title)}>{display(track.metadata.title)}</span>
          <span className="tabular">{duration(track.metadata.duration)}</span>
        </li>)}</ol> : <p className="album-disc-status">이 디스크의 곡이 없습니다. 앨범을 열어 최신 목록을 확인하세요.</p>}
      </>}
    </div>
    <div className={`album-disc-pages${activeCount <= pageSize ? ' album-disc-pages-empty' : ''}`} aria-label="디스크 곡 페이지" aria-hidden={activeCount <= pageSize || undefined}>
      <button aria-label="이전 곡 페이지" disabled={pending || page === 0 || activeCount <= pageSize} onClick={() => setPage(value => value - 1)}><ChevronLeft size={15}/></button>
      <span>{page + 1} / {Math.ceil(activeCount / pageSize)}</span>
      <button aria-label="다음 곡 페이지" disabled={pending || (page + 1) * pageSize >= activeCount} onClick={() => setPage(value => value + 1)}><ChevronRight size={15}/></button>
    </div>
    <footer className="album-preview-footer"><AlbumPreviewOpen album={album} open={openAlbum}/></footer>
  </div>, document.body);
}
