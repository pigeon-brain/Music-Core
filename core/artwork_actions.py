"""Album cover visibility and file location, without writing source media."""
import base64, hashlib, re
from pathlib import Path
from datetime import datetime, timezone
from fastapi import Depends, HTTPException
from pydantic import BaseModel, ConfigDict, Field
from sqlalchemy import update, select, func, cast, BigInteger, delete
from sqlalchemy.exc import IntegrityError
from .models import ArtworkState, ArtworkOverride, FileAsset, Library, ReleaseTrack, RemoteAsset
from .media import resolve_asset
from .artwork import folder_image, image_type


class ArtworkInput(BaseModel):
    model_config = ConfigDict(extra='forbid')
    hidden: bool
    expected_version: int = Field(ge=0)


class CoverInput(BaseModel):
    model_config = ConfigDict(extra='forbid')
    expected_version: int = Field(ge=0)
    content_base64: str | None = Field(default=None, max_length=44_739_244)
    filename: str | None = Field(default=None, max_length=500)
    reset: bool = False


def image_candidates(path):
    # No recursive search or parent-folder guess; album booklets stay selectable.
    return sorted((p for p in path.parent.iterdir() if p.suffix.casefold() in {'.jpg','.jpeg','.png','.webp'}
                   and not p.is_symlink() and p.is_file() and p.stat().st_size <= 32*1024*1024),key=lambda p:p.name.casefold())[:128]


def windows_root(root):
    """Resolve a CIFS library to its real SMB root, never guess a Downloads path."""
    if not Path('/proc/self/mountinfo').is_file():return ''
    def decode(value):return re.sub(r'\\([0-7]{3})',lambda m:chr(int(m[1],8)),value)
    matches=[]
    for line in Path('/proc/self/mountinfo').read_text().splitlines():
        left,right=line.split(' - ',1);fields=right.split();mount=Path(decode(left.split()[4]))
        if fields[0]=='cifs' and Path(root).is_relative_to(mount) and fields[1].startswith('//'):
            matches.append((len(mount.parts),decode(fields[1]).rstrip('/')+'/'+Path(root).relative_to(mount).as_posix()))
    if not matches:return ''
    return max(matches)[1].rstrip('/.').replace('/','\\')


def install_routes(app, auth, session, accessible_asset, thumbnails, catalog, catalog_query):
    def release(db, actor, asset_id):
        asset = accessible_asset(db, actor, asset_id)
        return db.get(ReleaseTrack, asset.release_track_id).release_id

    def data(db, actor, release_id):
        value = db.get(ArtworkState, (actor.user_id, release_id))
        return {'hidden': value.hidden if value else False, 'version': value.version if value else 0}

    @app.get('/api/assets/{asset_id}/album-identity')
    def album_identity(asset_id: str, actor=Depends(auth), db=Depends(session)):
        return {'release_id': release(db,actor,asset_id)}

    @app.get('/api/assets/{asset_id}/artwork-state')
    def get_state(asset_id: str, actor=Depends(auth), db=Depends(session)):
        return data(db, actor, release(db, actor, asset_id))

    @app.patch('/api/assets/{asset_id}/artwork-state')
    def save_state(asset_id: str, body: ArtworkInput, actor=Depends(auth), db=Depends(session)):
        rid = release(db, actor, asset_id)
        current = db.get(ArtworkState, (actor.user_id, rid))
        if (current.version if current else 0) != body.expected_version:
            raise HTTPException(409, '커버 설정이 바뀌었습니다. 메뉴를 다시 여세요.')
        if current is None:
            db.add(ArtworkState(user_id=actor.user_id, release_id=rid, hidden=body.hidden, version=1))
        else:
            changed = db.execute(update(ArtworkState).where(ArtworkState.user_id == actor.user_id,
                ArtworkState.release_id == rid, ArtworkState.version == body.expected_version)
                .values(hidden=body.hidden, version=body.expected_version + 1))
            if changed.rowcount != 1:
                raise HTTPException(409, '다른 화면에서 커버 설정이 바뀌었습니다.')
        try:
            db.commit()
        except IntegrityError:
            db.rollback()
            raise HTTPException(409, '다른 화면에서 커버 설정이 바뀌었습니다.') from None
        db.expire_all()
        return data(db, actor, rid)

    @app.get('/api/assets/{asset_id}/file-location')
    def file_location(asset_id: str, actor=Depends(auth), db=Depends(session)):
        asset = accessible_asset(db, actor, asset_id)
        if db.get(RemoteAsset, asset.id):
            raise HTTPException(409, '이 원격 저장소는 파일 위치를 제공하지 않습니다.')
        library = db.get(Library, asset.library_id)
        return {'library_id': library.id, 'library_name': library.name,
                'asset_id': asset.id, 'relative_path': asset.relative_path, 'root': library.root if actor.admin else '',
                'windows_root': windows_root(library.root) if actor.admin else ''}

    @app.get('/api/assets/{asset_id}/properties')
    def properties(asset_id: str, album: bool = False, actor=Depends(auth), db=Depends(session)):
        asset=accessible_asset(db,actor,asset_id)
        track=db.get(ReleaseTrack,asset.release_track_id)
        library=db.get(Library,asset.library_id)
        current=catalog(db,actor,catalog_query(asset_ids=[asset_id]))['items'][0]
        remote=db.get(RemoteAsset,asset_id)
        result=dict(asset_id=asset_id,release_id=track.release_id,metadata=current['metadata'],
                    file_tags=asset.raw_tags,user_tags=current['user_tags'],user_tags_version=current['user_tags_version'],
                    path=str(Path(library.root)/asset.relative_path) if actor.admin and not remote else asset.relative_path,
                    relative_path=asset.relative_path,size_bytes=int(asset.size),added_at=asset.added_at,
                    modified_at=datetime.fromtimestamp(int(asset.mtime_ns)/1e9,timezone.utc).isoformat() if not remote and int(asset.mtime_ns)>0 else None,
                    library_name=library.name,artwork_state=data(db,actor,track.release_id),
                    custom_artwork=db.get(ArtworkOverride,(actor.user_id,track.release_id)) is not None,
                    artwork_candidates=[],tracks=[],total_tracks=1)
        if not remote and asset.status=='available' and library.status not in {'unavailable','not_scanned'}:
            path=resolve_asset(asset,db)
            result['artwork_candidates']=[dict(filename=p.name,size_bytes=p.stat().st_size) for p in image_candidates(path)]
        if album:
            scope=select(FileAsset).join(ReleaseTrack).where(ReleaseTrack.release_id==track.release_id,
                FileAsset.library_id==asset.library_id,FileAsset.status=='available',FileAsset.catalog_duplicate.is_(False))
            total,size,duration=db.execute(scope.with_only_columns(func.count(FileAsset.id),func.sum(cast(FileAsset.size,BigInteger)),
                func.sum(FileAsset.tags['duration'].as_float()))).one()
            rows=catalog(db,actor,catalog_query(release_id=track.release_id,limit=100,sort_by='title'))
            result.update(total_tracks=total,album_size_bytes=size,album_duration=duration,
                          tracks=[dict(id=t['id'],title=t['metadata'].get('title'),path=t['path']) for t in rows['items']])
        return result

    @app.put('/api/assets/{asset_id}/artwork-override')
    def assign_cover(asset_id: str, body: CoverInput, actor=Depends(auth), db=Depends(session)):
        asset=accessible_asset(db,actor,asset_id);rid=db.get(ReleaseTrack,asset.release_track_id).release_id
        state=db.get(ArtworkState,(actor.user_id,rid))
        if (state.version if state else 0)!=body.expected_version:
            raise HTTPException(409,'커버 설정이 변경됐습니다. 속성을 다시 여세요.')
        if sum((body.reset,body.filename is not None,body.content_base64 is not None))!=1:
            raise HTTPException(422,'이미지 파일 선택 또는 기본 커버 복원 중 하나를 선택하세요.')
        converted=None
        if not body.reset:
            if body.filename is not None:
                if db.get(RemoteAsset,asset_id):raise HTTPException(409,'외부 서버의 이미지 폴더는 열 수 없습니다. 사진 파일을 선택하세요.')
                path=resolve_asset(asset,db)
                candidate=next((p for p in image_candidates(path) if p.name==body.filename),None)
                if candidate is None:raise HTTPException(404,'같은 앨범 폴더에서 사진을 찾을 수 없습니다.')
                stat=candidate.stat();art=folder_image(str(candidate),stat.st_mtime_ns,stat.st_size)
            else:
                try:raw=base64.b64decode(body.content_base64,validate=True)
                except ValueError:raise HTTPException(422,'사진 데이터를 읽을 수 없습니다.') from None
                if len(raw)>32*1024*1024:raise HTTPException(413,'사진은 32MiB까지 지원합니다.')
                mime=image_type(raw);art=(raw,mime) if mime else None
            converted=thumbnails.renderer(art,960)
            if not converted or len(converted[0])>2*1024*1024:
                raise HTTPException(422,'사진을 읽을 수 없습니다. JPEG는 1억 6천만, PNG·WebP는 2천만 픽셀까지 지원합니다.')
        if state is None:db.add(ArtworkState(user_id=actor.user_id,release_id=rid,hidden=False,version=1))
        else:
            changed=db.execute(update(ArtworkState).where(ArtworkState.user_id==actor.user_id,ArtworkState.release_id==rid,
                ArtworkState.version==body.expected_version).values(hidden=False,version=body.expected_version+1))
            if changed.rowcount!=1:raise HTTPException(409,'다른 화면에서 커버 설정이 변경됐습니다.')
        if body.reset:db.execute(delete(ArtworkOverride).where(ArtworkOverride.user_id==actor.user_id,ArtworkOverride.release_id==rid))
        else:db.merge(ArtworkOverride(user_id=actor.user_id,release_id=rid,data=converted[0],digest=hashlib.sha256(converted[0]).hexdigest()))
        try:db.commit()
        except IntegrityError:
            db.rollback();raise HTTPException(409,'다른 화면에서 커버 설정이 변경됐습니다.') from None
        db.expire_all()
        return dict(**data(db,actor,rid),custom_artwork=not body.reset)
