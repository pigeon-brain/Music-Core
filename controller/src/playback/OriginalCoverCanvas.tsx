import {useEffect, useRef, useState} from 'react';
import {decodeOriginalJPEGForViewport} from './originalJPEGViewport';

type Original = {blob: Blob; width: number; height: number};
/** Display pixels come from the fetched original, never from a thumbnail request. */
export function OriginalCoverCanvas({original, source, label, onReady, onError}: {
 original: Original; source: string; label: string; onReady: () => void; onError: () => void;
}) {
 const canvas = useRef<HTMLCanvasElement>(null);
 const [fallback, setFallback] = useState(false);
 const callbacks = useRef({onReady, onError});
 callbacks.current = {onReady, onError};
 useEffect(() => {
  if (fallback) return;
  const element = canvas.current;
  if (!element) return;
  let current: AbortController | null = null;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let disposed = false;
  let layout = "";
  const render = async () => {
   const bounds = element.parentElement!.getBoundingClientRect();
   if (!bounds.width || !bounds.height) return;
   const nextLayout = `${bounds.width}:${bounds.height}:${window.devicePixelRatio}`;
   if (layout === nextLayout) return;
   layout = nextLayout;
   current?.abort();
   const request = new AbortController(); current = request;
   try {
    const decoded = await decodeOriginalJPEGForViewport(original.blob, {
     sourceWidth: original.width, sourceHeight: original.height,
     viewportWidth: bounds.width, viewportHeight: bounds.height, dpr: window.devicePixelRatio || 1,
    }, request.signal);
    if (decoded.kind === 'unsupported') {
     if (disposed || request.signal.aborted) return;
     // Preserve the already supported browser image path; never hand a newly
     // admitted giant image to an unbounded full-frame browser decoder.
     if (original.width <= 6000 && original.height <= 6000) setFallback(true);
     else callbacks.current.onError();
     return;
    }
    try {
     if (disposed || request.signal.aborted) return;
     const dpr = window.devicePixelRatio || 1;
     const density = Math.min(dpr, decoded.frame.displayWidth / decoded.displayWidth, decoded.frame.displayHeight / decoded.displayHeight);
     element.width = Math.max(1, Math.floor(decoded.displayWidth * density));
     element.height = Math.max(1, Math.floor(decoded.displayHeight * density));
     element.style.width = `${decoded.displayWidth}px`;
     element.style.height = `${decoded.displayHeight}px`;
     const context = element.getContext('2d');
     if (!context) throw new Error('Canvas unavailable');
     context.drawImage(decoded.frame, 0, 0, element.width, element.height);
     callbacks.current.onReady();
    } finally { decoded.release(); }
   } catch {
    if (!disposed && !request.signal.aborted) callbacks.current.onError();
   }
  };
  const schedule = () => { clearTimeout(timer); timer = setTimeout(() => { void render(); }, 80); };
  const observer = new ResizeObserver(schedule);
  observer.observe(element.parentElement!);
  window.addEventListener('resize', schedule);
  void render();
  return () => {
   disposed = true; current?.abort(); clearTimeout(timer); observer.disconnect();
   window.removeEventListener('resize', schedule); element.width = 0; element.height = 0;
  };
 }, [original, fallback]);
 return fallback ? <img src={source} alt={label} decoding="async" onLoad={onReady} onError={onError}/>
  : <canvas ref={canvas} role="img" aria-label={label} style={{display:'block',maxWidth:'100%',maxHeight:'100%'}}/>;
}
