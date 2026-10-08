import {useEffect, useRef, type CSSProperties} from 'react';
import {normalizeAlbumCoverSize, readAlbumCoverSize, setAlbumCoverSize, useDisplayPreferences} from './displayPreferences';
import './albumGridZoom.css';

export function albumCoverSizeAfterWheel(size: number, deltaY: number, deltaMode = 0): number {
  if (!Number.isFinite(deltaY) || deltaY === 0) return normalizeAlbumCoverSize(size);
  const pixels = deltaY * (deltaMode === 1 ? 16 : deltaMode === 2 ? 800 : 1);
  const change = Math.sign(pixels) * Math.min(24, Math.max(1, Math.abs(pixels) * .15));
  return normalizeAlbumCoverSize(size - change);
}

export function attachAlbumGridZoom(element: HTMLElement) {
  if(window.matchMedia('(hover: none) and (pointer: coarse)').matches)return()=>{};
  const zoom = (event: WheelEvent) => {
    if (!event.ctrlKey) return;
    event.preventDefault();
    if (event.deltaY) setAlbumCoverSize(albumCoverSizeAfterWheel(readAlbumCoverSize(), event.deltaY, event.deltaMode));
  };
  element.addEventListener('wheel', zoom, {passive: false});
  return () => element.removeEventListener('wheel', zoom);
}

export default function useAlbumGridZoom(enabled = true) {
  const ref = useRef<HTMLDivElement>(null);
  const {coverSize, view} = useDisplayPreferences();
  useEffect(() => {
    if (!enabled || !ref.current) return;
    return attachAlbumGridZoom(ref.current);
  }, [enabled, view]);
  return {ref, style: {'--album-cover-size': `${coverSize}px`} as CSSProperties};
}
