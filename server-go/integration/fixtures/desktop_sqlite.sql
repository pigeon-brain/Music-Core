-- Generated test schema from core/models.py at 54586d6aca07051c4b8d755118bfd294b0a61c9b.
-- SQLAlchemy 2.0.54 SQLite dialect; tests only, no user data.
-- models.py SHA256 d1edcc36bfd27a2b95e01ed962865e7034354e4488dfb6784bcb429d1bb91d74

CREATE TABLE album_projection_scopes (
	id VARCHAR(64) NOT NULL, 
	libraries JSON NOT NULL, 
	updated_at VARCHAR(50) NOT NULL, 
	PRIMARY KEY (id)
)

;

CREATE TABLE api_tokens (
	id VARCHAR(36) NOT NULL, 
	user_id VARCHAR(100) NOT NULL, 
	digest VARCHAR(64) NOT NULL, 
	library_ids JSON NOT NULL, 
	revoked BOOLEAN NOT NULL, 
	PRIMARY KEY (id), 
	UNIQUE (digest)
)

;

CREATE TABLE artists (
	id VARCHAR(36) NOT NULL, 
	name TEXT NOT NULL, 
	name_key TEXT NOT NULL, 
	musicbrainz_id VARCHAR(36), 
	PRIMARY KEY (id), 
	UNIQUE (musicbrainz_id)
)

;

CREATE TABLE filter_preset_receipts (
	user_id VARCHAR(100) NOT NULL, 
	operation_id VARCHAR(36) NOT NULL, 
	request_hash VARCHAR(64) NOT NULL, 
	result JSON NOT NULL, 
	created_at VARCHAR(50) NOT NULL, 
	PRIMARY KEY (user_id, operation_id)
)

;

CREATE TABLE filter_presets (
	id VARCHAR(36) NOT NULL, 
	owner_id VARCHAR(100) NOT NULL, 
	name VARCHAR(200) NOT NULL, 
	rule JSON NOT NULL, 
	version INTEGER NOT NULL, 
	PRIMARY KEY (id)
)

;

CREATE TABLE libraries (
	id VARCHAR(36) NOT NULL, 
	name VARCHAR(200) NOT NULL, 
	root TEXT NOT NULL, 
	root_identity VARCHAR(100) NOT NULL, 
	status VARCHAR(30) NOT NULL, 
	last_scan VARCHAR(50), 
	scan_report JSON NOT NULL, 
	catalog_revision INTEGER DEFAULT '1' NOT NULL, 
	PRIMARY KEY (id), 
	UNIQUE (root)
)

;

CREATE TABLE mix_recipes (
	id VARCHAR(36) NOT NULL, 
	owner_id VARCHAR(100) NOT NULL, 
	name VARCHAR(200) NOT NULL, 
	config JSON NOT NULL, 
	version INTEGER NOT NULL, 
	PRIMARY KEY (id)
)

;

CREATE TABLE playback_sessions (
	id VARCHAR(36) NOT NULL, 
	owner_id VARCHAR(100) NOT NULL, 
	name VARCHAR(200) NOT NULL, 
	queue JSON NOT NULL, 
	queue_version INTEGER DEFAULT '1' NOT NULL, 
	repeat_mode VARCHAR(10) DEFAULT 'off' NOT NULL, 
	shuffled BOOLEAN DEFAULT 'false' NOT NULL, 
	ordered_ids JSON DEFAULT '[]' NOT NULL, 
	auto_dj JSON, 
	version INTEGER NOT NULL, 
	transport_revision INTEGER NOT NULL, 
	seek_revision INTEGER NOT NULL, 
	current_entry_id VARCHAR(36), 
	desired_state VARCHAR(20) NOT NULL, 
	desired_position FLOAT NOT NULL, 
	playback_id VARCHAR(36) NOT NULL, 
	playback_started_at VARCHAR(50) NOT NULL, 
	listened_seconds FLOAT NOT NULL, 
	output_id VARCHAR(36), 
	output_label VARCHAR(100), 
	output_generation INTEGER NOT NULL, 
	lease_digest VARCHAR(64), 
	lease_until FLOAT, 
	report_sequence INTEGER NOT NULL, 
	reported_entry_id VARCHAR(36), 
	reported_revision INTEGER NOT NULL, 
	reported_state VARCHAR(20) NOT NULL, 
	reported_position FLOAT NOT NULL, 
	reported_at FLOAT, 
	reported_error VARCHAR(50), 
	updated_at VARCHAR(50) NOT NULL, 
	PRIMARY KEY (id), 
	UNIQUE (owner_id, name)
)

;

CREATE TABLE playlist_receipts (
	user_id VARCHAR(100) NOT NULL, 
	operation_id VARCHAR(36) NOT NULL, 
	request_hash VARCHAR(64) NOT NULL, 
	result JSON NOT NULL, 
	created_at VARCHAR(50) NOT NULL, 
	PRIMARY KEY (user_id, operation_id)
)

;

CREATE TABLE playlists (
	id VARCHAR(36) NOT NULL, 
	owner_id VARCHAR(100) NOT NULL, 
	name VARCHAR(200) NOT NULL, 
	kind VARCHAR(30) NOT NULL, 
	rule JSON, 
	entries JSON NOT NULL, 
	sort_by VARCHAR(30) NOT NULL, 
	"limit" INTEGER NOT NULL, 
	version INTEGER NOT NULL, 
	PRIMARY KEY (id)
)

;

CREATE TABLE preference_receipts (
	user_id VARCHAR(100) NOT NULL, 
	operation_id VARCHAR(36) NOT NULL, 
	request_hash VARCHAR(64) NOT NULL, 
	result JSON NOT NULL, 
	created_at VARCHAR(50) NOT NULL, 
	PRIMARY KEY (user_id, operation_id)
)

;

CREATE TABLE recordings (
	id VARCHAR(36) NOT NULL, 
	PRIMARY KEY (id)
)

;

CREATE TABLE state_imports (
	id VARCHAR(36) NOT NULL, 
	user_id VARCHAR(100) NOT NULL, 
	created_at VARCHAR(50) NOT NULL, 
	status VARCHAR(20) NOT NULL, 
	snapshot JSON NOT NULL, 
	result JSON, 
	PRIMARY KEY (id)
)

;

CREATE TABLE stream_preferences (
	owner_id VARCHAR(100) NOT NULL, 
	profile_id VARCHAR(36) NOT NULL, 
	version INTEGER NOT NULL, 
	preferences JSON NOT NULL, 
	PRIMARY KEY (owner_id, profile_id)
)

;

CREATE TABLE subsonic_queues (
	user_id VARCHAR(100) NOT NULL, 
	entries JSON NOT NULL, 
	current VARCHAR(36), 
	position INTEGER NOT NULL, 
	client VARCHAR(100) NOT NULL, 
	updated_at VARCHAR(50) NOT NULL, 
	PRIMARY KEY (user_id)
)

;

CREATE TABLE album_projection_items (
	scope_id VARCHAR(64) NOT NULL, 
	release_id VARCHAR(36) NOT NULL, 
	payload JSON NOT NULL, 
	title_key TEXT NOT NULL, 
	artist_key TEXT NOT NULL, 
	search_text TEXT NOT NULL, 
	genres JSON NOT NULL, 
	artist_ids JSON NOT NULL, 
	artist_names JSON NOT NULL, 
	PRIMARY KEY (scope_id, release_id), 
	FOREIGN KEY(scope_id) REFERENCES album_projection_scopes (id) ON DELETE CASCADE
)

;

CREATE TABLE artist_profiles (
	artist_id VARCHAR(36) NOT NULL, 
	"values" JSON NOT NULL, 
	updated_at VARCHAR(50) NOT NULL, 
	PRIMARY KEY (artist_id), 
	FOREIGN KEY(artist_id) REFERENCES artists (id)
)

;

CREATE TABLE artist_redirects (
	source_id VARCHAR(36) NOT NULL, 
	target_id VARCHAR(36) NOT NULL, 
	PRIMARY KEY (source_id), 
	FOREIGN KEY(source_id) REFERENCES artists (id), 
	FOREIGN KEY(target_id) REFERENCES artists (id)
)

;

CREATE TABLE catalog_user_tags (
	user_id VARCHAR(100) NOT NULL, 
	recording_id VARCHAR(36) NOT NULL, 
	texts JSON NOT NULL, 
	PRIMARY KEY (user_id, recording_id), 
	FOREIGN KEY(recording_id) REFERENCES recordings (id) ON DELETE CASCADE
)

;

CREATE TABLE core_user_state (
	user_id VARCHAR(100) NOT NULL, 
	recording_id VARCHAR(36) NOT NULL, 
	"values" JSON NOT NULL, 
	version INTEGER NOT NULL, 
	PRIMARY KEY (user_id, recording_id), 
	FOREIGN KEY(recording_id) REFERENCES recordings (id)
)

;

CREATE TABLE listen_events (
	event_id VARCHAR(36) NOT NULL, 
	user_id VARCHAR(100) NOT NULL, 
	recording_id VARCHAR(36) NOT NULL, 
	source VARCHAR(100) NOT NULL, 
	session_id VARCHAR(100) NOT NULL, 
	played_at VARCHAR(50) NOT NULL, 
	listened_seconds FLOAT NOT NULL, 
	PRIMARY KEY (event_id), 
	FOREIGN KEY(recording_id) REFERENCES recordings (id)
)

;

CREATE TABLE playback_command_receipts (
	session_id VARCHAR(36) NOT NULL, 
	command_id VARCHAR(36) NOT NULL, 
	request_hash VARCHAR(64) NOT NULL, 
	result JSON NOT NULL, 
	created_at VARCHAR(50) NOT NULL, 
	PRIMARY KEY (session_id, command_id), 
	FOREIGN KEY(session_id) REFERENCES playback_sessions (id) ON DELETE CASCADE
)

;

CREATE TABLE releases (
	id VARCHAR(36) NOT NULL, 
	library_id VARCHAR(36) NOT NULL, 
	grouping_key VARCHAR(64) NOT NULL, 
	title TEXT NOT NULL, 
	PRIMARY KEY (id), 
	UNIQUE (library_id, grouping_key), 
	FOREIGN KEY(library_id) REFERENCES libraries (id)
)

;

CREATE TABLE remote_sources (
	library_id VARCHAR(36) NOT NULL, 
	kind VARCHAR(30) NOT NULL, 
	url TEXT NOT NULL, 
	username VARCHAR(200) NOT NULL, 
	credential TEXT NOT NULL, 
	enabled BOOLEAN NOT NULL, 
	generation INTEGER NOT NULL, 
	PRIMARY KEY (library_id), 
	UNIQUE (url, username), 
	FOREIGN KEY(library_id) REFERENCES libraries (id)
)

;

CREATE TABLE scan_jobs (
	id VARCHAR(36) NOT NULL, 
	library_id VARCHAR(36) NOT NULL, 
	status VARCHAR(30) NOT NULL, 
	created_at VARCHAR(50) NOT NULL, 
	finished_at VARCHAR(50), 
	progress JSON NOT NULL, 
	error TEXT, 
	PRIMARY KEY (id), 
	FOREIGN KEY(library_id) REFERENCES libraries (id)
)

;

CREATE TABLE state_import_receipts (
	user_id VARCHAR(100) NOT NULL, 
	library_id VARCHAR(36) NOT NULL, 
	service VARCHAR(20) NOT NULL, 
	imported_at VARCHAR(50) NOT NULL, 
	summary JSON NOT NULL, 
	PRIMARY KEY (user_id, library_id, service), 
	FOREIGN KEY(library_id) REFERENCES libraries (id) ON DELETE CASCADE
)

;

CREATE TABLE user_tags (
	user_id VARCHAR(100) NOT NULL, 
	recording_id VARCHAR(36) NOT NULL, 
	"values" JSON NOT NULL, 
	version INTEGER NOT NULL, 
	PRIMARY KEY (user_id, recording_id), 
	FOREIGN KEY(recording_id) REFERENCES recordings (id)
)

;

CREATE TABLE album_user_state (
	user_id VARCHAR(100) NOT NULL, 
	release_id VARCHAR(36) NOT NULL, 
	"values" JSON NOT NULL, 
	version INTEGER NOT NULL, 
	PRIMARY KEY (user_id, release_id), 
	FOREIGN KEY(release_id) REFERENCES releases (id)
)

;

CREATE TABLE artwork_overrides (
	user_id VARCHAR(100) NOT NULL, 
	release_id VARCHAR(36) NOT NULL, 
	data BLOB NOT NULL, 
	digest VARCHAR(64) NOT NULL, 
	PRIMARY KEY (user_id, release_id), 
	FOREIGN KEY(release_id) REFERENCES releases (id)
)

;

CREATE TABLE artwork_states (
	user_id VARCHAR(100) NOT NULL, 
	release_id VARCHAR(36) NOT NULL, 
	hidden BOOLEAN NOT NULL, 
	version INTEGER NOT NULL, 
	PRIMARY KEY (user_id, release_id), 
	FOREIGN KEY(release_id) REFERENCES releases (id)
)

;

CREATE TABLE release_redirects (
	source_id VARCHAR(36) NOT NULL, 
	target_id VARCHAR(36) NOT NULL, 
	PRIMARY KEY (source_id), 
	FOREIGN KEY(source_id) REFERENCES releases (id), 
	FOREIGN KEY(target_id) REFERENCES releases (id)
)

;

CREATE TABLE release_tracks (
	id VARCHAR(36) NOT NULL, 
	release_id VARCHAR(36) NOT NULL, 
	recording_id VARCHAR(36) NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(release_id) REFERENCES releases (id), 
	FOREIGN KEY(recording_id) REFERENCES recordings (id)
)

;

CREATE TABLE source_playlist_links (
	playlist_id VARCHAR(36) NOT NULL, 
	owner_id VARCHAR(100) NOT NULL, 
	source_id VARCHAR(36) NOT NULL, 
	external_id VARCHAR(500) NOT NULL, 
	username VARCHAR(200) NOT NULL, 
	configured BOOLEAN NOT NULL, 
	credential TEXT, 
	skip_unmatched BOOLEAN NOT NULL, 
	source_revision VARCHAR(64) NOT NULL, 
	synced_version INTEGER NOT NULL, 
	auto_enabled BOOLEAN NOT NULL, 
	status VARCHAR(30) NOT NULL, 
	checked_at VARCHAR(50), 
	error VARCHAR(100), 
	PRIMARY KEY (playlist_id), 
	FOREIGN KEY(playlist_id) REFERENCES playlists (id) ON DELETE CASCADE, 
	FOREIGN KEY(source_id) REFERENCES remote_sources (library_id)
)

;

CREATE TABLE file_assets (
	id VARCHAR(36) NOT NULL, 
	library_id VARCHAR(36) NOT NULL, 
	release_track_id VARCHAR(36) NOT NULL, 
	relative_path TEXT NOT NULL, 
	size VARCHAR(30) NOT NULL, 
	mtime_ns VARCHAR(30) NOT NULL, 
	content_hash VARCHAR(64) NOT NULL, 
	status VARCHAR(30) NOT NULL, 
	catalog_duplicate BOOLEAN DEFAULT '0' NOT NULL, 
	tags JSON NOT NULL, 
	raw_tags JSON NOT NULL, 
	search_text TEXT NOT NULL, 
	added_at VARCHAR(50) NOT NULL, 
	PRIMARY KEY (id), 
	UNIQUE (library_id, relative_path), 
	FOREIGN KEY(library_id) REFERENCES libraries (id), 
	FOREIGN KEY(release_track_id) REFERENCES release_tracks (id)
)

;

CREATE TABLE artist_indexes (
	asset_id VARCHAR(36) NOT NULL, 
	source_hash VARCHAR(64) NOT NULL, 
	"values" JSON NOT NULL, 
	file_credits JSON NOT NULL, 
	override JSON, 
	version INTEGER NOT NULL, 
	PRIMARY KEY (asset_id), 
	FOREIGN KEY(asset_id) REFERENCES file_assets (id) ON DELETE CASCADE
)

;

CREATE TABLE catalog_index (
	asset_id VARCHAR(36) NOT NULL, 
	title TEXT, 
	artist TEXT, 
	album TEXT, 
	texts JSON NOT NULL, 
	PRIMARY KEY (asset_id), 
	FOREIGN KEY(asset_id) REFERENCES file_assets (id) ON DELETE CASCADE
)

;

CREATE TABLE provider_mappings (
	id VARCHAR(36) NOT NULL, 
	instance VARCHAR(200) NOT NULL, 
	external_id VARCHAR(200) NOT NULL, 
	asset_id VARCHAR(36) NOT NULL, 
	method VARCHAR(50) NOT NULL, 
	PRIMARY KEY (id), 
	UNIQUE (instance, external_id), 
	FOREIGN KEY(asset_id) REFERENCES file_assets (id)
)

;

CREATE TABLE provider_user_state (
	instance VARCHAR(200) NOT NULL, 
	user_id VARCHAR(100) NOT NULL, 
	asset_id VARCHAR(36) NOT NULL, 
	"values" JSON NOT NULL, 
	fetched_at VARCHAR(50) NOT NULL, 
	PRIMARY KEY (instance, user_id, asset_id), 
	FOREIGN KEY(asset_id) REFERENCES file_assets (id)
)

;

CREATE TABLE remote_assets (
	asset_id VARCHAR(36) NOT NULL, 
	source_id VARCHAR(36) NOT NULL, 
	external_id VARCHAR(500) NOT NULL, 
	revision VARCHAR(64) NOT NULL, 
	cover_id TEXT, 
	PRIMARY KEY (asset_id), 
	UNIQUE (source_id, external_id), 
	FOREIGN KEY(asset_id) REFERENCES file_assets (id), 
	FOREIGN KEY(source_id) REFERENCES remote_sources (library_id)
)

;

CREATE TABLE remote_originals (
	asset_id VARCHAR(36) NOT NULL, 
	source_revision VARCHAR(64) NOT NULL, 
	source_generation INTEGER NOT NULL, 
	sha256 VARCHAR(64) NOT NULL, 
	size BIGINT NOT NULL, 
	verified_at FLOAT NOT NULL, 
	PRIMARY KEY (asset_id), 
	FOREIGN KEY(asset_id) REFERENCES file_assets (id) ON DELETE CASCADE
)

;

CREATE TABLE track_artists (
	asset_id VARCHAR(36) NOT NULL, 
	role VARCHAR(20) NOT NULL, 
	position INTEGER NOT NULL, 
	release_track_id VARCHAR(36) NOT NULL, 
	artist_id VARCHAR(36) NOT NULL, 
	credited_name TEXT NOT NULL, 
	name_key TEXT NOT NULL, 
	source VARCHAR(30) NOT NULL, 
	PRIMARY KEY (asset_id, role, position), 
	FOREIGN KEY(asset_id) REFERENCES file_assets (id) ON DELETE CASCADE, 
	FOREIGN KEY(release_track_id) REFERENCES release_tracks (id), 
	FOREIGN KEY(artist_id) REFERENCES artists (id)
)

;