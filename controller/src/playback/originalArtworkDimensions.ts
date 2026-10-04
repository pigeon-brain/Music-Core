const MAX_PIXELS = 20_000_000;
const invalid = () => new Error('Invalid original artwork dimensions');
const ascii = (data: Uint8Array, start: number, end: number) => String.fromCharCode(...data.subarray(start, end));
const le24 = (data: Uint8Array, offset: number) => data[offset] | data[offset + 1] << 8 | data[offset + 2] << 16;
function checked(width: number, height: number) {
  if (!width || !height || width * height > MAX_PIXELS) throw invalid();
  return {width, height};
}

/** Inspect encoded headers before handing an original to the browser decoder.
 * Reads at most 30 bytes per marker; metadata payloads are skipped, never decoded.
 */
export async function originalArtworkDimensions(blob: Blob, signal?: AbortSignal) {
  const read = async (offset: number, count: number) => {
    if (signal?.aborted) throw new DOMException('Aborted', 'AbortError');
    const data = new Uint8Array(await blob.slice(offset, offset + count).arrayBuffer());
    if (signal?.aborted) throw new DOMException('Aborted', 'AbortError');
    return data;
  };
  const head = await read(0, 30);
  if (blob.type === 'image/png') {
    if (head.length < 24 || ![137,80,78,71,13,10,26,10].every((v,i)=>head[i]===v) ||
        ascii(head,12,16) !== 'IHDR' || new DataView(head.buffer).getUint32(8) !== 13) throw invalid();
    const view = new DataView(head.buffer);
    return checked(view.getUint32(16), view.getUint32(20));
  }
  if (blob.type === 'image/jpeg') {
    if (head[0] !== 255 || head[1] !== 216) throw invalid();
    let offset = 2;
    for (let markers = 0; markers < 4096 && offset + 4 <= blob.size; markers++) {
      const data = await read(offset, 12);
      if (data[0] !== 255) throw invalid();
      const marker = data[1];
      if (marker === 255) { offset++; continue; }
      if (marker === 0 || marker === 216 || marker === 217 || marker === 218) throw invalid();
      if (marker === 1 || marker >= 208 && marker <= 215) { offset += 2; continue; }
      const length = data[2] << 8 | data[3];
      if (length < 2 || offset + 2 + length > blob.size) throw invalid();
      if ([192,193,194,195,197,198,199,201,202,203,205,206,207].includes(marker)) {
        if (length < 8 || data.length < 9) throw invalid();
        return checked(data[7] << 8 | data[8], data[5] << 8 | data[6]);
      }
      offset += 2 + length;
    }
    throw invalid();
  }
  if (blob.type === 'image/webp') {
    if (ascii(head,0,4) !== 'RIFF' || ascii(head,8,12) !== 'WEBP') throw invalid();
    const end = new DataView(head.buffer).getUint32(4,true) + 8;
    if (end > blob.size || end < 20) throw invalid();
    let offset = 12;
    for (let chunks = 0; chunks < 4096 && offset + 8 <= end; chunks++) {
      const data = await read(offset, 30), kind = ascii(data,0,4);
      const length = new DataView(data.buffer).getUint32(4,true);
      if (offset + 8 + length > end) throw invalid();
      if (kind === 'VP8X') {
        if (length < 10 || data.length < 18) throw invalid();
        return checked(le24(data,12) + 1, le24(data,15) + 1);
      }
      if (kind === 'VP8 ') {
        if (length < 10 || data.length < 18 || data[11] !== 157 || data[12] !== 1 || data[13] !== 42) throw invalid();
        return checked((data[14] | data[15] << 8) & 16383, (data[16] | data[17] << 8) & 16383);
      }
      if (kind === 'VP8L') {
        if (length < 5 || data.length < 13 || data[8] !== 47) throw invalid();
        const bits = new DataView(data.buffer).getUint32(9,true);
        return checked((bits & 16383) + 1, (bits >>> 14 & 16383) + 1);
      }
      offset += 8 + length + (length % 2);
    }
  }
  throw invalid();
}
