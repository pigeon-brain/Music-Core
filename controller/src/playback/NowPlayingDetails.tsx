import {useEffect, useId, useLayoutEffect, useMemo, useRef, useState} from 'react';
import {ArrowUpRight, Disc3, AudioLines, Users} from 'lucide-react';
import Artwork from '../Artwork';
import type {ArtistRef} from '../ArtistBrowser';
import {duration} from '../types';
import type {Api, QueueEntry} from './types';
import './nowPlayingDetails.css';

type Credit = ArtistRef & {role: string};
type ArtistDetail = {
  id: string; name: string; tracks?: number; albums?: number; cover_id?: string;
  genres?: string[]; years?: number[];
  info?: {biography?: string; country?: string; area?: string} | null;
};
const roleNames: Record<string, string> = {primary: '메인 아티스트', featured: '피처링', album: '앨범 아티스트', composer: '작곡가'};
const text = (value: unknown) => typeof value === 'string' ? value.trim() : '';
const names = (value: unknown) => (Array.isArray(value) ? value : [value]).map(text).filter(Boolean).slice(0, 24);
const positive = (value: unknown) => {const number = Number(value); return Number.isFinite(number) && number > 0 ? number : null;};

function creditsFrom(metadata: Record<string, unknown>): Credit[] {
  const credits: Credit[] = [];
  if (Array.isArray(metadata.artist_credits)) {
    for (const item of metadata.artist_credits.slice(0, 100)) {
      if (!item || typeof item !== 'object') continue;
      const value = item as Record<string, unknown>, name = text(value.name), role = text(value.role);
      if (name && roleNames[role]) credits.push({name, role, id: text(value.id) || undefined});
    }
  }
  if (!credits.length) {
    for (const [field, role] of [['artist', 'primary'], ['album_artist', 'album'], ['composer', 'composer']]) {
      const values = Array.isArray(metadata[field]) ? metadata[field] as unknown[] : [metadata[field]];
      const ids = Array.isArray(metadata[`${field}_ids`]) ? metadata[`${field}_ids`] as unknown[] : [];
      values.slice(0, 24).forEach((value, index) => {if (text(value)) credits.push({name: text(value), role, id: text(ids[index]) || undefined});});
    }
  }
  const seen = new Set<string>();
  return credits.filter(credit => {const key = `${credit.role}:${credit.id || credit.name}`; if (seen.has(key)) return false; seen.add(key); return true;}).slice(0, 24);
}

function ArtistBiography({biography}: {biography: string}) {
  const paragraph = useRef<HTMLParagraphElement>(null), id = useId();
  const [expanded, setExpanded] = useState(false), [overflowing, setOverflowing] = useState(false);
  useLayoutEffect(() => {
    const element = paragraph.current;
    if (!element) return;
    const measure = () => setOverflowing(element.scrollHeight > parseFloat(getComputedStyle(element).lineHeight) * 5 + 1);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, [biography]);
  return <div className="now-playing-biography">
    <p ref={paragraph} id={id} className={`now-playing-detail-biography${expanded ? ' is-expanded' : ''}`} tabIndex={expanded ? 0 : undefined} role={expanded ? 'region' : undefined} aria-label={expanded ? '아티스트 소개 전문' : undefined}>{biography}</p>
    {overflowing && <button className="now-playing-biography-toggle" aria-expanded={expanded} aria-controls={id} onClick={() => setExpanded(value => !value)}>{expanded ? '소개 접기' : '소개 더 보기'}</button>}
  </div>;
}

/** Facts use the current track; a visible card reads one cached artist profile. */
export default function NowPlayingDetails({api, track, openArtist, openAlbum, online=true}: {
  api: Api; track: QueueEntry['track']; openArtist: (artist: ArtistRef) => void; openAlbum?: () => void; online?: boolean;
}) {
  const section = useRef<HTMLDivElement>(null);
  const credits = useMemo(() => creditsFrom(track.metadata), [track.metadata]);
  const participants = useMemo(() => {
    const people = new Map<string, Credit & {roles: string[]}>();
    for (const credit of credits) {
      const key = credit.id || credit.name, person = people.get(key);
      if (person) person.roles.push(roleNames[credit.role]);
      else people.set(key, {...credit, roles: [roleNames[credit.role]]});
    }
    return Array.from(people.values());
  }, [credits]);
  const performers = credits.filter(credit => credit.role === 'primary' || credit.role === 'featured');
  const artist = performers.find(credit => credit.id);
  const artistId = artist?.id;
  const requestKey = `${track.id}:${artistId || ''}`;
  const [visibleKey, setVisibleKey] = useState('');
  const [loaded, setLoaded] = useState<{key: string; detail?: ArtistDetail; failed?: boolean} | null>(null);
  useEffect(() => {
    const element = section.current;
    if (!element) return;
    if (typeof IntersectionObserver === 'undefined') {setVisibleKey(requestKey); return;}
    const observer = new IntersectionObserver(entries => {
      if (entries.some(entry => entry.isIntersecting)) {setVisibleKey(requestKey); observer.disconnect();}
    }, {threshold: 0});
    observer.observe(element);
    return () => observer.disconnect();
  }, [requestKey]);
  useEffect(() => {
    if (!online || !artistId || visibleKey !== requestKey) return;
    const abort = new AbortController();
    void api<ArtistDetail>(`/browse/artists/${encodeURIComponent(artistId)}`, 'GET', undefined, {signal: abort.signal})
      .then(detail => {if (!abort.signal.aborted) setLoaded({key: requestKey, detail});})
      .catch(() => {if (!abort.signal.aborted) setLoaded({key: requestKey, failed: true});});
    return () => abort.abort();
  }, [api, artistId, requestKey, visibleKey, online]);
  const current = loaded?.key === requestKey ? loaded : null;
  const detail = current?.detail;
  const biography = useMemo(() => {
    const source = text(detail?.info?.biography).slice(0, 32768);
    return source ? (new DOMParser().parseFromString(source, 'text/html').body.textContent || '').trim().slice(0, 32768) : '';
  }, [detail?.info?.biography]);
  const metadata = track.metadata, album = text(metadata.album), genre = names(metadata.genre);
  const year = positive(metadata.year), sampleRate = positive(metadata.sample_rate), depth = positive(metadata.bit_depth);
  const bitrate = positive(metadata.bitrate), channels = positive(metadata.channels), length = positive(metadata.duration);
  const fileFacts = [
    ['형식', text(metadata.codec).toUpperCase()], ['길이', length ? duration(length) : ''],
    ['샘플레이트', sampleRate ? `${Number((sampleRate / 1000).toFixed(3))} kHz` : ''],
    ['비트 깊이', depth ? `${depth} bit` : ''], ['비트레이트', bitrate ? `${Math.round(bitrate / 1000)} kbps` : ''],
    ['채널', channels ? channels === 1 ? '모노' : channels === 2 ? '스테레오' : `${channels}채널` : ''],
  ].filter(([, value]) => value);
  const trackNumber = positive(metadata.track_number), discNumber = positive(metadata.disc_number);
  const profileGenres = names(detail?.genres);
  return <div className="now-playing-details" ref={section} aria-label="현재 곡 정보">
    {artist && <section className="now-playing-detail-card now-playing-artist-card" aria-label="아티스트 소개">
      <div className="now-playing-detail-heading"><h3>아티스트 소개</h3><button className="now-playing-detail-open" disabled={!online} title={!online?'Core 연결 후 볼 수 있습니다.':undefined} onClick={() => openArtist(artist)} aria-label={`${artist.name} 상세정보 보기`}>상세정보<ArrowUpRight size={15} aria-hidden="true"/></button></div>
      <div className="now-playing-artist-summary">
        {detail?.cover_id && <Artwork assetId={detail.cover_id} label={`${artist?.name || detail.name} 관련 앨범 커버`} className="now-playing-artist-artwork"/>}
        <div className="now-playing-artist-names"><button className="now-playing-detail-name" disabled={!online} title={detail?.name || artist.name} onClick={() => openArtist(artist)}>{detail?.name || artist.name}</button>
          {detail && <p className="now-playing-detail-muted">{[['앨범', detail.albums], ['곡', detail.tracks]].filter(([, count]) => typeof count === 'number' && Number.isFinite(count)).map(([label, count]) => `${label} ${Number(count).toLocaleString()}개`).join(' · ')}</p>}
        </div>
      </div>
      {(detail?.info?.area || detail?.info?.country) && <p className="now-playing-detail-muted">{[text(detail.info.area), text(detail.info.country)].filter(Boolean).join(' · ')}</p>}
      {!!profileGenres.length && <p className="now-playing-detail-muted">{profileGenres.slice(0, 6).join(' · ')}</p>}
      {biography && <ArtistBiography key={requestKey} biography={biography}/>}
      {detail && !biography && <p className="now-playing-detail-status">등록된 아티스트 소개 없음</p>}
      {online && artistId && visibleKey === requestKey && !current && <p className="now-playing-detail-status" role="status">아티스트 정보 불러오는 중…</p>}
      {!online&&<p className="now-playing-detail-status">아티스트 상세정보는 Core 연결 후 볼 수 있습니다.</p>}
      {online && current?.failed && <p className="now-playing-detail-status">아티스트 상세정보를 불러오지 못했습니다.</p>}
    </section>}
    <section className="now-playing-detail-card" aria-label="크레딧">
      <div className="now-playing-detail-heading"><h3>참여자와 역할</h3><Users size={18} aria-hidden="true"/></div>
      {participants.length ? <ul className="now-playing-credits">{participants.map(credit => <li key={credit.id || credit.name}><button className="now-playing-detail-name" disabled={!online} title={credit.name} onClick={() => openArtist(credit)}>{credit.name}</button><span className="now-playing-detail-muted">{credit.roles.join(' · ')}</span></li>)}</ul> : <p className="now-playing-detail-muted">등록된 참여자 정보 없음</p>}
    </section>
    <section className="now-playing-detail-card" aria-label="앨범 정보">
      <div className="now-playing-detail-heading"><h3>앨범 정보</h3><Disc3 size={18} aria-hidden="true"/></div>
      {album ? openAlbum ? <button className="now-playing-detail-name now-playing-detail-album" onClick={openAlbum}><span>{album}</span><ArrowUpRight size={16} aria-hidden="true"/></button> : <p className="now-playing-detail-album">{album}</p> : <p className="now-playing-detail-muted">앨범 정보 없음</p>}
      {!!names(metadata.album_artist).length && <p className="now-playing-detail-muted">{names(metadata.album_artist).join(' · ')}</p>}
      <dl className="now-playing-detail-facts">
        {year && <div><dt>연도</dt><dd>{year}</dd></div>}
        {!!genre.length && <div><dt>장르</dt><dd>{genre.join(' · ')}</dd></div>}
        {trackNumber && <div><dt>트랙 번호</dt><dd>{trackNumber}</dd></div>}
        {discNumber && <div><dt>디스크</dt><dd>{discNumber}</dd></div>}
      </dl>
    </section>
    <section className="now-playing-detail-card" aria-label="오디오 정보">
      <div className="now-playing-detail-heading"><h3>오디오 정보</h3><AudioLines size={18} aria-hidden="true"/></div>
      {fileFacts.length ? <dl className="now-playing-detail-facts">{fileFacts.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl> : <p className="now-playing-detail-muted">오디오 정보 없음</p>}
    </section>
  </div>;
}
