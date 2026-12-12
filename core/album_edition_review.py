"""Review a local album's recorded edition tags before explicitly separating its tracks."""
from collections import defaultdict
from dataclasses import dataclass, field
import hashlib
import json
import re
from sys import maxsize
from uuid import UUID, uuid4

from fastapi import Depends, HTTPException, Request, Response
from pydantic import BaseModel, ConfigDict, ValidationError
from sqlalchemy import exists, or_, select, update
from sqlalchemy.exc import DBAPIError

from .album_groups import lock_album_library, manual_album_edition_group, musicbrainz_release_id
from .models import (AlbumUserState, ArtworkOverride, ArtworkState, FileAsset, Library, Release,
                     ReleaseRedirect, ReleaseTrack, RemoteAsset, RemoteSource)
from .queue_revision import catalog_changed
from .scanner import album_scope_key

PAGE_SIZE = 20
REVISION = re.compile(r'[a-f0-9]{64}')


class ApplyInput(BaseModel):
    model_config = ConfigDict(extra='forbid', strict=True)
    preview_revision: str
    keep_musicbrainz_release_id: str
    acknowledge_shared_state: bool


def invalid():
    return HTTPException(422, '발매판 정보와 미리보기 확인 상태를 확인해 주세요.')


def conflict():
    return HTTPException(409, '앨범의 곡이나 설정이 바뀌었습니다. 변경 내용을 다시 확인해 주세요.')


def missing():
    return HTTPException(404, '곡을 찾을 수 없습니다.')


async def apply_input(request: Request):
    raw = bytearray()
    async for chunk in request.stream():
        if len(raw) + len(chunk) > 4096:
            raise invalid()
        raw.extend(chunk)
    try:
        body = ApplyInput.model_validate_json(raw)
    except ValidationError:
        raise invalid() from None
    keep = body.keep_musicbrainz_release_id
    if (not REVISION.fullmatch(body.preview_revision) or musicbrainz_release_id([keep]) != keep
            or not body.acknowledge_shared_state):
        raise invalid()
    return body


def page_parameters(request):
    offset, revision = 0, ''
    seen = set()
    for key, value in request.query_params.multi_items():
        if key in seen:
            raise invalid()
        seen.add(key)
        if key == 'offset' and re.fullmatch(r'[+-]?[0-9]+', value):
            digits = value.lstrip('+-').lstrip('0')
            if len(digits) > len(str(maxsize)):
                raise invalid()
            offset = int(digits or '0')
            if offset > maxsize or (offset and value.startswith('-')):
                raise invalid()
        elif key == 'preview_revision' and REVISION.fullmatch(value):
            revision = value
        else:
            raise invalid()
    return offset, revision


def asset_uuid(value):
    try:
        return str(UUID(value))
    except ValueError:
        raise invalid() from None


def fingerprint(value):
    return hashlib.sha256(json.dumps(value, ensure_ascii=False, sort_keys=True).encode()).hexdigest()


@dataclass
class EditionPlan:
    release_id: str
    library_id: str
    status: str = 'blocked'
    block_reasons: list = field(default_factory=list)
    preview_revision: str | None = None
    groups: list = field(default_factory=list)
    items: list = field(default_factory=list)
    impact: dict = field(default_factory=lambda: {
        'album_preference_rows': 0, 'artwork_state_rows': 0, 'artwork_override_rows': 0,
    })
    tracks: dict = field(default_factory=lambda: defaultdict(list))
    scopes: dict = field(default_factory=lambda: defaultdict(set))
    track_count: int = 0
    album_title: str = ''

    def preview(self, offset):
        return dict(release_id=self.release_id, status=self.status, block_reasons=self.block_reasons,
                    preview_revision=self.preview_revision, total=len(self.items), track_count=self.track_count,
                    page_size=PAGE_SIZE, groups=self.groups, items=self.items[offset:offset+PAGE_SIZE],
                    impact=self.impact)


def anchor(db, asset):
    return db.execute(select(FileAsset.library_id, ReleaseTrack.release_id).select_from(FileAsset)
                      .join(ReleaseTrack, ReleaseTrack.id == FileAsset.release_track_id)
                      .where(FileAsset.id == asset)).one_or_none()


def state_signature(db, plan):
    fields = (
        ('album_preference_rows', AlbumUserState, (AlbumUserState.version, AlbumUserState.values)),
        ('artwork_state_rows', ArtworkState, (ArtworkState.version, ArtworkState.hidden)),
        ('artwork_override_rows', ArtworkOverride, (ArtworkOverride.digest,)),
    )
    result = []
    for label, table, columns in fields:
        rows = [list(row) for row in db.execute(select(table.user_id, *columns)
                .where(table.release_id == plan.release_id).order_by(table.user_id))]
        plan.impact[label] = len(rows)
        result.append(fingerprint(rows))
    return result


def read_plan(db, actor, allowed_ids, asset, *, applying):
    location = anchor(db, asset)
    if location is None or location.library_id not in allowed_ids(db, actor):
        raise missing()
    library, release = location
    plan = EditionPlan(release, library)
    if applying:
        if not lock_album_library(db, library) or anchor(db, asset) != location:
            raise conflict()
    library_status = db.scalar(select(Library.status).where(Library.id == library))
    remote = db.scalar(select(exists().where(RemoteSource.library_id == library)))
    release_query = select(Release.library_id, Release.grouping_key, Release.title).where(Release.id == release)
    if applying:
        release_query = release_query.with_for_update()
    album = db.execute(release_query).one_or_none()
    if album is None:
        raise conflict()
    plan.album_title = album.title
    cross_library = db.scalar(select(select(ReleaseTrack.id)
        .join(FileAsset, FileAsset.release_track_id == ReleaseTrack.id)
        .where(ReleaseTrack.release_id == release, FileAsset.library_id != library).exists()))
    if album.library_id != library or cross_library:
        plan.block_reasons.append('cross_library_membership')
        return plan
    redirected = db.scalar(select(exists().where(or_(
        ReleaseRedirect.source_id == release, ReleaseRedirect.target_id == release))))
    if remote:
        plan.block_reasons.append('remote_release')
    if library_status in ('unavailable', 'not_scanned'):
        plan.block_reasons.append('library_unavailable')
    if redirected:
        plan.block_reasons.append('redirected_release')
    if plan.block_reasons:
        return plan

    evidence = ['album-edition-review-v1', library, library_status, release, album.grouping_key, album.title]
    reasons = set()
    groups = defaultdict(int)
    track_editions = {}
    tags = FileAsset.tags
    rows = db.execute(select(
        ReleaseTrack.id, FileAsset.id, FileAsset.status, tags['title'].as_string(),
        FileAsset.content_hash, FileAsset.relative_path, tags['musicbrainz_release_id'],
        tags['disc_number'], tags['track_number'], tags['album'].as_string(), RemoteAsset.asset_id,
    ).select_from(ReleaseTrack).outerjoin(FileAsset, FileAsset.release_track_id == ReleaseTrack.id)
        .outerjoin(RemoteAsset, RemoteAsset.asset_id == FileAsset.id)
        .where(ReleaseTrack.release_id == release).order_by(ReleaseTrack.id, FileAsset.id))
    for track, file, status, title, digest, relative, tag, disc, number, tagged_album, remote_asset in rows:
        if file is None:
            reasons.add('unindexed_track')
            track_editions[track] = None
            evidence.append([track])
            continue
        if remote_asset is not None:
            reasons.add('remote_release')
        edition = musicbrainz_release_id(tag)
        reason = 'musicbrainz_release_id'
        if edition is None:
            reason = 'missing_release_id' if tag is None or tag == [] else 'ambiguous_release_id'
            reasons.add('unresolved_release_id')
        else:
            groups[edition] += 1
            scope = album_scope_key(relative, tagged_album) if relative and tagged_album else None
            plan.scopes[edition].add(scope)
        if track in track_editions and track_editions[track] != edition:
            reasons.add('conflicting_track_release_ids')
        track_editions[track] = edition
        plan.items.append(dict(asset_id=file, track_id=track, title=title or '', disc_number=disc,
                               track_number=number, availability=status, musicbrainz_release_id=edition, reason=reason))
        evidence.append([track, file, status, title or '', digest, relative, [tag, disc, number, tagged_album]])

    for track, edition in track_editions.items():
        if edition is not None:
            plan.tracks[edition].append(track)
    plan.groups = [dict(musicbrainz_release_id=edition, asset_count=groups[edition],
                        track_count=len(plan.tracks[edition])) for edition in sorted(groups)]
    plan.track_count = len(track_editions)
    plan.block_reasons = sorted(reasons)
    plan.preview_revision = fingerprint([*evidence, state_signature(db, plan)])
    if not reasons:
        plan.status = 'ready' if len(plan.groups) >= 2 else 'not_mixed'
    return plan


def apply_plan(db, plan, keep):
    for group in plan.groups:
        edition = group['musicbrainz_release_id']
        if edition == keep:
            release = db.get(Release, plan.release_id)
            release.grouping_key = manual_album_edition_group(release.id, edition, plan.scopes[edition])
        else:
            release_id = str(uuid4())
            release = Release(id=release_id, library_id=plan.library_id, title=plan.album_title,
                              grouping_key=manual_album_edition_group(release_id, edition, plan.scopes[edition]))
            db.add(release)
            db.flush()
            tracks = plan.tracks[edition]
            changed = db.execute(update(ReleaseTrack).where(
                ReleaseTrack.release_id == plan.release_id, ReleaseTrack.id.in_(tracks))
                .values(release_id=release.id).execution_options(synchronize_session=False))
            if changed.rowcount != len(tracks):
                raise conflict()
        group['release_id'] = release.id
    db.execute(update(Library).where(Library.id == plan.library_id)
               .values(catalog_revision=Library.catalog_revision+1).execution_options(synchronize_session=False))
    catalog_changed(db)


def handle_db_error(error):
    code = getattr(error.orig, 'sqlstate', None)
    sqlite_code = getattr(error.orig, 'sqlite_errorcode', None)
    if code in ('40001', '40P01') or sqlite_code in (5, 6, 517):
        raise conflict() from None
    raise error


def install_routes(app, admin, session, allowed_ids):
    @app.get('/api/assets/{asset_id}/album-edition-preview')
    def preview(asset_id: str, request: Request, response: Response, actor=Depends(admin), db=Depends(session)):
        asset, (offset, revision) = asset_uuid(asset_id), page_parameters(request)
        connection = db.connection(execution_options={'isolation_level': 'REPEATABLE READ'}
                                   if db.get_bind().dialect.name == 'postgresql' else None)
        if connection.dialect.name == 'postgresql':
            connection.exec_driver_sql('SET TRANSACTION READ ONLY')
        elif connection.dialect.name == 'sqlite':
            connection.exec_driver_sql('BEGIN')
        try:
            plan = read_plan(db, actor, allowed_ids, asset, applying=False)
            if revision and revision != plan.preview_revision:
                raise conflict()
        except DBAPIError as error:
            handle_db_error(error)
        response.headers['Cache-Control'] = 'no-store'
        return plan.preview(offset)

    @app.post('/api/assets/{asset_id}/album-edition-apply')
    def apply(asset_id: str, response: Response, actor=Depends(admin), db=Depends(session),
              input: ApplyInput = Depends(apply_input)):
        try:
            plan = read_plan(db, actor, allowed_ids, asset_uuid(asset_id), applying=True)
            if plan.status != 'ready' or plan.preview_revision != input.preview_revision:
                raise conflict()
            if not plan.tracks[input.keep_musicbrainz_release_id]:
                raise invalid()
            apply_plan(db, plan, input.keep_musicbrainz_release_id)
            db.commit()
        except DBAPIError as error:
            handle_db_error(error)
        response.headers['Cache-Control'] = 'no-store'
        return dict(release_id=plan.release_id, groups=plan.groups)
