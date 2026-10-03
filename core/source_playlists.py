"""Explicit, user-scoped imports from a registered OpenSubsonic playlist.

The source is read only. Preview and apply both resolve exact song IDs in the
selected source; no title or path guesses, credentials, or source response are
persisted. A Core playlist commit remains atomic and retryable.
"""
import hashlib
import json
import time
from uuid import UUID

from fastapi import Depends, HTTPException
from pydantic import BaseModel, ConfigDict, Field, SecretStr, field_validator
from sqlalchemy import select

from .models import FileAsset, PlaylistReceipt, RemoteAsset, RemoteSource
from .offline_playlists import PlaylistCommit, SourceOrigin
from .providers import NavidromeAdapter

MAX_PLAYLISTS = 1000
MAX_ENTRIES = 5000


class Credentials(BaseModel):
    model_config = ConfigDict(extra='forbid')
    source_id: UUID
    configured: bool = False
    username: str = Field(default='', max_length=200)
    password: SecretStr = Field(default=SecretStr(''), exclude=True)


class Selection(Credentials):
    external_id: str = Field(min_length=1, max_length=500)


class Copy(Selection):
    preview_revision: str = Field(pattern='^[0-9a-f]{64}$')
    skip_unmatched: bool = False
    playlist_id: UUID
    operation_id: UUID
    expected_version: int = Field(default=0, ge=0)
    name: str = Field(min_length=1, max_length=200)

    @field_validator('name')
    @classmethod
    def name_not_blank(cls, value):
        if not value.strip():
            raise ValueError('재생목록 이름을 입력하세요.')
        return value.strip()


def digest(value):
    return hashlib.sha256(json.dumps(value, ensure_ascii=False, sort_keys=True,
        separators=(',', ':')).encode()).hexdigest()


def mapped(db, source_id, external_ids):
    if not external_ids:
        return {}
    return {external_id: (asset_id, status) for external_id, asset_id, status in db.execute(
        select(RemoteAsset.external_id, FileAsset.id, FileAsset.status)
        .join(FileAsset, FileAsset.id == RemoteAsset.asset_id)
        .where(RemoteAsset.source_id == source_id, FileAsset.library_id == source_id,
               RemoteAsset.external_id.in_(set(external_ids))))}


def preview_from_source(db, body, source, username):
    if not isinstance(source, dict) or source.get('id') != body.external_id:
        raise ValueError('원본 재생목록 응답을 확인할 수 없습니다.')
    entries = source.get('entry', [])
    if not isinstance(entries, list) or len(entries) > MAX_ENTRIES:
        raise ValueError('원본 재생목록은 최대 5,000곡까지 가져올 수 있습니다.')
    declared = source.get('songCount')
    if isinstance(declared, int) and not isinstance(declared, bool) and declared != len(entries):
        raise ValueError('원본 재생목록의 곡 수와 항목 수가 다릅니다. 다시 확인하세요.')
    external_ids = []
    for item in entries:
        external_id = item.get('id') if isinstance(item, dict) else None
        if not isinstance(external_id, str) or not 1 <= len(external_id) <= 500:
            raise ValueError('원본 재생목록에 잘못된 곡 ID가 있습니다.')
        external_ids.append(external_id)
    source_id = str(body.source_id)
    assets = mapped(db, source_id, external_ids)
    rows = []
    for position, (item, external_id) in enumerate(zip(entries, external_ids, strict=True), 1):
        result = assets.get(external_id)
        rows.append({'position': position, 'external_id': external_id,
                     'title': str(item.get('title') or '')[:500],
                     'asset_id': result[0] if result else None,
                     'status': 'missing' if result is None else
                               'unavailable' if result[1] != 'available' else 'matched'})
    name = str(source.get('name') or 'Navidrome 재생목록')[:200]
    revision = digest([source_id, body.external_id, username, name,
                       [(row['external_id'], row['asset_id'], row['status']) for row in rows]])
    return {'source_id': source_id, 'external_id': body.external_id, 'name': name,
            'revision': revision, 'total': len(rows),
            'matched': sum(row['asset_id'] is not None for row in rows),
            'missing': sum(row['asset_id'] is None for row in rows),
            'unavailable': sum(row['status'] == 'unavailable' for row in rows), 'rows': rows}


def connection(db, actor, body, sources, allowed_ids):
    source_id = str(body.source_id)
    if source_id not in allowed_ids(db, actor):
        raise HTTPException(403, '음악 저장소 접근 권한이 없습니다.')
    source = db.get(RemoteSource, source_id)
    if source is None:
        raise HTTPException(404, '등록된 원격 음악 저장소를 찾을 수 없습니다.')
    registered = sources.adapter(source)  # Checks enabled state and stored credential integrity.
    if body.configured:
        if not actor.admin:
            raise HTTPException(403, '저장소에 등록한 계정은 관리자만 사용할 수 있습니다.')
        return registered, source.username
    username, password = body.username.strip(), body.password.get_secret_value()
    if not username or not password:
        raise HTTPException(400, 'Navidrome 계정을 입력하세요.')
    return NavidromeAdapter(source.url, username, password, transport=sources.transport), username


def install_source_playlist_routes(app, auth, session, allowed_ids, sources, commit_playlist):

    def make_preview(db, body, adapter, username):
        source = adapter.playlist(body.external_id, deadline=time.monotonic() + 30)
        return preview_from_source(db, body, source, username)

    @app.post('/api/source-playlists/list')
    def list_playlists(body: Credentials, actor=Depends(auth), db=Depends(session)):
        adapter, _ = connection(db, actor, body, sources, allowed_ids)
        items = adapter.playlists(deadline=time.monotonic() + 30)
        if not isinstance(items, list) or len(items) > MAX_PLAYLISTS:
            raise ValueError('원본 재생목록은 한 번에 최대 1,000개까지 표시합니다.')
        result = []
        for item in items:
            if not isinstance(item, dict) or not isinstance(item.get('id'), str) or not 1 <= len(item['id']) <= 500:
                raise ValueError('원본 재생목록 목록 응답이 올바르지 않습니다.')
            result.append({'id': item['id'], 'name': str(item.get('name') or '')[:200],
                           'song_count': item.get('songCount') if isinstance(item.get('songCount'), int) else None,
                           'owner': str(item.get('owner') or '')[:200],
                           'readonly': bool(item.get('readonly'))})
        return result

    @app.post('/api/source-playlists/preview')
    def preview(body: Selection, actor=Depends(auth), db=Depends(session)):
        adapter, username = connection(db, actor, body, sources, allowed_ids)
        return make_preview(db, body, adapter, username)

    @app.post('/api/source-playlists/copy')
    def copy(body: Copy, actor=Depends(auth), db=Depends(session)):
        adapter, username = connection(db, actor, body, sources, allowed_ids)
        origin = SourceOrigin(source_id=body.source_id, external_id=body.external_id,
                              preview_revision=body.preview_revision, skip_unmatched=body.skip_unmatched)
        old = db.get(PlaylistReceipt, (actor.user_id, str(body.operation_id)))
        if old:
            if not isinstance(old.result, dict) or not isinstance(old.result.get('entries'), list):
                raise HTTPException(409, '같은 변경 ID가 다른 작업에 사용됐습니다.')
            entries = old.result['entries']
        else:
            current = make_preview(db, body, adapter, username)
            if current['revision'] != body.preview_revision:
                raise HTTPException(409, '원본 목록 또는 Core 곡 연결이 바뀌었습니다. 다시 미리 보세요.')
            if current['missing'] and not body.skip_unmatched:
                raise HTTPException(422, '연결되지 않은 곡을 제외할지 확인하세요.')
            entries = [row['asset_id'] for row in current['rows'] if row['asset_id'] is not None]
        change = PlaylistCommit(operation_id=body.operation_id, user_id=actor.user_id,
                                expected_version=body.expected_version, name=body.name,
                                kind='STATIC', entries=entries, origin=origin)
        return commit_playlist(body.playlist_id, change, actor, db)
