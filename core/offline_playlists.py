"""Atomic, retryable playlist documents from durable device drafts."""
import hashlib
import json
from uuid import UUID
from typing import Literal

from fastapi import Depends, HTTPException
from pydantic import BaseModel, ConfigDict, Field, field_validator, model_validator
from sqlalchemy import select, update
from sqlalchemy.exc import IntegrityError

from .models import FileAsset, Playlist, PlaylistReceipt
from .rules import Rule, validate_tree


class SourceOrigin(BaseModel):
    model_config = ConfigDict(extra='forbid')
    source_id: UUID
    external_id: str = Field(min_length=1, max_length=500)
    preview_revision: str = Field(pattern='^[0-9a-f]{64}$')
    skip_unmatched: bool


class PlaylistCommit(BaseModel):
    model_config = ConfigDict(extra='forbid')
    operation_id: UUID
    user_id: str = Field(min_length=1, max_length=100)
    expected_version: int = Field(ge=0)
    name: str = Field(min_length=1, max_length=200)
    entries: list[UUID] = Field(default_factory=list, max_length=5000)
    kind: Literal['STATIC', 'SMART'] = 'STATIC'
    rule: Rule | None = None
    sort_by: Literal['title', 'artist', 'album', 'year', 'added_at', 'play_count', 'total_play_count'] | None = None
    limit: int | None = Field(default=None, ge=1, le=5000)
    origin: SourceOrigin | None = None

    @model_validator(mode='after')
    def definition(self):
        if self.kind == 'SMART':
            if self.rule is None or self.entries:
                raise ValueError('스마트 목록에는 규칙이 필요하며 고정 곡 순서를 넣을 수 없습니다.')
            validate_tree(self.rule)
            self.sort_by = self.sort_by or 'title'
            self.limit = self.limit if self.limit is not None else 500
        elif self.rule is not None or self.sort_by is not None or self.limit is not None:
            raise ValueError('일반 목록에는 스마트 규칙·정렬·제한을 넣을 수 없습니다.')
        return self

    @field_validator('name')
    @classmethod
    def name_not_blank(cls, value):
        if not value.strip():
            raise ValueError('목록 이름을 입력하세요.')
        return value.strip()


def install_offline_playlist_routes(app, auth, session, allowed_ids, playlist_data):
    @app.post('/api/offline/playlists/{playlist_id}/commit')
    def commit(playlist_id: UUID, body: PlaylistCommit, actor=Depends(auth), db=Depends(session)):
        ident = str(playlist_id)
        if body.user_id != actor.user_id:
            raise HTTPException(403, '편집본의 계정과 현재 계정이 다릅니다.')
        entries = [str(value) for value in body.entries]
        # One bounded permission query, including missing originals: editing must not drop them.
        permitted = set(db.scalars(select(FileAsset.id).where(FileAsset.id.in_(set(entries)),
            FileAsset.library_id.in_(allowed_ids(db, actor))))) if entries else set()
        if set(entries) - permitted:
            raise HTTPException(404, '곡을 찾을 수 없습니다.')
        payload = body.model_dump(mode='json')
        if body.origin is None:
            payload.pop('origin')
        if body.kind == 'STATIC':
            # Existing devices may replay immutable v0.3.6 operations after upgrade.
            for key in ('kind', 'rule', 'sort_by', 'limit'):
                payload.pop(key)
        digest = hashlib.sha256(json.dumps({'playlist_id': ident, **payload},
            sort_keys=True, separators=(',', ':')).encode()).hexdigest()

        def receipt():
            old = db.get(PlaylistReceipt, (actor.user_id, str(body.operation_id)))
            if old and old.request_hash != digest:
                raise HTTPException(409, '같은 목록 변경 ID의 내용이 다릅니다.')
            return old

        if old := receipt():
            return old.result
        item = db.get(Playlist, ident)
        if item and item.owner_id != actor.user_id:
            raise HTTPException(404, '재생목록을 찾을 수 없습니다.')

        def conflict():
            db.rollback()
            if old := receipt():
                return old.result
            raise HTTPException(409, 'Core 목록이 변경되거나 삭제됐습니다. 내용을 비교한 뒤 선택하세요.')

        values = {'name': body.name, 'entries': entries}
        if body.kind == 'SMART':
            values.update(rule=body.rule.model_dump(mode='json'), sort_by=body.sort_by, limit=body.limit)
        if body.expected_version == 0:
            if item is not None:
                return conflict()
            db.add(Playlist(id=ident, owner_id=actor.user_id, kind=body.kind, **values))
        else:
            changed = db.execute(update(Playlist).where(Playlist.id == ident, Playlist.owner_id == actor.user_id,
                Playlist.kind == body.kind, Playlist.version == body.expected_version)
                .values(**values, version=body.expected_version + 1))
            if changed.rowcount != 1:
                return conflict()
        try:
            db.flush()
            db.expire_all()
            result = playlist_data(db.get(Playlist, ident))
            db.add(PlaylistReceipt(user_id=actor.user_id, operation_id=str(body.operation_id),
                request_hash=digest, result=result))
            db.commit()
            return result
        except IntegrityError:
            return conflict()
    return commit
