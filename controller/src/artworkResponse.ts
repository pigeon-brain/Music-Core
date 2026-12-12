const MAX_ARTWORK_BYTES = 8 * 1024 * 1024;
export const MAX_ORIGINAL_ARTWORK_BYTES = 32 * 1024 * 1024;
const PART_BYTES = 64 * 1024;

export async function readArtworkBlob(response: Response, options: {signal?: AbortSignal; maxBytes?: number} = {}) {
  const signal = options.signal;
  const maxBytes = options.maxBytes ?? MAX_ARTWORK_BYTES;
  if (!Number.isSafeInteger(maxBytes) || maxBytes <= 0 || maxBytes > MAX_ORIGINAL_ARTWORK_BYTES) throw new Error('Invalid artwork limit');
  const type = (response.headers.get('content-type') || '').trim().toLowerCase();
  const length = response.headers.get('content-length');
  if (signal?.aborted || !response.ok || !['image/jpeg', 'image/png', 'image/webp'].includes(type) ||
      (length !== null && /^\d+$/.test(length.trim()) && Number(length) > maxBytes)) {
    try { await response.body?.cancel(); } catch {}
    throw new Error('Invalid artwork');
  }
  if (!response.body) return new Blob([], {type});
  const reader = response.body.getReader();
  const abort = () => { void reader.cancel().catch(() => {}); };
  signal?.addEventListener('abort', abort, {once: true});
  const parts: Blob[] = [];
  let part = new ArrayBuffer(PART_BYTES), used = 0, bytes = 0;
  try {
    while (true) {
      const {value, done} = await reader.read();
      if (signal?.aborted) throw new DOMException('Aborted', 'AbortError');
      if (done) break;
      bytes += value.byteLength;
      if (bytes > maxBytes) throw new Error('Invalid artwork');
      let offset = 0;
      while (offset < value.byteLength) {
        const count = Math.min(PART_BYTES - used, value.byteLength - offset);
        new Uint8Array(part, used, count).set(value.subarray(offset, offset + count));
        used += count; offset += count;
        if (used === PART_BYTES) { parts.push(new Blob([part])); part = new ArrayBuffer(PART_BYTES); used = 0; }
      }
    }
    if (used) parts.push(new Blob([new Uint8Array(part, 0, used)]));
    // Bound network accumulation without changing image dimensions, quality,
    // or the original artwork file. Chromium composes Blob handles here,
    // avoiding another complete ArrayBuffer retained alongside the result.
    return new Blob(parts, {type});
  } catch (error) {
    try { await reader.cancel(); } catch {}
    throw error;
  } finally { signal?.removeEventListener('abort', abort); reader.releaseLock(); }
}
