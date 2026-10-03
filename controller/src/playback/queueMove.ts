/** Queue occurrence IDs, never asset IDs: repeated tracks are independent entries. */
export function queueMove(ids: readonly string[], active: string, over: string) {
  const from = ids.indexOf(active), to = ids.indexOf(over);
  if (from < 0 || to < 0 || from === to) return null;
  return {entry_id: active, before_entry_id: from < to ? ids[to + 1] ?? null : ids[to]};
}

export type QueueGuard = {session: string; version: number};
export function assertQueueGuard(current: {id: string; version: number} | null, guard: QueueGuard) {
  if (!current || current.id !== guard.session || current.version !== guard.version)
    throw new Error('재생 큐가 변경됐습니다. 새 순서를 확인하고 다시 이동하세요.');
}
