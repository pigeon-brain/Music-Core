/** History stores only opaque markers. Screen data stays in this document's memory. */
export type HistoryPort = {
  replace: (state: unknown) => void; push: (state: unknown) => void; back: () => void;
  listen: (listener: (state: unknown) => void) => () => void;
};
export class ScreenHistory<T> {
  private scope = crypto.randomUUID();
  private entries: {value: T; overlay: boolean}[];
  private index = 0;
  private pending = false;
  private stop: () => void;
  constructor(private port: HistoryPort, private capture: () => T,
    private apply: (value: T) => void, private changed: (canBack: boolean) => void) {
    this.entries = [{value: structuredClone(capture()), overlay: false}];
    port.replace(this.marker());
    this.stop = port.listen(state => this.pop(state));
    changed(false);
  }
  private marker() { return {musicCoreNavigation: this.scope, index: this.index}; }
  private save() { this.entries[this.index].value = structuredClone(this.capture()); }
  get canBack() { return this.index > 0; }
  open(value: T, overlay = false, replaceOverlay = false, preserveOverlay = false) {
    if (this.pending) return;
    this.save();
    // A menu choice replaces the menu entry; Back must not reopen that menu.
    const replace = !preserveOverlay && this.entries[this.index].overlay && (!overlay || replaceOverlay);
    if (!replace) this.index++;
    this.entries.splice(this.index, this.entries.length, {value: structuredClone(value), overlay});
    if (replace) this.port.replace(this.marker()); else this.port.push(this.marker());
    this.apply(value);
    this.changed(this.canBack);
  }
  back() {
    if (this.pending) return true;
    if (!this.canBack) return false;
    this.save(); this.pending = true; this.port.back(); return true;
  }
  private pop(state: unknown) {
    const target = state as {musicCoreNavigation?: string; index?: number} | null;
    if (target?.musicCoreNavigation !== this.scope || !Number.isInteger(target.index) || !this.entries[target.index!]) return;
    this.save(); this.index = target.index!; this.pending = false;
    this.apply(structuredClone(this.entries[this.index].value));
    this.changed(this.canBack);
  }
  reset(value = this.capture()) {
    this.scope = crypto.randomUUID(); this.index = 0; this.pending = false;
    this.entries = [{value: structuredClone(value), overlay: false}];
    this.apply(value);
    this.port.replace(this.marker()); this.changed(false);
  }
  dispose() { this.stop(); }
}

export const browserHistory: HistoryPort = {
  replace: state => window.history.replaceState(state, ''),
  push: state => window.history.pushState(state, ''),
  back: () => window.history.back(),
  listen: listener => {
    const pop = (event: PopStateEvent) => listener(event.state);
    window.addEventListener('popstate', pop);
    return () => window.removeEventListener('popstate', pop);
  },
};

let lockedScroll: {x: number; y: number} | null = null;
export function pageScroll() { return lockedScroll ?? {x: window.scrollX, y: window.scrollY}; }
export function lockPageScroll() {
  const position = pageScroll();
  const body = document.body.style, html = document.documentElement.style;
  const old = {position: body.position, top: body.top, left: body.left, width: body.width, overflow: html.overflow};
  lockedScroll = position;
  body.position = 'fixed'; body.top = `${-position.y}px`; body.left = `${-position.x}px`; body.width = '100%';
  html.overflow = 'hidden';
  return () => {
    body.position = old.position; body.top = old.top; body.left = old.left; body.width = old.width;
    html.overflow = old.overflow; lockedScroll = null;
    window.scrollTo({left: position.x, top: position.y, behavior: 'instant'});
  };
}
