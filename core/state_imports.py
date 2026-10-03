"""Two-step, user-scoped migration. Provider credentials never enter the snapshot."""
import hashlib
import json
import time
from collections import Counter, defaultdict
from datetime import datetime, timedelta, timezone
from typing import Literal
from urllib.parse import urlsplit
from uuid import UUID

from fastapi import Depends, HTTPException, Query
from pydantic import BaseModel, ConfigDict, Field, SecretStr
from sqlalchemy import delete, select, update

from .models import FileAsset, Library, ProviderMapping, ProviderUserState, RemoteAsset, RemoteSource, StateImport, StateImportReceipt, now
from .musicbee_import import MAX_BYTES, MAX_ROWS, parse_musicbee, state_row
from .imported_state import timestamp
from .playlist_files import clean_path
from .providers import NavidromeAdapter
from .sync import INSTANCE


class Target(BaseModel):
    model_config = ConfigDict(extra='forbid')
    library_id: UUID
    source_root: str = Field(default='', max_length=2000)


class MusicBeeInput(Target):
    auto_match: bool = False
    content_base64: str = Field(max_length=4 * ((MAX_BYTES + 2) // 3))
    source_name: str = Field(default='MusicBee', min_length=1, max_length=100)
    encoding: Literal['auto', 'utf-8', 'cp949', 'shift_jis', 'utf-16'] = 'auto'
    delimiter: Literal['auto', 'tab', 'comma', 'semicolon'] = 'auto'
    rating_scale: Literal[5, 100] = 5
    date_format: Literal['ymd', 'dmy', 'mdy'] = 'dmy'
    utc_offset_minutes: int = Field(default=540, ge=-720, le=840)


class NavidromeInput(Target):
    configured: bool = False
    url: str = Field(default='', max_length=2000)
    username: str = Field(default='', max_length=200)
    password: SecretStr = Field(default=SecretStr(''), exclude=True)


class ApplyInput(BaseModel):
    model_config = ConfigDict(extra='forbid')
    revision: str = Field(pattern='^[0-9a-f]{64}$')
    skip_unmatched: bool = False


def digest(value):
    return hashlib.sha256(json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(',', ':')).encode()).hexdigest()


def match_rows(db, actor, snapshot, allowed_ids):
    library_id = snapshot['library_id']
    if library_id not in allowed_ids(db, actor):
        raise HTTPException(403, '선택한 음악 폴더에 접근할 수 없습니다.')
    library = db.get(Library, library_id)
    remote_mode = snapshot.get('match_mode') == 'external_id'
    root, absolute, windows = clean_path(snapshot['source_root']) if not remote_mode else ('', False, False)
    root = root.rstrip('/')
    if root and not absolute:
        raise ValueError('원본 음악 폴더는 절대 경로로 입력하세요.')
    exact, folded, suffixes, provider_ids = (defaultdict(list) for _ in range(4))
    if remote_mode:
        for asset_id, external_id, revision, status in db.execute(select(
                FileAsset.id, RemoteAsset.external_id, RemoteAsset.revision, FileAsset.status)
                .join(RemoteAsset, RemoteAsset.asset_id == FileAsset.id)
                .where(FileAsset.library_id == library_id, RemoteAsset.source_id == library_id)):
            exact[external_id].append({'id': asset_id, 'path': external_id, 'hash': revision, 'status': status})
    else:
        for asset_id, path, content_hash, status in db.execute(select(
                FileAsset.id, FileAsset.relative_path, FileAsset.content_hash, FileAsset.status)
                .where(FileAsset.library_id == library_id)):
            normalized, _, _ = clean_path(path)
            asset = {'id': asset_id, 'path': path, 'hash': content_hash, 'status': status}
            exact[normalized].append(asset)
            folded[normalized.casefold()].append(asset)
            if snapshot.get('auto_match'):
                parts = normalized.casefold().split('/')
                for start in range(len(parts) - 1):
                    suffixes['/'.join(parts[start:])].append(asset)
        if snapshot.get('match_mode') == 'provider_id':
            for asset_id, external_id, path, content_hash, status in db.execute(select(
                    FileAsset.id, ProviderMapping.external_id, FileAsset.relative_path, FileAsset.content_hash, FileAsset.status)
                    .join(ProviderMapping, ProviderMapping.asset_id == FileAsset.id)
                    .where(FileAsset.library_id == library_id, ProviderMapping.instance == INSTANCE)):
                provider_ids[external_id].append({'id': asset_id, 'path': path, 'hash': content_hash, 'status': status})
    existing = dict(db.execute(select(ProviderUserState.asset_id, ProviderUserState.values).where(
        ProviderUserState.user_id == actor.user_id, ProviderUserState.instance == snapshot['instance'],
        ProviderUserState.asset_id.in_(select(FileAsset.id).where(FileAsset.library_id == library_id)))).all())
    results, matched_ids = [], defaultdict(list)
    for source in snapshot['rows']:
        row = {**source, 'status': 'unmatched', 'asset_id': None}
        if source['errors']:
            row['status'] = 'invalid'
        else:
            try:
                if remote_mode:
                    external_id = source.get('external_id')
                    candidates = exact.get(external_id, []) if external_id else []
                else:
                    path, is_absolute, _ = clean_path(source['path'])
                    candidates = provider_ids.get(source.get('external_id'), [])
                    if not candidates and snapshot.get('auto_match') and not root:
                        candidates = exact.get(path) or folded.get(path.casefold(), [])
                        if not candidates:
                            parts = path.casefold().split('/')
                            for start in range(len(parts) - 1):
                                candidates = suffixes.get('/'.join(parts[start:]), [])
                                if candidates:
                                    break
                    elif not candidates and is_absolute:
                        left, right = (path.casefold(), root.casefold()) if windows else (path, root)
                        if not root or not left.startswith(right + '/'):
                            row['status'] = 'unmapped_root'
                            results.append(row)
                            continue
                        path = path[len(root) + 1:]
                        candidates = exact.get(path) or folded.get(path.casefold(), [])
                    elif not candidates:
                        candidates = exact.get(path) or folded.get(path.casefold(), [])
                if len(candidates) == 1:
                    asset = candidates[0]
                    row.update(asset_id=asset['id'], asset_path=asset['path'], asset_hash=asset['hash'],
                               previous=existing.get(asset['id'], {}), status='matched')
                    if asset['status'] != 'available' or library.status in {'unavailable', 'not_scanned'}:
                        row['status'] = 'unavailable'
                    matched_ids[asset['id']].append(row)
                elif candidates:
                    row['status'] = 'ambiguous'
            except ValueError:
                row['status'] = 'invalid'
                row['errors'] = ['올바르지 않은 파일 경로']
        results.append(row)
    for rows in matched_ids.values():
        if len(rows) > 1:
            for row in rows:
                row['status'] = 'duplicate'
    return results


def summary(rows):
    counts = dict(Counter(row['status'] for row in rows))
    matched = [row for row in rows if row['status'] == 'matched']
    return {**counts, 'total': len(rows), 'matched': len(matched), 'skipped': len(rows) - len(matched),
            'favorites': sum(bool(row['values'].get('favorite')) for row in matched),
            'rated': sum(bool(row['values'].get('rating')) for row in matched),
            'played_tracks': sum(row['values'].get('imported_play_count', 0) > 0 for row in matched)}


def install_state_import_routes(app, auth, session, allowed_ids, settings, sources):
    def create_preview(db, actor, body, rows, fields, source, instance, match_mode='path'):
        snapshot = {'library_id': str(body.library_id), 'source_root': body.source_root,
                    'instance': instance, 'source': source, 'fields': fields, 'rows': rows,
                    'match_mode': match_mode, 'auto_match': getattr(body, 'auto_match', False)}
        result = match_rows(db, actor, snapshot, allowed_ids)
        snapshot.update(matched=result, revision=digest(result), summary=summary(result))
        # Keep at most five previews per user; all import records expire after 24 hours.
        cutoff = (datetime.now(timezone.utc) - timedelta(days=1)).isoformat()
        db.execute(delete(StateImport).where(StateImport.created_at < cutoff))
        old_ids = list(db.scalars(select(StateImport.id).where(StateImport.user_id == actor.user_id).order_by(StateImport.created_at.desc()).offset(4)))
        if old_ids:
            db.execute(delete(StateImport).where(StateImport.id.in_(old_ids)))
        job = StateImport(user_id=actor.user_id, snapshot=snapshot)
        db.add(job)
        db.commit()
        return report(job, 0, 'all')

    def owned(db, actor, job_id):
        job = db.get(StateImport, str(job_id))
        if not job or job.user_id != actor.user_id:
            raise HTTPException(404, '가져오기 미리보기를 찾을 수 없습니다.')
        if datetime.fromisoformat(job.created_at) < datetime.now(timezone.utc) - timedelta(days=1):
            raise HTTPException(410, '미리보기가 만료됐습니다. 다시 확인하세요.')
        if job.snapshot['library_id'] not in allowed_ids(db, actor):
            raise HTTPException(403, '음악 폴더 접근 권한이 바뀌었습니다.')
        return job

    def report(job, offset, show):
        snapshot = job.snapshot
        rows = [r for r in snapshot['matched'] if show == 'all' or r['status'] != 'matched']
        # Do not send previous provider values or internal content hashes to the UI.
        page = [{k: v for k, v in row.items() if k not in {'previous', 'asset_hash'}} for row in rows[offset:offset + 50]]
        return {'id': job.id, 'status': job.status, 'source': snapshot['source'], 'fields': snapshot['fields'],
                'revision': snapshot['revision'], 'summary': snapshot['summary'], 'rows': page,
                'row_total': len(rows), 'offset': offset, 'result': job.result}

    @app.post('/api/imports/musicbee/preview')
    def musicbee(body: MusicBeeInput, actor=Depends(auth), db=Depends(session)):
        if not body.source_name.strip():
            raise ValueError('기록 이름을 입력하세요.')
        if db.get(RemoteSource, str(body.library_id)):
            raise HTTPException(400, 'MusicBee 파일은 Core의 로컬 음악 폴더에 연결하세요.')
        rows, fields, file_type = parse_musicbee(body)
        instance = 'musicbee:' + digest([str(body.library_id), body.source_name.strip()])
        return create_preview(db, actor, body, rows, fields, 'MusicBee ' + file_type, instance)

    @app.get('/api/import-options')
    def options(actor=Depends(auth)):
        return {'admin': actor.admin, 'navidrome_configured': bool(settings.navidrome_url),
                'navidrome_url': settings.navidrome_url if not actor.admin else ''}

    @app.post('/api/imports/navidrome/preview')
    def navidrome(body: NavidromeInput, actor=Depends(auth), db=Depends(session)):
        library_id = str(body.library_id)
        if library_id not in allowed_ids(db, actor):
            raise HTTPException(403, '음악 폴더에 접근할 수 없습니다.')
        registered = db.get(RemoteSource, library_id)
        if registered:
            if body.url.strip():
                raise HTTPException(400, '등록된 저장소의 주소는 변경할 수 없습니다.')
            if body.source_root.strip():
                raise HTTPException(400, '원격 저장소는 음악 폴더 경로 대신 곡 ID로 연결합니다.')
            if body.configured:
                if not actor.admin:
                    raise HTTPException(403, '저장소에 등록된 계정은 관리자만 사용할 수 있습니다.')
                adapter = sources.adapter(registered)
                username = registered.username
            else:
                sources.adapter(registered)  # Enabled source and decryptable credentials.
                username = body.username.strip()
                password = body.password.get_secret_value()
                if not username or not password:
                    raise HTTPException(400, 'Navidrome 계정을 입력하세요.')
                adapter = NavidromeAdapter(registered.url, username, password, transport=sources.transport)
            url, match_mode = registered.url, 'external_id'
        else:
            if not actor.admin and (body.configured or not settings.navidrome_url or body.url.strip().rstrip('/') != settings.navidrome_url.rstrip('/')):
                raise HTTPException(403, '관리자가 등록한 Navidrome 주소에 본인 계정으로 연결하세요.')
            url = settings.navidrome_url if body.configured else body.url.strip().rstrip('/')
            username = settings.navidrome_user if body.configured else body.username.strip()
            password = settings.navidrome_password if body.configured else body.password.get_secret_value()
            adapter = NavidromeAdapter(url, username, password)
            match_mode = 'provider_id' if url.rstrip('/') == settings.navidrome_url.rstrip('/') else 'path'
        parsed = urlsplit(url)
        if parsed.scheme not in {'http', 'https'} or not parsed.hostname or parsed.username or parsed.password or parsed.query or parsed.fragment or not username or (not registered and not password):
            raise ValueError('Navidrome 주소와 계정을 확인하세요. 주소에는 사용자 정보·쿼리를 넣을 수 없습니다.')
        rows = []
        deadline = time.monotonic() + 90
        for song in adapter.songs(deadline=deadline, max_songs=MAX_ROWS):
            values = {'favorite': bool(song.get('starred')), 'rating': song.get('userRating') or 0,
                      'count': song.get('playCount') or 0, 'last': song.get('played')}
            state, errors = state_row(values, 5, 'ymd', 0)
            path = str(song.get('path') or '')
            external_id = song.get('id')
            if match_mode == 'external_id' and (not isinstance(external_id, str) or not 1 <= len(external_id) <= 500):
                errors.append('올바르지 않은 원격 곡 ID')
            if (not path and match_mode == 'path') or len(path) > 4000:
                errors.append('파일 경로 없음 또는 너무 긴 경로')
            rows.append({'row': len(rows) + 1, 'path': path[:4000], 'external_id': external_id if match_mode != 'path' else None,
                         'title': str(song.get('title') or '')[:500], 'values': state, 'errors': errors})
        if not rows:
            raise ValueError('Navidrome 계정에 표시되는 곡이 없습니다.')
        if body.configured and not body.source_root:
            body.source_root = settings.navidrome_music_root
        instance = INSTANCE if body.configured and not registered else 'navidrome:' + digest([url.rstrip('/'), username, library_id])
        return create_preview(db, actor, body, rows, ['favorite', 'rating', 'count', 'last'], 'Navidrome', instance, match_mode)

    @app.get('/api/imports/status')
    def completion_status(actor=Depends(auth), db=Depends(session)):
        return {'items': [{'service': row.service, 'library_id': row.library_id,
                'imported_at': row.imported_at, **row.summary}
            for row in db.scalars(select(StateImportReceipt).where(
                StateImportReceipt.user_id == actor.user_id,
                StateImportReceipt.library_id.in_(allowed_ids(db, actor))).order_by(StateImportReceipt.imported_at.desc()))]}

    @app.get('/api/imports/{job_id}')
    def preview(job_id: UUID, offset: int = Query(default=0, ge=0), show: Literal['all', 'skipped'] = 'all', actor=Depends(auth), db=Depends(session)):
        return report(owned(db, actor, job_id), offset, show)

    @app.post('/api/imports/{job_id}/apply')
    def apply(job_id: UUID, body: ApplyInput, actor=Depends(auth), db=Depends(session)):
        job = owned(db, actor, job_id)
        if body.revision != job.snapshot['revision']:
            raise HTTPException(409, '미리보기 버전이 바뀌었습니다.')
        if job.status == 'applied':
            return job.result
        # Conditional claim serializes two simultaneous applies, including on SQLite.
        changed = db.execute(update(StateImport).where(StateImport.id == job.id, StateImport.status == 'preview').values(status='applying'))
        if changed.rowcount != 1:
            raise HTTPException(409, '이미 적용 중입니다. 결과를 다시 확인하세요.')
        # Serialize updates to an existing source snapshot on PostgreSQL too.
        existing = {s.asset_id: s for s in db.scalars(select(ProviderUserState).where(
            ProviderUserState.user_id == actor.user_id, ProviderUserState.instance == job.snapshot['instance']).with_for_update())}
        current = match_rows(db, actor, job.snapshot, allowed_ids)
        if digest(current) != body.revision:
            raise HTTPException(409, '음악 파일이나 이전 가져오기 값이 바뀌었습니다. 새 미리보기를 만드세요.')
        counts = summary(current)
        if not counts['matched']:
            raise HTTPException(422, '연결된 곡이 없습니다. 원본 음악 폴더를 확인하세요.')
        if counts['skipped'] and not body.skip_unmatched:
            raise HTTPException(409, '연결되지 않은 곡을 제외하고 적용할지 확인하세요.')
        instance = job.snapshot['instance']
        for row in current:
            if row['status'] != 'matched':
                continue
            state = existing.get(row['asset_id'])
            # A migration unions useful history; an empty source must not erase it.
            values = dict(row['previous'])
            for key, value in row['values'].items():
                if not value:
                    continue
                if key == 'favorite':
                    values[key] = bool(values.get(key)) or value
                elif key == 'imported_play_count':
                    # Older Navidrome snapshots used provider-specific keys.
                    # Installing a generic key must not hide larger old history.
                    values[key] = max(values.get(key, 0) or 0, values.get('navidrome_play_count', 0) or 0, value)
                elif key == 'rating':
                    values[key] = max(values.get(key, 0), value)
                elif key == 'imported_last_played':
                    values[key] = max(timestamp(values.get(key)) or '', timestamp(values.get('navidrome_last_played')) or '', value)
                else:
                    values[key] = value
            if not values:
                continue
            if state is None:
                db.add(ProviderUserState(instance=instance, user_id=actor.user_id, asset_id=row['asset_id'], values=values))
            else:
                state.values, state.fetched_at = values, now()
        job.status = 'applied'
        imported_at = now()
        service = 'musicbee' if instance.startswith('musicbee:') else 'navidrome'
        job.result = {'applied': counts['matched'], 'skipped': counts['skipped'], 'source_writes': 0, 'imported_at': imported_at}
        # A small completion receipt survives preview expiry. Commit it together
        # with the provider snapshot; failed/preview-only imports never turn green.
        from sqlalchemy.dialects.postgresql import insert as postgres_insert
        from sqlalchemy.dialects.sqlite import insert as sqlite_insert
        insert = sqlite_insert if db.get_bind().dialect.name == 'sqlite' else postgres_insert
        statement = insert(StateImportReceipt).values(user_id=actor.user_id,
            library_id=job.snapshot['library_id'], service=service, imported_at=imported_at,
            summary={'applied': counts['matched'], 'skipped': counts['skipped'],
                     'favorites': counts.get('favorites', 0), 'played_tracks': counts.get('played_tracks', 0)})
        db.execute(statement.on_conflict_do_update(index_elements=['user_id', 'library_id', 'service'],
            set_={'imported_at': statement.excluded.imported_at, 'summary': statement.excluded.summary},
            where=StateImportReceipt.imported_at <= statement.excluded.imported_at))
        db.commit()
        return job.result
