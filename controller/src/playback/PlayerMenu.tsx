import {useLayoutEffect, useRef, type ReactNode} from 'react';
import {useBackAction} from '../useBackAction';

export default function PlayerMenu({point, close, children,label='재생 화면 레이아웃'}: {point: {x: number; y: number}; close: () => void; children: ReactNode;label?:string}) {
  const ref = useRef<HTMLDivElement>(null);
  useBackAction(true,close,true);
  useLayoutEffect(() => {
    const previous = document.activeElement as HTMLElement | null;
    const fit = () => {
      const el = ref.current; if (!el) return;
      el.style.left = `${Math.max(8, Math.min(point.x, innerWidth - el.offsetWidth - 8))}px`;
      el.style.top = `${Math.max(8, Math.min(point.y, innerHeight - el.offsetHeight - 8))}px`;
    };
    fit(); ref.current?.querySelector<HTMLButtonElement>('button')?.focus();
    const dismiss = (e: PointerEvent) => {if (!ref.current?.contains(e.target as Node)) close();};
    document.addEventListener('pointerdown', dismiss, true); window.addEventListener('resize', fit);
    return () => {document.removeEventListener('pointerdown', dismiss, true); window.removeEventListener('resize', fit); if (previous?.isConnected) previous.focus({preventScroll: true});};
  }, [point, close]);
  return <div ref={ref} role="menu" aria-label={label} className="player-layout-menu" onClick={e=>e.stopPropagation()} onContextMenu={e => {e.preventDefault();e.stopPropagation();}} onKeyDown={e => {
    if (e.key === 'Escape' || e.key === 'Tab') {e.preventDefault(); e.stopPropagation(); close();}
    if (['ArrowDown','ArrowUp','Home','End'].includes(e.key)) {
      e.preventDefault(); e.stopPropagation();
      const items = [...ref.current!.querySelectorAll<HTMLButtonElement>('button:not(:disabled)')], index = items.indexOf(document.activeElement as HTMLButtonElement);
      items[e.key === 'Home' ? 0 : e.key === 'End' ? items.length - 1 : (index + (e.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length]?.focus();
    }
  }}>{children}</div>;
}
