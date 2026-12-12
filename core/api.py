import hashlib
import json
import secrets
from dataclasses import dataclass
from datetime import datetime, timezone
from pathlib import Path
from typing import Literal
from uuid import UUID
from contextlib import asynccontextmanager

from fastapi import Depends, FastAPI, Header, HTTPException, Request, Query
from fastapi.responses import FileResponse, JSONResponse, Response
from fastapi.staticfiles import StaticFiles
from pydantic import BaseModel, ConfigDict, Field, model_validator
from sqlalchemy import DateTime, cast, func, select, update, text
from sqlalchemy.exc import IntegrityError
from sqlalchemy.orm import load_only

from .models import ApiToken, FileAsset, Library, ListenEvent, Playlist, ProviderMapping, ProviderUserState, ReleaseTrack, UserTags, CoreUserState, ScanJob, database
from .jobs import ScanJobs, job_data
from .sync import INSTANCE, sync_state
from .imported_state import merge_states, timestamp
from .media import issue_ticket, resolve_asset, resolve_ticket, resolve_playable
from .providers import NavidromeAdapter
from .rules import FIELDS, OPERATORS, Rule, evaluate, normalize, validate_tree
from .scanner import root_identity, scan
from .settings import Settings
from .access import TrustedAccess
from .playback import PlaybackService, install_playback_routes
from .playback_compression import PlaybackCompression
from .thumbnail_cache import ThumbnailCache
from .artwork import image_type
from .artwork_warmer import ArtworkWarmer, ForegroundArtworkPriority
from .albums import AlbumCatalog
from .lyrics import lyrics_for
from .offline import install_offline_routes
from .offline_playlists import install_offline_playlist_routes
from .playlist_files import install_playlist_file_routes
from .source_playlists import install_source_playlist_routes
from .source_playlist_sync import SourcePlaylistSync, install_link_routes
from .filter_presets import install_filter_preset_routes
from .models import PreferenceReceipt
from .discovery import Discovery,install_discovery_routes
from .autodj import AutoDJ,install_autodj_route
from . import artists
from .stream_quality import install_routes as install_quality_routes
from .transcode import Transcoder
from .models import ArtistIndex, TrackArtist
from .remote_sources import RemoteSources, install_routes as install_source_routes
from .remote_media import RemoteMedia
from .remote_offline import RemoteOfflineCache
from .remote_artwork import RemoteArtwork, lyrics as remote_lyrics
from .models import RemoteAsset, RemoteSource
from .models import ArtworkState, ArtworkOverride, AlbumUserState, Release
from .artwork_actions import install_routes as install_artwork_routes
from .album_edition_review import install_routes as install_album_edition_routes
from . import catalog_index
from .catalog_sql import CatalogSQL
from .folders import install_folder_routes


class Payload(BaseModel):
    model_config = ConfigDict(extra="forbid")


class LibraryInput(Payload):
    name: str = Field(min_length=1, max_length=200)
    path: str = Field(min_length=1, max_length=2000)


class CatalogQuery(Payload):
    query: str = Field(default="", max_length=500)
    library_ids: list[str] = Field(default_factory=list, max_length=100)
    asset_ids: list[str] = Field(default_factory=list, max_length=5000)
    rule: Rule | None = None
    sort_by: Literal["title", "artist", "album", "year", "added_at", "play_count", "total_play_count"] = "title"
    descending: bool = False
    limit: int = Field(default=100, ge=1, le=5000)
    offset: int = Field(default=0, ge=0)
    selection_limit: int | None = Field(default=None, ge=1, le=5000, strict=True)
    include_unavailable: bool = True
    release_id: str | None = None
    artist_id: UUID | None = None
    artist_name: str | None = Field(default=None, max_length=500)

    @model_validator(mode="after")
    def check_rule(self):
        if self.rule:
            validate_tree(self.rule)
        return self


class PlaylistInput(Payload):
    name: str = Field(min_length=1, max_length=200)
    kind: Literal["SMART", "STATIC"] = "SMART"
    rule: Rule | None = None
    entries: list[str] = Field(default_factory=list, max_length=5000)
    sort_by: Literal["title", "artist", "album", "year", "added_at", "play_count", "total_play_count"] = "title"
    limit: int = Field(default=100, ge=1, le=5000)
    expected_version: int | None = Field(default=None, ge=1)

    @model_validator(mode="after")
    def check_kind(self):
        if self.kind == "SMART":
            if self.rule is None or self.entries:
                raise ValueError("스마트 목록에는 규칙이 필요하며 곡 ID를 직접 넣을 수 없습니다.")
            validate_tree(self.rule)
        elif self.rule is not None:
            raise ValueError("일반 목록에는 규칙을 넣을 수 없습니다.")
        return self


class TagsInput(Payload):
    values: dict[str, list[str]]
    expected_version: int = Field(ge=0)

    @model_validator(mode="after")
    def bounds(self):
        import re
        if len(self.values) > 50:
            raise ValueError("사용자 태그는 최대 50개 필드까지 허용합니다.")
        for key, values in self.values.items():
            if not re.fullmatch(r"[\w-]{1,64}", key) or len(values) > 50 or any(not v.strip() or len(v) > 200 for v in values):
                raise ValueError("태그 이름·값의 길이나 형식이 올바르지 않습니다.")
        return self


class PreferenceInput(Payload):
    expected_version: int = Field(ge=0)
    operation_id: UUID | None = None
    favorite: bool | None = None
    rating: float | None = Field(default=None, ge=0, le=5, multiple_of=0.5, strict=True, allow_inf_nan=False)

    @model_validator(mode='after')
    def nonempty(self):
        if not ({'favorite', 'rating'} & self.model_fields_set):
            raise ValueError('변경할 좋아요 또는 별점을 지정하세요.')
        return self


class TokenInput(Payload):
    user_id: str = Field(min_length=1, max_length=100, pattern=r"^[A-Za-z0-9_-]+$")
    library_ids: list[str] = Field(max_length=100)


class MappingInput(Payload):
    instance: str = Field(min_length=1, max_length=200)
    external_id: str = Field(min_length=1, max_length=200)
    asset_id: str


class SyncInput(Payload):
    library_id: str
    verify_duplicate_paths: bool = False


class HistoryInput(Payload):
    event_id: UUID
    asset_id: str
    source: str = Field(min_length=1, max_length=100)
    session_id: str = Field(min_length=1, max_length=100)
    played_at: datetime
    listened_seconds: float = Field(gt=0, le=86400, allow_inf_nan=False)

    @model_validator(mode="after")
    def timestamp(self):
        if self.played_at.tzinfo is None or self.played_at > datetime.now(timezone.utc):
            raise ValueError("재생 시각에는 시간대가 필요하며 미래일 수 없습니다.")
        return self


class OfflineHistoryInput(HistoryInput):
    user_id: str = Field(min_length=1, max_length=100)
    source: Literal['android-offline-v2'] = 'android-offline-v2'


@dataclass
class Principal:
    user_id: str
    admin: bool
    library_ids: list[str]
    auth_mode: str = "token"
    credential_digest: str = ""


def create_app(settings: Settings):
    engine, factory = database(settings.database_url)
    scans = ScanJobs(factory, settings.scan_interval_seconds, settings.scan_on_startup)
    sources = RemoteSources(factory, settings.admin_token)
    source_playlist_sync = SourcePlaylistSync(factory, sources, settings.admin_token,
        settings.source_playlist_sync_interval_seconds)
    remote_offline = RemoteOfflineCache(settings, factory, sources)
    scans.scan_library = sources.scan_library
    playback = PlaybackService(settings.admin_token)
    from .playback_events import PlaybackEvents
    playback.events = PlaybackEvents()
    playback.sources = sources
    transcoder = Transcoder(settings)
    album_catalog = AlbumCatalog()
    artist_catalog = artists.ArtistCatalog()
    from .artwork_renderer import ArtworkRenderer
    artwork_renderer = ArtworkRenderer(settings.artwork_max_jobs, settings.ffmpeg)
    remote_artwork = RemoteArtwork(sources, renderer=artwork_renderer)
    thumbnail_cache = ThumbnailCache(settings.artwork_cache_dir, settings.artwork_cache_bytes, settings.artwork_max_jobs, renderer=artwork_renderer)
    artwork_warmer = ArtworkWarmer(factory, thumbnail_cache, settings.artwork_precache, settings.artwork_max_jobs)
    original_scan = sources.scan_library
    def scan_and_precache(factory, library_id, progress=None, **options):
        report = original_scan(factory, library_id, progress=progress, **options)
        if report.get('status') in {'complete', 'partial'} and any(report.get(k,0) for k in ('added','updated','moved')):
            # Navidrome phase_1_folders.go enqueues only after the DB commits.
            artwork_warmer.submit(library_id)
        return report
    sources.scan_library = scan_and_precache
    scans.scan_library = scan_and_precache
    @asynccontextmanager
    async def lifespan(_):
        artists.backfill(factory)
        artists.refresh_split_candidates(factory)
        catalog_index.backfill(factory)
        playback.recover(factory)
        scans.start()
        autodj.start()
        source_playlist_sync.start()
        artwork_warmer.start()
        try:
            yield
        finally:
            await transcoder.close()
            autodj.stop()
            source_playlist_sync.stop()
            scans.stop()
            artwork_warmer.stop()
            artwork_renderer.close()
    app = FastAPI(title="Music Core", version="0.1.0", docs_url=None, redoc_url=None, openapi_url=None, lifespan=lifespan)
    app.add_middleware(PlaybackCompression)
    app.add_middleware(ForegroundArtworkPriority, warmer=artwork_warmer)
    app.state.scans = scans
    app.state.sources = sources
    app.state.source_playlist_sync = source_playlist_sync
    app.state.remote_offline = remote_offline
    app.state.artwork_warmer = artwork_warmer
    app.state.playback = playback
    app.state.transcoder = transcoder
    app.state.factory, app.state.engine = factory, engine
    access = TrustedAccess(settings)
    app.state.trusted_access = access

    @app.exception_handler(ValueError)
    async def bad_value(_, error):
        return JSONResponse(status_code=400, content={"detail": str(error)})

    @app.exception_handler(IntegrityError)
    async def conflict(_, __):
        return JSONResponse(status_code=409, content={"detail": "이미 등록됐거나 다른 요청과 충돌했습니다. 새로고침하세요."})

    def session():
        with factory() as db:
            yield db

    def auth(request: Request, authorization: str | None = Header(default=None)):
        owner_digest = hashlib.sha256(settings.admin_token.encode()).hexdigest()
        if not authorization:
            mode = access.mode(request)
            if mode:
                return Principal("owner", True, [], mode, owner_digest)
            raise HTTPException(401, "Core 접속 토큰을 입력하세요.")
        if not authorization.startswith("Bearer "):
            raise HTTPException(401, "인증 형식이 올바르지 않습니다.")
        token = authorization[7:]
        digest = hashlib.sha256(token.encode()).hexdigest()
        if secrets.compare_digest(digest, hashlib.sha256(settings.admin_token.encode()).hexdigest()):
            return Principal("owner", True, [], "token", digest)
        with factory() as db:
            saved = db.scalar(select(ApiToken).where(ApiToken.digest == digest, ApiToken.revoked.is_(False)))
            if saved is None:
                raise HTTPException(401, "토큰이 유효하지 않거나 폐기됐습니다.")
            return Principal(saved.user_id, False, saved.library_ids, "token", digest)

    def admin(actor=Depends(auth)):
        if not actor.admin:
            raise HTTPException(403, "관리자 권한이 필요합니다.")
        return actor

    playback.events.install(app, auth)

    install_source_routes(app, sources, admin, session, scans)

    def allowed_ids(db, actor):
        return list(db.scalars(select(Library.id))) if actor.admin else actor.library_ids

    def accessible_asset(db, actor, asset_id):
        asset = db.get(FileAsset, asset_id)
        if asset is None or (not actor.admin and asset.library_id not in actor.library_ids):
            raise HTTPException(404, "곡을 찾을 수 없습니다.")
        return asset

    def catalog(db, actor, query, *, all_items=False):
        permitted = allowed_ids(db, actor)
        if query.library_ids and not set(query.library_ids) <= set(permitted):
            raise HTTPException(403, "이 라이브러리에 접근할 권한이 없습니다.")
        scope = query.library_ids or permitted
        # Scalar rows avoid constructing thousands of ORM objects and loading raw
        # metadata that the catalog never returns. Rules still use identical values.
        statement = select(FileAsset.id, FileAsset.library_id, FileAsset.relative_path, FileAsset.status,
            FileAsset.tags, FileAsset.added_at, ReleaseTrack.id, ReleaseTrack.recording_id, ReleaseTrack.release_id,
            Library.status).join(ReleaseTrack).join(Library, FileAsset.library_id == Library.id).outerjoin(ArtistIndex, ArtistIndex.asset_id == FileAsset.id)
        statement = statement.where(FileAsset.library_id.in_(scope))
        if query.asset_ids:
            statement = statement.where(FileAsset.id.in_(query.asset_ids))
        if query.release_id:
            from .album_groups import canonical_release
            statement = statement.where(ReleaseTrack.release_id == canonical_release(db,query.release_id))
        if query.artist_id or query.artist_name:
            statement = statement.where(FileAsset.id.in_(artists.artist_assets(query.artist_id, query.artist_name)))
        if query.query:
            statement = statement.where(FileAsset.search_text.contains(normalize(query.query), autoescape=True) |
                FileAsset.id.in_(select(TrackArtist.asset_id).where(TrackArtist.name_key.contains(normalize(query.query), autoescape=True))))
        planner = CatalogSQL(db, actor.user_id, scope, query)
        page_total, page_ids = planner.page(query, all_items)
        summary = {}
        if query.selection_limit is not None:
            summary['selection_storage'] = planner.selection_storage(query)
        if not page_ids:
            return {'total': page_total, 'items': [], **summary}
        statement = statement.where(FileAsset.id.in_(page_ids))
        user_tag_query=select(UserTags).where(UserTags.user_id==actor.user_id)
        preference_query=select(CoreUserState).where(CoreUserState.user_id==actor.user_id)
        provider_query=select(ProviderUserState.asset_id,ProviderUserState.instance,ProviderUserState.values).where(ProviderUserState.user_id==actor.user_id)
        history_query=select(ListenEvent.recording_id,func.count(),func.max(ListenEvent.played_at)).where(ListenEvent.user_id==actor.user_id)
        if page_ids is not None:
            recording_ids=select(ReleaseTrack.recording_id).join(FileAsset,FileAsset.release_track_id==ReleaseTrack.id).where(FileAsset.id.in_(page_ids))
            user_tag_query=user_tag_query.where(UserTags.recording_id.in_(recording_ids))
            preference_query=preference_query.where(CoreUserState.recording_id.in_(recording_ids))
            provider_query=provider_query.where(ProviderUserState.asset_id.in_(page_ids))
            history_query=history_query.where(ListenEvent.recording_id.in_(recording_ids))
        user_tags={t.recording_id:t for t in db.scalars(user_tag_query)}
        core_state={t.recording_id:t for t in db.scalars(preference_query)}
        provider_state=merge_states(db.execute(provider_query))
        history={row[0]:(row[1],row[2]) for row in db.execute(history_query.group_by(ListenEvent.recording_id))}
        results = []
        rows = db.execute(statement).all()
        artist_values = artists.values_for(db, (row[0] for row in rows))
        for asset_id, library_id, path, asset_status, metadata, added_at, track_id, recording_id, release_id, library_status in rows:
            metadata = {**metadata, **artist_values.get(asset_id, {})}
            tags = user_tags.get(recording_id)
            count, last = history.get(recording_id, (0, None))
            available = asset_status == "available" and library_status not in {"unavailable", "not_scanned"}
            if not query.include_unavailable and not available:
                continue
            source_state = provider_state.get(asset_id, {})
            preference = core_state.get(recording_id)
            fields = {**metadata, **(source_state or {}),
                      **(preference.values if preference else {}),
                      "added_at": added_at, "play_count": count, "last_played": last,
                      "total_play_count": count + source_state.get('imported_play_count', 0),
                      "total_last_played": max(filter(None, [timestamp(last), source_state.get('imported_last_played')]), default=None),
                      **{f"user.{key}": value for key, value in (tags.values if tags else {}).items()}}
            results.append({"id": asset_id, "library_id": library_id, "recording_id": recording_id,
                            "release_track_id": track_id, "release_id": release_id, "path": path,
                            "available": available, "metadata": fields, "user_tags": tags.values if tags else {},
                            "user_tags_version": tags.version if tags else 0})
        by_id = {row['id']: row for row in results}
        return {'total': page_total, 'items': [by_id[aid] for aid in page_ids if aid in by_id], **summary}

    install_folder_routes(app, allowed_ids, catalog, CatalogQuery, auth, session)

    @app.get("/health")
    def health():
        return {"status": "ok", "version": "0.1.0"}

    @app.get("/api/status")
    def status(actor=Depends(auth), db=Depends(session)):
        ids = allowed_ids(db, actor)
        return {"user_id": actor.user_id, "admin": actor.admin, "auth_mode": actor.auth_mode,
                "library_count": len(ids), "file_count": db.scalar(select(func.count()).select_from(FileAsset).where(FileAsset.library_id.in_(ids))),
                "protocols": {"core": {"version":1,"base":"/api"}, "opensubsonic": {"version":"1.16.1","base":"/rest"}},
                "capabilities": {"discovery_track_analysis": False, "catalog": True, "catalog_selection_storage": True, "album_edition_review": True, "nested_rules": True, "user_tags": True, "playback_sessions": True,
                                 "standard_saved_queue": True, "shared_queue": True, "direct_player_required": False,
                                 "server_playback": False, "dsp": False, "endpoints": False, "sonic_recommendations": True,
                                 "playlist_mixer": True, "filter_presets": True, "autodj": True, "offline_manifest": True, "offline_history_progress": True},
                "navidrome_configured": bool(settings.navidrome_url)}

    @app.get("/api/scan-settings")
    def scan_settings(_=Depends(admin)):
        return {"interval_seconds": scans.interval_seconds, "scan_on_startup": scans.scan_on_startup,
                "worker_count": 1, "schedule_error": scans.schedule_error,
                "artwork_precache": artwork_warmer.status()}

    @app.get("/api/openapi.json")
    def schema(_=Depends(admin)):
        return app.openapi()

    @app.get("/api/rule-fields")
    def fields(_=Depends(auth)):
        return {"fields": FIELDS, "operators": {k: sorted(v) for k, v in OPERATORS.items()},
                "custom_prefix": "user.", "missing_semantics": "unknown; NOT unknown stays unknown. Use missing/exists explicitly."}

    @app.get("/api/libraries")
    def libraries(actor=Depends(auth), db=Depends(session)):
        finished = ScanJob.finished_at
        is_postgres = db.bind.dialect.name == 'postgresql'
        chronological = cast(finished, DateTime(timezone=True)) if is_postgres else func.julianday(finished)
        valid_finished = (finished.regexp_match(
            r'^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]'
            r'(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$'
        ) if is_postgres else chronological.is_not(None))
        last_successful = (select(finished)
                           .where(ScanJob.library_id == Library.id, ScanJob.status == "complete", valid_finished,
                                  ScanJob.progress["status"].as_string() == "complete",
                                  ScanJob.progress["finished_at"].as_string().is_not(None),
                                  func.coalesce(ScanJob.progress["folder_path"].as_string(), "") == "",
                                  func.coalesce(ScanJob.progress["recovery"].as_string(), "") == "")
                           .order_by(chronological.desc(), finished.desc(), ScanJob.id.desc()).limit(1).scalar_subquery())
        query = select(Library, last_successful)
        if not actor.admin:
            query = query.where(Library.id.in_(actor.library_ids))
        return [{"id": item.id, "name": item.name, "status": item.status, "last_scan": item.last_scan,
                 "last_successful_scan": last_success,
                 "kind": "navidrome" if item.root.startswith('navidrome:') else "folder",
                 "path": item.root if actor.admin else None, "scan_report": item.scan_report if actor.admin else None,
                 **({"auto_scan": scans.auto_scan_state(db, item.id)} if actor.admin else {})}
                for item, last_success in db.execute(query).all()]

    @app.post("/api/libraries", status_code=201)
    def add_library(body: LibraryInput, _=Depends(admin), db=Depends(session)):
        try:
            root = Path(body.path).resolve(strict=True)
        except OSError:
            raise HTTPException(400, "음악 폴더에 접근할 수 없습니다.") from None
        if not any(root.is_relative_to(allowed.resolve()) for allowed in settings.allowed_roots):
            raise HTTPException(403, "서버의 MUSIC_ALLOWED_ROOTS에 등록된 경로만 추가할 수 있습니다.")
        if any(root.is_relative_to(Path(old)) or Path(old).is_relative_to(root) for old in db.scalars(select(Library.root))):
            raise HTTPException(409, "이미 등록된 라이브러리와 경로가 겹칩니다.")
        item = Library(name=body.name.strip(), root=str(root), root_identity=root_identity(root))
        db.add(item)
        db.commit()
        return {"id": item.id}

    @app.post("/api/libraries/{library_id}/scan")
    def scan_library(library_id: str, _=Depends(admin)):
        return scans.scan_now(library_id)

    @app.post("/api/libraries/{library_id}/scans", status_code=202)
    def start_scan(library_id: str, _=Depends(admin), db=Depends(session)):
        if db.get(Library, library_id) is None:
            raise HTTPException(404, "라이브러리를 찾을 수 없습니다.")
        return scans.submit(library_id)

    @app.get("/api/scans")
    def scan_jobs(_=Depends(admin), db=Depends(session)):
        return [job_data(job, db) for job in db.scalars(select(ScanJob).order_by(ScanJob.created_at.desc()).limit(50)).all()]

    @app.get("/api/scans/{job_id}")
    def scan_job(job_id: str, _=Depends(admin), db=Depends(session)):
        job = db.get(ScanJob, job_id)
        if job is None:
            raise HTTPException(404, "스캔 작업을 찾을 수 없습니다.")
        return job_data(job, db)

    @app.post("/api/scans/{job_id}/retry", status_code=202)
    async def retry_scan(job_id: str, request: Request, _=Depends(admin)):
        raw = bytearray()
        try:
            async for chunk in request.stream():
                if len(raw) + len(chunk) > 16 << 10:
                    raise ValueError()
                raw.extend(chunk)
            if raw.strip() and json.loads(raw) != {}:
                raise ValueError()
        except ValueError:
            raise HTTPException(422, "재시도에는 새 스캔 범위를 지정할 수 없습니다.") from None
        from starlette.concurrency import run_in_threadpool
        return await run_in_threadpool(scans.retry, job_id)

    @app.post("/api/catalog/query")
    def query_catalog(body: CatalogQuery, actor=Depends(auth), db=Depends(session)):
        if body.selection_limit is not None:
            if db.bind.dialect.name == 'postgresql':
                db.execute(text('SET TRANSACTION ISOLATION LEVEL REPEATABLE READ'))
            elif db.bind.dialect.name == 'sqlite':
                connection = db.connection()
                # sqlite3's legacy transaction mode skips BEGIN for SELECT.
                if not connection.connection.driver_connection.in_transaction:
                    connection.exec_driver_sql('BEGIN')
        return catalog(db, actor, body)

    @app.get("/api/browse/albums")
    def browse_albums(query: str = Query(default="", max_length=500), offset: int = Query(default=0, ge=0),
                      limit: int = Query(default=48, ge=1, le=100), sort: Literal["added", "title", "artist", "random", "count", "play_count", "year", "duration", "size_bytes", "rating", "favorite"] = "added",
                      artist: str | None = Query(default=None, max_length=500), artist_id: UUID | None = None,
                      seed: str = Query(default='', max_length=128), genre: str | None = Query(default=None, max_length=500),
                      year: int | None = Query(default=None, ge=0, le=9999), library_id: UUID | None = None,
                      format: str | None = Query(default=None, max_length=50), favorite: bool | None = None,
                      min_rating: float | None = Query(default=None, ge=0.5, le=5), descending: bool | None = None, actor=Depends(auth), db=Depends(session)):
        # The projection contains only JSON scalars/lists/maps. Returning the
        # response directly avoids a second recursive generic encoder walk;
        # request validation and authorization still run normally.
        return JSONResponse(album_catalog.browse(db, allowed_ids(db, actor), query, offset, limit, sort, artist, artist_id,
            seed, genre, year, library_id, format, favorite, min_rating, actor.user_id, descending))

    @app.post('/api/browse/album-projection')
    def prepare_album_projection(actor=Depends(auth), db=Depends(session)):
        from .album_projection import prepare
        if db.bind.dialect.name == 'postgresql':
            db.execute(text('SET TRANSACTION ISOLATION LEVEL REPEATABLE READ'))
        result = prepare(db, allowed_ids(db, actor))
        db.commit()
        return result

    def accessible_album(db, actor, release_id):
        scope = allowed_ids(db, actor)
        found = db.scalar(select(ReleaseTrack.release_id).join(FileAsset).join(Library,FileAsset.library_id==Library.id)
            .where(ReleaseTrack.release_id==release_id,FileAsset.library_id.in_(scope),FileAsset.status=='available',
                Library.status.notin_(['unavailable','not_scanned'])).limit(1))
        if not found: raise HTTPException(404,'앨범을 찾을 수 없습니다.')
        return scope

    def album_preferences_data(db, actor, scope, release_id):
        value = album_catalog.user_stats(db,scope,actor.user_id,[release_id]).get(release_id,{})
        return dict(version=value.get('preference_version',0),favorite=value.get('favorite',False),rating=value.get('rating',0))

    @app.get('/api/browse/albums/{release_id}/preferences')
    def album_preferences(release_id: UUID, actor=Depends(auth), db=Depends(session)):
        from .album_groups import canonical_release
        rid=canonical_release(db,str(release_id))
        return album_preferences_data(db,actor,accessible_album(db,actor,rid),rid)

    @app.patch('/api/browse/albums/{release_id}/preferences')
    def update_album_preferences(release_id: UUID, body: PreferenceInput, actor=Depends(auth), db=Depends(session)):
        from .album_groups import canonical_release, lock_album_library
        release = str(release_id)
        library_id = db.scalar(select(Release.library_id).where(Release.id == release))
        if library_id not in allowed_ids(db, actor) or not lock_album_library(db, library_id):
            raise HTTPException(404,'앨범을 찾을 수 없습니다.')
        rid=canonical_release(db,release); scope=accessible_album(db,actor,rid)
        current=db.get(AlbumUserState,(actor.user_id,rid))
        if (current.version if current else 0)!=body.expected_version:
            raise HTTPException(409,'앨범의 좋아요·별점이 변경됐습니다. 최신 값을 불러오세요.')
        values=dict(current.values if current else {})
        for key in {'favorite','rating'} & body.model_fields_set:
            value=getattr(body,key)
            if value is None: values.pop(key,None)
            else: values[key]=value
        if current is None: db.add(AlbumUserState(user_id=actor.user_id,release_id=rid,values=values))
        else:
            changed=db.execute(update(AlbumUserState).where(AlbumUserState.user_id==actor.user_id,AlbumUserState.release_id==rid,
                AlbumUserState.version==body.expected_version).values(values=values,version=body.expected_version+1))
            if changed.rowcount!=1:
                db.rollback(); raise HTTPException(409,'다른 화면에서 앨범 평가가 변경됐습니다.')
        try: db.commit()
        except IntegrityError:
            db.rollback(); raise HTTPException(409,'다른 화면에서 앨범 평가가 변경됐습니다.') from None
        return album_preferences_data(db,actor,scope,rid)

    @app.get('/api/browse/album-facets')
    def album_facets(actor=Depends(auth), db=Depends(session)):
        return album_catalog.facets(db, allowed_ids(db, actor))

    @app.get('/api/browse/artists')
    def browse_artists(query: str = Query(default='', max_length=500), offset: int = Query(default=0, ge=0),
                       limit: int = Query(default=48, ge=1, le=100), actor=Depends(auth), db=Depends(session)):
        return artist_catalog.browse(db, allowed_ids(db, actor), query, offset, limit)

    @app.get('/api/assets/{asset_id}/lyrics')
    def lyrics(asset_id: str, actor=Depends(auth), db=Depends(session)):
        asset = accessible_asset(db, actor, asset_id)
        if db.get(RemoteAsset, asset.id):
            return JSONResponse(remote_lyrics(sources, asset, db), headers={'Cache-Control': 'private, no-store'})
        path = resolve_asset(asset, db)
        return JSONResponse(lyrics_for(path), headers={'Cache-Control': 'private, no-store'})

    def preference_data(db, actor, asset):
        recording_id = db.get(ReleaseTrack, asset.release_track_id).recording_id
        current = db.get(CoreUserState, (actor.user_id, recording_id))
        provider = merge_states(db.execute(select(ProviderUserState.asset_id, ProviderUserState.instance, ProviderUserState.values).where(ProviderUserState.user_id == actor.user_id, ProviderUserState.asset_id == asset.id))).get(asset.id, {})
        own = current.values if current else {}
        effective = {**provider, **own}
        return {'version': current.version if current else 0, 'overrides': own,
                'favorite': bool(effective.get('favorite', False)), 'rating': effective.get('rating', 0)}

    @app.get('/api/assets/{asset_id}/preferences')
    def preferences(asset_id: str, actor=Depends(auth), db=Depends(session)):
        return preference_data(db, actor, accessible_asset(db, actor, asset_id))

    @app.patch('/api/assets/{asset_id}/preferences')
    def update_preferences(asset_id: str, body: PreferenceInput, actor=Depends(auth), db=Depends(session)):
        asset = accessible_asset(db, actor, asset_id)
        digest = hashlib.sha256(json.dumps({'asset_id': asset_id, **body.model_dump(mode='json', exclude_unset=True)}, sort_keys=True).encode()).hexdigest()
        def receipt():
            saved = db.get(PreferenceReceipt, (actor.user_id, str(body.operation_id))) if body.operation_id else None
            if saved and saved.request_hash != digest:
                raise HTTPException(409, '같은 오프라인 변경 ID의 내용이 다릅니다.')
            return saved
        if saved := receipt():
            return saved.result
        recording_id = db.get(ReleaseTrack, asset.release_track_id).recording_id
        current = db.get(CoreUserState, (actor.user_id, recording_id))
        if (current.version if current else 0) != body.expected_version:
            db.rollback()
            if saved := receipt():
                return saved.result
            raise HTTPException(409, '좋아요·별점이 변경됐습니다. 최신 값을 불러오세요.')
        values = dict(current.values if current else {})
        for key in {'favorite', 'rating'} & body.model_fields_set:
            value = getattr(body, key)
            if value is None:
                values.pop(key, None)
            else:
                values[key] = value
        if current is None:
            db.add(CoreUserState(user_id=actor.user_id, recording_id=recording_id, values=values))
        else:
            changed = db.execute(update(CoreUserState).where(CoreUserState.user_id == actor.user_id,
                CoreUserState.recording_id == recording_id, CoreUserState.version == body.expected_version)
                .values(values=values, version=body.expected_version + 1))
            if changed.rowcount != 1:
                db.rollback()
                if saved := receipt():
                    return saved.result
                raise HTTPException(409, '다른 화면에서 좋아요·별점이 변경됐습니다.')
        try:
            db.flush()
            db.expire_all()
            result = preference_data(db, actor, asset)
            if body.operation_id:
                db.add(PreferenceReceipt(user_id=actor.user_id, operation_id=str(body.operation_id), request_hash=digest, result=result))
            db.commit()
        except IntegrityError:
            db.rollback()
            if saved := receipt():
                return saved.result
            raise HTTPException(409, '다른 화면에서 좋아요·별점이 변경됐습니다.') from None
        db.expire_all()
        return result

    @app.get("/api/assets/{asset_id}/artwork")
    def artwork(asset_id: str, request: Request, size: int = Query(default=0, ge=0, le=960), actor=Depends(auth), db=Depends(session)):
        if size not in (0, 384, 960):
            raise HTTPException(422, "지원하지 않는 커버 크기입니다.")
        # Permission and mount checks also apply to conditional requests.
        # A cover needs path/revision, not the large raw-tag/search payload. One
        # joined read also populates the library/source identity-map entries.
        row = db.execute(select(FileAsset, Library, RemoteAsset, ArtworkState.hidden, FileAsset.tags['has_embedded_art'].as_boolean(),ArtworkOverride.data,ArtworkOverride.digest).join(Library, FileAsset.library_id == Library.id)
            .join(ReleaseTrack, FileAsset.release_track_id == ReleaseTrack.id)
            .outerjoin(ArtworkState, (ArtworkState.release_id == ReleaseTrack.release_id) & (ArtworkState.user_id == actor.user_id))
            .outerjoin(ArtworkOverride,(ArtworkOverride.release_id==ReleaseTrack.release_id)&(ArtworkOverride.user_id==actor.user_id))
            .outerjoin(RemoteAsset, RemoteAsset.asset_id == FileAsset.id)
            .options(load_only(FileAsset.id, FileAsset.library_id, FileAsset.relative_path, FileAsset.status,
                               FileAsset.content_hash),load_only(Library.id,Library.root,Library.root_identity,Library.status)).where(FileAsset.id == asset_id)).first()
        if row is None or (not actor.admin and row[0].library_id not in actor.library_ids):
            raise HTTPException(404, '곡을 찾을 수 없습니다.')
        asset, _library, remote, hidden, embedded, custom, digest = row
        if hidden:
            return Response(status_code=204, headers={"Cache-Control": "private, no-store"})
        if custom:
            custom_art = (custom, image_type(custom))
            art = thumbnail_cache._get(('override',actor.user_id,digest,size,'webp-v1'),
                lambda: artwork_renderer(custom_art,size)) if size else custom_art
        else:
            from .artwork import OriginalArtworkError
            try:
                art = remote_artwork.get(asset, db, size) if remote else thumbnail_cache.get(
                    resolve_asset(asset, db), size, embedded=embedded is True, revision=asset.content_hash)
            except OriginalArtworkError as error:
                raise HTTPException(error.status_code, str(error)) from None
        if art is None:
            return Response(status_code=204, headers={"Cache-Control": "private, no-store"})
        if not size:
            # Originals belong only to this response/viewer. Reopening must
            # reread the authorized source rather than revalidate stored bytes.
            from .artwork import large_artwork, original_artwork, OriginalArtworkError
            try:
                art = original_artwork(art)
                if not custom and large_artwork(art) and not artwork_renderer(art, 960):
                    raise OriginalArtworkError(422, '원본 사진을 읽을 수 없습니다.')
            except OriginalArtworkError as error:
                raise HTTPException(error.status_code, str(error), headers={"Cache-Control": "private, no-store"}) from None
            return Response(art[0], media_type=art[1], headers={
                "Cache-Control": "private, no-store", "Vary": "Authorization, X-Music-User",
                "X-Content-Type-Options": "nosniff"})
        etag = '"' + hashlib.sha256(actor.user_id.encode() + b'\0' + art[0]).hexdigest() + '"'
        headers = {"Cache-Control": "private, no-cache", "ETag": etag,
                   "Vary": "Authorization, X-Music-User", "X-Content-Type-Options": "nosniff"}
        candidates = [part.strip().removeprefix('W/') for part in request.headers.get('if-none-match', '').split(',')]
        if etag in candidates or '*' in candidates:
            return Response(status_code=304, headers=headers)
        return Response(art[0], media_type=art[1], headers=headers)

    install_artwork_routes(app, auth, session, accessible_asset, thumbnail_cache, catalog, CatalogQuery)
    install_album_edition_routes(app, admin, session, allowed_ids)
    from .subsonic import install_routes as install_subsonic_routes
    install_subsonic_routes(app, settings, factory, catalog, CatalogQuery, allowed_ids, accessible_asset,
        album_catalog, artwork, lyrics)

    @app.get("/api/assets/{asset_id}/provenance")
    def provenance(asset_id: str, actor=Depends(auth), db=Depends(session)):
        asset = accessible_asset(db, actor, asset_id)
        track = db.get(ReleaseTrack, asset.release_track_id)
        user_tags = db.get(UserTags, (actor.user_id, track.recording_id))
        mappings = db.scalars(select(ProviderMapping).where(ProviderMapping.asset_id == asset.id))
        state = db.get(ProviderUserState, (INSTANCE, actor.user_id, asset.id))
        return {"file_tags": asset.raw_tags, "normalized": asset.tags,
                "user_tags": user_tags.values if user_tags else {}, "identity": "provisional_tag_import",
                "navidrome_user_state": {"values": state.values, "fetched_at": state.fetched_at} if state else None,
                "mappings": [{"instance": m.instance, "external_id": m.external_id, "method": m.method} for m in mappings]}

    @app.post("/api/assets/{asset_id}/playback-ticket")
    def playback_ticket(asset_id: str, actor=Depends(auth), db=Depends(session)):
        asset = accessible_asset(db, actor, asset_id)
        resolve_playable(asset, db, sources)
        ticket = issue_ticket(settings.admin_token, asset.id, actor.credential_digest)
        return {"url": f"/api/media/{asset.id}?ticket={ticket}", "expires_in": 21600,
                "transport": "browser-original", "dsp": False}

    @app.api_route("/api/media/{asset_id}", methods=["GET", "HEAD"])
    def media(asset_id: str, ticket: str, db=Depends(session)):
        path, claims = resolve_ticket(settings.admin_token, ticket, asset_id, db, with_claims=True, sources=sources)
        if stream := claims.get('stream'):
            return transcoder.response(path, claims['revision'], stream['profile'], stream['start'])
        if isinstance(path, RemoteMedia):
            return path.response()
        return FileResponse(path, headers={"Cache-Control": "private, no-store", "Referrer-Policy": "no-referrer"})

    @app.api_route("/api/assets/{asset_id}/stream", methods=["GET", "HEAD"])
    def native_stream(asset_id: str, actor=Depends(auth), db=Depends(session)):
        """Native clients authenticate each request, so long queues need no expiring URLs."""
        path = resolve_playable(accessible_asset(db, actor, asset_id), db, sources)
        if isinstance(path, RemoteMedia):
            return path.response()
        return FileResponse(path, headers={"Cache-Control": "private, no-store", "Referrer-Policy": "no-referrer"})

    @app.put("/api/assets/{asset_id}/user-tags")
    def put_tags(asset_id: str, body: TagsInput, actor=Depends(auth), db=Depends(session)):
        asset = accessible_asset(db, actor, asset_id)
        recording_id = db.get(ReleaseTrack, asset.release_track_id).recording_id
        current = db.get(UserTags, (actor.user_id, recording_id))
        if current is None:
            if body.expected_version != 0:
                raise HTTPException(409, "사용자 태그가 변경됐습니다. 새로고침하세요.")
            current = UserTags(user_id=actor.user_id, recording_id=recording_id, values=body.values, version=1)
            db.add(current)
        else:
            changed = db.execute(update(UserTags).where(UserTags.user_id == actor.user_id,
                UserTags.recording_id == recording_id, UserTags.version == body.expected_version)
                .values(values=body.values, version=body.expected_version + 1))
            if changed.rowcount != 1:
                raise HTTPException(409, "다른 화면에서 태그가 변경됐습니다. 새로고침하세요.")
            from .models import CatalogUserTags
            catalog_index.upsert(db, CatalogUserTags, [dict(user_id=actor.user_id, recording_id=recording_id,
                texts=catalog_index.normalized_texts(body.values, True))], ['user_id', 'recording_id'])
        db.commit()
        return {"version": body.expected_version + 1}

    def playlist_data(item):
        return {"id": item.id, "name": item.name, "kind": item.kind, "rule": item.rule,
                "entries": item.entries, "sort_by": item.sort_by, "limit": item.limit, "version": item.version, "owner": "core"}

    def owned_playlist(db, actor, playlist_id):
        item = db.get(Playlist, playlist_id)
        if item is None or item.owner_id != actor.user_id:
            raise HTTPException(404, "재생 목록을 찾을 수 없습니다.")
        return item

    def playlist_values(body, actor, db):
        permitted = set(db.scalars(select(FileAsset.id).where(FileAsset.id.in_(set(body.entries)),
            FileAsset.library_id.in_(allowed_ids(db, actor))))) if body.entries else set()
        if set(body.entries) - permitted:
            raise HTTPException(404, '곡을 찾을 수 없습니다.')
        return {"name": body.name.strip(), "kind": body.kind, "rule": body.rule.model_dump() if body.rule else None,
                "entries": body.entries, "sort_by": body.sort_by, "limit": body.limit}

    @app.get("/api/playlists")
    def playlists(actor=Depends(auth), db=Depends(session)):
        return [playlist_data(p) for p in db.scalars(select(Playlist).where(Playlist.owner_id == actor.user_id).order_by(Playlist.name))]

    commit_playlist = install_offline_playlist_routes(app, auth, session, allowed_ids, playlist_data)

    @app.post("/api/playlists", status_code=201)
    def add_playlist(body: PlaylistInput, actor=Depends(auth), db=Depends(session)):
        item = Playlist(owner_id=actor.user_id, **playlist_values(body, actor, db))
        db.add(item)
        db.commit()
        return playlist_data(item)

    @app.get("/api/playlists/{playlist_id}")
    def playlist_detail(playlist_id: str, actor=Depends(auth), db=Depends(session)):
        return playlist_data(owned_playlist(db, actor, playlist_id))

    @app.put("/api/playlists/{playlist_id}")
    def change_playlist(playlist_id: str, body: PlaylistInput, actor=Depends(auth), db=Depends(session)):
        owned_playlist(db, actor, playlist_id)
        if body.expected_version is None:
            raise HTTPException(409, "expected_version이 필요합니다.")
        changed = db.execute(update(Playlist).where(Playlist.id == playlist_id, Playlist.owner_id == actor.user_id,
            Playlist.version == body.expected_version).values(**playlist_values(body, actor, db), version=body.expected_version + 1))
        if changed.rowcount != 1:
            raise HTTPException(409, "다른 화면에서 목록을 변경했습니다. 새로고침하세요.")
        db.commit()
        return playlist_data(db.get(Playlist, playlist_id))

    @app.delete("/api/playlists/{playlist_id}")
    def delete_playlist(playlist_id: str, expected_version: int, actor=Depends(auth), db=Depends(session)):
        item = owned_playlist(db, actor, playlist_id)
        from sqlalchemy import delete
        result = db.execute(delete(Playlist).where(Playlist.id == item.id, Playlist.version == expected_version))
        if result.rowcount != 1:
            raise HTTPException(409, "목록이 변경됐습니다. 새로고침하세요.")
        db.commit()
        return {"deleted": True}

    @app.get("/api/playlists/{playlist_id}/items")
    def playlist_items(playlist_id: str, actor=Depends(auth), db=Depends(session)):
        item = owned_playlist(db, actor, playlist_id)
        if item.kind == "SMART":
            result = catalog(db, actor, CatalogQuery(rule=Rule.model_validate(item.rule), sort_by=item.sort_by,
                limit=item.limit, include_unavailable=False, descending=item.sort_by == 'total_play_count'))
            return {"items": result["items"], "total": len(result["items"]), "matched_total": result["total"], "version": item.version}
        # Resolve only authorized entries; a lost grant never exposes cached metadata.
        if not item.entries:
            return {"items": [], "total": 0, "version": item.version}
        permitted = set(db.scalars(select(FileAsset.id).where(FileAsset.id.in_(set(item.entries)),
            FileAsset.library_id.in_(allowed_ids(db, actor)))))
        if set(item.entries) - permitted:
            raise HTTPException(404, "곡을 찾을 수 없습니다.")
        all_items = catalog(db, actor, CatalogQuery(asset_ids=item.entries, limit=5000))["items"]
        by_id = {r["id"]: r for r in all_items}
        return {"items": [by_id[i] for i in item.entries if i in by_id], "total": len(item.entries), "version": item.version}

    install_playlist_file_routes(app, auth, session, allowed_ids, playlist_items, owned_playlist, commit_playlist)
    install_source_playlist_routes(app, auth, session, allowed_ids, sources, commit_playlist)
    install_link_routes(app, auth, session, allowed_ids, sources, source_playlist_sync)

    @app.post("/api/history")
    def record_history(body: HistoryInput, actor=Depends(auth), db=Depends(session)):
        asset = accessible_asset(db, actor, body.asset_id)
        recording_id = db.get(ReleaseTrack, asset.release_track_id).recording_id
        stamp = body.played_at.astimezone(timezone.utc).isoformat()
        event_id = str(body.event_id)
        old = db.get(ListenEvent, event_id)
        values = {"user_id": actor.user_id, "recording_id": recording_id, "source": body.source,
                  "session_id": body.session_id, "played_at": stamp, "listened_seconds": body.listened_seconds}
        if old:
            if any(getattr(old, key) != value for key, value in values.items()):
                raise HTTPException(409, "같은 이벤트 ID의 내용이 다릅니다.")
            return {"accepted": True, "duplicate": True}
        db.add(ListenEvent(event_id=event_id, **values))
        try:
            db.commit()
        except IntegrityError:
            db.rollback()
            concurrent = db.get(ListenEvent, event_id)
            if concurrent and all(getattr(concurrent, key) == value for key, value in values.items()):
                return {"accepted": True, "duplicate": True}
            raise HTTPException(409, "같은 이벤트 ID의 내용이 다릅니다.") from None
        return {"accepted": True, "duplicate": False}

    @app.post('/api/offline/history')
    def record_offline_progress(body: OfflineHistoryInput, actor=Depends(auth), db=Depends(session)):
        if body.user_id != actor.user_id:
            raise HTTPException(403, '청취 기록의 계정과 현재 계정이 다릅니다.')
        asset = accessible_asset(db, actor, body.asset_id)
        recording = db.get(ReleaseTrack, asset.release_track_id).recording_id
        identity = dict(user_id=actor.user_id, recording_id=recording, source=body.source,
                        session_id=body.session_id, played_at=body.played_at.astimezone(timezone.utc).isoformat())
        ident = str(body.event_id)

        def advance(old):
            if any(getattr(old, k) != v for k, v in identity.items()):
                raise HTTPException(409, '같은 청취 ID의 곡·계정·시작 정보가 다릅니다.')
            # Cumulative checkpoints can arrive late, twice, or concurrently.
            db.execute(update(ListenEvent).where(ListenEvent.event_id == ident,
                ListenEvent.listened_seconds < body.listened_seconds).values(listened_seconds=body.listened_seconds))
            db.commit()
            return {'accepted': True, 'counted': True}

        if old := db.get(ListenEvent, ident):
            return advance(old)
        duration = asset.tags.get('duration')
        threshold = min(float(duration) / 2, 240) if isinstance(duration, (int, float)) and 0 < duration < float('inf') else 240
        if body.listened_seconds < threshold:
            return {'accepted': True, 'counted': False}
        db.add(ListenEvent(event_id=ident, **identity, listened_seconds=body.listened_seconds))
        try:
            db.commit()
        except IntegrityError:
            db.rollback()
            old = db.get(ListenEvent, ident)
            if old is None:
                raise
            return advance(old)
        return {'accepted': True, 'counted': True}

    @app.post("/api/tokens", status_code=201)
    def add_token(body: TokenInput, _=Depends(admin), db=Depends(session)):
        if body.user_id == "owner" or not set(body.library_ids) <= set(db.scalars(select(Library.id))):
            raise HTTPException(400, "사용자 또는 라이브러리 설정이 올바르지 않습니다.")
        secret = secrets.token_urlsafe(32)
        item = ApiToken(user_id=body.user_id, library_ids=body.library_ids, digest=hashlib.sha256(secret.encode()).hexdigest())
        db.add(item)
        db.commit()
        return {"id": item.id, "token": secret, "user_id": item.user_id}

    @app.delete("/api/tokens/{token_id}")
    def revoke_token(token_id: str, _=Depends(admin), db=Depends(session)):
        item = db.get(ApiToken, token_id)
        if item is None:
            raise HTTPException(404)
        item.revoked = True
        db.commit()
        return {"revoked": True}

    @app.post("/api/provider-mappings", status_code=201)
    def add_mapping(body: MappingInput, actor=Depends(admin), db=Depends(session)):
        accessible_asset(db, actor, body.asset_id)
        mapping = ProviderMapping(**body.model_dump())
        db.add(mapping)
        db.commit()
        return {"id": mapping.id}

    @app.post("/api/providers/navidrome/probe")
    def probe(_=Depends(admin)):
        if not settings.navidrome_url:
            raise HTTPException(409, "서버의 NAVIDROME_URL·NAVIDROME_USER·NAVIDROME_PASSWORD를 설정하세요.")
        return NavidromeAdapter(settings.navidrome_url, settings.navidrome_user, settings.navidrome_password).probe()

    def navidrome():
        if not settings.navidrome_url:
            raise HTTPException(409, "서버에 Navidrome 연결 정보를 설정하세요.")
        return NavidromeAdapter(settings.navidrome_url, settings.navidrome_user, settings.navidrome_password)

    @app.post("/api/providers/navidrome/sync")
    def sync_navidrome(body: SyncInput, actor=Depends(admin), db=Depends(session)):
        if db.get(Library, body.library_id) is None:
            raise HTTPException(404, "라이브러리를 찾을 수 없습니다.")
        return sync_state(db, navidrome(), body.library_id, actor.user_id,
                          body.verify_duplicate_paths, settings.navidrome_music_root)

    @app.get("/api/providers/navidrome/playlists")
    def navidrome_playlists(_=Depends(admin)):
        return [{"id": p["id"], "name": p["name"], "song_count": p.get("songCount", 0), "owner": "navidrome"}
                for p in navidrome().playlists()]

    @app.post("/api/providers/navidrome/playlists/{external_id}/copy", status_code=201)
    def copy_playlist(external_id: str, actor=Depends(admin), db=Depends(session)):
        source = navidrome().playlist(external_id)
        mappings = {m.external_id: m.asset_id for m in db.scalars(select(ProviderMapping).where(ProviderMapping.instance == INSTANCE))}
        songs = source.get("entry", [])
        missing = [s for s in songs if s["id"] not in mappings]
        if missing:
            raise HTTPException(409, f"원본 목록의 {len(missing)}곡이 Core에 연결되지 않았습니다. 먼저 라이브러리 스캔과 Navidrome 연결을 실행하세요.")
        if len(songs) > 5000:
            raise HTTPException(400, "Core 목록은 최대 5000곡까지 지원합니다.")
        item = Playlist(owner_id=actor.user_id, name=source.get("name", "Navidrome 목록") + " · 가져온 사본",
                        kind="STATIC", entries=[mappings[s["id"]] for s in songs])
        db.add(item)
        db.commit()
        return playlist_data(item)

    from .collections import CollectionCatalog, install_collection_routes
    collections = CollectionCatalog(playlist_items, owned_playlist,
        lambda db, actor, release_id: catalog(db, actor, CatalogQuery(release_id=release_id, limit=5000)))
    install_collection_routes(app, collections, auth, session)
    install_playback_routes(app, playback, auth, session, playlist_items, owned_playlist, collections, CatalogQuery, allowed_ids)
    install_quality_routes(app, playback.quality, auth, session)
    from .state_imports import install_state_import_routes
    install_state_import_routes(app, auth, session, allowed_ids, settings, sources)
    discovery=Discovery(lambda db,actor:catalog(db,actor,CatalogQuery(include_unavailable=False),all_items=True)['items'],
        playlist_items,owned_playlist,accessible_asset,navidrome)
    app.state.discovery=discovery
    install_discovery_routes(app,discovery,auth,session)
    install_filter_preset_routes(app,auth,session)
    from .artist_routes import install_artist_routes
    install_artist_routes(app, auth, admin, session, accessible_asset, allowed_ids)
    def background_actor(db,user_id,digest):
        if user_id=='owner' and secrets.compare_digest(digest,hashlib.sha256(settings.admin_token.encode()).hexdigest()):
            return Principal('owner',True,[],credential_digest=digest)
        saved=db.scalar(select(ApiToken).where(ApiToken.digest==digest,ApiToken.revoked.is_(False),ApiToken.user_id==user_id))
        if saved is None:raise HTTPException(403,'AutoDJ 인증이 만료됐습니다.')
        return Principal(saved.user_id,False,saved.library_ids,credential_digest=digest)
    autodj=AutoDJ(factory,playback,discovery,background_actor)
    app.state.autodj=autodj
    install_autodj_route(app,autodj,auth,session)
    install_offline_routes(app, auth, session, accessible_asset,
        lambda db, actor, ids: catalog(db, actor, CatalogQuery(asset_ids=ids, limit=5000))['items'],
        playlist_items, owned_playlist, preference_data, sources, remote_artwork, remote_offline)

    dist = Path(__file__).resolve().parents[1] / "controller" / "dist"
    if (dist / "assets").exists():
        app.mount("/assets", StaticFiles(directory=dist / "assets"), name="assets")

    @app.get('/connect.html', include_in_schema=False)
    def connection_setup():
        if not (dist / 'connect.html').exists():
            raise HTTPException(404, 'Controller build is unavailable')
        return FileResponse(dist / 'connect.html', headers={'Cache-Control': 'no-store'})

    @app.get("/", include_in_schema=False)
    def controller():
        if not (dist / "index.html").exists():
            return JSONResponse({"detail": "Controller를 먼저 빌드하세요: cd controller && npm ci && npm run build"}, status_code=503)
        return FileResponse(dist / "index.html")

    return app
