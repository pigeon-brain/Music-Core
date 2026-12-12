import {useCallback, useEffect, useRef, useState, type RefObject} from 'react';
import {NativeEndpoint, nativeRequest} from './NativeEndpoint';

type Volume = {value: number; max: number; fixed?: boolean};
export function useVolume(audio: RefObject<HTMLAudioElement | null>, enabled: boolean, onError: (message: string) => void) {
  const [volume, setVolume] = useState<Volume>({value: 100, max: 100});
  const [ready, setReady] = useState(false);
  const saved = useRef(100), sequence = useRef(0), writing = useRef(false), desired = useRef<number | null>(null);
  useEffect(() => {
    if (!enabled) {setReady(false); return;}
    let active = true;
    if (NativeEndpoint.present()) {
      const read = async () => {
        const generation = sequence.current;
        if (writing.current || document.hidden) return;
        try {
          const value = await nativeRequest<Volume>('volume');
          if (active && generation === sequence.current) {setVolume(value); setReady(true);}
        } catch {if (active) setReady(false);}
      };
      const refresh = () => { void read(); };
      refresh();
      window.addEventListener('music-core-app-volume-changed', refresh);
      const timer = setInterval(refresh, 1500);
      return () => {active = false; clearInterval(timer); window.removeEventListener('music-core-app-volume-changed', refresh);};
    }
    const element = audio.current;
    if (!element) return;
    try {
      const stored = localStorage.getItem('music-core.volume');
      if (stored !== null && Number.isFinite(Number(stored))) element.volume = Math.min(1, Math.max(0, Number(stored)));
    } catch { /* Keep the current volume if storage is disabled. */ }
    const read = () => {setVolume({value: element.muted ? 0 : Math.round(element.volume * 100), max: 100}); setReady(true);};
    read(); element.addEventListener('volumechange', read);
    return () => element.removeEventListener('volumechange', read);
  }, [enabled, audio]);
  const change = useCallback((value: number) => {
    if (!Number.isFinite(value) || volume.fixed) return;
    value = Math.round(Math.max(0, Math.min(volume.max, value)));
    if (value > 0) saved.current = value;
    setVolume(previous => ({...previous, value}));
    ++sequence.current;
    if (!NativeEndpoint.present()) {
      if (audio.current) {audio.current.muted = false; audio.current.volume = value / 100;}
      try {localStorage.setItem('music-core.volume', String(value / 100));} catch { /* Optional preference. */ }
      return;
    }
    // Coalesce fast drags; only the newest value follows the outstanding bridge request.
    desired.current = value;
    if (writing.current) return;
    writing.current = true;
    void (async () => {
      try {
        while (desired.current !== null) {
          const next = desired.current; desired.current = null;
          const result = await nativeRequest<Volume>('volume', {value: next});
          if (desired.current === null) setVolume(result);
        }
      } catch {desired.current = null; setReady(false); onError('기기 음량을 변경하지 못했습니다.');}
      finally {writing.current = false;}
    })();
  }, [audio, volume.max, volume.fixed, onError]);
  return {...volume, ready, change, toggle: () => {if (volume.value) saved.current = volume.value; change(volume.value ? 0 : Math.min(saved.current, volume.max));}};
}
