"""Read-only indexing, conservative move detection and incomplete-scan protection."""
import hashlib
import os
import re
import threading
import time
import stat
from functools import lru_cache
from collections import Counter, defaultdict
from pathlib import Path

import mutagen
from sqlalchemy import select

from .album_groups import (EDITION_GROUP_PREFIX, lock_album_library, manual_album_edition_anchor,
                           musicbrainz_release_id, protect_existing_album)
from .models import FileAsset, Library, Recording, Release, ReleaseTrack, now
from .rules import normalize
from .scan_failures import ScanFailure, ScanFailureCode, scan_failure_code

EXTENSIONS = {".flac", ".mp3", ".m4a", ".mp4", ".ogg", ".opus", ".wav", ".aif", ".aiff", ".ape", ".wv"}
RELEASE_ID_KEYS = {
    "musicbrainz_albumid", "musicbrainz album id", "txxx:musicbrainz album id",
    "----:com.apple.itunes:musicbrainz album id", "----:com.apple.itunes:musicbrainz_albumid",
}
_locks: dict[str, threading.Lock] = {}
_lock_guard = threading.Lock()


@lru_cache(maxsize=2)
def parsed_mounts(snapshot: str):
    """Reuse parsing only for identical kernel snapshots; never cache identity.

    Reading mountinfo and root stat still happens on every access, so an
    unmount/remount is observed immediately. Avoid rebuilding Path objects for
    every mounted filesystem on every thumbnail cache hit.
    """
    import re
    def unescape(value):
        return re.sub(r'\\([0-7]{3})', lambda m: chr(int(m[1], 8)), value)
    entries=[]
    for line in snapshot.splitlines():
        left,right=line.split(' - ',1)
        fields,source=left.split(),right.split()
        parts=Path(unescape(fields[4])).parts
        entries.append((parts,(len(parts),fields[3],source[0],unescape(source[1]))))
    return tuple(entries)


def root_identity(path: Path):
    info = path.stat()
    if not stat.S_ISDIR(info.st_mode):
        raise ValueError("음악 폴더가 아닙니다.")
    mounts = Path('/proc/self/mountinfo')
    if mounts.exists():
        # Device numbers may change after reboot. Root stat and mount snapshot
        # remain fresh; only parsing unchanged text is shared between requests.
        parts=path.parts
        candidates=[identity for prefix,identity in parsed_mounts(mounts.read_text())
                    if parts[:len(prefix)]==prefix]
        if candidates:
            identity=f'{max(candidates)}:{info.st_ino}'
            return hashlib.sha256(identity.encode()).hexdigest()
    return f"{info.st_dev}:{info.st_ino}"


def text_values(value):
    if hasattr(value, "text"):
        value = value.text
    if not isinstance(value, (list, tuple)):
        value = [value]
    result = []
    for v in value:
        # MP4 freeform ARTISTS/MBID fields are UTF-8 byte values in Mutagen.
        if isinstance(v, bytes):
            try: v = v.decode('utf-8').rstrip('\x00')
            except UnicodeDecodeError: continue
        if isinstance(v, (str, int, float, mutagen.id3.ID3TimeStamp)): result.append(str(v)[:8192])
    return result


def extract(path: Path):
    audio = mutagen.File(path)
    if audio is None or not getattr(audio, "info", None):
        raise ValueError("지원되는 오디오 정보를 읽을 수 없습니다.")
    raw = {}
    for key, value in (audio.tags or {}).items():
        if str(key).upper().startswith("APIC") or str(key).lower() in {"covr", "metadata_block_picture"}:
            continue
        values = text_values(value)
        if values:
            raw[str(key)] = values
    lookup = {normalize(key): values for key, values in raw.items()}
    def get(*keys):
        for key in keys:
            if normalize(key) in lookup:
                return lookup[normalize(key)]
        return []
    def first(*keys):
        return next(iter(get(*keys)), None)
    def number(value, integer=False):
        try:
            return int(str(value).split('/')[0]) if integer else float(value)
        except (TypeError, ValueError):
            return None
    year = first("date", "year", "TDRC", "TYER", "©day")
    info = audio.info
    tags = {
        "title": first("title", "TIT2", "©nam") or path.stem,
        "album": first("album", "TALB", "©alb") or path.parent.name,
        "artist": get("artist", "TPE1", "©ART"),
        "album_artist": get("albumartist", "album artist", "TPE2", "aART"),
        "genre": get("genre", "TCON", "©gen"),
        "composer": get("composer", "TCOM", "©wrt"),
        "label": get("label", "organization", "TPUB"),
        "year": number(str(year)[:4], True) if year else None,
        "track_number": number(first("tracknumber", "TRCK"), True),
        "disc_number": number(first("discnumber", "TPOS"), True),
        "bpm": number(first("bpm", "TBPM")),
        "duration": round(float(info.length), 3),
        "sample_rate": getattr(info, "sample_rate", None),
        "bit_depth": getattr(info, "bits_per_sample", None),
        "channels": getattr(info, "channels", None),
        "bitrate": getattr(info, "bitrate", None),
        "codec": path.suffix[1:].upper(),
        "musicbrainz_recording_id": get("musicbrainz_trackid", "TXXX:MusicBrainz Track Id"),
        "musicbrainz_release_id": sorted(v for key, values in raw.items()
                                        if normalize(key) in RELEASE_ID_KEYS for v in values),
        "isrc": get("isrc", "TSRC"),
        "replaygain_track_gain": first("replaygain_track_gain", "TXXX:replaygain_track_gain"),
        "replaygain_album_gain": first("replaygain_album_gain", "TXXX:replaygain_album_gain"),
        "has_embedded_art": bool(getattr(audio, "pictures", []) or any(str(k).upper().startswith("APIC") or k == "covr" for k in (audio.tags or {}))),
    }
    for key in ("r128_track_gain", "r128_album_gain"):
        values = get(key)
        if len(values) == 1 and len(values[0]) <= 6 and re.fullmatch(r"[+-]?[0-9]+", values[0]):
            gain = int(values[0])
            if -32768 <= gain <= 32767:
                tags[key] = gain
    return tags, raw


def hash_file(path: Path):
    with path.open("rb") as handle:
        return hashlib.file_digest(handle, "sha256").hexdigest()


def scan(factory, library_id: str, progress=None, retry_fence=None):
    with _lock_guard:
        lock = _locks.setdefault(library_id, threading.Lock())
    if not lock.acquire(blocking=False):
        raise ValueError("이 라이브러리는 이미 스캔 중입니다.")
    try:
        return _scan(factory, library_id, progress, retry_fence)
    finally:
        lock.release()


def album_group_key(relative, tags):
    """Use the named album folder for nested discs/weeks; keep other copies scoped."""
    scope = album_scope_key(relative, tags['album'])
    edition = musicbrainz_release_id(tags.get('musicbrainz_release_id'))
    if edition is None:
        return scope
    prefix = EDITION_GROUP_PREFIX + edition.replace('-', '') + ':'
    return prefix + scope[:64-len(prefix)]


def album_scope_key(relative, title):
    parent = Path(relative).parent
    album = normalize(title)
    for folder in (parent, *parent.parents):
        if folder.name and album and normalize(folder.name) == album:
            parent = folder
            break
    return hashlib.sha256(f"{parent.as_posix()}\n{title}".encode()).hexdigest()


def _scan(factory, library_id, progress=None, retry_fence=None):
    from .scan_staging import ScanStaging
    with factory() as db, ScanStaging() as parsed:
        library = db.get(Library, library_id)
        if library is None:
            raise ValueError("라이브러리를 찾을 수 없습니다.")
        if retry_fence is not None:
            retry_fence(db)
        previous_status = library.status
        library_snapshot = (library.root, library.root_identity, library.catalog_revision)
        root = Path(library.root)
        report = {"started_at": now(), "added": 0, "updated": 0, "moved": 0, "missing": 0, "unchanged": 0, "errors": []}
        # An unchanged-file pass needs file identity, not all embedded tag payloads.
        from sqlalchemy.orm import load_only
        existing = {a.relative_path: a for a in db.scalars(select(FileAsset).options(load_only(
            FileAsset.id, FileAsset.relative_path, FileAsset.size, FileAsset.mtime_ns,
            FileAsset.content_hash, FileAsset.status)).where(FileAsset.library_id == library_id))}
        seen = set()
        last_progress = 0.0
        read_bytes = 0
        def notify(stage, force=False):
            nonlocal last_progress
            if progress and (force or time.monotonic() - last_progress >= 5):
                progress({"stage": stage, "files_seen": len(seen), "files_read": len(parsed),
                          "bytes_read": read_bytes, "unchanged": report["unchanged"], "error_count": len(report["errors"])})
                last_progress = time.monotonic()
        notify("reading", True)
        try:
            if root_identity(root) != library.root_identity:
                raise ScanFailure(ScanFailureCode.SOURCE_CHANGED, "라이브러리 루트의 장치 식별 정보가 바뀌었습니다. 마운트를 확인하세요.")
            def walk_error(error):
                raise error
            for directory, dirs, files in os.walk(root, followlinks=False, onerror=walk_error):
                dirs[:] = sorted(d for d in dirs if not (Path(directory) / d).is_symlink())
                for filename in sorted(files):
                    notify("reading")
                    path = Path(directory) / filename
                    if path.suffix.lower() not in EXTENSIONS or path.is_symlink():
                        continue
                    if not path.resolve().is_relative_to(root):
                        raise OSError("음악 폴더 밖을 가리키는 파일을 발견했습니다.")
                    relative = path.relative_to(root).as_posix()
                    seen.add(relative)
                    before = path.stat()
                    old = existing.get(relative)
                    if old and old.size == str(before.st_size) and old.mtime_ns == str(before.st_mtime_ns):
                        report["unchanged"] += 1
                        continue
                    try:
                        tags, raw = extract(path)
                        digest = hash_file(path)
                        after = path.stat()
                        if (before.st_size, before.st_mtime_ns) != (after.st_size, after.st_mtime_ns):
                            raise OSError("스캔 중 파일이 변경됐습니다. 다시 스캔하세요.")
                        parsed[relative] = (before, tags, raw, digest)
                        read_bytes += before.st_size
                    except Exception as error:
                        report["errors"].append({"path": relative, "message": type(error).__name__})
            if root_identity(root) != library.root_identity:
                raise ScanFailure(ScanFailureCode.SOURCE_CHANGED, "스캔 도중 라이브러리 루트가 바뀌었습니다.")
            if existing and not seen:
                raise OSError("기존 라이브러리가 비어 있습니다. NAS 연결을 확인하세요. 누락 판정은 보류했습니다.")
        except (OSError, ValueError) as error:
            if retry_fence is not None:
                if not lock_album_library(db, library_id):
                    raise ScanFailure(ScanFailureCode.SOURCE_CHANGED, "라이브러리를 찾을 수 없습니다.")
                retry_fence(db)
            library.status = "unavailable"
            report["status"] = "unavailable"
            code = scan_failure_code(error)
            if code == ScanFailureCode.INTERNAL:
                code = ScanFailureCode.STORAGE_UNAVAILABLE
            report["message"] = "음악 폴더의 연결 또는 접근 권한을 확인하세요. 누락 판정은 보류했습니다."
            report["failure"] = {"code": code}
            library.scan_report = report
            if previous_status != library.status:
                from .queue_revision import catalog_changed
                catalog_changed(db)
            db.commit()
            return report

        notify("indexing", True)
        if not lock_album_library(db, library_id):
            raise ValueError("라이브러리를 찾을 수 없습니다.")
        if retry_fence is not None:
            retry_fence(db)
        db.refresh(library)
        if library_snapshot != (library.root, library.root_identity, library.catalog_revision):
            raise ScanFailure(ScanFailureCode.SOURCE_CHANGED, "라이브러리 설정 또는 카탈로그가 변경됐습니다. 스캔을 다시 실행하세요.")
        missing_by_hash = defaultdict(list)
        for relative, asset in existing.items():
            if relative not in seen:
                missing_by_hash[asset.content_hash].append(asset)
        new_hash_counts = Counter(data[3] for relative, data in parsed.items() if relative not in existing)
        moved_ids = set()
        protected_albums = {}
        for relative, (stat, tags, raw, digest) in parsed.items():
            asset = existing.get(relative)
            moved = False
            if asset is None and len(missing_by_hash[digest]) == 1 and new_hash_counts[digest] == 1:
                asset = missing_by_hash[digest][0]
                moved_ids.add(asset.id)
                moved = True
            track = None
            if asset is not None:
                old_title = (asset.tags or {}).get('album')
                if (old_title and album_scope_key(asset.relative_path, old_title)
                        != album_scope_key(relative, tags['album'])):
                    track = db.get(ReleaseTrack, asset.release_track_id)
                    if track.release_id not in protected_albums:
                        protected_albums[track.release_id] = protect_existing_album(db, track.release_id)
                    if protected_albums[track.release_id]:
                        track = None
            release = None
            if asset is None and (edition := musicbrainz_release_id(tags.get('musicbrainz_release_id'))):
                anchor = manual_album_edition_anchor(album_scope_key(relative, tags['album']), edition)
                candidates = list(db.scalars(select(Release).where(
                    Release.library_id == library_id,
                    Release.grouping_key.between(anchor + '0'*13, anchor + 'f'*13),
                    Release.grouping_key.startswith(anchor, autoescape=True)).limit(2)))
                if len(candidates) == 1:
                    release = candidates[0]
            if release is None and (asset is None or track is not None):
                key = album_group_key(relative, tags)
                release = db.scalar(select(Release).where(Release.library_id == library_id, Release.grouping_key == key))
                if release is None:
                    release = Release(library_id=library_id, grouping_key=key, title=tags["album"])
                    db.add(release)
                    db.flush()
            if asset is None:
                recording = Recording()
                db.add(recording)
                db.flush()
                track = ReleaseTrack(release_id=release.id, recording_id=recording.id)
                db.add(track)
                db.flush()
                asset = FileAsset(library_id=library_id, release_track_id=track.id)
                db.add(asset)
                report["added"] += 1
            else:
                report["moved" if moved else "updated"] += 1
                if track is not None:
                    track.release_id = release.id
            asset.relative_path = relative
            asset.size, asset.mtime_ns = str(stat.st_size), str(stat.st_mtime_ns)
            asset.content_hash, asset.tags, asset.raw_tags = digest, tags, raw
            asset.status = "available"
            asset.search_text = normalize(" ".join(str(v) for v in tags.values()) + " " + relative)
            db.flush()
            from .artists import index_asset
            index_asset(db, asset)
            # Existing assets remain in the move/availability map. Release the
            # payload after flushing instead of retaining tags for the full scan.
            db.flush()
            db.expire(asset, ['tags', 'raw_tags', 'search_text'])
        for relative, asset in existing.items():
            if asset.id in moved_ids:
                continue
            if relative in seen and not any(e["path"] == relative for e in report["errors"]):
                asset.status = "available"
            elif relative not in seen and not report["errors"]:
                asset.status = "missing"
                report["missing"] += 1
        report["status"] = "partial" if report["errors"] else "complete"
        if not report['errors']:
            prior=library.scan_report or {}
            pending=prior.get('album_groups') or {}
            if (previous_status!='complete' or prior.get('album_group_version')!=1 or
                    any(report[k] for k in ('added','updated','moved','missing')) or
                    pending.get('deferred') or pending.get('conflicts')):
                from .album_groups import reconcile as reconcile_albums
                report['album_groups'] = reconcile_albums(db, library_id)
            else:
                report['album_groups'] = {'merged':0,'duplicates':0,'deferred':0,'conflicts':0,'skipped_unchanged':True}
            report['album_group_version']=1
        report["finished_at"] = now()
        from .artists import reconcile
        report['artist_identity_updates'] = reconcile(db)
        library.status = report["status"]
        library.last_scan, library.scan_report = report["finished_at"], report
        if previous_status != library.status or any(report[k] for k in ("added", "updated", "moved", "missing")):
            from .queue_revision import catalog_changed
            catalog_changed(db)
        db.commit()
        return report
