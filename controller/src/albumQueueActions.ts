import type {Api} from './playback/types';
import type {PlaybackClient} from './playback/usePlayback';
import type {Track} from './types';

export type AlbumQueueMode = 'play' | 'next' | 'last';
type Page = {items: Track[]; total: number; revision: string; offset: number};
const maximum = 5000;

function shuffledCopy<T>(values: T[]): T[] {
  const result = [...values];
  for (let i = result.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [result[i], result[j]] = [result[j], result[i]];
  }
  return result;
}

/** Shuffle only the requested batch; never toggle the live queue's shuffle mode. */
export async function queueTracks(playback: PlaybackClient, assetIds: string[], mode: AlbumQueueMode, shuffle = false) {
  if (!assetIds.length) throw Error('선택한 재생 가능한 곡이 없습니다.');
  if (assetIds.length > maximum) throw Error('한 번에 최대 5,000곡까지 추가할 수 있습니다.');
  const source = {asset_ids: shuffle ? shuffledCopy(assetIds) : [...assetIds]};
  return mode === 'play' ? playback.replace(source) : playback.act(mode === 'next' ? 'insert_next' : 'append', {source});
}

/** Read on action only. Ordinary album commands resolve the guarded collection on the server. */
export async function queueAlbum(api: Api, playback: PlaybackClient, albumId: string, mode: AlbumQueueMode, shuffle = false) {
  const signal = AbortSignal.timeout(15000);
  const path = `/browse/collections/album/${encodeURIComponent(albumId)}`;
  const first = await api<Page>(`${path}?offset=0&limit=${shuffle ? 100 : 1}`, 'GET', undefined, {signal});
  if (!first.total || !first.items.length) throw Error('앨범에 재생 가능한 곡이 없습니다.');
  if (first.total > maximum) throw Error('한 번에 최대 5,000곡까지 추가할 수 있습니다.');
  if (!shuffle) {
    const source = {collection: {kind: 'album' as const, id: albumId, expected_revision: first.revision}};
    return mode === 'play' ? playback.replace(source) : playback.act(mode === 'next' ? 'insert_next' : 'append', {source});
  }
  const ids = first.items.filter(track => track.available).map(track => track.id);
  let offset = first.items.length;
  while (offset < first.total) {
    const page = await api<Page>(`${path}?offset=${offset}&limit=100`, 'GET', undefined, {signal});
    if (page.revision !== first.revision || page.total !== first.total || page.offset !== offset || !page.items.length)
      throw Error('앨범의 곡이 변경됐습니다. 다시 시도하세요.');
    ids.push(...page.items.filter(track => track.available).map(track => track.id));
    offset += page.items.length;
  }
  return queueTracks(playback, ids, mode, true);
}
