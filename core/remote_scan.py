"""Index remote metadata atomically; never turn a partial response into deletion."""
import hashlib
import json
import math
import time

from sqlalchemy import select

from . import artists
from .album_groups import lock_album_library
from .models import FileAsset, Library, Recording, Release, ReleaseTrack, RemoteAsset, RemoteSource, now
from .queue_revision import catalog_changed
from .rules import normalize
from .scanner import _lock_guard, _locks
from .scan_failures import ScanFailure, ScanFailureCode, ScanHTTPFailure
import threading


def text(value, default=''):
    return value[:8192] if isinstance(value, str) else default


def number(value):
    return value if type(value) in (int, float) and math.isfinite(value) and value >= 0 else None


def metadata(song):
    if not isinstance(song, dict) or not isinstance(song.get('id'), str) or not 1 <= len(song['id']) <= 500:
        raise ScanFailure(ScanFailureCode.INVALID_FORMAT, '서버가 유효하지 않은 곡 ID를 반환했습니다.')
    if song.get('isDir') or song.get('isVideo'):
        return None
    def names(plural, singular):
        items = song.get(plural)
        if isinstance(items, list):
            values = [text(v.get('name')) for v in items[:100] if isinstance(v, dict) and text(v.get('name'))]
            if values:
                return values
        value = text(song.get(singular))
        return [value] if value else []
    tags = {'title': text(song.get('title'), song['id']), 'album': text(song.get('album'), '알 수 없는 앨범'),
            'artist': names('artists', 'artist'), 'album_artist': names('albumArtists', 'albumArtist'),
            'genre': names('genres', 'genre'), 'composer': [], 'label': [],
            'codec': text(song.get('suffix')).upper(), 'duration': number(song.get('duration')),
            'sample_rate': number(song.get('samplingRate')), 'channels': number(song.get('channelCount')),
            'bit_depth': number(song.get('bitDepth')), 'bitrate': (number(song.get('bitRate')) or 0) * 1000,
            'year': number(song.get('year')), 'track_number': number(song.get('track')),
            'disc_number': number(song.get('discNumber')), 'musicbrainz_recording_id': [],
            'musicbrainz_release_id': [], 'has_embedded_art': bool(song.get('coverArt'))}
    raw = {'ARTISTS': tags['artist'], 'ALBUMARTISTS': tags['album_artist']}
    for field, key in [('artists', 'musicbrainz_artistid'), ('albumArtists', 'musicbrainz_albumartistid')]:
        items = song.get(field)
        if isinstance(items, list) and items and all(isinstance(v, dict) and text(v.get('musicBrainzId')) for v in items):
            raw[key] = [v['musicBrainzId'] for v in items]
    # Preserve source metadata separately, including provenance and timestamps.
    # API state (stars/counts) is NOT copied into shared tags or public raw tags.
    public = {k: v for k, v in song.items() if k not in {'starred', 'userRating', 'averageRating', 'playCount', 'played', 'bookmarkPosition'}}
    raw['opensubsonic'] = public
    return tags, raw


def scan_remote(sources, factory, library_id, progress=None, retry_fence=None):
    with _lock_guard:
        lock = _locks.setdefault(library_id, threading.Lock())
    if not lock.acquire(blocking=False):
        raise ValueError('이 저장소는 이미 갱신 중입니다.')
    try:
        return _scan(sources, factory, library_id, progress, retry_fence)
    finally:
        lock.release()


def _scan(sources, factory, library_id, progress, retry_fence=None):
    with factory() as db:
        source = db.get(RemoteSource, library_id)
        if source is None:
            raise ValueError('원격 저장소를 찾을 수 없습니다.')
        if retry_fence is not None:
            retry_fence(db)
        provider = sources.adapter(source)
        generation = source.generation
    # Fetch first, outside the write transaction. A failed final page cannot mark
    # previously indexed tracks missing. The response has a total deadline/cap.
    songs, total_bytes = [], 0
    for song in provider.songs(deadline=time.monotonic() + 600, max_songs=100000):
        value = metadata(song)
        if value is None:
            continue
        total_bytes += len(json.dumps(song, ensure_ascii=False).encode())
        if total_bytes > 128 * 1024 * 1024:
            raise ScanFailure(ScanFailureCode.INVALID_FORMAT, '원격 음악 목록이 128 MiB 한도를 초과했습니다.')
        songs.append((song, *value))
        if progress and len(songs) % 500 == 0:
            progress({'stage': 'reading', 'files_seen': len(songs), 'bytes_read': total_bytes})
    if progress:
        progress({'stage': 'indexing', 'files_seen': len(songs), 'bytes_read': total_bytes})
    with factory() as db:
        if retry_fence is not None:
            if not lock_album_library(db, library_id):
                raise ScanHTTPFailure(ScanFailureCode.SOURCE_CHANGED, 409, '저장소를 찾을 수 없습니다.')
            retry_fence(db)
        source = db.get(RemoteSource, library_id)
        if source is None or not source.enabled or generation != source.generation:
            raise ScanHTTPFailure(ScanFailureCode.SOURCE_CHANGED, 409, '저장소 설정이 변경됐습니다. 목록을 다시 갱신하세요.')
        library = db.get(Library, library_id)
        existing = {remote.external_id: (asset, remote) for asset, remote in db.execute(
            select(FileAsset, RemoteAsset).join(RemoteAsset).where(RemoteAsset.source_id == library_id))}
        releases = {r.grouping_key: r for r in db.scalars(select(Release).where(Release.library_id == library_id))}
        report = {'started_at': now(), 'added': 0, 'updated': 0, 'unchanged': 0, 'missing': 0, 'errors': []}
        seen = set()
        for song, tags, raw in songs:
            external_id = song['id']
            seen.add(external_id)
            key = hashlib.sha256(('album:' + text(song.get('albumId'), 'song:' + external_id)).encode()).hexdigest()
            release = releases.get(key)
            if release is None:
                release = Release(library_id=library_id, grouping_key=key, title=tags['album'])
                db.add(release)
                db.flush()
                releases[key] = release
            release.title = tags['album']
            # This is a metadata revision, NEVER an original-file checksum.
            revision = hashlib.sha256(json.dumps([library_id, external_id, raw], sort_keys=True, ensure_ascii=False).encode()).hexdigest()
            old = existing.get(external_id)
            if old and old[1].revision == revision and old[0].status == 'available':
                report['unchanged'] += 1
                continue
            if old:
                asset, remote = old
                db.get(ReleaseTrack, asset.release_track_id).release_id = release.id
                report['updated'] += 1
            else:
                recording = Recording()
                db.add(recording)
                db.flush()
                track = ReleaseTrack(release_id=release.id, recording_id=recording.id)
                db.add(track)
                db.flush()
                asset = FileAsset(library_id=library_id, release_track_id=track.id)
                db.add(asset)
                remote = None
                report['added'] += 1
            asset.relative_path = external_id
            asset.size = str(int(number(song.get('size')) or 0))
            asset.mtime_ns, asset.content_hash = '0', ''
            asset.status, asset.tags, asset.raw_tags = 'available', tags, raw
            asset.search_text = normalize(' '.join(str(v) for v in tags.values()))
            db.flush()
            if remote is None:
                remote = RemoteAsset(asset_id=asset.id, source_id=library_id, external_id=external_id)
                db.add(remote)
            remote.revision = revision
            remote.cover_id = text(song.get('coverArt')) or None
            artists.index_asset(db, asset)
        for external_id, (asset, _) in existing.items():
            if external_id not in seen and asset.status != 'missing':
                asset.status = 'missing'
                report['missing'] += 1
        report.update(status='complete', finished_at=now())
        library.status, library.last_scan, library.scan_report = 'complete', report['finished_at'], report
        if any(report[k] for k in ('added', 'updated', 'missing')):
            catalog_changed(db)
        db.commit()
        return report
