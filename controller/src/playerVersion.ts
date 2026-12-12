const playerVersion = /^(\d+)\.(\d+)\.(\d+)(?:-dev)?$/;

export function isPlayerVersion(value: unknown): value is string {
  return typeof value === 'string' && playerVersion.test(value);
}

export function newerVersion(candidate: string, current: string) {
  const next = playerVersion.exec(candidate);
  const installed = playerVersion.exec(current);
  if (!next || !installed) return false;
  for (let field = 1; field <= 3; field++) {
    const a = Number(next[field]);
    const b = Number(installed[field]);
    if (a !== b) return a > b;
  }
  return false;
}

export function releaseUrl(version: string) {
  if (!isPlayerVersion(version)) throw Error('업데이트 버전을 확인하세요.');
  // The Android package suffix is not part of the shared GitHub tag.
  return 'https://github.com/pigeon-brain/Music-Core/releases/tag/v' + version.replace(/-dev$/, '');
}
