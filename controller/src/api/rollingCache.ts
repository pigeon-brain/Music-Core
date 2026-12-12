import type {OfflinePlan,SavedMediaInfo} from './playerStore';

export const rollingPlanId = 'rolling-offline-cache';
export const rollingLimitsMiB = [32, 64, 128, 256, 512, 1024];
export const rollingLimitKey = 'offline-rolling-limit';
export const defaultRollingLimit = 256 * 1024 ** 2;

export const rollingCacheAvailable = () => !!globalThis.navigator?.locks;

export function supportsRollingCache(kind?: string) {
  return !!kind && kind !== 'core' && kind !== 'local' && kind !== 'files' && rollingCacheAvailable();
}

export function validRollingLimit(value: unknown): value is number {
  return typeof value === 'number' && rollingLimitsMiB.includes(value / 1024 ** 2);
}

export function rollingSelection(value: unknown): {asset_ids:string[]}|{playlist_id:string}|null {
  if (!value || typeof value !== 'object' || Object.keys(value).length !== 1) return null;
  if ('asset_ids' in value && Array.isArray(value.asset_ids) && value.asset_ids.length > 0 &&
    value.asset_ids.length <= 5000 && value.asset_ids.every((id: unknown) => typeof id === 'string' && id.length > 0))
    return {asset_ids: value.asset_ids as string[]};
  if ('playlist_id' in value && typeof value.playlist_id === 'string' && value.playlist_id.length > 0)
    return {playlist_id: value.playlist_id};
  return null;
}

// Count physical originals once, while keeping separate Core assets that
// have distinct metadata and happen to share the same content hash.
function fit(entries: {key:string;asset:string}[], files: SavedMediaInfo[], limit: number) {
  const sizes = new Map(files.map(file => [file.id, file.bytes]));
  const seen = new Set<string>();
  const counted = new Set<string>();
  const trackIds: string[] = [];
  const assetIds: string[] = [];
  let bytes = 0;
  for (const {key,asset} of entries) {
    const size = sizes.get(key);
    if (size === undefined || seen.has(asset)) continue;
    const additional = counted.has(key) ? 0 : size;
    if (bytes + additional > limit) break;
    seen.add(asset);
    counted.add(key);
    trackIds.push(key);
    assetIds.push(asset);
    bytes += additional;
  }
  return {trackIds, assetIds, bytes};
}

export function fitRollingCache(ids: string[], files: SavedMediaInfo[], limit: number) {
  const assetByKey = new Map(files.map(file => [file.id, file.assetId ?? file.id]));
  const {trackIds,bytes} = fit(ids.map(key => ({key,asset:assetByKey.get(key) ?? key})), files, limit);
  return {trackIds,bytes};
}

export function fitCoreRollingCache(hashes: string[], assets: string[], previous: OfflinePlan|undefined,
  files: SavedMediaInfo[], limit: number) {
  const entries = hashes.map((key,index) => ({key,asset:assets[index]}));
  previous?.coreAssetIds?.forEach((asset,index) => entries.push({asset,key:previous.trackIds[index]}));
  const {trackIds,assetIds,bytes} = fit(entries, files, limit);
  return {trackIds,coreAssetIds:assetIds,bytes};
}
