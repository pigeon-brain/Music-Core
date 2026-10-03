"""Resolve a playback scope without fetching browser pages or user metadata."""
from fastapi import HTTPException
from sqlalchemy import select
from .models import FileAsset, Library, ReleaseTrack
from .artists import artist_assets


def catalog_queue(db, actor, scope, maximum):
    statement = select(FileAsset.id).join(
        Library, FileAsset.library_id == Library.id).where(
        FileAsset.status == 'available', FileAsset.catalog_duplicate.is_(False), Library.status.not_in(['unavailable', 'not_scanned']))
    if not actor.admin:
        statement = statement.where(FileAsset.library_id.in_(actor.library_ids))
    if scope.kind == 'album':
        from .album_groups import canonical_release
        statement = statement.join(ReleaseTrack).where(ReleaseTrack.release_id == canonical_release(db,str(scope.album_id)))
    if scope.kind == 'artist':
        statement = statement.where(FileAsset.id.in_(artist_assets(scope.artist_id, scope.artist)))
    ids = list(db.scalars(statement.order_by(FileAsset.id).limit(maximum + 1)))
    if len(ids) > maximum:
        raise HTTPException(422, f'이 범위는 큐 한도 {maximum:,}곡을 넘습니다. 더 작은 범위를 선택하세요.')
    return ids
