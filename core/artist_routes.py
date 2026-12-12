from typing import Literal
from uuid import UUID
from fastapi import Depends, HTTPException, Query
from pydantic import BaseModel, ConfigDict, Field, model_validator
from .models import ArtistIndex
from .artists import index_asset, parse, project, identity, resolution_context, canonical_id
from sqlalchemy import select, func
from .models import FileAsset, TrackArtist, Library
from .rules import normalize
import hashlib
import json


class Credit(BaseModel):
    model_config = ConfigDict(extra='forbid')
    name: str = Field(min_length=1, max_length=500)
    role: Literal['primary', 'featured', 'album', 'composer', 'lyricist', 'remixer', 'conductor']
    musicbrainz_id: UUID | None = None

    @model_validator(mode='after')
    def trim(self):
        self.name = self.name.strip()
        if not self.name:
            raise ValueError('아티스트 이름을 입력하세요.')
        return self


class CreditsInput(BaseModel):
    model_config = ConfigDict(extra='forbid')
    expected_version: int = Field(ge=0)
    credits: list[Credit] | None = Field(max_length=100)


class SplitInput(BaseModel):
    model_config = ConfigDict(extra='forbid')
    names: list[str] = Field(min_length=2, max_length=30)
    expected_revision: str = Field(min_length=64, max_length=64)
    preview_revision: str | None = Field(default=None, min_length=64, max_length=64, pattern=r"^[0-9a-f]{64}$")

    @model_validator(mode='after')
    def valid_names(self):
        if 'preview_revision' in self.model_fields_set and self.preview_revision is None:
            raise ValueError('분리 미리보기 정보가 올바르지 않습니다.')
        self.names = [n.strip() for n in self.names]
        if any(not n or len(n)>500 for n in self.names) or len({normalize(n) for n in self.names}) != len(self.names):
            raise ValueError('서로 다른 아티스트 이름을 입력하세요.')
        return self


class InfoSearchInput(BaseModel):
    model_config = ConfigDict(extra='forbid')
    query: str = Field(min_length=1,max_length=200)


class InfoInput(BaseModel):
    model_config = ConfigDict(extra='forbid')
    musicbrainz_id: UUID | None = None


class ResolveApplyInput(BaseModel):
    model_config=ConfigDict(extra='forbid')
    token: str=Field(min_length=20,max_length=100)


class ResolveInput(BaseModel):
    model_config=ConfigDict(extra='forbid')
    release_id: UUID | None=None


class EvidenceResetInput(BaseModel):
    model_config=ConfigDict(extra='forbid')
    expected_version: int=Field(ge=0)


def data(index):
    return {'version': index.version, 'manual': index.override is not None, **index.values}


def install_artist_routes(app, auth, admin, session, accessible_asset, allowed_ids):
    @app.post('/api/browse/artists/{artist_id}/resolve')
    def resolve(artist_id: UUID,body: ResolveInput | None=None,actor=Depends(admin),db=Depends(session)):
        from .artist_enrichment import preview
        return preview(db,allowed_ids(db,actor),artist_id,release_hint=str(body.release_id) if body and body.release_id else None)

    @app.post('/api/browse/artists/{artist_id}/resolve/apply')
    def resolve_apply(artist_id: UUID,body: ResolveApplyInput,actor=Depends(admin),db=Depends(session)):
        from .artist_enrichment import apply_preview
        return apply_preview(db,allowed_ids(db,actor),artist_id,body.token)
    @app.get('/api/browse/artists/{artist_id}')
    def detail(artist_id: UUID,actor=Depends(auth),db=Depends(session)):
        from .artist_details import local_detail
        return local_detail(db,allowed_ids(db,actor),artist_id)

    @app.post('/api/browse/artists/{artist_id}/info')
    def info(artist_id: UUID,body: InfoInput | None=None,actor=Depends(admin),db=Depends(session)):
        from .artist_details import update_info
        return update_info(db,allowed_ids(db,actor),artist_id,str(body.musicbrainz_id) if body and body.musicbrainz_id else None)

    @app.post('/api/browse/artists/{artist_id}/info/search')
    def search_info(artist_id: UUID,body: InfoSearchInput,actor=Depends(admin),db=Depends(session)):
        from .artist_details import search_info
        return search_info(db,allowed_ids(db,actor),artist_id,body.query)

    def targets(db, actor, aid):
        aid=canonical_id(db,aid)
        query = select(FileAsset.id).join(TrackArtist, TrackArtist.asset_id==FileAsset.id).join(Library).where(
            TrackArtist.artist_id==str(aid),FileAsset.library_id.in_(allowed_ids(db,actor)),
            FileAsset.status=='available',Library.status.notin_(['unavailable','not_scanned']))
        return list(db.scalars(query.distinct().order_by(FileAsset.id)))

    def revision(db, assets):
        rows = list(db.execute(select(ArtistIndex.asset_id, ArtistIndex.source_hash, ArtistIndex.version)
            .where(ArtistIndex.asset_id.in_(assets)).order_by(ArtistIndex.asset_id)))
        return hashlib.sha256(json.dumps([tuple(r) for r in rows]).encode()).hexdigest()

    @app.get('/api/browse/artists/{artist_id}/split')
    def preview_split(artist_id: UUID, actor=Depends(admin), db=Depends(session)):
        artist_id=canonical_id(db,artist_id)
        assets=targets(db,actor,artist_id)
        if not assets: raise HTTPException(404,'아티스트를 찾을 수 없습니다.')
        names=list(db.scalars(select(TrackArtist.credited_name).where(TrackArtist.artist_id==str(artist_id),
            TrackArtist.asset_id.in_(assets)).distinct()))
        return dict(tracks=len(assets),names=sorted(names),revision=revision(db,assets))

    def plan_split(db, actor, artist_id, body, *, apply=False, offset=0):
        artist_id = str(canonical_id(db, artist_id))
        assets = targets(db, actor, artist_id)
        if apply:
            # Lock scalar source IDs without loading raw metadata for the whole artist.
            list(db.scalars(select(FileAsset.id).where(FileAsset.id.in_(assets)).order_by(FileAsset.id).with_for_update()))
            if assets != targets(db, actor, artist_id):
                raise HTTPException(409, '아티스트 정보가 변경됐습니다. 다시 열어 주세요.')
        current_revision = revision(db, assets)
        if not assets or current_revision != body.expected_revision:
            raise HTTPException(409, '아티스트 정보가 변경됐습니다. 다시 열어 주세요.')
        identified = resolution_context(db)[1]
        artists = []
        for name in body.names:
            mbid = identified.get(normalize(name))
            artists.append(dict(id=identity(name, mbid), name=name, musicbrainz_id=mbid))
        if len({artist['id'] for artist in artists}) != len(artists):
            raise HTTPException(422, '서로 다른 이름이 같은 아티스트로 연결됩니다. 분리할 이름을 확인해 주세요.')
        plan = [2, artist_id, current_revision, [[artist['name'], artist['musicbrainz_id']] for artist in artists]]
        preview_revision = hashlib.sha256(json.dumps(plan, ensure_ascii=False).encode()).hexdigest()
        if body.preview_revision is not None and body.preview_revision != preview_revision:
            raise HTTPException(409, '아티스트 정보가 변경됐습니다. 다시 열어 주세요.')
        items = []
        selected = assets if apply else assets[offset:offset+20]
        for start in range(0, len(selected), 100):
            batch = selected[start:start+100]
            rows = db.execute(select(FileAsset, ArtistIndex).join(ArtistIndex, FileAsset.id == ArtistIndex.asset_id)
                .where(FileAsset.id.in_(batch)).order_by(FileAsset.id)).all()
            if len(rows) != len(batch):
                raise HTTPException(409, '아티스트 색인을 다시 확인하세요.')
            for asset, row in rows:
                before = row.values['artist_credits']
                occupied = {(c['role'], c['id']) for c in before if c['id'] != artist_id}
                credits = []
                for credit in before:
                    role = credit['role']
                    if credit['id'] != artist_id:
                        credits.append(dict(name=credit['name'], role=role, musicbrainz_id=credit['musicbrainz_id']))
                        continue
                    for artist in artists:
                        key = (role, artist['id'])
                        if key not in occupied:
                            occupied.add(key)
                            credits.append(dict(name=artist['name'], role=role, musicbrainz_id=artist['musicbrainz_id']))
                if len(credits) > 100:
                    raise HTTPException(422, '한 곡의 참여자는 100명까지 지정할 수 있습니다.')
                if apply:
                    index_asset(db, asset, override_change=True, override=credits, expected=row.version)
                else:
                    # Match the effective credits that index_asset will store.
                    positions = {}
                    after = []
                    for credit in credits:
                        role = credit['role']
                        position = positions.get(role, 0)
                        positions[role] = position + 1
                        after.append(dict(**credit, position=position, source='manual',
                                          id=identity(credit['name'], credit['musicbrainz_id'])))
                    if row.override == credits:
                        after = before
                    items.append(dict(id=asset.id, title=asset.tags.get('title') or '', manual=row.override is not None,
                                      before=before, after=after))
        if not apply:
            return dict(total=len(assets), items=items, page_size=20, preview_revision=preview_revision)
        db.commit()
        return dict(tracks=len(assets), artists=[dict(id=a['id'], name=a['name']) for a in artists])

    @app.post('/api/browse/artists/{artist_id}/split-preview')
    def split_preview(artist_id: UUID, body: SplitInput, offset: int=Query(default=0, ge=0),
                      actor=Depends(admin), db=Depends(session)):
        return plan_split(db, actor, artist_id, body, offset=offset)

    @app.post('/api/browse/artists/{artist_id}/split')
    def split(artist_id: UUID, body: SplitInput, actor=Depends(admin), db=Depends(session)):
        if body.preview_revision is None:
            raise HTTPException(422, '아티스트 분리 미리보기를 먼저 확인해 주세요.')
        return plan_split(db, actor, artist_id, body, apply=True)

    @app.get('/api/assets/{asset_id}/artists')
    def read(asset_id: UUID, actor=Depends(auth), db=Depends(session)):
        asset = accessible_asset(db, actor, str(asset_id))
        row = db.get(ArtistIndex, asset.id)
        if row:
            return data(row)
        credits, issues = parse(asset.tags, asset.raw_tags)
        credits = [{**c, 'id': identity(c['name'], c['musicbrainz_id'])} for c in credits]
        return {'version': 0, 'manual': False, **project(credits, asset.tags, issues)}

    @app.put('/api/assets/{asset_id}/artists')
    def write(asset_id: UUID, body: CreditsInput, actor=Depends(admin), db=Depends(session)):
        asset = accessible_asset(db, actor, str(asset_id))
        # Lock the source revision while replacing its derived credit rows.
        from sqlalchemy import select
        from .models import FileAsset
        db.execute(select(FileAsset.id).where(FileAsset.id == asset.id).with_for_update())
        db.refresh(asset)
        row = index_asset(db, asset, override_change=True,
                          override=None if body.credits is None else [c.model_dump(mode='json') for c in body.credits],
                          expected=body.expected_version,resolution=resolution_context(db,exclude_asset_id=asset.id) if body.credits is None else None)
        result = data(row)
        db.commit()
        return result

    @app.delete('/api/assets/{asset_id}/artist-evidence')
    def reset_evidence(asset_id: UUID,body: EvidenceResetInput,actor=Depends(admin),db=Depends(session)):
        asset=accessible_asset(db,actor,str(asset_id))
        db.execute(select(FileAsset.id).where(FileAsset.id==asset.id).with_for_update());db.refresh(asset)
        old=db.get(ArtistIndex,asset.id)
        if (old.version if old else 0)!=body.expected_version:raise HTTPException(409,'아티스트 정보가 변경됐습니다. 다시 열어 주세요.')
        row=index_asset(db,asset,evidence_change=True,evidence=None,expected=body.expected_version)
        if row.version!=body.expected_version:
            from .queue_revision import catalog_changed
            catalog_changed(db)
        result=data(row);db.commit();return result
