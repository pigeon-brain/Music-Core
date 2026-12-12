from datetime import datetime, timezone
from uuid import uuid4

from sqlalchemy import JSON, BigInteger, Boolean, Float, ForeignKey, Integer, String, Text, LargeBinary, UniqueConstraint, Index, create_engine, event, inspect
from sqlalchemy.types import TypeDecorator
from sqlalchemy.orm import DeclarativeBase, Mapped, mapped_column, sessionmaker


class DialectJSON(TypeDecorator):
    """Same JSON/JSONB storage; import PostgreSQL only when that dialect is used."""
    impl = JSON
    cache_ok = True
    should_evaluate_none = True

    @property
    def python_type(self):
        return dict

    def load_dialect_impl(self, dialect):
        if dialect.name == 'postgresql':
            from sqlalchemy.dialects.postgresql import JSONB
            return dialect.type_descriptor(JSONB())
        return dialect.type_descriptor(self.impl)

    def coerce_compared_value(self, op, value):
        coerced = self.impl.coerce_compared_value(op, value)
        # Preserve index/scalar coercion, while JSON values keep this dialect's
        # JSONB bind type rather than acquiring a generic PostgreSQL JSON cast.
        return self if coerced is self.impl else coerced


def uid():
    return str(uuid4())


def now():
    return datetime.now(timezone.utc).isoformat()


class Base(DeclarativeBase):
    pass


class Library(Base):
    __tablename__ = "libraries"
    id: Mapped[str] = mapped_column(String(36), primary_key=True, default=uid)
    name: Mapped[str] = mapped_column(String(200))
    root: Mapped[str] = mapped_column(Text, unique=True)
    root_identity: Mapped[str] = mapped_column(String(100))
    status: Mapped[str] = mapped_column(String(30), default="not_scanned")
    last_scan: Mapped[str | None] = mapped_column(String(50), nullable=True)
    scan_report: Mapped[dict] = mapped_column(JSON, default=dict)
    catalog_revision: Mapped[int] = mapped_column(Integer, default=1, server_default='1')


class Release(Base):
    __tablename__ = "releases"
    id: Mapped[str] = mapped_column(String(36), primary_key=True, default=uid)
    library_id: Mapped[str] = mapped_column(ForeignKey("libraries.id"), index=True)
    grouping_key: Mapped[str] = mapped_column(String(64))
    title: Mapped[str] = mapped_column(Text)
    __table_args__ = (UniqueConstraint("library_id", "grouping_key"),)


class ReleaseRedirect(Base):
    __tablename__ = 'release_redirects'
    source_id: Mapped[str] = mapped_column(ForeignKey('releases.id'), primary_key=True)
    target_id: Mapped[str] = mapped_column(ForeignKey('releases.id'), index=True)


class ArtworkState(Base):
    __tablename__ = 'artwork_states'
    user_id: Mapped[str] = mapped_column(String(100), primary_key=True)
    release_id: Mapped[str] = mapped_column(ForeignKey('releases.id'), primary_key=True)
    hidden: Mapped[bool] = mapped_column(Boolean, nullable=False, default=False)
    version: Mapped[int] = mapped_column(Integer, nullable=False, default=1)


class ArtworkOverride(Base):
    __tablename__ = 'artwork_overrides'
    user_id: Mapped[str] = mapped_column(String(100), primary_key=True)
    release_id: Mapped[str] = mapped_column(ForeignKey('releases.id'), primary_key=True)
    data: Mapped[bytes] = mapped_column(LargeBinary, nullable=False)
    digest: Mapped[str] = mapped_column(String(64), nullable=False)


class RemoteSource(Base):
    __tablename__ = 'remote_sources'
    library_id: Mapped[str] = mapped_column(ForeignKey('libraries.id'), primary_key=True)
    kind: Mapped[str] = mapped_column(String(30), default='navidrome')
    url: Mapped[str] = mapped_column(Text)
    username: Mapped[str] = mapped_column(String(200))
    credential: Mapped[str] = mapped_column(Text)
    enabled: Mapped[bool] = mapped_column(Boolean, default=True)
    generation: Mapped[int] = mapped_column(Integer, default=1)
    __table_args__ = (UniqueConstraint('url', 'username'),)


class RemoteAsset(Base):
    __tablename__ = 'remote_assets'
    asset_id: Mapped[str] = mapped_column(ForeignKey('file_assets.id'), primary_key=True)
    source_id: Mapped[str] = mapped_column(ForeignKey('remote_sources.library_id'), index=True)
    external_id: Mapped[str] = mapped_column(String(500))
    revision: Mapped[str] = mapped_column(String(64))
    cover_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    __table_args__ = (UniqueConstraint('source_id', 'external_id'),)


class RemoteOriginal(Base):
    """Verified bytes prepared for offline transfer, separate from source metadata."""
    __tablename__ = 'remote_originals'
    asset_id: Mapped[str] = mapped_column(ForeignKey('file_assets.id', ondelete='CASCADE'), primary_key=True)
    source_revision: Mapped[str] = mapped_column(String(64))
    source_generation: Mapped[int] = mapped_column(Integer)
    sha256: Mapped[str] = mapped_column(String(64))
    size: Mapped[int] = mapped_column(BigInteger)
    verified_at: Mapped[float] = mapped_column(Float)


class Recording(Base):
    __tablename__ = "recordings"
    id: Mapped[str] = mapped_column(String(36), primary_key=True, default=uid)


class ReleaseTrack(Base):
    __tablename__ = "release_tracks"
    id: Mapped[str] = mapped_column(String(36), primary_key=True, default=uid)
    release_id: Mapped[str] = mapped_column(ForeignKey("releases.id"), index=True)
    recording_id: Mapped[str] = mapped_column(ForeignKey("recordings.id"), index=True)


class FileAsset(Base):
    __tablename__ = "file_assets"
    id: Mapped[str] = mapped_column(String(36), primary_key=True, default=uid)
    library_id: Mapped[str] = mapped_column(ForeignKey("libraries.id"), index=True)
    release_track_id: Mapped[str] = mapped_column(ForeignKey("release_tracks.id"))
    relative_path: Mapped[str] = mapped_column(Text)
    size: Mapped[str] = mapped_column(String(30))
    mtime_ns: Mapped[str] = mapped_column(String(30))
    content_hash: Mapped[str] = mapped_column(String(64), index=True)
    status: Mapped[str] = mapped_column(String(30), default="available")
    catalog_duplicate: Mapped[bool] = mapped_column(Boolean, nullable=False, default=False, server_default='0')
    tags: Mapped[dict] = mapped_column(DialectJSON())
    raw_tags: Mapped[dict] = mapped_column(JSON)
    search_text: Mapped[str] = mapped_column(Text)
    added_at: Mapped[str] = mapped_column(String(50), default=now)
    __table_args__ = (UniqueConstraint("library_id", "relative_path"), Index('ix_file_assets_release_track_id','release_track_id'))


class Artist(Base):
    __tablename__ = 'artists'
    id: Mapped[str] = mapped_column(String(36), primary_key=True)
    name: Mapped[str] = mapped_column(Text)
    name_key: Mapped[str] = mapped_column(Text)
    musicbrainz_id: Mapped[str | None] = mapped_column(String(36), nullable=True, unique=True)


class ArtistIndex(Base):
    __tablename__ = 'artist_indexes'
    asset_id: Mapped[str] = mapped_column(ForeignKey('file_assets.id', ondelete='CASCADE'), primary_key=True)
    source_hash: Mapped[str] = mapped_column(String(64))
    values: Mapped[dict] = mapped_column(JSON)
    file_credits: Mapped[dict] = mapped_column(JSON)
    override: Mapped[list | None] = mapped_column(JSON, nullable=True)
    version: Mapped[int] = mapped_column(Integer, default=1)


class ArtistRedirect(Base):
    __tablename__ = 'artist_redirects'
    source_id: Mapped[str] = mapped_column(ForeignKey('artists.id'), primary_key=True)
    target_id: Mapped[str] = mapped_column(ForeignKey('artists.id'), index=True)


class ArtistProfile(Base):
    __tablename__ = 'artist_profiles'
    artist_id: Mapped[str] = mapped_column(ForeignKey('artists.id'), primary_key=True)
    values: Mapped[dict] = mapped_column(JSON, default=dict)
    updated_at: Mapped[str] = mapped_column(String(50), default=now)


class CatalogIndex(Base):
    """Derived, rebuildable query keys; original tags remain authoritative."""
    __tablename__ = 'catalog_index'
    asset_id: Mapped[str] = mapped_column(ForeignKey('file_assets.id', ondelete='CASCADE'), primary_key=True)
    title: Mapped[str | None] = mapped_column(Text, nullable=True, index=True)
    artist: Mapped[str | None] = mapped_column(Text, nullable=True, index=True)
    album: Mapped[str | None] = mapped_column(Text, nullable=True, index=True)
    texts: Mapped[dict] = mapped_column(JSON)


class CatalogUserTags(Base):
    __tablename__ = 'catalog_user_tags'
    user_id: Mapped[str] = mapped_column(String(100), primary_key=True)
    recording_id: Mapped[str] = mapped_column(ForeignKey('recordings.id', ondelete='CASCADE'), primary_key=True)
    texts: Mapped[dict] = mapped_column(JSON)


class TrackArtist(Base):
    __tablename__ = 'track_artists'
    asset_id: Mapped[str] = mapped_column(ForeignKey('file_assets.id', ondelete='CASCADE'), primary_key=True)
    role: Mapped[str] = mapped_column(String(20), primary_key=True)
    position: Mapped[int] = mapped_column(Integer, primary_key=True)
    release_track_id: Mapped[str] = mapped_column(ForeignKey('release_tracks.id'), index=True)
    artist_id: Mapped[str] = mapped_column(ForeignKey('artists.id'), index=True)
    credited_name: Mapped[str] = mapped_column(Text)
    name_key: Mapped[str] = mapped_column(Text)
    source: Mapped[str] = mapped_column(String(30))


class UserTags(Base):
    __tablename__ = "user_tags"
    user_id: Mapped[str] = mapped_column(String(100), primary_key=True)
    recording_id: Mapped[str] = mapped_column(ForeignKey("recordings.id"), primary_key=True)
    values: Mapped[dict] = mapped_column(JSON, default=dict)
    version: Mapped[int] = mapped_column(Integer, default=1)


class Playlist(Base):
    __tablename__ = "playlists"
    id: Mapped[str] = mapped_column(String(36), primary_key=True, default=uid)
    owner_id: Mapped[str] = mapped_column(String(100), index=True)
    name: Mapped[str] = mapped_column(String(200))
    kind: Mapped[str] = mapped_column(String(30))
    rule: Mapped[dict | None] = mapped_column(JSON, nullable=True)
    entries: Mapped[list] = mapped_column(JSON, default=list)
    sort_by: Mapped[str] = mapped_column(String(30), default="title")
    limit: Mapped[int] = mapped_column(Integer, default=100)
    version: Mapped[int] = mapped_column(Integer, default=1)


class SourcePlaylistLink(Base):
    """Opt-in, source-to-Core synchronization of one static playlist."""
    __tablename__ = 'source_playlist_links'
    playlist_id: Mapped[str] = mapped_column(ForeignKey('playlists.id', ondelete='CASCADE'), primary_key=True)
    owner_id: Mapped[str] = mapped_column(String(100), index=True)
    source_id: Mapped[str] = mapped_column(ForeignKey('remote_sources.library_id'), index=True)
    external_id: Mapped[str] = mapped_column(String(500))
    username: Mapped[str] = mapped_column(String(200))
    configured: Mapped[bool] = mapped_column(Boolean)
    credential: Mapped[str | None] = mapped_column(Text, nullable=True)
    skip_unmatched: Mapped[bool] = mapped_column(Boolean)
    source_revision: Mapped[str] = mapped_column(String(64))
    synced_version: Mapped[int] = mapped_column(Integer)
    auto_enabled: Mapped[bool] = mapped_column(Boolean, default=True)
    status: Mapped[str] = mapped_column(String(30), default='current')
    checked_at: Mapped[str | None] = mapped_column(String(50), nullable=True)
    error: Mapped[str | None] = mapped_column(String(100), nullable=True)


class CoreUserState(Base):
    __tablename__ = "core_user_state"
    user_id: Mapped[str] = mapped_column(String(100), primary_key=True)
    recording_id: Mapped[str] = mapped_column(ForeignKey("recordings.id"), primary_key=True)
    values: Mapped[dict] = mapped_column(JSON, default=dict)
    version: Mapped[int] = mapped_column(Integer, default=1)


class AlbumUserState(Base):
    __tablename__ = 'album_user_state'
    user_id: Mapped[str] = mapped_column(String(100), primary_key=True)
    release_id: Mapped[str] = mapped_column(ForeignKey('releases.id'), primary_key=True)
    values: Mapped[dict] = mapped_column(JSON, default=dict)
    version: Mapped[int] = mapped_column(Integer, default=1)


class AlbumProjectionScope(Base):
    """Rebuildable summaries scoped to an exact set of permitted libraries."""
    __tablename__ = 'album_projection_scopes'
    id: Mapped[str] = mapped_column(String(64), primary_key=True)
    libraries: Mapped[list] = mapped_column(DialectJSON())
    updated_at: Mapped[str] = mapped_column(String(50), default=now)


class AlbumProjectionItem(Base):
    __tablename__ = 'album_projection_items'
    scope_id: Mapped[str] = mapped_column(ForeignKey('album_projection_scopes.id', ondelete='CASCADE'), primary_key=True)
    release_id: Mapped[str] = mapped_column(String(36), primary_key=True)
    payload: Mapped[dict] = mapped_column(DialectJSON())
    title_key: Mapped[str] = mapped_column(Text)
    artist_key: Mapped[str] = mapped_column(Text)
    search_text: Mapped[str] = mapped_column(Text)
    genres: Mapped[list] = mapped_column(DialectJSON())
    artist_ids: Mapped[list] = mapped_column(DialectJSON())
    artist_names: Mapped[list] = mapped_column(DialectJSON())
    __table_args__ = (Index('ix_album_projection_title', 'scope_id', 'title_key', 'release_id'),
                     Index('ix_album_projection_artist', 'scope_id', 'artist_key', 'release_id'))


class MixRecipe(Base):
    __tablename__ = 'mix_recipes'
    id: Mapped[str] = mapped_column(String(36), primary_key=True, default=uid)
    owner_id: Mapped[str] = mapped_column(String(100), index=True)
    name: Mapped[str] = mapped_column(String(200))
    config: Mapped[dict] = mapped_column(JSON)
    version: Mapped[int] = mapped_column(Integer, default=1)


class ApiToken(Base):
    __tablename__ = "api_tokens"
    id: Mapped[str] = mapped_column(String(36), primary_key=True, default=uid)
    user_id: Mapped[str] = mapped_column(String(100))
    digest: Mapped[str] = mapped_column(String(64), unique=True)
    library_ids: Mapped[list] = mapped_column(JSON)
    revoked: Mapped[bool] = mapped_column(Boolean, default=False)


class FilterPreset(Base):
    __tablename__ = 'filter_presets'
    id: Mapped[str] = mapped_column(String(36), primary_key=True)
    owner_id: Mapped[str] = mapped_column(String(100), index=True)
    name: Mapped[str] = mapped_column(String(200))
    rule: Mapped[dict] = mapped_column(JSON)
    version: Mapped[int] = mapped_column(Integer, default=1)


class FilterPresetReceipt(Base):
    __tablename__ = 'filter_preset_receipts'
    user_id: Mapped[str] = mapped_column(String(100), primary_key=True)
    operation_id: Mapped[str] = mapped_column(String(36), primary_key=True)
    request_hash: Mapped[str] = mapped_column(String(64))
    result: Mapped[dict] = mapped_column(JSON)
    created_at: Mapped[str] = mapped_column(String(50), default=now)


class PreferenceReceipt(Base):
    __tablename__ = 'preference_receipts'
    user_id: Mapped[str] = mapped_column(String(100), primary_key=True)
    operation_id: Mapped[str] = mapped_column(String(36), primary_key=True)
    request_hash: Mapped[str] = mapped_column(String(64))
    result: Mapped[dict] = mapped_column(JSON)
    created_at: Mapped[str] = mapped_column(String(50), default=now)


class PlaylistReceipt(Base):
    __tablename__ = 'playlist_receipts'
    user_id: Mapped[str] = mapped_column(String(100), primary_key=True)
    operation_id: Mapped[str] = mapped_column(String(36), primary_key=True)
    request_hash: Mapped[str] = mapped_column(String(64))
    result: Mapped[dict] = mapped_column(JSON)
    created_at: Mapped[str] = mapped_column(String(50), default=now)


class ProviderMapping(Base):
    __tablename__ = "provider_mappings"
    id: Mapped[str] = mapped_column(String(36), primary_key=True, default=uid)
    instance: Mapped[str] = mapped_column(String(200))
    external_id: Mapped[str] = mapped_column(String(200))
    asset_id: Mapped[str] = mapped_column(ForeignKey("file_assets.id"), index=True)
    method: Mapped[str] = mapped_column(String(50), default="manual")
    __table_args__ = (UniqueConstraint("instance", "external_id"),)


class ListenEvent(Base):
    __tablename__ = "listen_events"
    event_id: Mapped[str] = mapped_column(String(36), primary_key=True)
    user_id: Mapped[str] = mapped_column(String(100), index=True)
    recording_id: Mapped[str] = mapped_column(ForeignKey("recordings.id"), index=True)
    source: Mapped[str] = mapped_column(String(100))
    session_id: Mapped[str] = mapped_column(String(100))
    played_at: Mapped[str] = mapped_column(String(50))
    listened_seconds: Mapped[float] = mapped_column(Float)
    __table_args__ = (Index('ix_listen_events_user_recording','user_id','recording_id'),)


class ProviderUserState(Base):
    __tablename__ = "provider_user_state"
    instance: Mapped[str] = mapped_column(String(200), primary_key=True)
    user_id: Mapped[str] = mapped_column(String(100), primary_key=True)
    asset_id: Mapped[str] = mapped_column(ForeignKey("file_assets.id"), primary_key=True)
    values: Mapped[dict] = mapped_column(DialectJSON())
    fetched_at: Mapped[str] = mapped_column(String(50), default=now)
    __table_args__ = (Index('ix_provider_user_state_user_asset','user_id','asset_id'),)


class StateImport(Base):
    __tablename__ = 'state_imports'
    id: Mapped[str] = mapped_column(String(36), primary_key=True, default=uid)
    user_id: Mapped[str] = mapped_column(String(100), index=True)
    created_at: Mapped[str] = mapped_column(String(50), default=now)
    status: Mapped[str] = mapped_column(String(20), default='preview')
    snapshot: Mapped[dict] = mapped_column(JSON)
    result: Mapped[dict | None] = mapped_column(JSON, nullable=True)


class ScanJob(Base):
    __tablename__ = "scan_jobs"
    id: Mapped[str] = mapped_column(String(36), primary_key=True, default=uid)
    library_id: Mapped[str] = mapped_column(ForeignKey("libraries.id"), index=True)
    status: Mapped[str] = mapped_column(String(30), default="queued")
    created_at: Mapped[str] = mapped_column(String(50), default=now)
    finished_at: Mapped[str | None] = mapped_column(String(50), nullable=True)
    progress: Mapped[dict] = mapped_column(JSON, default=dict)
    error: Mapped[str | None] = mapped_column(Text, nullable=True)


class ScanJobRequest(Base):
    __tablename__ = "scan_job_requests"
    job_id: Mapped[str] = mapped_column(ForeignKey("scan_jobs.id", ondelete="CASCADE"), primary_key=True)
    operation: Mapped[dict] = mapped_column(JSON)
    source_fingerprint: Mapped[str] = mapped_column(String(64))
    retry_of: Mapped[str | None] = mapped_column(ForeignKey("scan_jobs.id"), unique=True)
    initiator: Mapped[str | None] = mapped_column(String(12))


class SubsonicQueue(Base):
    __tablename__ = 'subsonic_queues'
    user_id: Mapped[str] = mapped_column(String(100), primary_key=True)
    entries: Mapped[list] = mapped_column(JSON, default=list)
    current: Mapped[str | None] = mapped_column(String(36), nullable=True)
    position: Mapped[int] = mapped_column(Integer, default=0)
    client: Mapped[str] = mapped_column(String(100), default='')
    updated_at: Mapped[str] = mapped_column(String(50), default=now)


class PlaybackSession(Base):
    __tablename__ = "playback_sessions"
    id: Mapped[str] = mapped_column(String(36), primary_key=True, default=uid)
    owner_id: Mapped[str] = mapped_column(String(100), index=True)
    name: Mapped[str] = mapped_column(String(200), default="기본 세션")
    queue: Mapped[list] = mapped_column(JSON, default=list)
    queue_version: Mapped[int] = mapped_column(Integer, default=1, server_default="1")
    repeat_mode: Mapped[str] = mapped_column(String(10), default="off", server_default="off")
    shuffled: Mapped[bool] = mapped_column(Boolean, default=False, server_default="false")
    ordered_ids: Mapped[list] = mapped_column(JSON, default=list, server_default="[]")
    auto_dj: Mapped[dict | None] = mapped_column(JSON, nullable=True)
    version: Mapped[int] = mapped_column(Integer, default=1)
    transport_revision: Mapped[int] = mapped_column(Integer, default=1)
    seek_revision: Mapped[int] = mapped_column(Integer, default=1)
    current_entry_id: Mapped[str | None] = mapped_column(String(36), nullable=True)
    desired_state: Mapped[str] = mapped_column(String(20), default="stopped")
    desired_position: Mapped[float] = mapped_column(Float, default=0)
    playback_id: Mapped[str] = mapped_column(String(36), default=uid)
    playback_started_at: Mapped[str] = mapped_column(String(50), default=now)
    listened_seconds: Mapped[float] = mapped_column(Float, default=0)
    output_id: Mapped[str | None] = mapped_column(String(36), nullable=True)
    output_label: Mapped[str | None] = mapped_column(String(100), nullable=True)
    output_generation: Mapped[int] = mapped_column(Integer, default=0)
    lease_digest: Mapped[str | None] = mapped_column(String(64), nullable=True)
    lease_until: Mapped[float | None] = mapped_column(Float, nullable=True)
    report_sequence: Mapped[int] = mapped_column(Integer, default=0)
    reported_entry_id: Mapped[str | None] = mapped_column(String(36), nullable=True)
    reported_revision: Mapped[int] = mapped_column(Integer, default=0)
    reported_state: Mapped[str] = mapped_column(String(20), default="stopped")
    reported_position: Mapped[float] = mapped_column(Float, default=0)
    reported_at: Mapped[float | None] = mapped_column(Float, nullable=True)
    reported_error: Mapped[str | None] = mapped_column(String(50), nullable=True)
    updated_at: Mapped[str] = mapped_column(String(50), default=now)
    __table_args__ = (UniqueConstraint("owner_id", "name"),)


class PlaybackCommandReceipt(Base):
    __tablename__ = "playback_command_receipts"
    session_id: Mapped[str] = mapped_column(ForeignKey("playback_sessions.id", ondelete="CASCADE"), primary_key=True)
    command_id: Mapped[str] = mapped_column(String(36), primary_key=True)
    request_hash: Mapped[str] = mapped_column(String(64))
    result: Mapped[dict] = mapped_column(JSON)
    created_at: Mapped[str] = mapped_column(String(50), default=now)


class StateImportReceipt(Base):
    __tablename__ = 'state_import_receipts'
    user_id: Mapped[str] = mapped_column(String(100), primary_key=True)
    library_id: Mapped[str] = mapped_column(ForeignKey('libraries.id', ondelete='CASCADE'), primary_key=True)
    service: Mapped[str] = mapped_column(String(20), primary_key=True)
    imported_at: Mapped[str] = mapped_column(String(50))
    summary: Mapped[dict] = mapped_column(JSON)


class StreamPreference(Base):
    __tablename__ = 'stream_preferences'
    owner_id: Mapped[str] = mapped_column(String(100), primary_key=True)
    profile_id: Mapped[str] = mapped_column(String(36), primary_key=True)
    version: Mapped[int] = mapped_column(Integer, nullable=False)
    preferences: Mapped[dict] = mapped_column(JSON, nullable=False)


def database(url):
    engine = create_engine(url, connect_args={"check_same_thread": False} if url.startswith("sqlite") else {})
    if url.startswith("sqlite"):
        @event.listens_for(engine, "connect")
        def foreign_keys(connection, _):
            connection.execute("PRAGMA foreign_keys=ON")
    # Desktop SQLite is persistent too. Apply this additive upgrade before the
    # first ORM read; PostgreSQL changes remain explicit Alembic migrations.
    if url.startswith("sqlite"):
        Base.metadata.create_all(engine)
        # create_all skips indexes on pre-existing tables. Desktop databases
        # must receive the same lookup indexes as Alembic-managed servers.
        for model, name in ((FileAsset,'ix_file_assets_release_track_id'),(ProviderUserState,'ix_provider_user_state_user_asset'),(ListenEvent,'ix_listen_events_user_recording')):
            next(index for index in model.__table__.indexes if index.name==name).create(engine,checkfirst=True)
        if 'catalog_revision' not in {c['name'] for c in inspect(engine).get_columns('libraries')}:
            with engine.begin() as connection:
                connection.exec_driver_sql('ALTER TABLE libraries ADD COLUMN catalog_revision INTEGER NOT NULL DEFAULT 1')
        if 'catalog_duplicate' not in {c['name'] for c in inspect(engine).get_columns('file_assets')}:
            with engine.begin() as connection:
                connection.exec_driver_sql('ALTER TABLE file_assets ADD COLUMN catalog_duplicate BOOLEAN NOT NULL DEFAULT 0')
        if 'queue_version' not in {c['name'] for c in inspect(engine).get_columns('playback_sessions')}:
            with engine.begin() as connection:
                connection.exec_driver_sql('ALTER TABLE playback_sessions ADD COLUMN queue_version INTEGER NOT NULL DEFAULT 1')
    return engine, sessionmaker(engine, expire_on_commit=False)
