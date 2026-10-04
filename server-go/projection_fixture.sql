-- Transaction-local fixtures. Unqualified production table names resolve to
-- these temporary tables; every test rolls back, including on failure.
CREATE TEMP TABLE libraries (
 id varchar PRIMARY KEY, last_scan varchar, status varchar NOT NULL, catalog_revision integer NOT NULL
) ON COMMIT DROP;
CREATE TEMP TABLE release_tracks (id varchar PRIMARY KEY,release_id varchar NOT NULL) ON COMMIT DROP;
CREATE TEMP TABLE file_assets (
 id varchar PRIMARY KEY,library_id varchar NOT NULL,release_track_id varchar NOT NULL,
 added_at varchar NOT NULL,tags jsonb NOT NULL,size varchar NOT NULL,status varchar NOT NULL,
 catalog_duplicate boolean NOT NULL
) ON COMMIT DROP;
CREATE TEMP TABLE track_artists (
 asset_id varchar NOT NULL,artist_id varchar NOT NULL,credited_name text NOT NULL,
 name_key text NOT NULL,role varchar NOT NULL,position integer NOT NULL,source varchar NOT NULL
) ON COMMIT DROP;
CREATE TEMP TABLE artist_indexes (asset_id varchar PRIMARY KEY,override jsonb) ON COMMIT DROP;
CREATE TEMP TABLE album_user_state (user_id varchar,release_id varchar,"values" jsonb) ON COMMIT DROP;
CREATE TEMP TABLE album_projection_scopes (
 id varchar PRIMARY KEY,libraries jsonb NOT NULL,updated_at varchar NOT NULL
) ON COMMIT DROP;
CREATE TEMP TABLE album_projection_items (
 scope_id varchar REFERENCES album_projection_scopes(id) ON DELETE CASCADE,
 release_id varchar,payload jsonb NOT NULL,title_key text NOT NULL,artist_key text NOT NULL,
 search_text text NOT NULL,genres jsonb NOT NULL,artist_ids jsonb NOT NULL,artist_names jsonb NOT NULL,
 PRIMARY KEY(scope_id,release_id)
) ON COMMIT DROP;

INSERT INTO libraries VALUES
 ('public',NULL,'ready',1),('private','2026-01-01T00:00:00+00:00','ready',3),
 ('offline',NULL,'unavailable',1),('new',NULL,'not_scanned',1),('scanning',NULL,'scanning',1);
INSERT INTO release_tracks VALUES
 ('t1','multi'),('t2','multi'),('t3','multi'),('t4','lone'),
 ('t5','edition'),('t6','private-release'),('t7','scanning-release');
INSERT INTO file_assets VALUES
 ('a001','public','t1','2026-01-01T00:00:00+00:00',
  '{"album":"Ａlbum Straße","year":2024,"duration":1.25,"genre":["Ｊａｚｚ","Rock"],"codec":"flac","disc_number":0}',
  '9223372036854775807','available',false),
 ('a002','public','t2','2026-01-03T00:00:00+00:00',
  '{"album":"Second title","year":2023,"duration":2.75,"genre":"Rock","codec":"mp3","disc_number":2,"has_embedded_art":true,"artist":"Wrong raw artist","album_artist":"Wrong raw album artist"}',
  '9223372036854775807','available',false),
 ('a003','public','t3','2026-01-02T00:00:00+00:00',
  '{"album":"Ignored representative","year":"not-a-year","duration":0,"genre":"Ambient","disc_number":2,"has_embedded_art":true}',
  '4','available',false),
 ('b001','public','t4','2026-01-01T00:00:00+00:00',
  '{"album":"Lone disc 2","disc_number":2}', '10','available',false),
 ('c001','public','t5','2026-01-01T00:00:00+00:00',
  '{"album":"Ａlbum Straße","year":2024,"disc_number":1}', '10','available',false),
 ('p001','private','t6','2026-01-01T00:00:00+00:00',
  '{"album":"Private title","has_embedded_art":true}', '10','available',false),
 ('s001','scanning','t7','2026-01-01T00:00:00+00:00','{}','10','available',false),
 ('a000-missing','public','t1','2026-01-01T00:00:00+00:00',
  '{"album":"Missing","disc_number":5,"duration":99}', '10','missing',false),
 ('a000-duplicate','public','t1','2026-01-01T00:00:00+00:00',
  '{"album":"Duplicate","disc_number":6,"duration":99}', '10','available',true),
 ('a000-offline','offline','t1','2026-01-01T00:00:00+00:00',
  '{"album":"Unavailable library","disc_number":7,"duration":99}', '10','available',false),
 ('a000-new','new','t1','2026-01-01T00:00:00+00:00',
  '{"album":"Unscanned library","disc_number":8,"duration":99}', '10','available',false),
 ('z001','private','t1','2026-01-01T00:00:00+00:00',
  '{"album":"Cross-library release","disc_number":3,"duration":5}', '10','available',false);
INSERT INTO track_artists VALUES
 ('a001','album-group','Literal, Group (CV: A, B)','literal, group (cv: a, b)','album',0,'artists_tag'),
 ('a001','hidden-primary','Primary when album exists','primary when album exists','primary',0,'artists_tag'),
 ('a001','writer','Composer','composer','composer',0,'composer_tag'),
 ('a001','unsupported','Unsupported role','unsupported role','producer',0,'tag'),
 ('a002','manual','Manual Name','manual name','primary',0,'manual'),
 ('a002','guest','Featured','featured','featured',0,'featured_tag'),
 ('a003','remixer','Remixer','remixer','remixer',0,'evidence'),
 ('a003','conductor','Conductor','conductor','conductor',0,'evidence'),
 ('a003','lyricist','Lyricist','lyricist','lyricist',0,'evidence'),
 ('a000-missing','missing','Missing credit','missing credit','album',0,'tag'),
 ('a000-duplicate','duplicate','Duplicate credit','duplicate credit','album',0,'tag'),
 ('a000-offline','offline','Offline credit','offline credit','album',0,'tag'),
 ('a000-new','new','New credit','new credit','album',0,'tag'),
 ('p001','private-artist','Private Artist','private artist','album',0,'tag');
INSERT INTO artist_indexes VALUES ('a002','[{"name":"Manual Name","role":"primary"}]');
INSERT INTO album_user_state VALUES ('owner','multi','{"favorite":true,"rating":5}');
