type QueueWindowInput = {
  count: number;
  rowHeight: number;
  viewportHeight: number;
  scrollTop: number;
  overscan?: number;
};

const nonnegative = (value: number) => Number.isFinite(value) ? Math.max(0, value) : 0;

/** The half-open range to mount, measured from the queue's scroll origin. */
export function queueWindow({count, rowHeight, viewportHeight, scrollTop, overscan = 4}: QueueWindowInput) {
  const rows = Math.floor(nonnegative(count));
  const height = nonnegative(rowHeight);
  const viewport = nonnegative(viewportHeight);
  const padding = Math.floor(nonnegative(overscan));
  const totalHeight = rows * height;
  const clamped = Math.min(nonnegative(scrollTop), Math.max(0, totalHeight - viewport));
  if (!rows || !height || !viewport) {
    return {start: 0, end: 0, offset: 0, totalHeight, scrollTop: clamped};
  }
  const start = Math.max(0, Math.floor(clamped / height) - padding);
  const end = Math.min(rows, Math.ceil((clamped + viewport) / height) + padding);
  return {start, end, offset: start * height, totalHeight, scrollTop: clamped};
}
