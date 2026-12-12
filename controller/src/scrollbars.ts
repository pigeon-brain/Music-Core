import './scrollbars.css';

// Native scrolling and thumb dragging stay intact. Only paint changes at the edge;
// pointer movement does not update React state or run a timer.
const regions = '.sidebar-scroll,.queue-panel-scroll,.queue-panel-body,.drawer,.output-popover,.now-playing-scroll,.lyric-lines,.mix-results,.album-table-scroll,.table-scroll,.player-layout-menu,.artist-split-modal,.home-decade-dialog,.lyrics-full,.lyrics-popover,.playing-album-list,.playback-tools-dialog,.mini-body,.settings-tabs,.import-table-scroll,.filter-inspect,.recent-albums .album-grid,.home-taste-tabs,.home-taste-albums,.about-document pre,.storage-disclosure-body pre,.collection-toolbar,.selection-bar,.plain-lyrics,.player-error';
export function installScrollbars() {
  const root = document.documentElement;
  const mouse = matchMedia('(hover: hover) and (pointer: fine)');
  let active = new Set<Element>();
  function show(next: Set<Element>) {
    for (const element of active) if (!next.has(element)) element.removeAttribute('data-scrollbar-active');
    for (const element of next) if (!active.has(element)) element.setAttribute('data-scrollbar-active', '');
    active = next;
  }
  function move(event: PointerEvent) {
    if (!mouse.matches || event.pointerType !== 'mouse' || event.buttons) return;
    const next = new Set<Element>();
    if (event.clientX >= root.clientWidth - 20) next.add(root);
    let element = event.target instanceof Element ? event.target.closest(regions) : null;
    while (element) {
      const vertical = element.scrollHeight > element.clientHeight;
      const horizontal = element.scrollWidth > element.clientWidth;
      if (vertical || horizontal) {
        const bounds = element.getBoundingClientRect();
        if (vertical && event.clientX >= bounds.right - 20 || horizontal && event.clientY >= bounds.bottom - 20) next.add(element);
        break;
      }
      element = element.parentElement?.closest(regions) ?? null;
    }
    show(next);
  }
  function leave(event: PointerEvent) { if (!event.relatedTarget && !event.buttons) show(new Set()); }
  function keyboard(event: KeyboardEvent) {
    if (event.target instanceof HTMLElement && (event.target.isContentEditable || event.target.matches('input,textarea,select'))) return;
    if (['PageDown', 'PageUp', 'Home', 'End', 'ArrowDown', 'ArrowUp'].includes(event.key)) {
      const element = event.target instanceof Element ? event.target.closest(regions) : null;
      show(new Set([element ?? root]));
    }
  }
  document.addEventListener('pointermove', move, {passive: true});
  document.addEventListener('pointerout', leave, {passive: true});
  document.addEventListener('keydown', keyboard);
  return () => {
    document.removeEventListener('pointermove', move);
    document.removeEventListener('pointerout', leave);
    document.removeEventListener('keydown', keyboard);
    show(new Set());
  };
}
