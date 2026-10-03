export const LIST_PAGE_SIZE = 100;

/** Clamp after removals so the last page never becomes an empty dead end. */
export function pageOffset(offset: number, total: number, size = LIST_PAGE_SIZE) {
  const last = Math.max(0, Math.ceil(total / size) - 1) * size;
  return Math.max(0, Math.min(last, Math.floor(offset / size) * size));
}

/** Selection is by asset, as in the existing selection actions, not occurrence. */
export function selectPage(selected: ReadonlySet<string>, ids: string[], checked: boolean) {
  const next = new Set(selected);
  for (const id of ids) { if (checked) next.add(id); else next.delete(id); }
  return next;
}
