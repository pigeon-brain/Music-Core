from typing import Literal
from uuid import UUID
from fastapi import Depends, HTTPException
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

    @model_validator(mode='after')
    def valid_names(self):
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

    @app.post('/api/browse/artists/{artist_id}/split')
    def split(artist_id: UUID, body: SplitInput, actor=Depends(admin), db=Depends(session)):
        artist_id=canonical_id(db,artist_id)
        identified=resolution_context(db)[1]
        assets=targets(db,actor,artist_id)
        # Lock scalar source IDs without loading raw metadata for the whole
        # artist. Subsequent edits hydrate at most 100 source rows at a time.
        list(db.scalars(select(FileAsset.id).where(FileAsset.id.in_(assets)).order_by(FileAsset.id).with_for_update()))
        if not assets or revision(db,assets)!=body.expected_revision:
            raise HTTPException(409,'아티스트 정보가 변경됐습니다. 분리 화면을 다시 열어 주세요.')
        for start in range(0,len(assets),100):
            for asset in db.scalars(select(FileAsset).where(FileAsset.id.in_(assets[start:start+100]))):
                row=db.get(ArtistIndex,asset.id)
                if row is None: raise HTTPException(409,'아티스트 색인을 다시 확인하세요.')
                credits=[]
                for c in row.values['artist_credits']:
                    names=body.names if c['id']==str(artist_id) else [c['name']]
                    for name in names:
                        credits.append(dict(name=name,role=c['role'],musicbrainz_id=identified.get(normalize(name)) if c['id']==str(artist_id) else c['musicbrainz_id']))
                if len(credits)>100: raise HTTPException(422,'한 곡의 참여자는 100명까지 지정할 수 있습니다.')
                index_asset(db,asset,override_change=True,override=credits,expected=row.version)
        db.commit()
        return dict(tracks=len(assets),artists=[dict(id=identity(n,identified.get(normalize(n))),name=n) for n in body.names])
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
