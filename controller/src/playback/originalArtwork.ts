import {MAX_ORIGINAL_ARTWORK_BYTES, readArtworkBlob} from '../artworkResponse';
import {originalArtworkDimensions} from './originalArtworkDimensions';

export async function fetchOriginalArtwork(assetId: string, token: string, user: string, signal: AbortSignal) {
  const response = await fetch(`/api/assets/${encodeURIComponent(assetId)}/artwork?size=0`, {
    signal, redirect: 'error', cache: 'no-store',
    headers: {...(token ? {Authorization: `Bearer ${token}`} : {}), 'X-Music-User': user},
  });
  if (signal.aborted || response.status === 204 || response.status === 404) {
    try { await response.body?.cancel(); } catch {}
    signal.throwIfAborted();
    throw new Error('원본 커버가 없습니다.');
  }
  return readArtworkBlob(response, {signal, maxBytes: MAX_ORIGINAL_ARTWORK_BYTES});
}

/** A single open viewer owns this request and URL. There is no reusable cache. */
export function loadOriginalArtwork(assetId: string, token: string, user: string) {
  const controller = new AbortController();
  let source = '', released = false;
  let original: {blob: Blob; width: number; height: number} | null = null;
  const timeout = setTimeout(() => controller.abort(), 15000);
  const loaded = (async () => {
    try {
      const blob = await fetchOriginalArtwork(assetId, token, user, controller.signal);
      const dimensions = await originalArtworkDimensions(blob, controller.signal);
      if (controller.signal.aborted) throw new DOMException('Aborted', 'AbortError');
      original = {blob, ...dimensions};
      source = URL.createObjectURL(blob);
      return source;
    } finally { clearTimeout(timeout); }
  })();
  return {
    loaded,
    get original() { return original; },
    release() {
      if (released) return;
      released = true;
      clearTimeout(timeout);
      controller.abort();
      if (source) URL.revokeObjectURL(source);
      source = '';
      original = null;
    },
  };
}
