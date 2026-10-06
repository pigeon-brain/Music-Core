-- Generated from migrations/versions at Alembic head c81925a30f62.
-- Schema only: no user data, credentials, owner/ACL or psql/session settings.

CREATE TABLE public.album_projection_items (
    scope_id character varying(64) NOT NULL,
    release_id character varying(36) NOT NULL,
    payload jsonb NOT NULL,
    title_key text NOT NULL,
    artist_key text NOT NULL,
    search_text text NOT NULL,
    genres jsonb NOT NULL,
    artist_ids jsonb NOT NULL,
    artist_names jsonb NOT NULL
);
CREATE TABLE public.album_projection_scopes (
    id character varying(64) NOT NULL,
    libraries jsonb NOT NULL,
    updated_at character varying(50) NOT NULL
);
CREATE TABLE public.album_user_state (
    user_id character varying(100) NOT NULL,
    release_id character varying(36) NOT NULL,
    "values" json NOT NULL,
    version integer NOT NULL
);
CREATE TABLE public.alembic_version (
    version_num character varying(32) NOT NULL
);
CREATE TABLE public.api_tokens (
    id character varying(36) NOT NULL,
    user_id character varying(100) NOT NULL,
    digest character varying(64) NOT NULL,
    library_ids json NOT NULL,
    revoked boolean NOT NULL
);
CREATE TABLE public.artist_indexes (
    asset_id character varying(36) NOT NULL,
    source_hash character varying(64) NOT NULL,
    "values" json NOT NULL,
    file_credits json NOT NULL,
    override json,
    version integer NOT NULL
);
CREATE TABLE public.artist_profiles (
    artist_id character varying(36) NOT NULL,
    "values" json NOT NULL,
    updated_at character varying(50) NOT NULL
);
CREATE TABLE public.artist_redirects (
    source_id character varying(36) NOT NULL,
    target_id character varying(36) NOT NULL
);
CREATE TABLE public.artists (
    id character varying(36) NOT NULL,
    name text NOT NULL,
    name_key text NOT NULL,
    musicbrainz_id character varying(36)
);
CREATE TABLE public.artwork_overrides (
    user_id character varying(100) NOT NULL,
    release_id character varying(36) NOT NULL,
    data bytea NOT NULL,
    digest character varying(64) NOT NULL
);
CREATE TABLE public.artwork_states (
    user_id character varying(100) NOT NULL,
    release_id character varying(36) NOT NULL,
    hidden boolean NOT NULL,
    version integer NOT NULL
);
CREATE TABLE public.catalog_index (
    asset_id character varying(36) NOT NULL,
    title text,
    artist text,
    album text,
    texts json NOT NULL
);
CREATE TABLE public.catalog_user_tags (
    user_id character varying(100) NOT NULL,
    recording_id character varying(36) NOT NULL,
    texts json NOT NULL
);
CREATE TABLE public.core_user_state (
    user_id character varying(100) NOT NULL,
    recording_id character varying(36) NOT NULL,
    "values" json NOT NULL,
    version integer NOT NULL
);
CREATE TABLE public.file_assets (
    id character varying(36) NOT NULL,
    library_id character varying(36) NOT NULL,
    release_track_id character varying(36) NOT NULL,
    relative_path text NOT NULL,
    size character varying(30) NOT NULL,
    mtime_ns character varying(30) NOT NULL,
    content_hash character varying(64) NOT NULL,
    status character varying(30) NOT NULL,
    tags jsonb NOT NULL,
    raw_tags json NOT NULL,
    search_text text NOT NULL,
    added_at character varying(50) NOT NULL,
    catalog_duplicate boolean DEFAULT false NOT NULL
);
CREATE TABLE public.filter_preset_receipts (
    user_id character varying(100) NOT NULL,
    operation_id character varying(36) NOT NULL,
    request_hash character varying(64) NOT NULL,
    result json NOT NULL,
    created_at character varying(50) NOT NULL
);
CREATE TABLE public.filter_presets (
    id character varying(36) NOT NULL,
    owner_id character varying(100) NOT NULL,
    name character varying(200) NOT NULL,
    rule json NOT NULL,
    version integer NOT NULL
);
CREATE TABLE public.libraries (
    id character varying(36) NOT NULL,
    name character varying(200) NOT NULL,
    root text NOT NULL,
    root_identity character varying(100) NOT NULL,
    status character varying(30) NOT NULL,
    last_scan character varying(50),
    scan_report json NOT NULL,
    catalog_revision integer DEFAULT 1 NOT NULL
);
CREATE TABLE public.listen_events (
    event_id character varying(36) NOT NULL,
    user_id character varying(100) NOT NULL,
    recording_id character varying(36) NOT NULL,
    source character varying(100) NOT NULL,
    session_id character varying(100) NOT NULL,
    played_at character varying(50) NOT NULL,
    listened_seconds double precision NOT NULL
);
CREATE TABLE public.mix_recipes (
    id character varying(36) NOT NULL,
    owner_id character varying(100) NOT NULL,
    name character varying(200) NOT NULL,
    config json NOT NULL,
    version integer NOT NULL
);
CREATE TABLE public.playback_command_receipts (
    session_id character varying(36) NOT NULL,
    command_id character varying(36) NOT NULL,
    request_hash character varying(64) NOT NULL,
    result json NOT NULL,
    created_at character varying(50) NOT NULL
);
CREATE TABLE public.playback_sessions (
    id character varying(36) NOT NULL,
    owner_id character varying(100) NOT NULL,
    name character varying(200) NOT NULL,
    queue json NOT NULL,
    version integer NOT NULL,
    transport_revision integer NOT NULL,
    seek_revision integer NOT NULL,
    current_entry_id character varying(36),
    desired_state character varying(20) NOT NULL,
    desired_position double precision NOT NULL,
    playback_id character varying(36) NOT NULL,
    playback_started_at character varying(50) NOT NULL,
    listened_seconds double precision NOT NULL,
    output_id character varying(36),
    output_label character varying(100),
    output_generation integer NOT NULL,
    lease_digest character varying(64),
    lease_until double precision,
    report_sequence integer NOT NULL,
    reported_entry_id character varying(36),
    reported_revision integer NOT NULL,
    reported_state character varying(20) NOT NULL,
    reported_position double precision NOT NULL,
    reported_at double precision,
    reported_error character varying(50),
    updated_at character varying(50) NOT NULL,
    repeat_mode character varying(10) DEFAULT 'off'::character varying NOT NULL,
    shuffled boolean DEFAULT false NOT NULL,
    ordered_ids json DEFAULT '[]'::json NOT NULL,
    auto_dj json,
    queue_version integer DEFAULT 1 NOT NULL
);
CREATE TABLE public.playlist_receipts (
    user_id character varying(100) NOT NULL,
    operation_id character varying(36) NOT NULL,
    request_hash character varying(64) NOT NULL,
    result json NOT NULL,
    created_at character varying(50) NOT NULL
);
CREATE TABLE public.playlists (
    id character varying(36) NOT NULL,
    owner_id character varying(100) NOT NULL,
    name character varying(200) NOT NULL,
    kind character varying(30) NOT NULL,
    rule json,
    entries json NOT NULL,
    sort_by character varying(30) NOT NULL,
    "limit" integer NOT NULL,
    version integer NOT NULL
);
CREATE TABLE public.preference_receipts (
    user_id character varying(100) NOT NULL,
    operation_id character varying(36) NOT NULL,
    request_hash character varying(64) NOT NULL,
    result json NOT NULL,
    created_at character varying(50) NOT NULL
);
CREATE TABLE public.provider_mappings (
    id character varying(36) NOT NULL,
    instance character varying(200) NOT NULL,
    external_id character varying(200) NOT NULL,
    asset_id character varying(36) NOT NULL,
    method character varying(50) NOT NULL
);
CREATE TABLE public.provider_user_state (
    instance character varying(200) NOT NULL,
    user_id character varying(100) NOT NULL,
    asset_id character varying(36) NOT NULL,
    "values" jsonb NOT NULL,
    fetched_at character varying(50) NOT NULL
);
CREATE TABLE public.recordings (
    id character varying(36) NOT NULL
);
CREATE TABLE public.release_redirects (
    source_id character varying(36) NOT NULL,
    target_id character varying(36) NOT NULL
);
CREATE TABLE public.release_tracks (
    id character varying(36) NOT NULL,
    release_id character varying(36) NOT NULL,
    recording_id character varying(36) NOT NULL
);
CREATE TABLE public.releases (
    id character varying(36) NOT NULL,
    library_id character varying(36) NOT NULL,
    grouping_key character varying(64) NOT NULL,
    title text NOT NULL
);
CREATE TABLE public.remote_assets (
    asset_id character varying(36) NOT NULL,
    source_id character varying(36) NOT NULL,
    external_id character varying(500) NOT NULL,
    revision character varying(64) NOT NULL,
    cover_id text
);
CREATE TABLE public.remote_originals (
    asset_id character varying(36) NOT NULL,
    source_revision character varying(64) NOT NULL,
    source_generation integer NOT NULL,
    sha256 character varying(64) NOT NULL,
    size bigint NOT NULL,
    verified_at double precision NOT NULL
);
CREATE TABLE public.remote_sources (
    library_id character varying(36) NOT NULL,
    kind character varying(30) NOT NULL,
    url text NOT NULL,
    username character varying(200) NOT NULL,
    credential text NOT NULL,
    enabled boolean NOT NULL,
    generation integer NOT NULL
);
CREATE TABLE public.scan_jobs (
    id character varying(36) NOT NULL,
    library_id character varying(36) NOT NULL,
    status character varying(30) NOT NULL,
    created_at character varying(50) NOT NULL,
    finished_at character varying(50),
    progress json NOT NULL,
    error text
);
CREATE TABLE public.source_playlist_links (
    playlist_id character varying(36) NOT NULL,
    owner_id character varying(100) NOT NULL,
    source_id character varying(36) NOT NULL,
    external_id character varying(500) NOT NULL,
    username character varying(200) NOT NULL,
    configured boolean NOT NULL,
    credential text,
    skip_unmatched boolean NOT NULL,
    source_revision character varying(64) NOT NULL,
    synced_version integer NOT NULL,
    auto_enabled boolean NOT NULL,
    status character varying(30) NOT NULL,
    checked_at character varying(50),
    error character varying(100)
);
CREATE TABLE public.state_import_receipts (
    user_id character varying(100) NOT NULL,
    library_id character varying(36) NOT NULL,
    service character varying(20) NOT NULL,
    imported_at character varying(50) NOT NULL,
    summary json NOT NULL
);
CREATE TABLE public.state_imports (
    id character varying(36) NOT NULL,
    user_id character varying(100) NOT NULL,
    created_at character varying(50) NOT NULL,
    status character varying(20) NOT NULL,
    snapshot json NOT NULL,
    result json
);
CREATE TABLE public.stream_preferences (
    owner_id character varying(100) NOT NULL,
    profile_id character varying(36) NOT NULL,
    version integer NOT NULL,
    preferences json NOT NULL
);
CREATE TABLE public.subsonic_queues (
    user_id character varying(100) NOT NULL,
    entries json NOT NULL,
    current character varying(36),
    "position" integer NOT NULL,
    client character varying(100) NOT NULL,
    updated_at character varying(50) NOT NULL
);
CREATE TABLE public.track_artists (
    asset_id character varying(36) NOT NULL,
    role character varying(20) NOT NULL,
    "position" integer NOT NULL,
    release_track_id character varying(36) NOT NULL,
    artist_id character varying(36) NOT NULL,
    credited_name text NOT NULL,
    name_key text NOT NULL,
    source character varying(30) NOT NULL
);
CREATE TABLE public.user_tags (
    user_id character varying(100) NOT NULL,
    recording_id character varying(36) NOT NULL,
    "values" json NOT NULL,
    version integer NOT NULL
);
ALTER TABLE ONLY public.album_projection_items
    ADD CONSTRAINT album_projection_items_pkey PRIMARY KEY (scope_id, release_id);
ALTER TABLE ONLY public.album_projection_scopes
    ADD CONSTRAINT album_projection_scopes_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.album_user_state
    ADD CONSTRAINT album_user_state_pkey PRIMARY KEY (user_id, release_id);
ALTER TABLE ONLY public.alembic_version
    ADD CONSTRAINT alembic_version_pkc PRIMARY KEY (version_num);
ALTER TABLE ONLY public.api_tokens
    ADD CONSTRAINT api_tokens_digest_key UNIQUE (digest);
ALTER TABLE ONLY public.api_tokens
    ADD CONSTRAINT api_tokens_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.artist_indexes
    ADD CONSTRAINT artist_indexes_pkey PRIMARY KEY (asset_id);
ALTER TABLE ONLY public.artist_profiles
    ADD CONSTRAINT artist_profiles_pkey PRIMARY KEY (artist_id);
ALTER TABLE ONLY public.artist_redirects
    ADD CONSTRAINT artist_redirects_pkey PRIMARY KEY (source_id);
ALTER TABLE ONLY public.artists
    ADD CONSTRAINT artists_musicbrainz_id_key UNIQUE (musicbrainz_id);
ALTER TABLE ONLY public.artists
    ADD CONSTRAINT artists_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.artwork_overrides
    ADD CONSTRAINT artwork_overrides_pkey PRIMARY KEY (user_id, release_id);
ALTER TABLE ONLY public.artwork_states
    ADD CONSTRAINT artwork_states_pkey PRIMARY KEY (user_id, release_id);
ALTER TABLE ONLY public.catalog_index
    ADD CONSTRAINT catalog_index_pkey PRIMARY KEY (asset_id);
ALTER TABLE ONLY public.catalog_user_tags
    ADD CONSTRAINT catalog_user_tags_pkey PRIMARY KEY (user_id, recording_id);
ALTER TABLE ONLY public.core_user_state
    ADD CONSTRAINT core_user_state_pkey PRIMARY KEY (user_id, recording_id);
ALTER TABLE ONLY public.file_assets
    ADD CONSTRAINT file_assets_library_id_relative_path_key UNIQUE (library_id, relative_path);
ALTER TABLE ONLY public.file_assets
    ADD CONSTRAINT file_assets_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.filter_preset_receipts
    ADD CONSTRAINT filter_preset_receipts_pkey PRIMARY KEY (user_id, operation_id);
ALTER TABLE ONLY public.filter_presets
    ADD CONSTRAINT filter_presets_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.libraries
    ADD CONSTRAINT libraries_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.libraries
    ADD CONSTRAINT libraries_root_key UNIQUE (root);
ALTER TABLE ONLY public.listen_events
    ADD CONSTRAINT listen_events_pkey PRIMARY KEY (event_id);
ALTER TABLE ONLY public.mix_recipes
    ADD CONSTRAINT mix_recipes_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.playback_command_receipts
    ADD CONSTRAINT playback_command_receipts_pkey PRIMARY KEY (session_id, command_id);
ALTER TABLE ONLY public.playback_sessions
    ADD CONSTRAINT playback_sessions_owner_id_name_key UNIQUE (owner_id, name);
ALTER TABLE ONLY public.playback_sessions
    ADD CONSTRAINT playback_sessions_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.playlist_receipts
    ADD CONSTRAINT playlist_receipts_pkey PRIMARY KEY (user_id, operation_id);
ALTER TABLE ONLY public.playlists
    ADD CONSTRAINT playlists_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.preference_receipts
    ADD CONSTRAINT preference_receipts_pkey PRIMARY KEY (user_id, operation_id);
ALTER TABLE ONLY public.provider_mappings
    ADD CONSTRAINT provider_mappings_instance_external_id_key UNIQUE (instance, external_id);
ALTER TABLE ONLY public.provider_mappings
    ADD CONSTRAINT provider_mappings_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.provider_user_state
    ADD CONSTRAINT provider_user_state_pkey PRIMARY KEY (instance, user_id, asset_id);
ALTER TABLE ONLY public.recordings
    ADD CONSTRAINT recordings_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.release_redirects
    ADD CONSTRAINT release_redirects_pkey PRIMARY KEY (source_id);
ALTER TABLE ONLY public.release_tracks
    ADD CONSTRAINT release_tracks_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.releases
    ADD CONSTRAINT releases_library_id_grouping_key_key UNIQUE (library_id, grouping_key);
ALTER TABLE ONLY public.releases
    ADD CONSTRAINT releases_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.remote_assets
    ADD CONSTRAINT remote_assets_pkey PRIMARY KEY (asset_id);
ALTER TABLE ONLY public.remote_assets
    ADD CONSTRAINT remote_assets_source_id_external_id_key UNIQUE (source_id, external_id);
ALTER TABLE ONLY public.remote_originals
    ADD CONSTRAINT remote_originals_pkey PRIMARY KEY (asset_id);
ALTER TABLE ONLY public.remote_sources
    ADD CONSTRAINT remote_sources_pkey PRIMARY KEY (library_id);
ALTER TABLE ONLY public.remote_sources
    ADD CONSTRAINT remote_sources_url_username_key UNIQUE (url, username);
ALTER TABLE ONLY public.scan_jobs
    ADD CONSTRAINT scan_jobs_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.source_playlist_links
    ADD CONSTRAINT source_playlist_links_pkey PRIMARY KEY (playlist_id);
ALTER TABLE ONLY public.state_import_receipts
    ADD CONSTRAINT state_import_receipts_pkey PRIMARY KEY (user_id, library_id, service);
ALTER TABLE ONLY public.state_imports
    ADD CONSTRAINT state_imports_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.stream_preferences
    ADD CONSTRAINT stream_preferences_pkey PRIMARY KEY (owner_id, profile_id);
ALTER TABLE ONLY public.subsonic_queues
    ADD CONSTRAINT subsonic_queues_pkey PRIMARY KEY (user_id);
ALTER TABLE ONLY public.track_artists
    ADD CONSTRAINT track_artists_pkey PRIMARY KEY (asset_id, role, "position");
ALTER TABLE ONLY public.user_tags
    ADD CONSTRAINT user_tags_pkey PRIMARY KEY (user_id, recording_id);
CREATE INDEX ix_album_projection_artist ON public.album_projection_items USING btree (scope_id, artist_key, release_id);
CREATE INDEX ix_album_projection_title ON public.album_projection_items USING btree (scope_id, title_key, release_id);
CREATE INDEX ix_artist_redirects_target_id ON public.artist_redirects USING btree (target_id);
CREATE INDEX ix_catalog_index_album ON public.catalog_index USING btree (album);
CREATE INDEX ix_catalog_index_artist ON public.catalog_index USING btree (artist);
CREATE INDEX ix_catalog_index_title ON public.catalog_index USING btree (title);
CREATE INDEX ix_file_assets_content_hash ON public.file_assets USING btree (content_hash);
CREATE INDEX ix_file_assets_library_id ON public.file_assets USING btree (library_id);
CREATE INDEX ix_file_assets_release_track_id ON public.file_assets USING btree (release_track_id);
CREATE INDEX ix_filter_presets_owner_id ON public.filter_presets USING btree (owner_id);
CREATE INDEX ix_listen_events_recording_id ON public.listen_events USING btree (recording_id);
CREATE INDEX ix_listen_events_user_id ON public.listen_events USING btree (user_id);
CREATE INDEX ix_listen_events_user_recording ON public.listen_events USING btree (user_id, recording_id);
CREATE INDEX ix_mix_recipes_owner_id ON public.mix_recipes USING btree (owner_id);
CREATE INDEX ix_playback_sessions_owner_id ON public.playback_sessions USING btree (owner_id);
CREATE INDEX ix_playlists_owner_id ON public.playlists USING btree (owner_id);
CREATE INDEX ix_provider_mappings_asset_id ON public.provider_mappings USING btree (asset_id);
CREATE INDEX ix_provider_user_state_user_asset ON public.provider_user_state USING btree (user_id, asset_id);
CREATE INDEX ix_release_redirects_target_id ON public.release_redirects USING btree (target_id);
CREATE INDEX ix_release_tracks_recording_id ON public.release_tracks USING btree (recording_id);
CREATE INDEX ix_release_tracks_release_id ON public.release_tracks USING btree (release_id);
CREATE INDEX ix_releases_library_id ON public.releases USING btree (library_id);
CREATE INDEX ix_remote_assets_source_id ON public.remote_assets USING btree (source_id);
CREATE INDEX ix_scan_jobs_library_id ON public.scan_jobs USING btree (library_id);
CREATE INDEX ix_source_playlist_links_owner_id ON public.source_playlist_links USING btree (owner_id);
CREATE INDEX ix_source_playlist_links_source_id ON public.source_playlist_links USING btree (source_id);
CREATE INDEX ix_state_imports_user_id ON public.state_imports USING btree (user_id);
CREATE INDEX ix_track_artists_artist_id ON public.track_artists USING btree (artist_id);
CREATE INDEX ix_track_artists_release_track_id ON public.track_artists USING btree (release_track_id);
ALTER TABLE ONLY public.album_projection_items
    ADD CONSTRAINT album_projection_items_scope_id_fkey FOREIGN KEY (scope_id) REFERENCES public.album_projection_scopes(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.album_user_state
    ADD CONSTRAINT album_user_state_release_id_fkey FOREIGN KEY (release_id) REFERENCES public.releases(id);
ALTER TABLE ONLY public.artist_indexes
    ADD CONSTRAINT artist_indexes_asset_id_fkey FOREIGN KEY (asset_id) REFERENCES public.file_assets(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.artist_profiles
    ADD CONSTRAINT artist_profiles_artist_id_fkey FOREIGN KEY (artist_id) REFERENCES public.artists(id);
ALTER TABLE ONLY public.artist_redirects
    ADD CONSTRAINT artist_redirects_source_id_fkey FOREIGN KEY (source_id) REFERENCES public.artists(id);
ALTER TABLE ONLY public.artist_redirects
    ADD CONSTRAINT artist_redirects_target_id_fkey FOREIGN KEY (target_id) REFERENCES public.artists(id);
ALTER TABLE ONLY public.artwork_overrides
    ADD CONSTRAINT artwork_overrides_release_id_fkey FOREIGN KEY (release_id) REFERENCES public.releases(id);
ALTER TABLE ONLY public.artwork_states
    ADD CONSTRAINT artwork_states_release_id_fkey FOREIGN KEY (release_id) REFERENCES public.releases(id);
ALTER TABLE ONLY public.catalog_index
    ADD CONSTRAINT catalog_index_asset_id_fkey FOREIGN KEY (asset_id) REFERENCES public.file_assets(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.catalog_user_tags
    ADD CONSTRAINT catalog_user_tags_recording_id_fkey FOREIGN KEY (recording_id) REFERENCES public.recordings(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.core_user_state
    ADD CONSTRAINT core_user_state_recording_id_fkey FOREIGN KEY (recording_id) REFERENCES public.recordings(id);
ALTER TABLE ONLY public.file_assets
    ADD CONSTRAINT file_assets_library_id_fkey FOREIGN KEY (library_id) REFERENCES public.libraries(id);
ALTER TABLE ONLY public.file_assets
    ADD CONSTRAINT file_assets_release_track_id_fkey FOREIGN KEY (release_track_id) REFERENCES public.release_tracks(id);
ALTER TABLE ONLY public.listen_events
    ADD CONSTRAINT listen_events_recording_id_fkey FOREIGN KEY (recording_id) REFERENCES public.recordings(id);
ALTER TABLE ONLY public.playback_command_receipts
    ADD CONSTRAINT playback_command_receipts_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.playback_sessions(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.provider_mappings
    ADD CONSTRAINT provider_mappings_asset_id_fkey FOREIGN KEY (asset_id) REFERENCES public.file_assets(id);
ALTER TABLE ONLY public.provider_user_state
    ADD CONSTRAINT provider_user_state_asset_id_fkey FOREIGN KEY (asset_id) REFERENCES public.file_assets(id);
ALTER TABLE ONLY public.release_redirects
    ADD CONSTRAINT release_redirects_source_id_fkey FOREIGN KEY (source_id) REFERENCES public.releases(id);
ALTER TABLE ONLY public.release_redirects
    ADD CONSTRAINT release_redirects_target_id_fkey FOREIGN KEY (target_id) REFERENCES public.releases(id);
ALTER TABLE ONLY public.release_tracks
    ADD CONSTRAINT release_tracks_recording_id_fkey FOREIGN KEY (recording_id) REFERENCES public.recordings(id);
ALTER TABLE ONLY public.release_tracks
    ADD CONSTRAINT release_tracks_release_id_fkey FOREIGN KEY (release_id) REFERENCES public.releases(id);
ALTER TABLE ONLY public.releases
    ADD CONSTRAINT releases_library_id_fkey FOREIGN KEY (library_id) REFERENCES public.libraries(id);
ALTER TABLE ONLY public.remote_assets
    ADD CONSTRAINT remote_assets_asset_id_fkey FOREIGN KEY (asset_id) REFERENCES public.file_assets(id);
ALTER TABLE ONLY public.remote_assets
    ADD CONSTRAINT remote_assets_source_id_fkey FOREIGN KEY (source_id) REFERENCES public.remote_sources(library_id);
ALTER TABLE ONLY public.remote_originals
    ADD CONSTRAINT remote_originals_asset_id_fkey FOREIGN KEY (asset_id) REFERENCES public.file_assets(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.remote_sources
    ADD CONSTRAINT remote_sources_library_id_fkey FOREIGN KEY (library_id) REFERENCES public.libraries(id);
ALTER TABLE ONLY public.scan_jobs
    ADD CONSTRAINT scan_jobs_library_id_fkey FOREIGN KEY (library_id) REFERENCES public.libraries(id);
ALTER TABLE ONLY public.source_playlist_links
    ADD CONSTRAINT source_playlist_links_playlist_id_fkey FOREIGN KEY (playlist_id) REFERENCES public.playlists(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.source_playlist_links
    ADD CONSTRAINT source_playlist_links_source_id_fkey FOREIGN KEY (source_id) REFERENCES public.remote_sources(library_id);
ALTER TABLE ONLY public.state_import_receipts
    ADD CONSTRAINT state_import_receipts_library_id_fkey FOREIGN KEY (library_id) REFERENCES public.libraries(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.track_artists
    ADD CONSTRAINT track_artists_artist_id_fkey FOREIGN KEY (artist_id) REFERENCES public.artists(id);
ALTER TABLE ONLY public.track_artists
    ADD CONSTRAINT track_artists_asset_id_fkey FOREIGN KEY (asset_id) REFERENCES public.file_assets(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.track_artists
    ADD CONSTRAINT track_artists_release_track_id_fkey FOREIGN KEY (release_track_id) REFERENCES public.release_tracks(id);
ALTER TABLE ONLY public.user_tags
    ADD CONSTRAINT user_tags_recording_id_fkey FOREIGN KEY (recording_id) REFERENCES public.recordings(id);
