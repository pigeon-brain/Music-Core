import {useCallback, useEffect, useId, useRef, useState} from 'react';
import {AlignLeft, X} from 'lucide-react';
import {LyricsContent, useTrackLyrics, type Lyrics} from '../TrackExtras';
import {useBackAction} from '../useBackAction';
import type {Api} from './types';
import type {PlaybackClient} from './usePlayback';
import './lyrics.css';
import {usePlaybackPosition} from './usePlaybackPosition';
import {lyricAssetKey} from './lyricOffset';
import {continuityFor} from './coreContinuity';

export default function LyricsButton({api, client, run, data}: {api: Api; client: PlaybackClient;
  run: (work: () => Promise<unknown>) => void; data?: {value: Lyrics | null; error: string}}) {
  const [open, setOpen] = useState(false);
  const root = useRef<HTMLDivElement>(null), button = useRef<HTMLButtonElement>(null), panel = useRef<HTMLDivElement>(null);
  const id = useId(), track = client.state?.current?.track;
  const coreOffline = !!client.state?.device_offline && !!continuityFor(api);
  const loaded = useTrackLyrics(api, !coreOffline && !data && open ? track?.id : undefined);
  const position = usePlaybackPosition(client,open&&!!(data||loaded).value?.synced);
  const close = useCallback(() => {setOpen(false); button.current?.focus({preventScroll: true});}, []);
  useBackAction(open, close, true);
  useEffect(()=>{if(coreOffline)setOpen(false);},[coreOffline]);
  useEffect(() => {
    if (!open) return;
    panel.current?.querySelector<HTMLButtonElement>('button')?.focus({preventScroll: true});
    const outside = (event: PointerEvent) => {if (!root.current?.contains(event.target as Node)) setOpen(false);};
    const escape = (event: KeyboardEvent) => {if (event.key === 'Escape') {event.preventDefault(); event.stopImmediatePropagation(); close();}};
    document.addEventListener('pointerdown', outside, true); document.addEventListener('keydown', escape, true);
    return () => {document.removeEventListener('pointerdown', outside, true); document.removeEventListener('keydown', escape, true);};
  }, [open, close]);
  return <div className="lyrics-button" ref={root}>
    <button className={`icon-button ${open ? 'selected-control' : ''}`} aria-label="가사 패널" title={coreOffline?'가사는 Core 연결 후 사용할 수 있습니다.':'가사'} aria-haspopup="dialog" aria-expanded={open} aria-controls={open ? id : undefined} disabled={!track||coreOffline} ref={button} onClick={() => setOpen(v => !v)}><AlignLeft size={20}/></button>
    {open && !coreOffline && <div className="lyrics-popover" role="dialog" aria-label="현재 곡 가사" id={id} ref={panel}>
      <button className="icon-button lyrics-popover-close" aria-label="가사 패널 닫기" onClick={close}><X size={18}/></button>
      <LyricsContent key={track?.id} {...(data || loaded)} preview assetKey={lyricAssetKey(track)} duration={Number(track?.metadata.duration)} position={position} seek={position => run(() => client.act('seek', {position}))}/>
    </div>}
  </div>;
}
