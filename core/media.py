"""Short-lived media URLs keep API credentials out of audio element URLs."""
import base64
import hashlib
import hmac
import json
import time
import stat
from pathlib import Path

from fastapi import HTTPException

from .models import ApiToken, FileAsset, Library, PlaybackSession, RemoteAsset, RemoteSource
from .scanner import root_identity
from . import prepared
from sqlalchemy import select


def issue_ticket(secret: str, asset_id: str, token_digest: str, ttl=21600, playback=None, revision=None, stream=None):
    claims = {"asset": asset_id, "auth": token_digest, "expires": int(time.time()) + ttl}
    if playback is not None:
        claims["playback"] = playback
    if revision is not None:
        claims['revision'] = revision
    if stream is not None:
        claims['stream'] = stream
    payload = base64.urlsafe_b64encode(json.dumps(claims, separators=(",", ":")).encode()).decode().rstrip("=")
    signature = hmac.new(secret.encode(), payload.encode(), hashlib.sha256).hexdigest()
    return f"{payload}.{signature}"


def resolve_ticket(secret: str, ticket: str, asset_id: str, db, *, with_claims=False, sources=None):
    try:
        if len(ticket) > 2048:
            raise ValueError()
        payload, signature = ticket.split(".")
        expected = hmac.new(secret.encode(), payload.encode(), hashlib.sha256).hexdigest()
        if not hmac.compare_digest(expected, signature):
            raise ValueError()
        claims = json.loads(base64.urlsafe_b64decode(payload + "=" * (-len(payload) % 4)))
        if claims["asset"] != asset_id or claims["expires"] <= time.time():
            raise ValueError()
    except (ValueError, KeyError, TypeError):
        raise HTTPException(401, "재생 링크가 만료됐습니다. 곡을 다시 선택하세요.") from None
    asset = db.get(FileAsset, asset_id)
    if asset is None:
        raise HTTPException(404, "곡을 찾을 수 없습니다.")
    if not hmac.compare_digest(claims["auth"], hashlib.sha256(secret.encode()).hexdigest()):
        actor = db.scalar(select(ApiToken).where(ApiToken.digest == claims["auth"], ApiToken.revoked.is_(False)))
        if actor is None or asset.library_id not in actor.library_ids:
            raise HTTPException(403, "이 재생 링크의 접근 권한이 없습니다.")
    binding = claims.get("playback")
    if binding is not None:
        row = db.get(PlaybackSession, binding.get("session"))
        current = next((entry for entry in row.queue if entry["id"] == row.current_entry_id), None) if row else None
        active = bool(row and row.playback_id == binding.get('playback') and current and current['asset_id'] == asset_id)
        pending = bool(prepared.matches(row, binding, time.time()) and any(
            entry['id'] == binding.get('entry') and entry['asset_id'] == asset_id for entry in row.queue))
        if (row is None or not row.lease_digest or not row.lease_until or row.lease_until <= time.time() or
                row.output_generation != binding.get("generation") or not (active or pending)):
            raise HTTPException(409, "재생 출력이나 현재 곡이 변경됐습니다.")
    path = resolve_playable(asset, db, sources) if sources is not None else resolve_asset(asset, db)
    if 'revision' in claims:
        if claims['revision'] != media_revision(asset, db):
            raise HTTPException(409, '원본 버전이 바뀌었습니다. 스캔 후 곡을 다시 선택하세요.')
        if isinstance(path, Path):
            stat = path.stat()
            if (str(stat.st_size), str(stat.st_mtime_ns)) != (asset.size, asset.mtime_ns):
                raise HTTPException(409, '원본 버전이 바뀌었습니다. 스캔 후 곡을 다시 선택하세요.')
    return (path, claims) if with_claims else path


def media_revision(asset, db):
    remote = db.get(RemoteAsset, asset.id)
    return remote.revision if remote else asset.content_hash


def resolve_playable(asset, db, sources):
    remote = db.get(RemoteAsset, asset.id)
    if remote is None:
        from .offline import checked_original
        return checked_original(asset, db)
    library = db.get(Library, asset.library_id)
    source = db.get(RemoteSource, remote.source_id)
    if asset.status != 'available' or library.status in {'unavailable', 'not_scanned'}:
        raise HTTPException(409, '음악 저장소 목록을 갱신하세요.')
    from .remote_media import RemoteMedia
    return RemoteMedia(sources.adapter(source), remote.external_id, remote.revision,
                       int(asset.size), asset.tags.get('codec', ''))


def resolve_asset(asset: FileAsset, db) -> Path:
    library = db.get(Library, asset.library_id)
    if library.root.startswith('navidrome:'):
        raise HTTPException(409, '원격 저장소의 오프라인 원본 검증은 아직 지원하지 않습니다.')
    if asset.status != "available" or library.status in {"unavailable", "not_scanned"}:
        raise HTTPException(409, "음악 파일 연결을 확인하세요.")
    try:
        root = Path(library.root).resolve(strict=True)
        if root_identity(root) != library.root_identity:
            raise OSError()
        relative = Path(asset.relative_path)
        if relative.is_absolute() or '..' in relative.parts or not relative.parts:
            raise OSError()
        path = root
        # Check each component once, without a second resolve/stat traversal.
        # lstat rejects links even when they target another file inside the root.
        for index, part in enumerate(relative.parts):
            path = path / part
            mode = path.lstat().st_mode
            if stat.S_ISLNK(mode) or (not stat.S_ISDIR(mode) if index < len(relative.parts)-1 else not stat.S_ISREG(mode)):
                raise OSError()
        return path
    except (OSError, ValueError):
        raise HTTPException(409, "원본 폴더 또는 파일에 접근할 수 없습니다. 다시 스캔하세요.") from None
