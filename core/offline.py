"""Versioned original downloads. Selection and smart-list evaluation stay in Core."""
import hashlib
import json
from uuid import UUID

from fastapi import Depends, HTTPException, Query, Request
from fastapi.responses import FileResponse, JSONResponse, Response
from pydantic import BaseModel, ConfigDict, Field, model_validator

from .media import resolve_asset
from .artwork import OriginalArtworkError, artwork_for
from .lyrics import lyrics_for
from .models import CoreUserState, FileAsset, Library, RemoteAsset, RemoteOriginal, RemoteSource
from .remote_artwork import lyrics as remote_lyrics
from sqlalchemy import select
from sqlalchemy.orm import load_only


class ManifestInput(BaseModel):
    model_config = ConfigDict(extra='forbid')
    asset_ids: list[UUID] = Field(default_factory=list, max_length=5000)
    playlist_id: UUID | None = None

    @model_validator(mode='after')
    def one_source(self):
        if bool(self.asset_ids) == bool(self.playlist_id):
            raise ValueError('곡 또는 재생목록 중 하나를 선택하세요.')
        return self


def checked_original(asset, db):
    path = resolve_asset(asset, db)
    stat = path.stat()
    if (str(stat.st_size), str(stat.st_mtime_ns)) != (asset.size, asset.mtime_ns):
        raise HTTPException(409, '원본이 변경됐습니다. 스캔 후 다운로드를 갱신하세요.')
    return path


def install_offline_routes(app, auth, session, accessible_asset, catalog_by_ids, playlist_items, owned_playlist,
                           preferences, sources, remote_artwork, remote_cache):
    def original(asset_id, revision, actor, db):
        asset = accessible_asset(db, actor, str(asset_id))
        remote = db.get(RemoteAsset, asset.id)
        if remote:
            source = db.get(RemoteSource, remote.source_id)
            sources.adapter(source)
            verified = remote_cache.metadata(asset.id, remote, source, db, fresh=False)
            if not verified or revision != verified.sha256:
                raise HTTPException(409, '원격 원본 버전이 변경됐습니다. 오프라인 목록을 갱신하세요.')
            return asset, None
        path = checked_original(asset, db)
        if revision != asset.content_hash:
            raise HTTPException(409, '다운로드할 원본 버전이 변경됐습니다. 목록을 갱신하세요.')
        return asset, path

    @app.api_route('/api/offline/assets/{asset_id}/artwork', methods=['GET', 'HEAD'])
    def artwork(request: Request, asset_id: UUID, revision: str = Query(pattern=r'^[0-9a-f]{64}$'),
                actor=Depends(auth), db=Depends(session)):
        asset, path = original(asset_id, revision, actor, db)
        try:
            image = artwork_for(path) if path else remote_artwork.get(asset, db, 960)
        except OriginalArtworkError as error:
            raise HTTPException(error.status_code, str(error)) from None
        if image is None:
            return Response(status_code=204, headers={'Cache-Control': 'private, no-store'})
        data, mime = image
        digest = hashlib.sha256(data).hexdigest()
        headers = {'X-Content-SHA256': digest, 'ETag': '"'+digest+'"', 'Content-Length': str(len(data)),
                   'Cache-Control': 'private, no-store', 'X-Content-Type-Options': 'nosniff'}
        return Response(b'' if request.method == 'HEAD' else data, media_type=mime, headers=headers)

    @app.get('/api/offline/assets/{asset_id}/lyrics')
    def lyrics(asset_id: UUID, revision: str = Query(pattern=r'^[0-9a-f]{64}$'), actor=Depends(auth), db=Depends(session)):
        # Sidecars may change independently of the audio; clients refresh optional metadata periodically.
        asset, path = original(asset_id, revision, actor, db)
        data = json.dumps(lyrics_for(path) if path else remote_lyrics(sources, asset, db),
                          ensure_ascii=False, separators=(',', ':')).encode()
        digest = hashlib.sha256(data).hexdigest()
        return Response(data, media_type='application/json', headers={'X-Content-SHA256': digest, 'ETag': '"'+digest+'"',
            'Cache-Control': 'private, no-store', 'X-Content-Type-Options': 'nosniff'})

    @app.post('/api/offline/manifest')
    def manifest(body: ManifestInput, actor=Depends(auth), db=Depends(session)):
        source = None
        if body.playlist_id:
            source_id = str(body.playlist_id)
            playlist = owned_playlist(db, actor, source_id)
            source = {'id': playlist.id, 'name': playlist.name, 'kind': playlist.kind, 'version': playlist.version}
            if playlist.kind == 'STATIC':
                # Keep the full order, including unavailable originals, for safe offline editing.
                source['entries'] = playlist.entries
            else:
                # Definition and evaluated result have independent lifetimes offline.
                source.update(rule=playlist.rule, sort_by=playlist.sort_by, limit=playlist.limit, entries=[])
            rows = playlist_items(source_id, actor, db)['items']
        else:
            ids = [str(value) for value in body.asset_ids]
            by_id = {item['id']: item for item in catalog_by_ids(db, actor, list(set(ids)))}
            if set(ids) - by_id.keys():
                raise HTTPException(404, '곡을 찾을 수 없습니다.')
            rows = [by_id[asset_id] for asset_id in ids]
        # Fetch bounded metadata in batches; large saved lists must not issue a query per song.
        asset_rows = db.execute(select(FileAsset, Library).join(Library, Library.id == FileAsset.library_id)
            .where(FileAsset.id.in_({row['id'] for row in rows})).options(
                load_only(FileAsset.id, FileAsset.library_id, FileAsset.relative_path, FileAsset.status,
                          FileAsset.size, FileAsset.mtime_ns, FileAsset.content_hash),
                load_only(Library.id, Library.root, Library.root_identity, Library.status))).all()
        # Keep the joined libraries available to resolve_asset through the session identity map.
        assets = {asset.id: asset for asset, _ in asset_rows}
        remote_rows = {row.asset_id: row for row in db.scalars(
            select(RemoteAsset).where(RemoteAsset.asset_id.in_(assets)))}
        verified_rows, source_rows = {}, {}
        if remote_rows:
            verified_rows = {row.asset_id: row for row in db.scalars(
                select(RemoteOriginal).where(RemoteOriginal.asset_id.in_(remote_rows)))}
            source_rows = {row.library_id: row for row in db.scalars(select(RemoteSource).where(
                RemoteSource.library_id.in_({remote.source_id for remote in remote_rows.values()})))}
        for source_row in source_rows.values():
            sources.adapter(source_row)
        states = {s.recording_id:s for s in db.scalars(select(CoreUserState).where(
            CoreUserState.user_id == actor.user_id, CoreUserState.recording_id.in_({r['recording_id'] for r in rows})))}
        order, items, unavailable, unavailable_items, pending_remote = [], {}, [], [], []
        for track in rows:
            asset_id = track['id']
            if not track['available']:
                if asset_id not in unavailable:
                    unavailable.append(asset_id)
                    unavailable_items.append({k:v for k,v in track.items() if k != 'path'})
                continue
            order.append(asset_id)
            if asset_id in items or asset_id in pending_remote:
                continue
            asset = assets[asset_id]
            remote = remote_rows.get(asset_id)
            if remote:
                source_row = source_rows[remote.source_id]
                verified = remote_cache.valid(verified_rows.get(asset_id), remote, source_row)
                if verified:
                    digest, size = verified.sha256, verified.size
                else:
                    pending_remote.append(asset_id)
                    continue
            else:
                checked_original(asset, db)
                digest, size = asset.content_hash, int(asset.size)
            own = states.get(track['recording_id'])
            preference = {'version': own.version if own else 0, 'overrides': own.values if own else {},
                'favorite': bool(track['metadata'].get('favorite', False)), 'rating': track['metadata'].get('rating', 0)}
            items[asset_id] = {**{k: v for k, v in track.items() if k != 'path'}, 'bytes': size,
                'sha256': digest, 'preferences': preference,
                'content_url': f'/api/offline/assets/{asset_id}/content?revision={digest}'}
        data = {'source': source, 'order': order, 'items': list(items.values()), 'unavailable': unavailable,
                'unavailable_items': unavailable_items,
                'pending_remote': pending_remote,
                'total_bytes': sum(item['bytes'] for item in items.values()) +
                    sum(max(0, int(assets[asset_id].size)) for asset_id in pending_remote), 'user_id': actor.user_id}
        data['revision'] = hashlib.sha256(json.dumps(data, sort_keys=True, separators=(',', ':'), ensure_ascii=False).encode()).hexdigest()
        return JSONResponse(data, headers={'Cache-Control': 'private, no-store'})

    @app.post('/api/offline/assets/{asset_id}/prepare')
    async def prepare(asset_id: UUID, actor=Depends(auth), db=Depends(session)):
        asset = accessible_asset(db, actor, str(asset_id))
        if db.get(RemoteAsset, asset.id) is None:
            raise HTTPException(400, '원격 저장소의 곡만 준비할 수 있습니다.')
        verified = await remote_cache.prepare(asset.id)
        return JSONResponse({'id': asset.id, 'sha256': verified.sha256, 'bytes': verified.size},
                            headers={'Cache-Control': 'private, no-store'})

    @app.api_route('/api/offline/assets/{asset_id}/content', methods=['GET', 'HEAD'])
    async def download(asset_id: UUID, revision: str = Query(pattern=r'^[0-9a-f]{64}$'), actor=Depends(auth), db=Depends(session)):
        asset = accessible_asset(db, actor, str(asset_id))
        remote = db.get(RemoteAsset, asset.id)
        if remote:
            source = db.get(RemoteSource, remote.source_id)
            sources.adapter(source)
            verified = remote_cache.metadata(asset.id, remote, source, db, fresh=False)
            if not verified or revision != verified.sha256:
                raise HTTPException(503, '원격 원본이 바뀌어 다운로드 목록을 다시 확인합니다.', headers={'Retry-After': '2'})
            verified = await remote_cache.prepare(asset.id, expected=revision)
            path = remote_cache.path(verified.sha256)
            remote_cache.acquire(revision)

            class LeasedFileResponse(FileResponse):
                async def __call__(self, scope, receive, send):
                    try:
                        await super().__call__(scope, receive, send)
                    finally:
                        await remote_cache.release(revision)

            return LeasedFileResponse(path, headers={'ETag': '"' + revision + '"', 'X-Content-SHA256': revision,
                'Cache-Control': 'private, no-store', 'Referrer-Policy': 'no-referrer', 'X-Content-Type-Options': 'nosniff'})
        path = checked_original(asset, db)
        if revision != asset.content_hash:
            raise HTTPException(409, '다운로드할 원본 버전이 변경됐습니다. 목록을 갱신하세요.')
        return FileResponse(path, headers={'ETag': '"' + asset.content_hash + '"', 'X-Content-SHA256': asset.content_hash,
            'Cache-Control': 'private, no-store', 'Referrer-Policy': 'no-referrer', 'X-Content-Type-Options': 'nosniff'})
