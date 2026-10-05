CREATE TEMP TABLE libraries(id varchar PRIMARY KEY,status varchar NOT NULL) ON COMMIT DROP;
CREATE TEMP TABLE release_tracks(id varchar PRIMARY KEY,release_id varchar NOT NULL,recording_id varchar NOT NULL) ON COMMIT DROP;
CREATE TEMP TABLE release_redirects(source_id varchar PRIMARY KEY,target_id varchar NOT NULL) ON COMMIT DROP;
CREATE TEMP TABLE artist_redirects(source_id varchar PRIMARY KEY,target_id varchar NOT NULL) ON COMMIT DROP;
CREATE TEMP TABLE file_assets(id varchar PRIMARY KEY,library_id varchar NOT NULL,release_track_id varchar NOT NULL,
 relative_path text NOT NULL,status varchar NOT NULL,tags jsonb NOT NULL,added_at varchar NOT NULL,
 search_text text NOT NULL,catalog_duplicate boolean NOT NULL) ON COMMIT DROP;
CREATE TEMP TABLE track_artists(asset_id varchar,artist_id varchar,name_key text,role varchar) ON COMMIT DROP;
CREATE TEMP TABLE catalog_index(asset_id varchar PRIMARY KEY,title text,artist text,album text,texts json) ON COMMIT DROP;
CREATE TEMP TABLE catalog_user_tags(user_id varchar,recording_id varchar,texts json,PRIMARY KEY(user_id,recording_id)) ON COMMIT DROP;
CREATE TEMP TABLE artist_indexes(asset_id varchar PRIMARY KEY,"values" json) ON COMMIT DROP;
CREATE TEMP TABLE user_tags(user_id varchar,recording_id varchar,"values" json,version integer,PRIMARY KEY(user_id,recording_id)) ON COMMIT DROP;
CREATE TEMP TABLE core_user_state(user_id varchar,recording_id varchar,"values" json,PRIMARY KEY(user_id,recording_id)) ON COMMIT DROP;
CREATE TEMP TABLE provider_user_state(user_id varchar,asset_id varchar,instance varchar,"values" jsonb) ON COMMIT DROP;
CREATE TEMP TABLE listen_events(event_id varchar,user_id varchar,recording_id varchar,played_at varchar) ON COMMIT DROP;

INSERT INTO libraries VALUES ('public','ready'),('private','ready'),('offline','unavailable'),('new','not_scanned'),('remote','ready');
INSERT INTO release_tracks VALUES ('ta','release','ra'),('tb','release','rb'),('td','release','ra'),('tm','other','rm'),
 ('to','other','ro'),('tn','other','rn'),('tp','private-release','rp'),('tr','remote-release','rr'),('tx','other','rx');
INSERT INTO release_redirects VALUES ('old-release','mid-release'),('mid-release','release'),('cycle-a','cycle-b'),('cycle-b','cycle-a');
INSERT INTO artist_redirects VALUES ('bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa');
INSERT INTO file_assets VALUES
 ('a','public','ta','music/a.flac','available','{"title":"Ａlpha","artist":["Raw Artist"],"album":"Album","year":2024,"duration":2.5,"favorite":true,"rating":2.5,"unrecognized":{"keep":[1,null]},"artist_credit_issues":["original"]}','2026-01-01T00:00:00+00:00','alpha 100% literal_',false),
 ('b','public','tb','music/b.flac','available','{"title":"Beta","artist":"Fallback","year":null,"favorite":false}','2026-01-02T00:00:00+00:00','beta',false),
 ('d','public','td','copy/a.flac','available','{"title":"Duplicate","year":2024}','2026-01-01T00:00:00+00:00','duplicate',true),
 ('m','public','tm','music/m.flac','missing','{"title":"Missing","year":2001}','2026-01-03T00:00:00+00:00','missing',false),
 ('n','new','tn','music/n.flac','available','{"title":"New","year":2002}','2026-01-04T00:00:00+00:00','new',false),
 ('o','offline','to','music/o.flac','available','{"title":"Offline","year":2003}','2026-01-05T00:00:00+00:00','offline',false),
 ('p','private','tp','secret/p.flac','available','{"title":"Private","year":2004}','2026-01-06T00:00:00+00:00','private',false),
 ('r','remote','tr','Remote Artist/remote.flac','available','{"title":"Remote","year":2005,"remote_original":true,"provider_asset_id":"source-id"}','2026-01-07T00:00:00+00:00','remote',false),
 ('x','public','tx','music/x.flac','available','{"title":"Absent index","year":2006}','2026-01-08T00:00:00+00:00','absent index',false);
INSERT INTO catalog_index SELECT id,lower(tags->>'title'),'artist','album',
 jsonb_build_object('title',jsonb_build_array(lower(tags->>'title')),'artist',jsonb_build_array('artist'),'genre',jsonb_build_array('rock'))::json
 FROM file_assets WHERE id<>'x';
UPDATE catalog_index SET title='alpha',texts='{"title":["alpha"],"artist":["structured artist","guest"],"genre":["j-pop","café"]}' WHERE asset_id='a';
UPDATE catalog_index SET texts='{"title":["beta"],"artist":["fallback"],"genre":[]}' WHERE asset_id='b';
INSERT INTO track_artists VALUES ('a','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','structured artist','primary'),
 ('a','cccccccc-cccc-cccc-cccc-cccccccccccc','unfiltered marker','producer'),
 ('p','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','structured artist','primary');
INSERT INTO artist_indexes VALUES ('a','{"artist":["Structured Artist","Guest"],"artist_ids":["artist-a","artist-b"],"album_artist":["Ensemble"],"album_artist_ids":["ensemble"],"composer":[],"composer_ids":[],"artist_credits":["must not be copied"],"artist_credit_issues":["must not replace original"],"artist_evidence":{"private":true}}');
INSERT INTO user_tags VALUES ('owner','ra','{"mood":["ＣＡＬＭ","Straße"],"empty":[]}',7),('other','ra','{"private":["secret"]}',9);
INSERT INTO catalog_user_tags VALUES ('owner','ra','{"mood":["calm","strasse"],"empty":[]}'),('other','ra','{"private":["secret"]}');
INSERT INTO core_user_state VALUES ('owner','ra','{"favorite":false,"rating":null,"extra_preference":"keep"}'),('other','ra','{"rating":5}');
INSERT INTO provider_user_state VALUES
 ('owner','a','musicbee:one','{"imported_play_count":7,"favorite":false,"rating":3,"imported_last_played":"2026-02-03T09:00:00+09:00"}'),
 ('owner','a','musicbee:alias','{"imported_play_count":5,"favorite":true,"rating":4}'),
 ('owner','a','navidrome-primary','{"navidrome_play_count":3,"rating":4.5,"navidrome_last_played":"2026-01-01T00:00:00Z"}'),
 ('other','a','musicbee:one','{"imported_play_count":999,"favorite":true}'),
 ('owner','b','navidrome-primary','{"imported_play_count":null,"navidrome_play_count":9,"imported_last_played":null,"navidrome_last_played":"2025-01-01T00:00:00Z","rating":-2}');
INSERT INTO listen_events VALUES ('one','owner','ra','2026-01-01T00:00:00Z'),('two','owner','ra','2026-02-04T00:00:00Z'),
 ('other','other','ra','2026-03-01T00:00:00Z');
