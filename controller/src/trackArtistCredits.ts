import type {ArtistRef} from './ArtistBrowser';
import {artistRoleNames, type ArtistRole} from './types';

export type TrackCredit = ArtistRef & {role: ArtistRole};
const text = (value: unknown) => typeof value === 'string' ? value.trim() : '';
export const artistNameKey = (name: string) => String(name ?? '').normalize('NFKC').toLocaleLowerCase();
const musicBrainzId = /^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/i;

export function musicBrainzSource(url: string) {
  try {
    const parsed = new URL(url);
    return parsed.protocol === 'https:' && parsed.hostname === 'musicbrainz.org' &&
      !parsed.username && !parsed.password && !parsed.port ? parsed.href : null;
  } catch { return null; }
}

export function artistRef(value: unknown): ArtistRef | null {
  if (!value || typeof value !== 'object') return null;
  const fields = value as Record<string, unknown>, name = text(fields.name);
  if (!name) return null;
  const id = text(fields.id);
  const mbid = text(fields.musicbrainz_id) || text(fields.musicBrainzId);
  return {name, ...(id ? {id} : {}), ...(musicBrainzId.test(mbid) ? {musicbrainz_id:mbid.toLowerCase()} : {})};
}

export function creditRole(value: unknown): ArtistRole | null {
  const role = text(value).toLowerCase();
  return Object.hasOwn(artistRoleNames, role) ? role as ArtistRole : null;
}

export function artistRefKey(artist: ArtistRef) {
  return artist.id ? `id:${artist.id}` : artist.musicbrainz_id
    ? `mbid:${artist.musicbrainz_id}` : `name:${artistNameKey(artist.name)}`;
}

export function distinctArtists<T extends ArtistRef>(artists: T[]): T[] {
  const seen = new Set<string>();
  return artists.filter(artist => {
    const key = artistRefKey(artist);
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}

export function artistBadge(artist: ArtistRef & {homonym?: boolean}, others: ArtistRef[], short = false): string {
  const key = artistRefKey(artist), name = artistNameKey(artist.name);
  const homonym = (other: ArtistRef) => artistNameKey(other.name) === name && artistRefKey(other) !== key;
  if (!artist.homonym && !others.some(homonym)) return '';
  const mbid = musicBrainzId.test(artist.musicbrainz_id || '') ? artist.musicbrainz_id : null;
  const id = mbid || artist.id;
  if (!id) return 'ID 확인 안 됨';
  if (short) {
    const prefix=id.slice(0,8);
    return others.some(other=>homonym(other)&&(other.musicbrainz_id||other.id)?.slice(0,8)===prefix) ? id : prefix;
  }
  return `${mbid ? 'MusicBrainz' : '아티스트 ID'} · ${id}`;
}

const legacyFields = [
  ['artist', 'primary'], ['album_artist', 'album'], ['composer', 'composer'],
  ['lyricist', 'lyricist'], ['remixer', 'remixer'], ['conductor', 'conductor'],
] as const;

export function trackArtistCredits(metadata: Record<string, unknown>): TrackCredit[] {
  if (Array.isArray(metadata.artist_credits)) {
    const credits = metadata.artist_credits.flatMap(value => {
      const ref = artistRef(value), role = ref && creditRole(value.role);
      return ref && role ? [{...ref, role}] : [];
    });
    if (credits.length || metadata.artist_credits.length === 0) return credits;
  }
  return legacyFields.flatMap(([field, role]) => {
    const value = metadata[field], names = Array.isArray(value) ? value : [value];
    const ids = metadata[`${field}_ids`];
    return names.flatMap((name, index) => {
      const ref = artistRef({name, id:Array.isArray(ids) ? ids[index] : undefined});
      return ref ? [{...ref, role}] : [];
    });
  });
}
