export type PlayerLayout = 'full' | 'cover' | 'compact' | 'wide';
export type PlayerWindowState = {mode: PlayerLayout; alwaysOnTop: boolean};
declare global {interface Window {
  MusicCorePlayerWindow?: {set: (state: PlayerWindowState) => Promise<PlayerWindowState>};
  MusicCorePlayerBack?: () => boolean;
}}
export const miniLayouts = {cover: '큰 앨범 커버', compact: '작은 재생기', wide: '가로 재생기'} as const;
export function savedPlayerPreferences(): {mini: Exclude<PlayerLayout, 'full'>; rating: boolean; pinned: boolean} {
  try {
    const v = JSON.parse(localStorage.getItem('music-core-player-layout') || '{}');
    return {mini: Object.hasOwn(miniLayouts, v.mini) ? v.mini : 'cover', rating: v.rating !== false, pinned: v.pinned === true};
  } catch {return {mini: 'cover', rating: true, pinned: false};}
}
