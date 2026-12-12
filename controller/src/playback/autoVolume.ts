export const autoVolumeKey = 'music-core.track-level-matching';

export function readAutoVolume(): boolean {
  try { return localStorage.getItem(autoVolumeKey) === 'true'; }
  catch { return false; }
}

export function writeAutoVolume(enabled: boolean) {
  localStorage.setItem(autoVolumeKey, String(enabled));
}

export function trackLevelMultiplier(value: unknown): number {
  if (typeof value !== 'number' || !Number.isFinite(value) || value <= 0 || value > 1) {
    throw new Error('곡의 음량을 확인하지 못했습니다.');
  }
  return value;
}
