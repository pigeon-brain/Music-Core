import {useSyncExternalStore} from 'react';
export type AlbumView = 'grid' | 'list' | 'stack';
export type ArtistView = 'grid' | 'list';
export const artistViewKey = 'music-core.artist-view';
export const displayPreferenceEvent = 'music-core.display-preferences';
export const albumCoverSizeKey = 'music-core.album-cover-size';
export const albumCoverSizeDefault = 200;
export const albumCoverSizeMin = 120;
export const albumCoverSizeMax = 300;
const event = displayPreferenceEvent;
export function normalizeAlbumView(value: unknown): AlbumView {
  if (value === 'grid' || value === 'compact') return 'grid';
  return value === 'list' ? 'list' : 'stack';
}
export function normalizeArtistView(value: unknown): ArtistView {return value === 'list' ? 'list' : 'grid';}
export function readArtistView(): ArtistView {return normalizeArtistView(read(artistViewKey, 'grid'));}
export function setArtistView(value: ArtistView) {save(artistViewKey, normalizeArtistView(value));}
export function normalizeAlbumCoverSize(value: unknown): number {
  const size = typeof value === 'number' ? value : typeof value === 'string' && value.trim() ? Number(value) : NaN;
  return Number.isFinite(size) ? Math.round(Math.min(albumCoverSizeMax, Math.max(albumCoverSizeMin, size))) : albumCoverSizeDefault;
}
export function readAlbumCoverSize(): number {return normalizeAlbumCoverSize(read(albumCoverSizeKey, String(albumCoverSizeDefault)));}
export function setAlbumCoverSize(value: number) {save(albumCoverSizeKey, String(normalizeAlbumCoverSize(value)));}
const subscribe = (listener: () => void) => {
  window.addEventListener(event, listener); window.addEventListener('storage', listener);
  return () => {window.removeEventListener(event, listener); window.removeEventListener('storage', listener);};
};
function read(key: string, fallback: string) {try {return localStorage.getItem(key) || fallback;} catch {return fallback;}}
function save(key: string, value: string) {try {localStorage.setItem(key, value);} catch { /* Optional preference. */ } window.dispatchEvent(new Event(event));}
export function useDisplayPreferences() {
  const collapsed = useSyncExternalStore(subscribe, () => read('music-core.sidebar-collapsed', 'false') === 'true');
  const view = useSyncExternalStore(subscribe, () => {
    const stored = read('music-core.album-view', 'stack');
    return normalizeAlbumView(stored);
  });
  const coverSize = useSyncExternalStore(subscribe, readAlbumCoverSize);
  const artistView = useSyncExternalStore(subscribe, readArtistView);
  return {collapsed, view, artistView, setArtistView, coverSize, setCoverSize: setAlbumCoverSize, collapse: (value: boolean) => save('music-core.sidebar-collapsed', String(value)),
    setView: (value: AlbumView) => save('music-core.album-view', value)};
}
