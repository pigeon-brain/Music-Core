import {useEffect, useRef, useState} from 'react';
import type {MouseEvent, PointerEvent, ReactNode, RefObject} from 'react';
import {ChevronDown, CornerUpRight, ListEnd, MoreHorizontal, Play, Shuffle} from 'lucide-react';
import Artwork from './Artwork';
import type {Album} from './AlbumBrowser';
import type {createCoreApi} from './api/client';
import type {PlaybackClient} from './playback/usePlayback';
import {queueAlbum} from './albumQueueActions';
import {display} from './types';
import './albumCard.css';

type Mode = 'play' | 'next' | 'last';
export default function AlbumCard({album, api, playback, disabled, open, menu, preview, covers, expanded, controlsId, primaryLabel, footer, anchorRef}: {
  album: Album; api: ReturnType<typeof createCoreApi>; playback: PlaybackClient; disabled: boolean;
  open: () => void; menu: (event: MouseEvent<HTMLElement>) => void;
  preview: (anchor: HTMLElement) => void; covers?: ReactNode; expanded?: boolean; controlsId?: string;
  primaryLabel?: string; footer?: string; anchorRef?: RefObject<HTMLButtonElement | null>;
}) {
  const [busy, setBusy] = useState(false), [error, setError] = useState(''), [holding, setHolding] = useState<Mode | null>(null);
  const busyRef = useRef(false), mounted = useRef(true);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const gesture = useRef<{pointerId: number; consumed: boolean} | null>(null);
  function cancelHold(cancelGesture = false) {
    if (timer.current !== null) clearTimeout(timer.current);
    timer.current = null;
    if (cancelGesture && gesture.current) gesture.current.consumed = true;
    if (mounted.current) setHolding(null);
  }
  useEffect(() => {
    mounted.current = true;
    const cancel = () => cancelHold(true);
    window.addEventListener('blur', cancel);
    return () => {mounted.current = false; cancelHold(true); window.removeEventListener('blur', cancel);};
  }, []);
  useEffect(() => {if (disabled) cancelHold(true);}, [disabled]);
  async function act(mode: Mode, shuffled = false) {
    if (disabled || playback.busy || busyRef.current) return;
    busyRef.current = true; setBusy(true); setError('');
    try {await queueAlbum(api, playback, album.id, mode, shuffled);}
    catch (cause) {if (mounted.current) setError(cause instanceof Error ? cause.message : '재생목록에 추가하지 못했습니다.');}
    finally {busyRef.current = false; if (mounted.current) setBusy(false);}
  }
  function begin(event: PointerEvent<HTMLButtonElement>, mode: Mode) {
    if (event.button !== 0 || !event.isPrimary || disabled || playback.busy || busyRef.current) return;
    cancelHold(); gesture.current = {pointerId: event.pointerId, consumed: false}; setHolding(mode);
    timer.current = setTimeout(() => {
      timer.current = null;
      if (gesture.current?.pointerId !== event.pointerId) return;
      gesture.current.consumed = true; setHolding(null); void act(mode, true);
    }, 500);
  }
  function click(event: MouseEvent<HTMLButtonElement>, mode: Mode) {
    const consumed = event.detail !== 0 && !!gesture.current?.consumed;
    cancelHold(); gesture.current = null;
    if (!consumed) void act(mode);
  }
  const actionDisabled = disabled || busy || playback.busy;
  return <article className={`album-card album-interactive-card${covers ? ' album-disc-stack' : ''}`} onContextMenu={event => {event.preventDefault(); menu(event);}} aria-busy={busy}>
    <div className="album-card-cover">
      <button ref={anchorRef} type="button" className="album-card-open" disabled={disabled} onClick={open}
        aria-label={primaryLabel || `${album.title} 앨범 열기`} aria-expanded={expanded} aria-controls={expanded ? controlsId : undefined}
        aria-haspopup={controlsId ? 'dialog' : undefined}>
        {covers || <Artwork assetId={album.cover_id} label={`${album.title} 커버`}/>}
      </button>
      <div className="album-card-playback" aria-label={`${album.title} 재생 동작`}>
        <button type="button" className={`album-card-action${holding === 'next' ? ' is-holding' : ''}`} disabled={actionDisabled}
          aria-label={`${album.title} Next (Hold to shuffle)`} title="Next (Hold to shuffle)" onPointerDown={event => begin(event, 'next')}
          onPointerUp={() => cancelHold()} onPointerCancel={() => cancelHold(true)} onPointerLeave={() => cancelHold(true)} onClick={event => click(event, 'next')}><CornerUpRight size={17}/></button>
        <button type="button" className="album-card-action album-card-play" disabled={actionDisabled} aria-label={`${album.title} Play`} title="Play" onClick={() => void act('play')}><Play size={21} fill="currentColor"/></button>
        <button type="button" className={`album-card-action${holding === 'last' ? ' is-holding' : ''}`} disabled={actionDisabled}
          aria-label={`${album.title} Last (Hold to shuffle)`} title="Last (Hold to shuffle)" onPointerDown={event => begin(event, 'last')}
          onPointerUp={() => cancelHold()} onPointerCancel={() => cancelHold(true)} onPointerLeave={() => cancelHold(true)} onClick={event => click(event, 'last')}><ListEnd size={17}/></button>
      </div>
      <button type="button" className="album-card-corner album-card-preview" disabled={disabled} aria-label={`${album.title} 곡 선택 미리보기`} title="곡 선택" onClick={event => preview(event.currentTarget)}><ChevronDown size={18}/></button>
      <button type="button" className="album-card-corner album-card-menu" disabled={disabled} aria-label={`${album.title} 앨범 메뉴`} title="앨범 메뉴" onClick={menu}><MoreHorizontal size={20}/></button>
      {holding && <span className="album-card-hold" aria-hidden="true"><Shuffle size={12}/>길게 눌러 섞기</span>}
    </div>
    <button type="button" className="album-card-title" disabled={disabled} onClick={open} title={album.title}><strong>{album.title}</strong></button>
    <span title={display(album.artists)}>{display(album.artists) || '아티스트 정보 없음'}</span>
    <small>{album.year ? `${album.year} · ` : ''}{album.count}곡{footer ? ` · ${footer}` : ''}</small>
    {error && <p className="album-card-error" role="alert">{error}</p>}
  </article>;
}
