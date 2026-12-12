package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed scan_artist_index_fixture.json
var scanArtistIndexFixture []byte

type scanArtistGolden struct {
	Name                                     string
	AssetID                                  string `json:"asset_id"`
	LibraryID                                string `json:"library_id"`
	ReleaseTrackID                           string `json:"release_track_id"`
	Tags, Raw, Old, Expected, Before, Stored map[string]any
	Changed                                  bool
}

func scanArtistGoldens(t *testing.T) []scanArtistGolden {
	t.Helper()
	var cases []scanArtistGolden
	if err := tracksDecode(scanArtistIndexFixture, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func scanArtistRowDocument(row *scanArtistIndexRow) map[string]any {
	if row == nil {
		return nil
	}
	return map[string]any{"source_hash": row.SourceHash, "values": row.Values, "file_credits": row.FileCredits, "override": row.Override, "version": row.Version}
}

func scanArtistRowFromDocument(doc map[string]any) *scanArtistIndexRow {
	if doc == nil {
		return nil
	}
	return &scanArtistIndexRow{SourceHash: doc["source_hash"].(string), Values: doc["values"].(map[string]any), FileCredits: doc["file_credits"].(map[string]any), Override: doc["override"], Version: int(playbackInteger(doc["version"]))}
}

func scanArtistAssertJSON(t *testing.T, actual, expected any) {
	t.Helper()
	a, err := offlineManifestJSON(actual)
	if err != nil {
		t.Fatal(err)
	}
	e, err := offlineManifestJSON(expected)
	if err != nil {
		t.Fatal(err)
	}
	if a != e {
		t.Fatalf("artist index mismatch\nactual: %s\nexpected: %s", a, e)
	}
}

func TestScanArtistFileRoleTags(t *testing.T) {
	for _, keys := range [][]string{
		{"LYRICIST", "REMIXER", "CONDUCTOR"},
		{"TEXT", "TPE4", "TPE3"},
		{"----:com.apple.iTunes:LYRICIST", "----:com.apple.iTunes:REMIXER", "----:com.apple.iTunes:CONDUCTOR"},
	} {
		t.Run(keys[0], func(t *testing.T) {
			raw := map[string]any{
				keys[0]:     []string{"Synthetic A feat. B", "Synthetic Lyricist"},
				keys[1]:     []string{"Synthetic Remix"},
				keys[2]:     []string{"Synthetic Conductor"},
				"USLT::eng": []string{"Not an artist"},
			}
			row, _, err := scanBuildArtistIndex(nil, raw, nil)
			if err != nil {
				t.Fatal(err)
			}
			credits := row.Values["artist_credits"].([]any)
			wantRoles := []string{"lyricist", "lyricist", "remixer", "conductor"}
			wantNames := []string{"Synthetic A feat. B", "Synthetic Lyricist", "Synthetic Remix", "Synthetic Conductor"}
			if len(credits) != len(wantRoles) {
				t.Fatalf("credits = %v", credits)
			}
			for i, value := range credits {
				credit := value.(map[string]any)
				if credit["role"] != wantRoles[i] || credit["name"] != wantNames[i] || credit["source"] != "artists_tag" {
					t.Fatalf("credit %d = %v", i, credit)
				}
			}
			oldHash, err := scanArtistHash([]any{scanArtistIndexVersion, nil, raw, nil})
			if err != nil || oldHash == row.SourceHash {
				t.Fatal("old index must be rebuilt for existing role tags", err)
			}
		})
	}
}

func TestScanArtistSparseSlotsDoNotAttachIDs(t *testing.T) {
	const first = "11111111-1111-4111-8111-111111111111"
	const second = "22222222-2222-4222-8222-222222222222"
	tests := []struct {
		name, role string
		raw        map[string]any
	}{
		{"blank artist name", "primary", map[string]any{"ARTISTS": []any{"First", "\u3000", "Second"}, "MUSICBRAINZ_ARTISTID": []string{first, second}}},
		{"blank album artist ID", "album", map[string]any{"TXXX:ALBUMARTISTS": []string{"First", "Second"}, "TXXX:MusicBrainz Album Artist Id": []any{first, nil, second}}},
		{"blank composer name", "composer", map[string]any{"©wrt": []string{"First", "", "Second"}, "----:com.apple.iTunes:MusicBrainz Composer Id": []string{first, second}}},
		{"gaps on both sides", "primary", map[string]any{"ARTISTS": []string{"First", "", "Second"}, "MUSICBRAINZ_ARTISTID": []string{first, "", second}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldHash, err := scanArtistHash([]any{scanArtistIndexVersion, nil, tt.raw, nil})
			if err != nil {
				t.Fatal(err)
			}
			old := &scanArtistIndexRow{SourceHash: oldHash, Version: 1}
			row, changed, err := scanBuildArtistIndex(nil, tt.raw, old)
			if err != nil || !changed || row.Version != 2 {
				t.Fatalf("sparse tag was not reindexed: changed=%v error=%v", changed, err)
			}
			scanArtistAssertJSON(t, row.Values["artist_credit_issues"], []any{tt.role + ":mbid_mismatch"})
			credits := row.Values["artist_credits"].([]any)
			if len(credits) != 2 {
				t.Fatalf("named credits were not preserved: %v", credits)
			}
			for i, name := range []string{"First", "Second"} {
				credit := credits[i].(map[string]any)
				if credit["name"] != name || credit["role"] != tt.role || credit["musicbrainz_id"] != nil {
					t.Fatalf("incorrect credit: %v", credit)
				}
			}
		})
	}
}

func TestScanArtistIndexPython(t *testing.T) {
	for _, c := range scanArtistGoldens(t) {
		t.Run(c.Name, func(t *testing.T) {
			tags, raw := scanArtistCopy(c.Tags), scanArtistCopy(c.Raw)
			row, changed, err := scanBuildArtistIndex(c.Tags, c.Raw, scanArtistRowFromDocument(c.Old))
			if err != nil {
				t.Fatal(err)
			}
			if changed != c.Changed {
				t.Fatalf("changed=%v expected=%v", changed, c.Changed)
			}
			scanArtistAssertJSON(t, scanArtistRowDocument(row), c.Expected)
			if !reflect.DeepEqual(tags, c.Tags) || !reflect.DeepEqual(raw, c.Raw) {
				t.Fatal("builder mutated source metadata")
			}
		})
	}
}

type scanArtistFixtureRow struct {
	values []any
	err    error
}

func (row scanArtistFixtureRow) Scan(targets ...any) error {
	if row.err != nil {
		return row.err
	}
	if len(targets) != len(row.values) {
		return errors.New("artist fixture column count")
	}
	for i, target := range targets {
		reflect.ValueOf(target).Elem().Set(reflect.ValueOf(row.values[i]))
	}
	return nil
}

type scanArtistFixtureTx struct {
	pgx.Tx
	Case      scanArtistGolden
	Row       *scanArtistIndexRow
	Artists   map[string]map[string]any
	Credits   []any
	Writes    int
	FailWrite int
}

func scanArtistMock(c scanArtistGolden) *scanArtistFixtureTx {
	tx := &scanArtistFixtureTx{Case: c, Row: scanArtistRowFromDocument(scanArtistCopy(c.Old).(map[string]any)), Artists: map[string]map[string]any{}, Credits: scanArtistCopy(c.Before["track_artists"]).([]any)}
	for _, item := range c.Before["artists"].([]any) {
		a := scanArtistCopy(item).(map[string]any)
		tx.Artists[a["id"].(string)] = a
	}
	return tx
}

func (tx *scanArtistFixtureTx) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, "FROM file_assets") {
		if args[0] != tx.Case.AssetID || args[1] != tx.Case.LibraryID {
			return scanArtistFixtureRow{err: pgx.ErrNoRows}
		}
		return scanArtistFixtureRow{values: []any{tx.Case.ReleaseTrackID}}
	}
	if !strings.Contains(sql, "FROM artist_indexes") || !strings.Contains(sql, "FOR UPDATE") {
		return scanArtistFixtureRow{err: errors.New("unexpected artist fixture query")}
	}
	if tx.Row == nil {
		return scanArtistFixtureRow{err: pgx.ErrNoRows}
	}
	values, _ := json.Marshal(tx.Row.Values)
	file, _ := json.Marshal(tx.Row.FileCredits)
	override, _ := json.Marshal(tx.Row.Override)
	return scanArtistFixtureRow{values: []any{tx.Row.SourceHash, json.RawMessage(values), json.RawMessage(file), json.RawMessage(override), tx.Row.Version}}
}

func (tx *scanArtistFixtureTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	tx.Writes++
	if tx.Writes == tx.FailWrite {
		return pgconn.CommandTag{}, errors.New("synthetic artist storage failure")
	}
	decode := func(v any) any {
		var out any
		if err := tracksDecode([]byte(v.(string)), &out); err != nil {
			panic(err)
		}
		return out
	}
	switch {
	case strings.HasPrefix(sql, "INSERT INTO artist_indexes"), strings.HasPrefix(sql, "UPDATE artist_indexes"):
		version := 1
		if strings.HasPrefix(sql, "UPDATE") {
			if tx.Row.Version != args[6].(int) {
				return pgconn.NewCommandTag("UPDATE 0"), nil
			}
			version = args[5].(int)
		}
		tx.Row = &scanArtistIndexRow{SourceHash: args[1].(string), Values: decode(args[2]).(map[string]any), FileCredits: decode(args[3]).(map[string]any), Override: decode(args[4]), Version: version}
	case strings.HasPrefix(sql, "DELETE FROM track_artists"):
		tx.Credits = []any{}
	case strings.HasPrefix(sql, "INSERT INTO artists"):
		id := args[0].(string)
		if tx.Artists[id] == nil {
			tx.Artists[id] = map[string]any{"id": id, "name": args[1], "name_key": args[2], "musicbrainz_id": args[3]}
		}
	case strings.HasPrefix(sql, "INSERT INTO track_artists"):
		tx.Credits = append(tx.Credits, map[string]any{"asset_id": args[0], "role": args[1], "position": args[2], "release_track_id": args[3], "artist_id": args[4], "credited_name": args[5], "name_key": args[6], "source": args[7]})
	default:
		return pgconn.CommandTag{}, errors.New("unexpected artist fixture write")
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (tx *scanArtistFixtureTx) state() map[string]any {
	people := []any{}
	for _, a := range tx.Artists {
		people = append(people, a)
	}
	sort.Slice(people, func(i, j int) bool {
		return people[i].(map[string]any)["id"].(string) < people[j].(map[string]any)["id"].(string)
	})
	credits := scanArtistCopy(tx.Credits).([]any)
	sort.Slice(credits, func(i, j int) bool {
		a, b := credits[i].(map[string]any), credits[j].(map[string]any)
		if a["role"] != b["role"] {
			return a["role"].(string) < b["role"].(string)
		}
		return artistFixturePosition(a["position"]) < artistFixturePosition(b["position"])
	})
	aliases := []any{}
	seen := map[string]bool{}
	for _, item := range credits {
		c := item.(map[string]any)
		key := c["artist_id"].(string) + "\x00" + c["credited_name"].(string) + "\x00" + c["name_key"].(string)
		if !seen[key] {
			seen[key] = true
			aliases = append(aliases, map[string]any{"artist_id": c["artist_id"], "name": c["credited_name"], "name_key": c["name_key"]})
		}
	}
	sort.Slice(aliases, func(i, j int) bool {
		a, b := aliases[i].(map[string]any), aliases[j].(map[string]any)
		if a["artist_id"] != b["artist_id"] {
			return a["artist_id"].(string) < b["artist_id"].(string)
		}
		if a["name"] != b["name"] {
			return a["name"].(string) < b["name"].(string)
		}
		return a["name_key"].(string) < b["name_key"].(string)
	})
	return map[string]any{"artists": people, "track_artists": credits, "aliases": aliases}
}

func artistFixturePosition(value any) int {
	if v, ok := value.(int); ok {
		return v
	}
	return int(playbackInteger(value))
}

func TestScanArtistIndexStoragePython(t *testing.T) {
	for _, c := range scanArtistGoldens(t) {
		t.Run(c.Name, func(t *testing.T) {
			tx := scanArtistMock(c)
			if err := scanIndexArtists(context.Background(), tx, c.AssetID, c.LibraryID, c.Tags, c.Raw); err != nil {
				t.Fatal(err)
			}
			scanArtistAssertJSON(t, scanArtistRowDocument(tx.Row), c.Expected)
			scanArtistAssertJSON(t, tx.state(), c.Stored)
			if !c.Changed && tx.Writes != 0 {
				t.Fatalf("unchanged index performed %d writes", tx.Writes)
			}
		})
	}
}

func TestScanArtistIndexWriteFailureAndScope(t *testing.T) {
	c := scanArtistGoldens(t)[0]
	for failure := 1; failure <= 4; failure++ {
		tx := scanArtistMock(c)
		tx.FailWrite = failure
		if err := scanIndexArtists(context.Background(), tx, c.AssetID, c.LibraryID, c.Tags, c.Raw); err == nil || !strings.Contains(err.Error(), "synthetic artist storage failure") {
			t.Fatalf("write %d failure not propagated: %v", failure, err)
		}
	}
	tx := scanArtistMock(c)
	if err := scanIndexArtists(context.Background(), tx, c.AssetID, "other-library", c.Tags, c.Raw); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("library mismatch: %v", err)
	}
	if tx.Writes != 0 {
		t.Fatal("wrong library wrote artist state")
	}
}

// Real SQL validation is opt-in and only accepts the existing disposable test
// database naming convention. The connection owns private temporary tables.
func TestScanArtistIndexPostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable musiccore_go_probe_ database")
	}
	ctx := context.Background()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	_, err = conn.Exec(ctx, `CREATE TEMP TABLE file_assets(id varchar PRIMARY KEY,library_id varchar,release_track_id varchar);
CREATE TEMP TABLE artists(id varchar PRIMARY KEY,name text,name_key text,musicbrainz_id varchar UNIQUE);
CREATE TEMP TABLE artist_indexes(asset_id varchar PRIMARY KEY,source_hash varchar,"values" json,file_credits json,override json,version integer);
CREATE TEMP TABLE track_artists(asset_id varchar,role varchar,position integer,release_track_id varchar,artist_id varchar REFERENCES artists(id),credited_name text,name_key text,source varchar,PRIMARY KEY(asset_id,role,position));`)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range scanArtistGoldens(t) {
		t.Run(c.Name, func(t *testing.T) {
			tx, err := conn.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			if _, err = tx.Exec(ctx, `TRUNCATE track_artists,artist_indexes,artists,file_assets`); err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(ctx, `INSERT INTO file_assets VALUES($1,$2,$3)`, c.AssetID, c.LibraryID, c.ReleaseTrackID); err != nil {
				t.Fatal(err)
			}
			for _, item := range c.Before["artists"].([]any) {
				a := item.(map[string]any)
				if _, err = tx.Exec(ctx, `INSERT INTO artists VALUES($1,$2,$3,$4)`, a["id"], a["name"], a["name_key"], a["musicbrainz_id"]); err != nil {
					t.Fatal(err)
				}
			}
			for _, item := range c.Before["track_artists"].([]any) {
				a := item.(map[string]any)
				if _, err = tx.Exec(ctx, `INSERT INTO track_artists VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, a["asset_id"], a["role"], artistFixturePosition(a["position"]), a["release_track_id"], a["artist_id"], a["credited_name"], a["name_key"], a["source"]); err != nil {
					t.Fatal(err)
				}
			}
			if c.Old != nil {
				v, _ := json.Marshal(c.Old["values"])
				f, _ := json.Marshal(c.Old["file_credits"])
				o, _ := json.Marshal(c.Old["override"])
				if _, err = tx.Exec(ctx, `INSERT INTO artist_indexes VALUES($1,$2,$3::json,$4::json,$5::json,$6)`, c.AssetID, c.Old["source_hash"], string(v), string(f), string(o), int(playbackInteger(c.Old["version"]))); err != nil {
					t.Fatal(err)
				}
			}
			if err = scanIndexArtists(ctx, tx, c.AssetID, c.LibraryID, c.Tags, c.Raw); err != nil {
				t.Fatal(err)
			}
			var actual json.RawMessage
			if err = tx.QueryRow(ctx, `SELECT row_to_json(a) FROM (SELECT source_hash,"values",file_credits,override,version FROM artist_indexes WHERE asset_id=$1) a`, c.AssetID).Scan(&actual); err != nil {
				t.Fatal(err)
			}
			scanArtistAssertJSON(t, actual, c.Expected)
			for key, sql := range map[string]string{"artists": `SELECT coalesce(jsonb_agg(to_jsonb(a) ORDER BY id),'[]'::jsonb) FROM artists a`, "track_artists": `SELECT coalesce(jsonb_agg(to_jsonb(a) ORDER BY role,position),'[]'::jsonb) FROM track_artists a`, "aliases": `SELECT coalesce(jsonb_agg(to_jsonb(a) ORDER BY artist_id,name,name_key),'[]'::jsonb) FROM (SELECT DISTINCT artist_id,credited_name AS name,name_key FROM track_artists) a`} {
				if err = tx.QueryRow(ctx, sql).Scan(&actual); err != nil {
					t.Fatal(err)
				}
				scanArtistAssertJSON(t, actual, c.Stored[key])
			}
		})
	}
}
