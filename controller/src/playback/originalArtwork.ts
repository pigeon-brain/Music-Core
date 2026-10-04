import {readArtworkBlob} from '../artworkResponse';
import {originalArtworkDimensions} from './originalArtworkDimensions';

/** A single open viewer owns this request and URL. There is no reusable cache. */
export function loadOriginalArtwork(assetId: string, token: string, user: string) {
  const controller = new AbortController();
  let source = '', released = false;
  const timeout = setTimeout(() => controller.abort(), 15000);
  const loaded = (async () => {
    try {
      const response = await fetch(`/api/assets/${encodeURIComponent(assetId)}/artwork?size=0`, {
        signal: controller.signal, redirect: 'error', cache: 'no-store',
        headers: {...(token ? {Authorization: `Bearer ${token}`} : {}), 'X-Music-User': user},
      });
      // Some native transports finish after cancellation. Never retain that body.
      if (controller.signal.aborted) {
        try { await response.body?.cancel(); } catch {}
        throw new DOMException('Aborted', 'AbortError');
      }
      if (response.status === 204 || response.status === 404) {
        try { await response.body?.cancel(); } catch {}
        throw new Error('원본 커버가 없습니다.');
      }
      const blob = await readArtworkBlob(response, {signal: controller.signal, maxBytes: 32 * 1024 * 1024});
      await originalArtworkDimensions(blob, controller.signal);
      if (controller.signal.aborted) throw new DOMException('Aborted', 'AbortError');
      source = URL.createObjectURL(blob);
      return source;
    } finally { clearTimeout(timeout); }
  })();
  return {
    loaded,
    release() {
      if (released) return;
      released = true;
      clearTimeout(timeout);
      controller.abort();
      if (source) URL.revokeObjectURL(source);
      source = '';
    },
  };
}
