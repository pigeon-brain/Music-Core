"""Opt-in, one-way updates for playlists linked to a registered provider.

Local edits, revoked access and incomplete source mappings never get overwritten.
Personal provider credentials are encrypted with a distinct key and stay on Core.
"""
import base64
import hashlib
import json
import threading
import time
from datetime import datetime, timedelta, timezone
from types import SimpleNamespace
from uuid import UUID

from functools import cached_property
from fastapi import Depends, HTTPException
from pydantic import BaseModel, ConfigDict, Field, SecretStr
from sqlalchemy import or_, select, update

from .models import ApiToken, Playlist, RemoteSource, SourcePlaylistLink, now
from .providers import NavidromeAdapter
from .source_playlists import connection, preview_from_source


class LinkInput(BaseModel):
    model_config = ConfigDict(extra='forbid')
    source_id: UUID
    external_id: str = Field(min_length=1, max_length=500)
    configured: bool = False
    username: str = Field(default='', max_length=200)
    password: SecretStr = Field(default=SecretStr(''), exclude=True)
    preview_revision: str = Field(pattern='^[0-9a-f]{64}$')
    expected_version: int = Field(ge=1)
    skip_unmatched: bool = False


class LinkSwitch(BaseModel):
    model_config = ConfigDict(extra='forbid')
    auto_enabled: bool


def link_data(row):
    return {'playlist_id': row.playlist_id, 'source_id': row.source_id,
            'external_id': row.external_id, 'username': row.username,
            'configured': row.configured, 'auto_enabled': row.auto_enabled,
            'status': row.status, 'checked_at': row.checked_at, 'error': row.error,
            'synced_version': row.synced_version, 'skip_unmatched': row.skip_unmatched}


class SourcePlaylistSync:
    def __init__(self, factory, sources, secret, interval_seconds=3600):
        self.factory, self.sources = factory, sources
        key = hashlib.sha256(b'music-core:playlist-user-credentials:v1\0' + secret.encode()).digest()
        # Derivation and domain separation stay identical; load the cipher on use.
        self._cipher_key = base64.urlsafe_b64encode(key)
        self.interval_seconds = interval_seconds
        self.stopping = threading.Event()
        self.worker = None

    @cached_property
    def cipher(self):
        from cryptography.fernet import Fernet
        return Fernet(self._cipher_key)

    def seal(self, playlist_id, source_id, username, password):
        if not 1 <= len(password) <= 4096:
            raise HTTPException(400, '자동 갱신할 Navidrome 비밀번호를 입력하세요.')
        return self.cipher.encrypt(json.dumps([playlist_id, source_id, username, password]).encode()).decode()

    def open(self, row):
        from cryptography.fernet import InvalidToken
        try:
            playlist_id, source_id, username, password = json.loads(self.cipher.decrypt(row.credential.encode()))
            if [playlist_id, source_id, username] != [row.playlist_id, row.source_id, row.username]:
                raise ValueError()
            return password
        except (InvalidToken, ValueError, TypeError, AttributeError):
            raise ValueError('stored credential unavailable') from None

    @staticmethod
    def has_grant(db, row):
        if row.owner_id == 'owner':
            return True
        return any(row.source_id in (token.library_ids or []) for token in db.scalars(
            select(ApiToken).where(ApiToken.user_id == row.owner_id, ApiToken.revoked.is_(False))))

    def record(self, playlist_id, status, error=None):
        with self.factory() as db:
            row = db.get(SourcePlaylistLink, playlist_id)
            if row:
                row.status, row.error, row.checked_at = status, error, now()
                db.commit()
                return link_data(row)
        return None

    def refresh(self, playlist_id):
        """Fetch remotely, then compare both link and target inside one DB commit."""
        initial_status = None
        adapter = None
        original = None
        with self.factory() as db:
            row = db.get(SourcePlaylistLink, playlist_id)
            if row is None:
                raise HTTPException(404, '연결된 재생목록을 찾을 수 없습니다.')
            target = db.get(Playlist, playlist_id)
            if target is None or target.owner_id != row.owner_id or target.kind != 'STATIC':
                initial_status = 'conflict'
            elif target.version != row.synced_version:
                initial_status = 'conflict'
            else:
                source = db.get(RemoteSource, row.source_id)
                if source is None or not source.enabled:
                    initial_status = 'source_offline'
                elif not self.has_grant(db, row):
                    initial_status = 'permission'
                else:
                    original = (row.source_id, row.external_id, row.username, row.configured,
                                row.source_revision, row.synced_version, row.skip_unmatched,
                                row.credential, source.generation)
                    try:
                        adapter = self.sources.adapter(source) if row.configured else NavidromeAdapter(
                            source.url, row.username, self.open(row), transport=self.sources.transport)
                    except (ValueError, HTTPException):
                        initial_status = 'credential'
            db.rollback()
        if initial_status:
            return self.record(playlist_id, initial_status)
        try:
            provider = adapter.playlist(original[1], deadline=time.monotonic() + 30)
            with self.factory() as db:
                body = SimpleNamespace(source_id=original[0], external_id=original[1])
                preview = preview_from_source(db, body, provider, original[2])
                # The provider request above did not keep a DB transaction open.
                db.rollback()
        except Exception as error:
            return self.record(playlist_id, 'source_error', type(error).__name__[:100])

        with self.factory() as db:
            row = db.scalar(select(SourcePlaylistLink).where(SourcePlaylistLink.playlist_id == playlist_id).with_for_update())
            target = db.get(Playlist, playlist_id)
            if row is None:
                raise HTTPException(404, '연결된 재생목록을 찾을 수 없습니다.')
            source = db.get(RemoteSource, row.source_id)
            if (row.source_id, row.external_id, row.username, row.configured,
                row.source_revision, row.synced_version, row.skip_unmatched,
                row.credential, source.generation if source else None) != original:
                return link_data(row)
            if source is None or not source.enabled:
                row.status, row.error, row.checked_at = 'source_offline', None, now()
            elif not self.has_grant(db, row):
                row.status, row.error, row.checked_at = 'permission', None, now()
            elif target is None or target.version != row.synced_version or target.owner_id != row.owner_id or target.kind != 'STATIC':
                row.status, row.error, row.checked_at = 'conflict', None, now()
            elif preview['missing'] and not row.skip_unmatched:
                row.status, row.error, row.checked_at = 'missing', None, now()
            else:
                entries = [item['asset_id'] for item in preview['rows'] if item['asset_id'] is not None]
                if entries != target.entries:
                    changed = db.execute(update(Playlist).where(Playlist.id == playlist_id,
                        Playlist.owner_id == row.owner_id, Playlist.kind == 'STATIC',
                        Playlist.version == row.synced_version).values(entries=entries,
                        version=row.synced_version + 1))
                    if changed.rowcount != 1:
                        db.rollback()
                        return self.record(playlist_id, 'conflict')
                    row.synced_version += 1
                row.source_revision = preview['revision']
                row.status, row.error, row.checked_at = 'current', None, now()
            db.commit()
            return link_data(row)

    def run_due(self):
        cutoff = (datetime.now(timezone.utc) - timedelta(seconds=self.interval_seconds)).isoformat()
        with self.factory() as db:
            playlist_id = db.scalar(select(SourcePlaylistLink.playlist_id).where(
                SourcePlaylistLink.auto_enabled.is_(True),
                or_(SourcePlaylistLink.checked_at.is_(None), SourcePlaylistLink.checked_at <= cutoff))
                .order_by(SourcePlaylistLink.checked_at).limit(1))
        if playlist_id:
            self.refresh(playlist_id)
        return playlist_id

    def start(self):
        if self.worker is not None:
            return
        self.stopping.clear()
        self.worker = threading.Thread(target=self._loop, name='source-playlist-sync', daemon=True)
        self.worker.start()

    def _loop(self):
        while not self.stopping.wait(30):
            try:
                self.run_due()
            except Exception:
                # A per-link error is recorded by refresh; this also protects the worker.
                pass

    def stop(self):
        self.stopping.set()
        if self.worker:
            self.worker.join(timeout=2)
            self.worker = None


def install_link_routes(app, auth, session, allowed_ids, sources, service):
    @app.get('/api/source-playlists/links')
    def list_links(actor=Depends(auth), db=Depends(session)):
        return [link_data(row) for row in db.scalars(select(SourcePlaylistLink)
            .where(SourcePlaylistLink.owner_id == actor.user_id).order_by(SourcePlaylistLink.playlist_id))]

    @app.post('/api/source-playlists/links/{playlist_id}')
    def attach(playlist_id: UUID, body: LinkInput, actor=Depends(auth), db=Depends(session)):
        ident = str(playlist_id)
        target = db.get(Playlist, ident)
        if target is None or target.owner_id != actor.user_id or target.kind != 'STATIC':
            raise HTTPException(404, '본인의 일반 재생목록을 찾을 수 없습니다.')
        if target.version != body.expected_version:
            raise HTTPException(409, 'Core 목록이 바뀌었습니다. 다시 미리 보세요.')
        adapter, username = connection(db, actor, body, sources, allowed_ids)
        provider = adapter.playlist(body.external_id, deadline=time.monotonic() + 30)
        preview = preview_from_source(db, body, provider, username)
        if preview['revision'] != body.preview_revision:
            raise HTTPException(409, '원본 목록이 바뀌었습니다. 다시 미리 보세요.')
        if preview['missing'] and not body.skip_unmatched:
            raise HTTPException(422, '연결되지 않은 곡을 제외할지 확인하세요.')
        entries = [item['asset_id'] for item in preview['rows'] if item['asset_id'] is not None]
        if target.entries != entries:
            raise HTTPException(409, 'Core 목록 내용이 원본 미리보기와 다릅니다.')
        credential = None if body.configured else service.seal(ident, str(body.source_id), username,
                                                                body.password.get_secret_value())
        row = db.get(SourcePlaylistLink, ident)
        if row is None:
            row = SourcePlaylistLink(playlist_id=ident, owner_id=actor.user_id)
            db.add(row)
        elif row.owner_id != actor.user_id:
            raise HTTPException(404, '연결된 재생목록을 찾을 수 없습니다.')
        row.source_id, row.external_id, row.username = str(body.source_id), body.external_id, username
        row.configured, row.credential, row.skip_unmatched = body.configured, credential, body.skip_unmatched
        row.source_revision, row.synced_version = preview['revision'], target.version
        row.auto_enabled, row.status, row.checked_at, row.error = True, 'current', now(), None
        db.commit()
        return link_data(row)

    @app.post('/api/source-playlists/links/{playlist_id}/refresh')
    def refresh(playlist_id: UUID, actor=Depends(auth), db=Depends(session)):
        row = db.get(SourcePlaylistLink, str(playlist_id))
        if row is None or row.owner_id != actor.user_id:
            raise HTTPException(404, '연결된 재생목록을 찾을 수 없습니다.')
        db.rollback()
        return service.refresh(str(playlist_id))

    @app.put('/api/source-playlists/links/{playlist_id}')
    def switch(playlist_id: UUID, body: LinkSwitch, actor=Depends(auth), db=Depends(session)):
        row = db.get(SourcePlaylistLink, str(playlist_id))
        if row is None or row.owner_id != actor.user_id:
            raise HTTPException(404, '연결된 재생목록을 찾을 수 없습니다.')
        row.auto_enabled = body.auto_enabled
        db.commit()
        return link_data(row)

    @app.delete('/api/source-playlists/links/{playlist_id}')
    def detach(playlist_id: UUID, actor=Depends(auth), db=Depends(session)):
        row = db.get(SourcePlaylistLink, str(playlist_id))
        if row is None or row.owner_id != actor.user_id:
            raise HTTPException(404, '연결된 재생목록을 찾을 수 없습니다.')
        db.delete(row)
        db.commit()
        return {'unlinked': True, 'playlist_id': str(playlist_id)}
