import {readArtworkBlob} from './artworkResponse';
export type ArtworkFailure =
  | {kind: 'error'; reason: 'http'; status: number; retryable: boolean}
  | {kind: 'error'; reason: 'invalid-payload' | 'timeout' | 'network'; retryable: boolean};
export type ArtworkOutcome = {kind: 'pending' | 'image' | 'absent' | 'cancelled'} | ArtworkFailure;
type Entry = {url: string; bytes: number; pixels: number; expires: number; users: number; visibleUsers:number; outcome: ArtworkOutcome; pending?: Promise<string>; abort?: AbortController};
export const artworkCacheLimits={entries:96,compressedBytes:12*1024*1024,rgbaEstimateBytes:24*1024*1024};
const entries = new Map<string, Entry>();
let idleTimer:ReturnType<typeof setTimeout>|undefined;
let running = 0;
const waiting: Array<{entry:Entry;resolve:()=>void}> = [];
async function slot(entry:Entry) {
  // Navidrome useImageUrl reserves two HTTP/1.1 connections for catalog APIs.
  if (running >= 4) await new Promise<void>(resolve => waiting.push({entry,resolve}));
  else running++;
}
function freeSlot() {
  const visible=waiting.findIndex(item=>item.entry.visibleUsers>0);
  const next=waiting.splice(visible<0?0:visible,1)[0];
  if(next)next.resolve();else running--;
}
function discard(key: string, entry: Entry) {
  if (entries.get(key) === entry) entries.delete(key);
  if (!entry.users && entry.url) { URL.revokeObjectURL(entry.url); entry.url = ''; }
}
function trim() {
  // Budget the idle working set separately: preloading a screen must not evict
  // every recently viewed cover just because currently leased images are large.
  let idle=0,bytes=0,pixels=0;
  for(const entry of entries.values())if(!entry.users&&!entry.pending){idle++;bytes+=entry.bytes;pixels+=entry.pixels;}
  for (const [key, entry] of entries) {
    if (entry.users || entry.pending) continue;
    // RGBA is an estimate of one decoded copy, not Chromium/GPU total memory.
    if (idle <= artworkCacheLimits.entries && bytes <= artworkCacheLimits.compressedBytes && pixels <= artworkCacheLimits.rgbaEstimateBytes && entry.expires > Date.now()) continue;
    idle--;bytes -= entry.bytes; pixels -= entry.pixels; discard(key, entry);
  }
  clearTimeout(idleTimer);idleTimer=undefined;
  const deadlines=[...entries.values()].filter(e=>!e.users&&!e.pending).map(e=>e.expires);
  if(deadlines.length){idleTimer=setTimeout(trim,Math.max(1,Math.min(...deadlines)-Date.now()));(idleTimer as unknown as {unref?:()=>void}).unref?.();}
}
export function clearArtworkCache() {
  clearTimeout(idleTimer);idleTimer=undefined;
  for (const [key, entry] of entries) {entry.abort?.abort();discard(key, entry);}
}
export function artworkKey(url: string, token: string, user: string) { return JSON.stringify([url, token, user]); }
export function cachedArtwork(key: string) {
  const entry = entries.get(key);
  return entry && (entry.users > 0 || entry.expires > Date.now()) ? entry.url : '';
}
export function invalidateArtwork(key:string, source:string) {
  const entry=entries.get(key);
  if(entry?.url===source)discard(key,entry);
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
export function acquireArtwork(url: string, token: string, user: string, size = 384, onScreen = true) {
  const key = artworkKey(url, token, user);
  let entry = entries.get(key);
  if (entry && !entry.users && !entry.pending && entry.expires <= Date.now()) { discard(key, entry); entry = undefined; }
  if (!entry) {
    const created: Entry = {url: '', bytes: 0, pixels: size * size * 4, expires: 0, users: 0, visibleUsers:0, outcome:{kind:'pending'}, abort: new AbortController()};
    entry = created;
    entries.set(key, created);
    created.pending = (async () => {
      await slot(created);
      const abort = created.abort!;
      let timedOut = false;
      const timeout = setTimeout(() => { timedOut = true; abort.abort(); }, 15000);
      const active = () => created.users > 0 && entries.get(key) === created;
      const fail = (failure: ArtworkFailure) => {
        created.outcome = active() ? failure : {kind:'cancelled'};
        discard(key, created);
        return '';
      };
      try {
        if (abort.signal.aborted || !active()) return '';
        const response = await fetch(url, {signal: abort.signal, redirect: 'error', headers: {
          ...(token ? {Authorization: `Bearer ${token}`} : {}), 'X-Music-User': user,
        }});
        if (abort.signal.aborted || !active()) {
          await response.body?.cancel().catch(() => {});
          return '';
        }
        if (response.status === 204) {
          created.outcome = {kind:'absent'};
          created.pixels = 0;
          created.expires = Date.now() + 60000;
          return '';
        }
        if (!response.ok) {
          await response.body?.cancel().catch(() => {});
          const status = response.status;
          return fail({kind:'error', reason:'http', status, retryable:status===408||status===429||status>=500});
        }
        const blob = await readArtworkBlob(response,{signal:abort.signal});
        if (abort.signal.aborted || !active()) return '';
        if (!blob.size) return fail({kind:'error', reason:'invalid-payload', retryable:false});
        created.bytes = blob.size;
        created.url = URL.createObjectURL(blob);
        created.outcome = {kind:'image'};
        created.expires = Date.now() + 5 * 60000;
        return created.url;
      } catch(error) {
        const invalid = error instanceof Error && error.message === 'Invalid artwork';
        return fail(timedOut ? {kind:'error', reason:'timeout', retryable:true}
          : invalid ? {kind:'error', reason:'invalid-payload', retryable:false}
          : {kind:'error', reason:'network', retryable:true});
      }
      finally {
        if (created.outcome.kind === 'pending') {
          if (timedOut && active()) fail({kind:'error', reason:'timeout', retryable:true});
          else created.outcome = {kind:'cancelled'};
        }
        clearTimeout(timeout); freeSlot(); created.pending = undefined;
        if (entries.get(key) !== created && !created.users) discard(key, created);
        trim();
      }
    })();
  }
  const chosen = entry;
  chosen.users++;
  if(onScreen)chosen.visibleUsers++;
  entries.delete(key); entries.set(key, chosen);
  let released = false, visible = onScreen;
  return {source: chosen.url, loaded: chosen.pending || Promise.resolve(chosen.url), outcome:()=>chosen.outcome,
    retryable:()=>chosen.outcome.kind==='error'&&chosen.outcome.retryable,
    invalidate:()=>{if(!released&&!chosen.pending)discard(key,chosen);}, setVisible: (value:boolean) => {
    if(released||value===visible)return;
    chosen.visibleUsers+=value?1:-1;visible=value;
  }, release: () => {
    if (released) return;
    released = true; chosen.users--;
    if(visible)chosen.visibleUsers--;
    // React remounts can immediately acquire the same request. Cancel only
    // after that turn when the old page has no remaining image consumers.
    if(!chosen.users&&chosen.pending)queueMicrotask(()=>{
      if(!chosen.users&&chosen.pending){chosen.abort?.abort();discard(key,chosen);}
    });
    if (entries.get(key) !== chosen) discard(key, chosen);
    trim();
  }};
}
