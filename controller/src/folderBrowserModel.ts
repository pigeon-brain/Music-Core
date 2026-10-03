import type {Track} from './types';

export type FolderLocation = {library_id: string | null; path: string};
export type FolderEntry = {id: string; name: string; library_id: string; path: string; has_children: boolean};
export type FolderResult = FolderLocation & {name: string; parent_path: string | null; folders: FolderEntry[];
  items: Track[]; total: number; folder_total: number; offset: number; limit: number; folder_offset: number; folder_limit: number};
export type FolderCrumb = {location: FolderLocation; name: string};
export const folderRoot: FolderLocation = {library_id: null, path: ''};
export const folderPageSize = 100;
export function folderKey(location: FolderLocation) {return JSON.stringify([location.library_id, location.path]);}
export function folderRequest(location: FolderLocation, offset = 0, folderOffset = 0, tree = false, refresh = '') {
  return `/browse/folders?${new URLSearchParams({...(location.library_id ? {library_id: location.library_id} : {}),
    path: location.path, offset: String(offset), limit: tree ? '0' : String(folderPageSize),
    folder_offset: String(folderOffset), folder_limit: String(folderPageSize), ...(refresh ? {refresh} : {})})}`;
}

type TreePage = {location: FolderLocation; offset: number; folders: FolderEntry[]; total: number};
/** Retains folder rows only; tracks and artwork never enter the tree cache. */
export class FolderTreeCache {
  private pages = new Map<string, TreePage>();
  constructor(private readonly maxPages = 24) {}
  get size() {return this.pages.size;}
  clear() {this.pages.clear();}
  put(result: Pick<FolderResult, 'library_id' | 'path' | 'folders' | 'folder_total' | 'folder_offset'>) {
    const location = {library_id: result.library_id, path: result.path};
    const key = `${folderKey(location)}:${result.folder_offset}`;
    this.pages.delete(key);
    this.pages.set(key, {location, offset: result.folder_offset, folders: result.folders.slice(0, folderPageSize), total: result.folder_total});
    while (this.pages.size > Math.max(1, this.maxPages)) this.pages.delete(this.pages.keys().next().value!);
  }
  has(location: FolderLocation, offset: number) {return this.pages.has(`${folderKey(location)}:${offset}`);}
  touch(location: FolderLocation) {
    for (const [key, page] of [...this.pages]) if (folderKey(page.location) === folderKey(location)) {
      this.pages.delete(key); this.pages.set(key, page);
    }
  }
  snapshot(location: FolderLocation): {folders: FolderEntry[]; total: number; next: number} | null {
    const pages = [...this.pages.values()].filter(page => folderKey(page.location) === folderKey(location)).sort((a, b) => a.offset - b.offset);
    if (pages[0]?.offset !== 0) return null;
    const folders: FolderEntry[] = [], seen = new Set<string>();
    let next = 0, total = pages[0].total;
    for (const page of pages) {
      if (page.offset !== next) break;
      total = page.total;
      for (const row of page.folders) {const key = folderKey(row); if (!seen.has(key)) {seen.add(key); folders.push(row);}}
      next = page.offset + page.folders.length;
      if (page.folders.length < folderPageSize) break;
    }
    return {folders, total, next};
  }
}
