type Viewport = {
  sourceWidth: number;
  sourceHeight: number;
  viewportWidth: number;
  viewportHeight: number;
  dpr: number;
};

type UnsupportedReason =
  | 'insecure_context'
  | 'codec_unavailable'
  | 'invalid_input'
  | 'orientation'
  | 'unexpected_dimensions'
  | 'decode_failed';

type JPEGViewportResult =
  | {kind: 'unsupported'; reason: UnsupportedReason}
  | {kind: 'decoded'; frame: VideoFrame; displayWidth: number; displayHeight: number; release: () => void};

const maxBlobBytes = 32 * 1024 * 1024;
const maxSourceEdge = 13000;
const maxSourcePixels = 120_000_000;
const maxDecodedPixels = 8_000_000;
const jpeg = 'image/jpeg';

function aborted() {
  return new DOMException('JPEG decoding canceled', 'AbortError');
}

function identityEXIF(data: Uint8Array) {
  if (![69, 120, 105, 102, 0, 0].every((byte, index) => data[index] === byte)) return true;
  if (data.length < 14) return false;
  const tiff = new DataView(data.buffer, data.byteOffset + 6, data.byteLength - 6);
  const order = tiff.getUint16(0);
  if (order !== 0x4949 && order !== 0x4d4d) return false;
  const little = order === 0x4949;
  if (tiff.getUint16(2, little) !== 42) return false;
  const directory = tiff.getUint32(4, little);
  if (directory < 8 || directory > tiff.byteLength - 2) return false;
  const entries = tiff.getUint16(directory, little);
  if (entries > Math.floor((tiff.byteLength - directory - 2) / 12)) return false;
  for (let index = 0; index < entries; index++) {
    const offset = directory + 2 + index * 12;
    if (tiff.getUint16(offset, little) !== 0x112) continue;
    if (tiff.getUint16(offset + 2, little) !== 3 || tiff.getUint32(offset + 4, little) !== 1 ||
        tiff.getUint16(offset + 8, little) !== 1) return false;
  }
  return true;
}

async function inspectJPEG(blob: Blob, width: number, height: number, signal?: AbortSignal): Promise<UnsupportedReason | null> {
  const read = async (start: number, bytes: number) => {
    if (signal?.aborted) throw aborted();
    const data = new Uint8Array(await blob.slice(start, start + bytes).arrayBuffer());
    if (signal?.aborted) throw aborted();
    return data;
  };
  const head = await read(0, 2);
  if (head[0] !== 255 || head[1] !== 216) return 'invalid_input';
  let position = 2;
  let sawBaselineFrame = false;
  for (let count = 0; count < 4096 && position + 4 <= blob.size; count++) {
    const header = await read(position, 4);
    if (header[0] !== 255) return 'invalid_input';
    const marker = header[1];
    if (marker === 255) {
      position++;
      continue;
    }
    if (marker === 218) return sawBaselineFrame ? null : 'invalid_input';
    if (marker === 0 || marker === 216 || marker === 217) return 'invalid_input';
    const length = header[2] << 8 | header[3];
    if (length < 2 || length > blob.size - position - 2) return 'invalid_input';
    if (marker === 225 && !identityEXIF(await read(position + 4, length - 2))) return 'orientation';
    if (marker === 192) {
      const frame = await read(position + 4, Math.min(5, length - 2));
      if (sawBaselineFrame || frame.length !== 5 || frame[0] !== 8 ||
          ((frame[1] << 8) | frame[2]) !== height || ((frame[3] << 8) | frame[4]) !== width) {
        return 'invalid_input';
      }
      sawBaselineFrame = true;
    }
    position += length + 2;
  }
  return 'invalid_input';
}

/** Validate and draw a frame from the original JPEG without changing or replacing its bytes. */
export async function decodeOriginalJPEGForViewport(blob: Blob, viewport: Viewport, signal?: AbortSignal): Promise<JPEGViewportResult> {
  if (signal?.aborted) throw aborted();
  if (!globalThis.isSecureContext) return {kind: 'unsupported', reason: 'insecure_context'};
  if (typeof ImageDecoder !== 'function' || typeof ImageDecoder.isTypeSupported !== 'function') {
    return {kind: 'unsupported', reason: 'codec_unavailable'};
  }
  const {sourceWidth, sourceHeight, viewportWidth, viewportHeight, dpr} = viewport;
  if (blob.type !== jpeg || !blob.size || blob.size > maxBlobBytes ||
      ![sourceWidth, sourceHeight].every(side => Number.isInteger(side) && side > 0 && side <= maxSourceEdge) ||
      sourceWidth * sourceHeight > maxSourcePixels ||
      ![viewportWidth, viewportHeight, dpr].every(value => Number.isFinite(value) && value > 0)) {
    return {kind: 'unsupported', reason: 'invalid_input'};
  }
  const fit = Math.min(1, viewportWidth / sourceWidth, viewportHeight / sourceHeight);
  const roundingPixels = maxSourceEdge * 2 + 1;
  const samplingBudget = Math.sqrt((maxDecodedPixels - roundingPixels) / (sourceWidth * sourceHeight));
  const target = (side: number, cross: number, viewportSide: number, viewportCross: number) =>
    Math.ceil(Math.max(side / 8, Math.min(side, side * samplingBudget,
      viewportSide * dpr, (viewportCross * dpr * side) / cross)));
  const desiredWidth = target(sourceWidth, sourceHeight, viewportWidth, viewportHeight);
  const desiredHeight = target(sourceHeight, sourceWidth, viewportHeight, viewportWidth);

  let decoder: ImageDecoder | undefined;
  let frame: VideoFrame | undefined;
  let retained = false;
  let cancel: (() => void) | undefined;
  const canceled = signal && new Promise<never>((_, reject) => { cancel = () => reject(aborted()); });
  const watch = <T>(task: Promise<T>) => canceled ? Promise.race([task, canceled]) : task;
  const closeDecoder = () => {
    const active = decoder;
    decoder = undefined;
    active?.close();
  };
  const release = () => {
    signal?.removeEventListener('abort', onAbort);
    closeDecoder();
    const active = frame;
    frame = undefined;
    active?.close();
  };
  const onAbort = () => {
    if (!retained) cancel?.();
    release();
  };
  signal?.addEventListener('abort', onAbort, {once: true});

  try {
    if (!await watch(ImageDecoder.isTypeSupported(jpeg))) return {kind: 'unsupported', reason: 'codec_unavailable'};
    const rejected = await watch(inspectJPEG(blob, sourceWidth, sourceHeight, signal));
    if (rejected) return {kind: 'unsupported', reason: rejected};
    if (signal?.aborted) throw aborted();
    decoder = new ImageDecoder({data: blob.stream(), type: jpeg, desiredWidth, desiredHeight, preferAnimation: false});
    const result = await watch(decoder.decode({frameIndex: 0, completeFramesOnly: true}).then(result => {
      if (signal?.aborted) {
        result.image.close();
        throw aborted();
      }
      frame = result.image;
      return result;
    }));
    if (signal?.aborted) throw aborted();
    closeDecoder();
    frame = result.image;
    const width = frame.displayWidth, height = frame.displayHeight;
    const codedWidth = frame.codedWidth, codedHeight = frame.codedHeight;
    if (!result.complete || ![width, height, codedWidth, codedHeight].every(side => Number.isInteger(side) && side > 0) ||
        width > desiredWidth + 1 || height > desiredHeight + 1 ||
        width < Math.floor(sourceWidth / 8) || height < Math.floor(sourceHeight / 8) ||
        Math.abs(width * sourceHeight - height * sourceWidth) > sourceWidth + sourceHeight ||
        codedWidth < width || codedHeight < height || codedWidth > width + 16 || codedHeight > height + 16 ||
        codedWidth * codedHeight > maxDecodedPixels) {
      return {kind: 'unsupported', reason: 'unexpected_dimensions'};
    }
    retained = true;
    return {kind: 'decoded', frame, displayWidth: sourceWidth * fit, displayHeight: sourceHeight * fit, release};
  } catch {
    if (signal?.aborted) throw aborted();
    return {kind: 'unsupported', reason: 'decode_failed'};
  } finally {
    if (!retained) release();
  }
}
