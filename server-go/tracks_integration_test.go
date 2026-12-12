package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed tracks_fixture.sql
var tracksFixtureSQL string

func tracksTestTransaction(t *testing.T) (context.Context, pgx.Tx) {
	t.Helper()
	dsn := os.Getenv("MUSIC_GO_TRACKS_TEST_DSN")
	if dsn == "" {
		t.Skip("MUSIC_GO_TRACKS_TEST_DSN is required for the disposable PostgreSQL fixture")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.Database, "musiccore_go_probe_") {
		t.Fatal("track fixtures require a musiccore_go_probe_ disposable database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if _, err = tx.Exec(ctx, tracksFixtureSQL); err != nil {
		t.Fatal(err)
	}
	return ctx, tx
}

func tracksTestPage(t *testing.T, ctx context.Context, tx pgx.Tx, actor principal, raw string) (int64, []tracksItem) {
	t.Helper()
	q, err := parseTracksQuery([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	page, err := queryTracks(ctx, tx, actor, q)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Total int64        `json:"total"`
		Items []tracksItem `json:"items"`
	}
	if err := tracksDecode(page, &result); err != nil {
		t.Fatal(err)
	}
	return result.Total, result.Items
}

func TestTracksPostgresFiltersAndPagination(t *testing.T) {
	ctx, tx := tracksTestTransaction(t)
	actor := principal{User: "owner", Libraries: []string{"public", "offline", "new", "remote"}}
	cases := []struct {
		name, query string
		total       int64
		ids         []string
	}{
		{"default includes unavailable and excludes duplicate; sort index is not a count filter", `{}`, 7, []string{"a", "b", "m", "n", "o", "r"}},
		{"available", `{"include_unavailable":false}`, 4, []string{"a", "b", "r"}},
		{"empty page preserves count", `{"offset":100}`, 7, []string{}},
		{"page", `{"offset":1,"limit":2}`, 7, []string{"b", "m"}},
		{"descending reverse ties", `{"descending":true,"limit":2}`, 7, []string{"r", "o"}},
		{"explicit IDs include duplicate", `{"asset_ids":["d","d","p"]}`, 1, []string{"d"}},
		{"subset libraries", `{"library_ids":["remote"]}`, 1, []string{"r"}},
		{"literal query wildcards", `{"query":"%"}`, 1, []string{"a"}},
		{"literal underscore", `{"query":"_"}`, 1, []string{"a"}},
		{"Unicode query", `{"query":"ＡLPHA"}`, 1, []string{"a"}},
		{"free-text includes every indexed credit role", `{"query":"unfiltered marker"}`, 1, []string{"a"}},
		{"artist role filter excludes unsupported role", `{"artist_name":"unfiltered marker"}`, 0, []string{}},
		{"artist credited name", `{"artist_name":" Structured Artist "}`, 1, []string{"a"}},
		{"redirected artist ID wins name", `{"artist_id":"bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb","artist_name":"wrong"}`, 1, []string{"a"}},
		{"release redirect chain", `{"release_id":"old-release"}`, 2, []string{"a", "b"}},
		{"unknown release", `{"release_id":"does-not-exist"}`, 0, []string{}},
		{"numeric NULL ascending", `{"sort_by":"year"}`, 7, []string{"m", "n", "o", "r", "x", "a", "b"}},
		{"numeric NULL descending", `{"sort_by":"year","descending":true}`, 7, []string{"b", "a", "x", "r", "o", "n", "m"}},
		{"history reverse ties", `{"sort_by":"play_count","descending":true}`, 7, []string{"a", "x", "r", "o", "n", "m", "b"}},
		{"service count SQL null coalesce", `{"sort_by":"total_play_count","descending":true}`, 7, []string{"a", "b", "x", "r", "o", "n", "m"}},
		{"text normalized index", `{"rule":{"kind":"condition","field":"genre","op":"contains","value":"CAFÉ"}}`, 1, []string{"a"}},
		{"user multivalue", `{"rule":{"kind":"condition","field":"user.mood","op":"eq","value":"strasse"}}`, 1, []string{"a"}},
		{"missing empty text", `{"rule":{"kind":"condition","field":"genre","op":"missing"}}`, 1, []string{"b"}},
		{"NOT unknown remains unknown", `{"rule":{"kind":"not","children":[{"kind":"condition","field":"user.mood","op":"eq","value":"calm"}]}}`, 0, []string{}},
		{"core false overrides imported true", `{"rule":{"kind":"condition","field":"favorite","op":"eq","value":false}}`, 2, []string{"a", "b"}},
		{"core null overrides imported rating", `{"rule":{"kind":"condition","field":"rating","op":"missing"}}`, 6, []string{"a", "m", "n", "o", "r"}},
		{"rule stats retain legacy SQL, hydration has separate merge", `{"rule":{"kind":"condition","field":"imported_play_count","op":"eq","value":9}}`, 1, []string{"b"}},
		{"OR candidate scope", `{"asset_ids":["a","b"],"rule":{"kind":"any","children":[{"kind":"condition","field":"favorite","op":"eq","value":true},{"kind":"condition","field":"title","op":"eq","value":"alpha"}]}}`, 1, []string{"a"}},
		{"date rule", `{"rule":{"kind":"condition","field":"added_at","op":"older_than_days","value":0}}`, 7, []string{"a", "b", "m", "n", "o", "r"}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			total, items := tracksTestPage(t, ctx, tx, actor, test.query)
			ids := make([]string, 0, len(items))
			for _, item := range items {
				ids = append(ids, item.ID)
			}
			if total != test.total || !reflect.DeepEqual(ids, test.ids) {
				t.Fatalf("total=%d IDs=%v; want %d %v", total, ids, test.total, test.ids)
			}
		})
	}
	q, _ := parseTracksQuery([]byte(`{"library_ids":["private"]}`))
	if _, err := queryTracks(ctx, tx, actor, q); !errors.Is(err, errTracksForbidden) {
		t.Fatal("unauthorized library subset must return forbidden", err)
	}
	q, _ = parseTracksQuery([]byte(`{"release_id":"cycle-a"}`))
	if _, err := queryTracks(ctx, tx, actor, q); !errors.Is(err, errTracksReleaseCycle) {
		t.Fatal("release redirect cycle must be reported", err)
	}
	if total, items := tracksTestPage(t, ctx, tx, principal{User: "owner", Libraries: []string{}}, `{}`); total != 0 || len(items) != 0 {
		t.Fatal("empty permission scope leaked tracks")
	}
}

func TestTracksPostgresArtistRoleMatchesQueueScope(t *testing.T) {
	ctx, tx := tracksTestTransaction(t)
	if _, err := tx.Exec(ctx, `INSERT INTO track_artists VALUES
 ('a','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','structured artist','composer'),
 ('b','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','structured artist','remixer'),
 ('b','cccccccc-cccc-cccc-cccc-cccccccccccc','another artist','composer'),
 ('m','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','structured artist','composer'),
 ('p','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','structured artist','composer')`); err != nil {
		t.Fatal(err)
	}
	actor := principal{User: "owner", Libraries: []string{"public"}}
	id := "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb" // Redirects to the credited artist.
	total, page := tracksTestPage(t, ctx, tx, actor, `{"artist_id":"`+id+`","artist_role":"composer","include_unavailable":false}`)
	if total != 1 || len(page) != 1 || page[0].ID != "a" {
		t.Fatalf("composer list: total=%d page=%+v", total, page)
	}
	source := map[string]any{"catalog_query": map[string]any{"artist_id": id, "artist_role": "composer"}}
	ids, _, err := resolvePlaybackQueueSource(ctx, tx, actor, false, source, time.Now())
	if err != nil || !reflect.DeepEqual(ids, []string{"a"}) {
		t.Fatalf("composer queue: IDs=%v error=%v", ids, err)
	}
	total, page = tracksTestPage(t, ctx, tx, actor, `{"artist_id":"`+id+`","artist_role":"remixer","include_unavailable":false}`)
	if total != 1 || len(page) != 1 || page[0].ID != "b" {
		t.Fatalf("remixer list: total=%d page=%+v", total, page)
	}
}

func TestTracksPostgresMetadataOverlays(t *testing.T) {
	ctx, tx := tracksTestTransaction(t)
	actor := principal{User: "owner", Libraries: []string{"public", "offline", "new", "remote"}}
	_, items := tracksTestPage(t, ctx, tx, actor, `{"asset_ids":["a"]}`)
	if len(items) != 1 {
		t.Fatal(items)
	}
	item := items[0]
	if item.Path != "music/a.flac" || item.ReleaseTrackID != "ta" || item.RecordingID != "ra" || item.ReleaseID != "release" || !item.Available || item.UserTagsVersion != 7 {
		t.Fatalf("file identity changed: %+v", item)
	}
	fields := item.Metadata
	if !reflect.DeepEqual(fields["artist"], []any{"Structured Artist", "Guest"}) || !reflect.DeepEqual(fields["composer"], []any{}) ||
		!reflect.DeepEqual(fields["artist_credit_issues"], []any{"original"}) || fields["extra_preference"] != "keep" || fields["favorite"] != false || fields["rating"] != nil {
		t.Fatalf("metadata precedence differs: %#v", fields)
	}
	for _, key := range []string{"artist_credits", "artist_evidence", "user.private"} {
		if _, exists := fields[key]; exists {
			t.Fatal("unrequested/private field copied", key)
		}
	}
	for key, expected := range map[string]any{"play_count": json.Number("2"), "musicbee_play_count": json.Number("7"),
		"navidrome_play_count": json.Number("3"), "imported_play_count": json.Number("10"), "total_play_count": json.Number("12"),
		"last_played": "2026-02-04T00:00:00Z", "total_last_played": "2026-02-04T00:00:00+00:00", "imported_last_played": "2026-02-03T00:00:00+00:00"} {
		if fields[key] != expected {
			t.Errorf("%s=%v, want %v", key, fields[key], expected)
		}
	}
	if !reflect.DeepEqual(item.UserTags["mood"], fields["user.mood"]) || !reflect.DeepEqual(fields["unrecognized"], map[string]any{"keep": []any{json.Number("1"), nil}}) {
		t.Fatal("arbitrary source metadata/user tags were lost")
	}
	_, items = tracksTestPage(t, ctx, tx, actor, `{"asset_ids":["b"]}`)
	if fields = items[0].Metadata; fields["artist"] != "Fallback" || fields["imported_play_count"] != json.Number("0") || fields["rating"] != json.Number("0") || fields["imported_last_played"] != nil {
		t.Fatalf("missing artist index or present-null source keys differ: %#v", fields)
	}
	_, items = tracksTestPage(t, ctx, tx, actor, `{"asset_ids":["m","n","o","r"]}`)
	for _, item := range items {
		if item.Available != (item.ID == "r") {
			t.Fatal("availability differs", item.ID)
		}
		if item.ID == "r" && (item.Metadata["provider_asset_id"] != "source-id" || item.Path != "Remote Artist/remote.flac") {
			t.Fatal("remote metadata/path changed")
		}
	}
	// Live user edits must change the next page without a catalog rebuild.
	if _, err := tx.Exec(ctx, `UPDATE core_user_state SET "values"='{"favorite":true,"rating":0}' WHERE user_id='owner' AND recording_id='ra'`); err != nil {
		t.Fatal(err)
	}
	_, items = tracksTestPage(t, ctx, tx, actor, `{"asset_ids":["a"]}`)
	if items[0].Metadata["favorite"] != true || items[0].Metadata["rating"] != json.Number("0") {
		t.Fatal("live user edits were cached")
	}
}

func TestTracksPostgresSourceCountRange(t *testing.T) {
	ctx, tx := tracksTestTransaction(t)
	_, err := tx.Exec(ctx, `INSERT INTO provider_user_state VALUES
 ('owner','a','musicbee:large','{"imported_play_count":2147483647}'),
 ('owner','a','navidrome-large','{"navidrome_play_count":2147483647}'),
 ('owner','a','musicbee:negative','{"imported_play_count":-1}')`)
	if err != nil {
		t.Fatal(err)
	}
	actor := principal{User: "owner", Libraries: []string{"public"}}
	total, items := tracksTestPage(t, ctx, tx, actor, `{"rule":{"kind":"condition","field":"imported_play_count","op":"eq","value":4294967294}}`)
	if total != 1 || len(items) != 1 || items[0].ID != "a" || items[0].Metadata["total_play_count"] != json.Number("4294967296") {
		t.Fatal("service maxima must be added without int32 overflow or counting aliases twice")
	}
}

func TestTracksPostgresEscapedUnicodeMetadata(t *testing.T) {
	ctx, tx := tracksTestTransaction(t)
	_, err := tx.Exec(ctx, `UPDATE file_assets SET tags='{"title":"\ud55c\uae00 / \u65e5\u672c / \ud83c\udfb5"}'::json WHERE id='a';
 UPDATE artist_indexes SET values='{"artist":["\u65e5\u672c"],"album_artist":["\ud55c\uae00"]}'::json WHERE asset_id='a';
 UPDATE provider_user_state SET values='{"favorite":true,"rating":4,"unused":"\u65e5\u672c"}'::json WHERE asset_id='a';
 UPDATE core_user_state SET values='{"favorite":true,"unused":"\ud55c\uae00"}'::json WHERE recording_id='ra' AND user_id='owner';`)
	if err != nil {
		t.Fatal(err)
	}
	total, items := tracksTestPage(t, ctx, tx, principal{User: "owner", Libraries: []string{"public"}}, `{"asset_ids":["a"],"rule":{"kind":"condition","field":"favorite","op":"eq","value":true}}`)
	if total != 1 || len(items) != 1 || items[0].Metadata["title"] != "한글 / 日本 / 🎵" {
		t.Fatalf("Unicode page failed: %d %#v", total, items)
	}
}

func TestTracksPostgresSelectionStorage(t *testing.T) {
	ctx, tx := tracksTestTransaction(t)
	if _, err := tx.Exec(ctx, `ALTER TABLE file_assets ADD COLUMN size varchar(30) NOT NULL DEFAULT '0';
        UPDATE file_assets SET size=CASE id WHEN 'a' THEN '9007199254740993' WHEN 'b' THEN '2'
        WHEN 'r' THEN 'not a size' ELSE '999' END`); err != nil {
		t.Fatal(err)
	}
	actor := principal{User: "owner", Libraries: []string{"public", "remote", "offline", "new"}}
	q, err := parseTracksQuery([]byte(`{"include_unavailable":false,"offset":2,"limit":1,"selection_limit":3}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := queryTracks(ctx, tx, actor, q)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Total   int64                   `json:"total"`
		Items   []tracksItem            `json:"items"`
		Storage catalogSelectionStorage `json:"selection_storage"`
	}
	if err := tracksDecode(raw, &result); err != nil {
		t.Fatal(err)
	}
	if result.Total != 4 || len(result.Items) != 1 || result.Items[0].ID != "r" ||
		result.Storage != (catalogSelectionStorage{SelectedCount: 3, KnownBytes: "9007199254740995", UnknownCount: 1}) {
		t.Fatalf("unexpected page or summary: %+v", result)
	}
	q.LibraryIDs = []string{"private"}
	if _, err := queryTracks(ctx, tx, actor, q); !errors.Is(err, errTracksForbidden) {
		t.Fatalf("private selection scope: %v", err)
	}
	for _, cap := range []string{"0", "5001", "true", "1.5", `"1"`} {
		if _, err := parseTracksQuery([]byte(`{"selection_limit":` + cap + "}")); err == nil {
			t.Errorf("invalid cap accepted: %s", cap)
		}
	}
}
