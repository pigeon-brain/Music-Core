package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fernet/fernet-go"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The catalog fixture is shared SQL, but all relations below are TEMP and the
// sole connection is retained for the test. Real installation rows are never read.
const offlineManifestExtraSQL = `
TRUNCATE libraries,release_tracks,release_redirects,artist_redirects,file_assets,track_artists,
 catalog_index,catalog_user_tags,artist_indexes,user_tags,core_user_state,provider_user_state,listen_events;
ALTER TABLE libraries ADD root text,ADD root_identity text;
ALTER TABLE file_assets ADD size varchar,ADD mtime_ns varchar,ADD content_hash varchar;
ALTER TABLE core_user_state ADD version integer;
CREATE TEMP TABLE api_tokens(digest varchar PRIMARY KEY,user_id varchar,library_ids json,revoked boolean) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE playlists(id varchar PRIMARY KEY,owner_id varchar,name varchar,kind varchar,rule json,entries json,sort_by varchar,"limit" integer,version integer) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE remote_assets(asset_id varchar PRIMARY KEY,source_id varchar,external_id varchar,revision varchar) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE remote_sources(library_id varchar PRIMARY KEY,kind varchar,url text,username varchar,credential text,enabled boolean,generation integer) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE remote_originals(asset_id varchar PRIMARY KEY,source_revision varchar,source_generation integer,sha256 varchar,size bigint,verified_at double precision) ON COMMIT PRESERVE ROWS;
`

func offlineManifestSyntheticID(n int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
}

// Full goldens were obtained by executing the production Python /manifest
// endpoint using the synthetic catalog snapshots below, with the fixture
// driver's DB batch boundary and checked-original boundary. Actual checked
// descriptors are exercised independently here. No Go builder generated them.
const offlineManifestStorageGolden = `{"mixed":{"source":null,"order":["00000000-0000-4000-8000-000000001006","00000000-0000-4000-8000-000000001001","00000000-0000-4000-8000-000000001004","00000000-0000-4000-8000-000000001001","00000000-0000-4000-8000-000000001006","00000000-0000-4000-8000-000000001002","00000000-0000-4000-8000-000000001005"],"items":[{"id":"00000000-0000-4000-8000-000000001001","library_id":"00000000-0000-4000-8000-000000002001","recording_id":"00000000-0000-4000-8000-000000003001","release_track_id":"00000000-0000-4000-8000-000000004001","release_id":"00000000-0000-4000-8000-000000005001","available":true,"metadata":{"title":"A Local 🎵 <>& ","year":2024,"codec":"FLAC","duration":1.25,"favorite":false,"rating":null,"extension":{"large":9007199254740993,"text":"합성 🎵 <>& "},"artist":["Structured Artist"],"artist_ids":["synthetic-artist"],"label":"내 선택 🎵","user.mood":["평온"],"added_at":"2026-01-01T00:00:00+00:00","play_count":0,"last_played":null,"total_play_count":0,"total_last_played":null},"user_tags":{"mood":["평온"]},"user_tags_version":3,"bytes":4,"sha256":"21e32f5321cad49ab4cf78ba5ed231e0f36d0c78d34108fda1be939f33fba149","preferences":{"version":7,"overrides":{"favorite":false,"rating":null,"label":"내 선택 🎵"},"favorite":false,"rating":null},"content_url":"/api/offline/assets/00000000-0000-4000-8000-000000001001/content?revision=21e32f5321cad49ab4cf78ba5ed231e0f36d0c78d34108fda1be939f33fba149"},{"id":"00000000-0000-4000-8000-000000001004","library_id":"00000000-0000-4000-8000-000000002002","recording_id":"00000000-0000-4000-8000-000000003004","release_track_id":"00000000-0000-4000-8000-000000004004","release_id":"00000000-0000-4000-8000-000000005001","available":true,"metadata":{"title":"B Verified","year":2024,"codec":"FLAC","duration":1.25,"favorite":true,"rating":4,"extension":{"large":9007199254740993,"text":"합성 🎵 <>& "},"added_at":"2026-01-01T00:00:00+00:00","play_count":0,"last_played":null,"total_play_count":0,"total_last_played":null},"user_tags":{},"user_tags_version":0,"bytes":4,"sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","preferences":{"version":0,"overrides":{},"favorite":true,"rating":4},"content_url":"/api/offline/assets/00000000-0000-4000-8000-000000001004/content?revision=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},{"id":"00000000-0000-4000-8000-000000001002","library_id":"00000000-0000-4000-8000-000000002001","recording_id":"00000000-0000-4000-8000-000000003001","release_track_id":"00000000-0000-4000-8000-000000004002","release_id":"00000000-0000-4000-8000-000000005001","available":true,"metadata":{"title":"A Duplicate","year":2024,"codec":"FLAC","duration":1.25,"favorite":false,"rating":null,"extension":{"large":9007199254740993,"text":"합성 🎵 <>& "},"label":"내 선택 🎵","user.mood":["평온"],"added_at":"2026-01-01T00:00:00+00:00","play_count":0,"last_played":null,"total_play_count":0,"total_last_played":null},"user_tags":{"mood":["평온"]},"user_tags_version":3,"bytes":4,"sha256":"21e32f5321cad49ab4cf78ba5ed231e0f36d0c78d34108fda1be939f33fba149","preferences":{"version":7,"overrides":{"favorite":false,"rating":null,"label":"내 선택 🎵"},"favorite":false,"rating":null},"content_url":"/api/offline/assets/00000000-0000-4000-8000-000000001002/content?revision=21e32f5321cad49ab4cf78ba5ed231e0f36d0c78d34108fda1be939f33fba149"}],"unavailable":["00000000-0000-4000-8000-000000001003","00000000-0000-4000-8000-000000001007"],"unavailable_items":[{"id":"00000000-0000-4000-8000-000000001003","library_id":"00000000-0000-4000-8000-000000002001","recording_id":"00000000-0000-4000-8000-000000003003","release_track_id":"00000000-0000-4000-8000-000000004003","release_id":"00000000-0000-4000-8000-000000005001","available":false,"metadata":{"title":"A Missing","year":2024,"codec":"FLAC","duration":1.25,"favorite":true,"rating":4,"extension":{"large":9007199254740993,"text":"합성 🎵 <>& "},"added_at":"2026-01-01T00:00:00+00:00","play_count":0,"last_played":null,"total_play_count":0,"total_last_played":null},"user_tags":{},"user_tags_version":0},{"id":"00000000-0000-4000-8000-000000001007","library_id":"00000000-0000-4000-8000-000000002002","recording_id":"00000000-0000-4000-8000-000000003007","release_track_id":"00000000-0000-4000-8000-000000004007","release_id":"00000000-0000-4000-8000-000000005001","available":false,"metadata":{"title":"E Unavailable","year":2024,"codec":"FLAC","duration":1.25,"favorite":true,"rating":4,"extension":{"large":9007199254740993,"text":"합성 🎵 <>& "},"added_at":"2026-01-01T00:00:00+00:00","play_count":0,"last_played":null,"total_play_count":0,"total_last_played":null},"user_tags":{},"user_tags_version":0}],"pending_remote":["00000000-0000-4000-8000-000000001006","00000000-0000-4000-8000-000000001005"],"total_bytes":28,"user_id":"synthetic-owner","revision":"f5a27260c00d5f8ccae76223309d550de5cbae79033fbf7ea61717968298dff7"},"static":{"source":{"id":"00000000-0000-4000-8000-000000006001","name":"합성 STATIC 🎵","kind":"STATIC","version":17,"entries":["00000000-0000-4000-8000-000000001003","00000000-0000-4000-8000-000000001001","00000000-0000-4000-8000-000000001001","00000000-0000-4000-8000-000000001004","00000000-0000-4000-8000-000000001006","00000000-0000-4000-8000-000000001007"]},"order":["00000000-0000-4000-8000-000000001001","00000000-0000-4000-8000-000000001001","00000000-0000-4000-8000-000000001004","00000000-0000-4000-8000-000000001006"],"items":[{"id":"00000000-0000-4000-8000-000000001001","library_id":"00000000-0000-4000-8000-000000002001","recording_id":"00000000-0000-4000-8000-000000003001","release_track_id":"00000000-0000-4000-8000-000000004001","release_id":"00000000-0000-4000-8000-000000005001","available":true,"metadata":{"title":"A Local 🎵 <>& ","year":2024,"codec":"FLAC","duration":1.25,"favorite":false,"rating":null,"extension":{"large":9007199254740993,"text":"합성 🎵 <>& "},"artist":["Structured Artist"],"artist_ids":["synthetic-artist"],"label":"내 선택 🎵","user.mood":["평온"],"added_at":"2026-01-01T00:00:00+00:00","play_count":0,"last_played":null,"total_play_count":0,"total_last_played":null},"user_tags":{"mood":["평온"]},"user_tags_version":3,"bytes":4,"sha256":"21e32f5321cad49ab4cf78ba5ed231e0f36d0c78d34108fda1be939f33fba149","preferences":{"version":7,"overrides":{"favorite":false,"rating":null,"label":"내 선택 🎵"},"favorite":false,"rating":null},"content_url":"/api/offline/assets/00000000-0000-4000-8000-000000001001/content?revision=21e32f5321cad49ab4cf78ba5ed231e0f36d0c78d34108fda1be939f33fba149"},{"id":"00000000-0000-4000-8000-000000001004","library_id":"00000000-0000-4000-8000-000000002002","recording_id":"00000000-0000-4000-8000-000000003004","release_track_id":"00000000-0000-4000-8000-000000004004","release_id":"00000000-0000-4000-8000-000000005001","available":true,"metadata":{"title":"B Verified","year":2024,"codec":"FLAC","duration":1.25,"favorite":true,"rating":4,"extension":{"large":9007199254740993,"text":"합성 🎵 <>& "},"added_at":"2026-01-01T00:00:00+00:00","play_count":0,"last_played":null,"total_play_count":0,"total_last_played":null},"user_tags":{},"user_tags_version":0,"bytes":4,"sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","preferences":{"version":0,"overrides":{},"favorite":true,"rating":4},"content_url":"/api/offline/assets/00000000-0000-4000-8000-000000001004/content?revision=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}],"unavailable":["00000000-0000-4000-8000-000000001003","00000000-0000-4000-8000-000000001007"],"unavailable_items":[{"id":"00000000-0000-4000-8000-000000001003","library_id":"00000000-0000-4000-8000-000000002001","recording_id":"00000000-0000-4000-8000-000000003003","release_track_id":"00000000-0000-4000-8000-000000004003","release_id":"00000000-0000-4000-8000-000000005001","available":false,"metadata":{"title":"A Missing","year":2024,"codec":"FLAC","duration":1.25,"favorite":true,"rating":4,"extension":{"large":9007199254740993,"text":"합성 🎵 <>& "},"added_at":"2026-01-01T00:00:00+00:00","play_count":0,"last_played":null,"total_play_count":0,"total_last_played":null},"user_tags":{},"user_tags_version":0},{"id":"00000000-0000-4000-8000-000000001007","library_id":"00000000-0000-4000-8000-000000002002","recording_id":"00000000-0000-4000-8000-000000003007","release_track_id":"00000000-0000-4000-8000-000000004007","release_id":"00000000-0000-4000-8000-000000005001","available":false,"metadata":{"title":"E Unavailable","year":2024,"codec":"FLAC","duration":1.25,"favorite":true,"rating":4,"extension":{"large":9007199254740993,"text":"합성 🎵 <>& "},"added_at":"2026-01-01T00:00:00+00:00","play_count":0,"last_played":null,"total_play_count":0,"total_last_played":null},"user_tags":{},"user_tags_version":0}],"pending_remote":["00000000-0000-4000-8000-000000001006"],"total_bytes":17,"user_id":"synthetic-owner","revision":"81e009df752754755e3c130f9da51ff8338ca3e52d3bc640a983d6328a9da11e"},"smart":{"source":{"id":"00000000-0000-4000-8000-000000006002","name":"합성 SMART 🎵","kind":"SMART","version":18,"rule":{"kind":"condition","children":[],"field":"year","op":"gte","value":2024},"sort_by":"title","limit":2,"entries":[]},"order":["00000000-0000-4000-8000-000000001001","00000000-0000-4000-8000-000000001004"],"items":[{"id":"00000000-0000-4000-8000-000000001001","library_id":"00000000-0000-4000-8000-000000002001","recording_id":"00000000-0000-4000-8000-000000003001","release_track_id":"00000000-0000-4000-8000-000000004001","release_id":"00000000-0000-4000-8000-000000005001","available":true,"metadata":{"title":"A Local 🎵 <>& ","year":2024,"codec":"FLAC","duration":1.25,"favorite":false,"rating":null,"extension":{"large":9007199254740993,"text":"합성 🎵 <>& "},"artist":["Structured Artist"],"artist_ids":["synthetic-artist"],"label":"내 선택 🎵","user.mood":["평온"],"added_at":"2026-01-01T00:00:00+00:00","play_count":0,"last_played":null,"total_play_count":0,"total_last_played":null},"user_tags":{"mood":["평온"]},"user_tags_version":3,"bytes":4,"sha256":"21e32f5321cad49ab4cf78ba5ed231e0f36d0c78d34108fda1be939f33fba149","preferences":{"version":7,"overrides":{"favorite":false,"rating":null,"label":"내 선택 🎵"},"favorite":false,"rating":null},"content_url":"/api/offline/assets/00000000-0000-4000-8000-000000001001/content?revision=21e32f5321cad49ab4cf78ba5ed231e0f36d0c78d34108fda1be939f33fba149"},{"id":"00000000-0000-4000-8000-000000001004","library_id":"00000000-0000-4000-8000-000000002002","recording_id":"00000000-0000-4000-8000-000000003004","release_track_id":"00000000-0000-4000-8000-000000004004","release_id":"00000000-0000-4000-8000-000000005001","available":true,"metadata":{"title":"B Verified","year":2024,"codec":"FLAC","duration":1.25,"favorite":true,"rating":4,"extension":{"large":9007199254740993,"text":"합성 🎵 <>& "},"added_at":"2026-01-01T00:00:00+00:00","play_count":0,"last_played":null,"total_play_count":0,"total_last_played":null},"user_tags":{},"user_tags_version":0,"bytes":4,"sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","preferences":{"version":0,"overrides":{},"favorite":true,"rating":4},"content_url":"/api/offline/assets/00000000-0000-4000-8000-000000001004/content?revision=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}],"unavailable":[],"unavailable_items":[],"pending_remote":[],"total_bytes":8,"user_id":"synthetic-owner","revision":"721a26fbf51e2b2a99ea884340e5bc8e51a6c86a4d3f0c9392b0c0fed92c2d0c"}}`

func TestOfflineManifestStoragePostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable musiccore_go_probe_ database")
	}
	if !transcodeSupported {
		t.Skip("checked original descriptors require Linux")
	}
	cfg.MaxConns, cfg.MinConns = 1, 0
	cfg.MaxConnLifetime, cfg.MaxConnIdleTime = time.Hour, time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("synthetic manifest pool failed: %T", err)
	}
	defer pool.Close()
	exec := func(t *testing.T, sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("synthetic manifest SQL failed: %T", err)
		}
	}
	exec(t, strings.ReplaceAll(tracksFixtureSQL, "ON COMMIT DROP", "ON COMMIT PRESERVE ROWS"))
	exec(t, offlineManifestExtraSQL)
	local, remote, private := offlineManifestSyntheticID(2001), offlineManifestSyntheticID(2002), offlineManifestSyntheticID(2003)
	static, smart, foreign := offlineManifestSyntheticID(6001), offlineManifestSyntheticID(6002), offlineManifestSyntheticID(6003)
	ids := make([]string, 8)
	for i := range ids {
		ids[i] = offlineManifestSyntheticID(1001 + i)
	}
	const token = "synthetic-manifest-token"
	const otherToken = "synthetic-manifest-other-token"
	const owner = "synthetic-owner"
	const added = "2026-01-01T00:00:00+00:00"
	digest := sha256.Sum256([]byte(token))
	tokenDigest := hex.EncodeToString(digest[:])
	otherDigest := sha256.Sum256([]byte(otherToken))
	grantJSON, _ := json.Marshal([]string{local, remote})
	exec(t, `INSERT INTO api_tokens VALUES($1,$2,$3,false),($4,'other-owner',$3,false)`, tokenDigest, owner, json.RawMessage(grantJSON), hex.EncodeToString(otherDigest[:]))
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal("synthetic manifest original root failed")
	}
	path := filepath.Join(root, "synthetic.flac")
	if err = os.WriteFile(path, []byte("WXYZ"), 0600); err != nil {
		t.Fatal("synthetic manifest original setup failed")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal("synthetic manifest original stat failed")
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal("synthetic manifest root stat failed")
	}
	stat := reflect.Indirect(reflect.ValueOf(rootInfo.Sys()))
	dev, ino := stat.FieldByName("Dev"), stat.FieldByName("Ino")
	if !dev.IsValid() || !ino.IsValid() {
		t.Fatal("native synthetic root identity unavailable")
	}
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil && !os.IsNotExist(err) {
		t.Fatal("synthetic manifest mount identity read failed")
	}
	identity, err := originalRootIdentity(root, string(mounts), dev.Uint(), ino.Uint())
	if err != nil {
		t.Fatal("synthetic manifest root identity failed")
	}
	sha := sha256.Sum256([]byte("WXYZ"))
	localSHA := hex.EncodeToString(sha[:])
	exec(t, `INSERT INTO libraries(id,status,root,root_identity) VALUES($1,'ready',$4,$5),($2,'ready','navidrome:synthetic','synthetic'),($3,'ready',$4,$5)`, local, remote, private, root, identity)
	titles := []string{"A Local 🎵 <>&\u2028", "A Duplicate", "A Missing", "B Verified", "C Stale", "D Pending", "E Unavailable", "A Private"}
	sizes := []string{"4", "4", "4", "123", "7", "9", "13", "4"}
	for i, id := range ids {
		library := local
		if i >= 3 && i <= 6 {
			library = remote
		} else if i == 7 {
			library = private
		}
		recording := offlineManifestSyntheticID(3001 + i)
		if i == 1 {
			recording = offlineManifestSyntheticID(3001)
		}
		rt := offlineManifestSyntheticID(4001 + i)
		exec(t, `INSERT INTO release_tracks VALUES($1,$2,$3)`, rt, offlineManifestSyntheticID(5001), recording)
		status := "available"
		if i == 2 || i == 6 {
			status = "missing"
		}
		tags, _ := json.Marshal(map[string]any{"title": titles[i], "year": 2024, "codec": "FLAC", "duration": 1.25, "favorite": true, "rating": 4,
			"extension": map[string]any{"large": json.Number("9007199254740993"), "text": "합성 🎵 <>&\u2028"}})
		exec(t, `INSERT INTO file_assets(id,library_id,release_track_id,relative_path,status,tags,added_at,search_text,catalog_duplicate,size,mtime_ns,content_hash)
 VALUES($1,$2,$3,'synthetic.flac',$4,$5,$6,$7,$8,$9,$10,$11)`, id, library, rt, status, json.RawMessage(tags), added, strings.ToLower(titles[i]), i == 1, sizes[i], strconv.FormatInt(info.ModTime().UnixNano(), 10), localSHA)
		if i >= 3 && i <= 6 {
			exec(t, `INSERT INTO remote_assets VALUES($1,$2,$3,'synthetic-revision')`, id, remote, "synthetic external 🎵 "+strconv.Itoa(i))
		}
	}
	exec(t, `INSERT INTO catalog_index SELECT id,lower(tags->>'title'),'artist','album',jsonb_build_object('title',jsonb_build_array(lower(tags->>'title')))::json FROM file_assets`)
	exec(t, `INSERT INTO core_user_state VALUES($1,$2,'{"favorite":false,"rating":null,"label":"내 선택 🎵"}',7),('other-owner',$2,'{"private":true}',99)`, owner, offlineManifestSyntheticID(3001))
	exec(t, `INSERT INTO user_tags VALUES($1,$2,'{"mood":["평온"]}',3),('other-owner',$2,'{"private":["secret"]}',99)`, owner, offlineManifestSyntheticID(3001))
	exec(t, `INSERT INTO artist_indexes VALUES($1,'{"artist":["Structured Artist"],"artist_ids":["synthetic-artist"]}')`, ids[0])
	exec(t, `INSERT INTO remote_originals VALUES($1,'synthetic-revision',7,$3,4,4102444800),($2,'synthetic-revision',7,$3,4,0)`, ids[3], ids[4], strings.Repeat("a", 64))
	entries := []string{ids[2], ids[0], ids[0], ids[3], ids[5], ids[6]}
	entryJSON, _ := json.Marshal(entries)
	rule := `{"kind":"condition","children":[],"field":"year","op":"gte","value":2024}`
	exec(t, `INSERT INTO playlists VALUES($1,$4,'합성 STATIC 🎵','STATIC','null',$5,'title',25,17),($2,$4,'합성 SMART 🎵','SMART',$6,'[]','title',2,18),($3,'other-owner','Private','STATIC','null',$5,'title',25,19)`, static, smart, foreign, owner, json.RawMessage(entryJSON), json.RawMessage(rule))

	var networkCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		networkCalls.Add(1)
		http.Error(w, "synthetic provider must not be contacted by manifest", 500)
	}))
	defer provider.Close()
	s := newServer(pool, "synthetic-manifest-admin", nil)
	s.remote = newRemoteSourcesRuntime()
	s.offline, err = newOfflineCache(filepath.Join(t.TempDir(), "offline"), 1<<20)
	if err != nil {
		s.remote.close()
		t.Fatal("synthetic manifest cache setup failed")
	}
	defer func() { _ = s.offline.close(); s.remote.close() }()
	key := fernet.Key(sha256.Sum256(append([]byte("music-core:source-credentials:v1\x00"), s.mediaSecret...)))
	plain, _ := json.Marshal([]string{remote, "synthetic-password"})
	credential, err := fernet.EncryptAndSign(plain, &key)
	if err != nil {
		t.Fatal("synthetic manifest credential seal failed")
	}
	exec(t, `INSERT INTO remote_sources VALUES($1,'navidrome',$2,'synthetic-user',$3,true,7)`, remote, provider.URL, string(credential))
	host := httptest.NewServer(s)
	defer host.Close()
	client := host.Client()
	client.Timeout = 8 * time.Second
	request := func(t *testing.T, auth string, input any, status int) map[string]any {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal("synthetic manifest request encoding failed")
		}
		r, _ := http.NewRequestWithContext(ctx, "POST", host.URL+"/api/offline/manifest", bytes.NewReader(raw))
		r.Header.Set("Authorization", "Bearer "+auth)
		r.Header.Set("Content-Type", "application/json")
		response, err := client.Do(r)
		if err != nil {
			t.Fatalf("synthetic manifest HTTP failed: %T", err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != status {
			t.Fatalf("manifest HTTP status=%d expected=%d read_error=%t", response.StatusCode, status, err != nil)
		}
		var result map[string]any
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.UseNumber()
		if decoder.Decode(&result) != nil {
			t.Fatal("manifest did not return JSON")
		}
		if status == 200 && response.Header.Get("Cache-Control") != "private, no-store" {
			t.Fatal("manifest privacy cache header changed")
		}
		if networkCalls.Load() != 0 {
			t.Fatal("manifest contacted the source provider")
		}
		return result
	}
	assetsBody := func(ids ...string) any { return map[string]any{"asset_ids": ids} }
	playlistBody := func(id string) any { return map[string]any{"playlist_id": id} }
	goldens := map[string]map[string]any{}
	decoder := json.NewDecoder(strings.NewReader(offlineManifestStorageGolden))
	decoder.UseNumber()
	if err := decoder.Decode(&goldens); err != nil {
		t.Fatal("synthetic Python manifest goldens are invalid")
	}
	assertGolden := func(t *testing.T, name string, result map[string]any) {
		t.Helper()
		if !reflect.DeepEqual(result, goldens[name]) {
			// Do not dump response bodies, authorization or private paths.
			t.Fatalf("actual manifest differs from full Python golden %s", name)
		}
	}
	idsFrom := func(t *testing.T, result map[string]any, key string) []string {
		t.Helper()
		values, ok := result[key].([]any)
		if !ok {
			t.Fatalf("manifest %s is not an array", key)
		}
		out := []string{}
		for _, value := range values {
			if row, ok := value.(map[string]any); ok {
				value = row["id"]
			}
			id, ok := value.(string)
			if !ok {
				t.Fatal("manifest array identity changed")
			}
			out = append(out, id)
		}
		return out
	}
	assertIDs := func(t *testing.T, result map[string]any, key string, expected []string) {
		t.Helper()
		if !reflect.DeepEqual(idsFrom(t, result, key), expected) {
			t.Fatalf("manifest %s order, duplicate or availability contract changed", key)
		}
	}
	mixed := []string{ids[5], ids[0], ids[3], ids[0], ids[2], ids[5], ids[6], ids[1], ids[4]}
	snapshot := func(t *testing.T) string {
		t.Helper()
		var value string
		// Tables modified by prepare or user state must remain byte-for-byte unchanged.
		err := pool.QueryRow(ctx, `SELECT jsonb_build_object('verified',(SELECT jsonb_agg(to_jsonb(r) ORDER BY asset_id) FROM remote_originals r),
 'sources',(SELECT jsonb_agg(to_jsonb(r) ORDER BY library_id) FROM remote_sources r),'states',(SELECT jsonb_agg(to_jsonb(r) ORDER BY user_id,recording_id) FROM core_user_state r),
 'playlists',(SELECT jsonb_agg(to_jsonb(r) ORDER BY id) FROM playlists r),'tokens',(SELECT jsonb_agg(to_jsonb(r) ORDER BY digest) FROM api_tokens r))::text`).Scan(&value)
		if err != nil {
			t.Fatal("synthetic read-only manifest snapshot failed")
		}
		return value
	}

	t.Run("mixed_exact_python_response_and_read_only", func(t *testing.T) {
		before := snapshot(t)
		assertGolden(t, "mixed", request(t, token, assetsBody(mixed...), 200))
		if before != snapshot(t) {
			t.Fatal("manifest mutated verification or preference rows")
		}
	})
	t.Run("static_full_definition_and_unavailable_entries", func(t *testing.T) {
		assertGolden(t, "static", request(t, token, playlistBody(static), 200))
	})
	t.Run("smart_definition_result_and_private_duplicate_omission", func(t *testing.T) {
		assertGolden(t, "smart", request(t, token, playlistBody(smart), 200))
	})
	t.Run("duplicate_5000_limit_counts_unique_bytes", func(t *testing.T) {
		repeated := make([]string, 5000)
		for i := range repeated {
			repeated[i] = ids[0]
		}
		result := request(t, token, assetsBody(repeated...), 200)
		assertIDs(t, result, "order", repeated)
		assertIDs(t, result, "items", ids[:1])
		if result["total_bytes"] != json.Number("4") {
			t.Fatal("duplicate bytes were counted more than once")
		}
	})
	t.Run("artist_roles_only_include_authorized_complete_originals", func(t *testing.T) {
		artist := offlineManifestSyntheticID(6301)
		exec(t, `INSERT INTO track_artists VALUES ($1,$5,'synthetic','primary'),($2,$5,'synthetic','primary'),
($3,$5,'synthetic','composer'),($4,$5,'synthetic','composer')`, ids[0], ids[1], ids[3], ids[7], artist)
		defer exec(t, `DELETE FROM track_artists WHERE artist_id=$1`, artist)
		body := func(role string) map[string]string {
			selection := map[string]string{"artist_id": artist}
			if role != "" {
				selection["artist_role"] = role
			}
			return selection
		}
		assertIDs(t, request(t, token, body(""), 200), "order", []string{ids[0], ids[3]})
		result := request(t, token, body("composer"), 200)
		assertIDs(t, result, "order", []string{ids[3]})
		if source := result["source"].(map[string]any); source["kind"] != "ARTIST" || source["artist_id"] != artist || source["artist_role"] != "composer" {
			t.Fatal("artist selection identity was lost")
		}
		request(t, token, body("lyricist"), 404)
		request(t, token, body("invalid"), 422)
		request(t, token, json.RawMessage(`{"artist_id":"`+artist+`","asset_ids":[]}`), 422)
		request(t, token, json.RawMessage(`{"artist_id":"`+artist+`","playlist_id":null}`), 422)
		request(t, token, json.RawMessage(`{"artist_role":"primary","playlist_id":"`+static+`"}`), 422)

		exec(t, `UPDATE libraries SET status='unavailable' WHERE id=$1`, remote)
		defer exec(t, `UPDATE libraries SET status='ready' WHERE id=$1`, remote)
		request(t, token, body(""), 503)
		request(t, token, body("composer"), 503)
		assertIDs(t, request(t, token, body("primary"), 200), "order", []string{ids[0]})
	})
	t.Run("genre_uses_the_exact_normalized_catalog_membership_and_permissions", func(t *testing.T) {
		exec(t, `UPDATE catalog_index SET texts=jsonb_set(texts::jsonb,'{genre}',to_jsonb($2::text[]))::json WHERE asset_id=ANY($1::varchar[])`,
			[]string{ids[0], ids[1], ids[3]}, []string{"café synth", "electronic"})
		exec(t, `UPDATE catalog_index SET texts=jsonb_set(texts::jsonb,'{genre}',to_jsonb($2::text[]))::json WHERE asset_id=ANY($1::varchar[])`,
			[]string{ids[4]}, []string{"café synth pop"})
		exec(t, `UPDATE catalog_index SET texts=jsonb_set(texts::jsonb,'{genre}',to_jsonb($2::text[]))::json WHERE asset_id=ANY($1::varchar[])`,
			[]string{ids[7]}, []string{"café synth", "private fixture genre"})
		defer exec(t, `UPDATE catalog_index SET texts=(texts::jsonb-'genre')::json WHERE asset_id=ANY($1::varchar[])`, ids)
		body := map[string]string{"genre": "ＣＡＦÉ Synth"}
		result := request(t, token, body, 200)
		assertIDs(t, result, "order", []string{ids[0], ids[3]})
		if source := result["source"].(map[string]any); source["kind"] != "GENRE" || source["genre"] != body["genre"] {
			t.Fatal("genre selection identity was lost")
		}
		request(t, token, map[string]string{"genre": "private fixture genre"}, 404)
		request(t, token, map[string]string{"genre": "Café"}, 404)
		request(t, token, map[string]string{"genre": strings.Repeat("장", 501)}, 422)
		request(t, token, json.RawMessage(`{"genre":null}`), 422)
		request(t, token, json.RawMessage(`{"genre":" ","asset_ids":[]}`), 422)
		request(t, token, json.RawMessage(`{"genre":"café synth","playlist_id":null}`), 422)
		request(t, token, json.RawMessage(`{"genre":"café synth","artist_role":"primary"}`), 422)
		t.Run("missing_local_original_rejects_the_entire_manifest", func(t *testing.T) {
			unavailable := path + ".unavailable"
			if err := os.Rename(path, unavailable); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := os.Rename(unavailable, path); err != nil {
					t.Fatal(err)
				}
			}()
			request(t, token, body, 503)
		})
		exec(t, `UPDATE libraries SET status='unavailable' WHERE id=$1`, remote)
		defer exec(t, `UPDATE libraries SET status='ready' WHERE id=$1`, remote)
		request(t, token, body, 503)
	})
	t.Run("explicit_unique_5000_batch_exceeds_default_100_page", func(t *testing.T) {
		batch, releaseTracks, recordings := []string{}, []string{}, []string{}
		for i := 0; i < 5000; i++ {
			batch = append(batch, offlineManifestSyntheticID(7000+i))
			releaseTracks = append(releaseTracks, offlineManifestSyntheticID(8000+i))
			recordings = append(recordings, offlineManifestSyntheticID(9000+i))
		}
		exec(t, `INSERT INTO release_tracks SELECT id,$3,recording FROM unnest($1::varchar[],$2::varchar[]) AS seed(id,recording)`, releaseTracks, recordings, offlineManifestSyntheticID(5001))
		exec(t, `INSERT INTO file_assets SELECT id,$2,rt,'synthetic-external','available','{"title":"Bulk"}'::jsonb,$4,'bulk',false,'1','0',''
 FROM unnest($1::varchar[],$3::varchar[]) AS seed(id,rt)`, batch, remote, releaseTracks, added)
		exec(t, `INSERT INTO remote_assets SELECT id,$2,id,'synthetic-revision' FROM unnest($1::varchar[]) AS seed(id)`, batch, remote)
		defer func() {
			exec(t, `DELETE FROM remote_assets WHERE asset_id=ANY($1::varchar[])`, batch)
			exec(t, `DELETE FROM release_tracks WHERE id IN(SELECT release_track_id FROM file_assets WHERE id=ANY($1::varchar[]))`, batch)
			exec(t, `DELETE FROM file_assets WHERE id=ANY($1::varchar[])`, batch)
		}()
		result := request(t, token, assetsBody(batch...), 200)
		assertIDs(t, result, "order", batch)
		assertIDs(t, result, "pending_remote", batch)
		assertIDs(t, result, "items", []string{})
		if result["total_bytes"] != json.Number("5000") {
			t.Fatal("batch pending-byte estimate was truncated")
		}
		artist := offlineManifestSyntheticID(6302)
		exec(t, `INSERT INTO track_artists SELECT id,$2,'synthetic','primary' FROM unnest($1::varchar[]) AS source(id)`, append(append([]string{}, batch...), ids[0]), artist)
		defer exec(t, `DELETE FROM track_artists WHERE artist_id=$1`, artist)
		request(t, token, map[string]string{"artist_id": artist}, 422)
		exec(t, `INSERT INTO catalog_index SELECT id,'bulk','artist','album','{"genre":["bulk fixture"]}'::json FROM unnest($1::varchar[]) AS source(id)`, batch)
		defer exec(t, `DELETE FROM catalog_index WHERE asset_id=ANY($1::varchar[])`, batch)
		exec(t, `UPDATE catalog_index SET texts=jsonb_set(texts::jsonb,'{genre}','["bulk fixture"]'::jsonb)::json WHERE asset_id=$1`, ids[0])
		defer exec(t, `UPDATE catalog_index SET texts=(texts::jsonb-'genre')::json WHERE asset_id=$1`, ids[0])
		request(t, token, map[string]string{"genre": "bulk fixture"}, 422)
	})
	t.Run("private_or_missing_explicit_reference_is_404", func(t *testing.T) {
		request(t, token, assetsBody(ids[0], ids[7]), 404)
		request(t, token, assetsBody(ids[0], offlineManifestSyntheticID(9999)), 404)
		request(t, token, playlistBody(foreign), 404)
		request(t, otherToken, playlistBody(static), 404)
	})
	t.Run("static_references_rechecked_after_scope_change", func(t *testing.T) {
		onlyLocal, _ := json.Marshal([]string{local})
		exec(t, `UPDATE api_tokens SET library_ids=$2 WHERE digest=$1`, tokenDigest, json.RawMessage(onlyLocal))
		defer exec(t, `UPDATE api_tokens SET library_ids=$2 WHERE digest=$1`, tokenDigest, json.RawMessage(grantJSON))
		request(t, token, playlistBody(static), 404)
		result := request(t, token, playlistBody(smart), 200)
		assertIDs(t, result, "order", ids[:1])
	})
	t.Run("revocation_and_missing_auth", func(t *testing.T) {
		exec(t, `UPDATE api_tokens SET revoked=true WHERE digest=$1`, tokenDigest)
		defer exec(t, `UPDATE api_tokens SET revoked=false WHERE digest=$1`, tokenDigest)
		request(t, token, assetsBody(ids[0]), 401)
		request(t, "", assetsBody(ids[0]), 401)
	})
	t.Run("source_credentials_validated_even_for_unavailable", func(t *testing.T) {
		exec(t, `UPDATE remote_sources SET enabled=false`)
		request(t, token, assetsBody(ids[6]), 409)
		exec(t, `UPDATE remote_sources SET enabled=true,credential='invalid-synthetic-seal'`)
		request(t, token, assetsBody(ids[6]), 409)
		exec(t, `UPDATE remote_sources SET credential=$1`, string(credential))
	})
	t.Run("revision_generation_and_age_make_remote_pending", func(t *testing.T) {
		for _, mutation := range []string{`UPDATE remote_originals SET source_revision='old' WHERE verified_at>0`, `UPDATE remote_originals SET source_generation=8 WHERE verified_at>0`, `UPDATE remote_originals SET verified_at=0`} {
			exec(t, mutation)
			result := request(t, token, assetsBody(ids[3], ids[3]), 200)
			assertIDs(t, result, "pending_remote", ids[3:4])
			assertIDs(t, result, "order", []string{ids[3], ids[3]})
			if result["total_bytes"] != json.Number("123") {
				t.Fatal("pending bytes did not use catalog estimate")
			}
			exec(t, `UPDATE remote_originals SET source_revision='synthetic-revision',source_generation=7,verified_at=4102444800 WHERE asset_id=$1`, ids[3])
		}
	})
	t.Run("recording_preferences_change_revision_without_writes", func(t *testing.T) {
		first := request(t, token, assetsBody(ids[0], ids[1]), 200)
		exec(t, `UPDATE core_user_state SET version=8 WHERE user_id=$1`, owner)
		defer exec(t, `UPDATE core_user_state SET version=7 WHERE user_id=$1`, owner)
		before := snapshot(t)
		second := request(t, token, assetsBody(ids[0], ids[1]), 200)
		if first["revision"] == second["revision"] || before != snapshot(t) {
			t.Fatal("preferences version did not affect read-only revision")
		}
		for _, value := range second["items"].([]any) {
			if value.(map[string]any)["preferences"].(map[string]any)["version"] != json.Number("8") {
				t.Fatal("shared recording preferences were not applied to both assets")
			}
		}
	})
	t.Run("local_size_change_preserving_mtime_is_409", func(t *testing.T) {
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal("synthetic local mutation open failed")
		}
		_, writeErr := file.WriteString("!")
		closeErr := file.Close()
		if writeErr != nil || closeErr != nil || os.Chtimes(path, info.ModTime(), info.ModTime()) != nil {
			t.Fatal("synthetic local mutation failed")
		}
		request(t, token, assetsBody(ids[0]), 409)
	})
	if networkCalls.Load() != 0 {
		t.Fatal("manifest performed provider I/O")
	}
	s.offline.mu.Lock()
	cacheBusy := len(s.offline.stages) != 0 || len(s.offline.leases) != 0 || len(s.offline.locks) != 0
	s.offline.mu.Unlock()
	if cacheBusy {
		t.Fatal("read-only manifest acquired download or byte-cache resources")
	}
}
