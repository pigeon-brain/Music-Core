type Entry = {url: string; bytes: number; pixels: number; expires: number; users: number; idleUntil?:number; pending?: Promise<string>; abort?: AbortController};
const entries = new Map<string, Entry>();
let idleTimer:ReturnType<typeof setTimeout>|undefined;
let running = 0;
const waiting: Array<() => void> = [];
async function slot() {
  // Navidrome useImageUrl reserves two HTTP/1.1 connections for catalog APIs.
  if (running >= 4) await new Promise<void>(resolve => waiting.push(resolve));
  else running++;
}
function freeSlot() { const next = waiting.shift(); if (next) next(); else running--; }
function discard(key: string, entry: Entry) {
  if (entries.get(key) === entry) entries.delete(key);
  if (!entry.users && entry.url) { URL.revokeObjectURL(entry.url); entry.url = ''; }
}
function trim() {
  let bytes = [...entries.values()].reduce((total, entry) => total + entry.bytes, 0);
  let pixels = [...entries.values()].reduce((total, entry) => total + entry.pixels, 0);
  for (const [key, entry] of entries) {
    if (entry.users || entry.pending) continue;
    // RGBA is an estimate of one decoded copy, not Chromium/GPU total memory.
    if (entries.size <= 32 && bytes <= 4 * 1024 * 1024 && pixels <= 8 * 1024 * 1024 && Math.min(entry.expires,entry.idleUntil??Infinity) > Date.now()) continue;
    bytes -= entry.bytes; pixels -= entry.pixels; discard(key, entry);
  }
  clearTimeout(idleTimer);idleTimer=undefined;
  const deadlines=[...entries.values()].filter(e=>!e.users&&!e.pending).map(e=>Math.min(e.expires,e.idleUntil??Infinity));
  if(deadlines.length){idleTimer=setTimeout(trim,Math.max(1,Math.min(...deadlines)-Date.now()));(idleTimer as unknown as {unref?:()=>void}).unref?.();}
}
export function clearArtworkCache() {
  clearTimeout(idleTimer);idleTimer=undefined;
  for (const [key, entry] of entries) {entry.abort?.abort();discard(key, entry);}
}
export function artworkKey(url: string, token: string, user: string) { return JSON.stringify([url, token, user]); }
export function cachedArtwork(key: string) {
  const entry = entries.get(key);
  return entry && entry.expires > Date.now() ? entry.url : '';
}
export function recordArtworkDimensions(key: string, width: number, height: number) {
  const entry = entries.get(key);
  if (entry && width > 0 && height > 0 && Number.isFinite(width * height)) {
    entry.pixels = width * height * 4; trim();
  }
}
export function artworkCacheStats() {
  const values = [...entries.values()];
  return {entries: values.length, users: values.reduce((n,e)=>n+e.users,0),
    compressedBytes: values.reduce((n,e)=>n+e.bytes,0), rgbaEstimateBytes: values.reduce((n,e)=>n+e.pixels,0),
    activeEntries: values.filter(e=>e.users>0).length, running, waiting:waiting.length};
}
export function acquireArtwork(url: string, token: string, user: string, size = 384) {
  const key = artworkKey(url, token, user);
  let entry = entries.get(key);
  if (entry && !entry.pending && entry.expires <= Date.now()) { discard(key, entry); entry = undefined; }
  if (!entry) {
    const created: Entry = {url: '', bytes: 0, pixels: size * size * 4, expires: 0, users: 0, abort: new AbortController()};
    entry = created;
    entries.set(key, created);
    created.pending = (async () => {
      await slot();
      const abort = created.abort!;
      const timeout = setTimeout(() => abort.abort(), 15000);
      try {
        if(abort.signal.aborted || !created.users) return '';
        const response = await fetch(url, {signal: abort.signal, redirect: 'error', headers: {
          ...(token ? {Authorization: `Bearer ${token}`} : {}), 'X-Music-User': user,
        }});
        if (!response.ok) throw new Error('Artwork unavailable');
        if (response.status === 204) { created.pixels = 0; created.expires = Date.now() + 60000; return ''; }
        const blob = await response.blob();
        if (blob.size > 8 * 1024 * 1024 || !['image/jpeg', 'image/png', 'image/webp'].includes(blob.type)) throw new Error('Invalid artwork');
        if (abort.signal.aborted || !created.users || entries.get(key) !== created) return '';
        created.bytes = blob.size;
        created.url = URL.createObjectURL(blob);
        created.expires = Date.now() + 5 * 60000;
        return created.url;
      } catch { discard(key, created); return ''; }
      finally {
        clearTimeout(timeout); freeSlot(); created.pending = undefined;
        if (entries.get(key) !== created && !created.users) discard(key, created);
        trim();
      }
    })();
  }
  const chosen = entry;
  chosen.users++;
  chosen.idleUntil=undefined;
  entries.delete(key); entries.set(key, chosen);
  let released = false;
  return {source: chosen.url, loaded: chosen.pending || Promise.resolve(chosen.url), release: () => {
    if (released) return;
    released = true; chosen.users--;
    if(!chosen.users)chosen.idleUntil=Date.now()+20000;
    // React remounts can immediately acquire the same request. Cancel only
    // after that turn when the old page has no remaining image consumers.
    if(!chosen.users&&chosen.pending)queueMicrotask(()=>{
      if(!chosen.users&&chosen.pending){chosen.abort?.abort();discard(key,chosen);}
    });
    if (entries.get(key) !== chosen) discard(key, chosen);
    trim();
  }};
}
