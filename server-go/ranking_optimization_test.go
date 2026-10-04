package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The integration probe executes this exported fixture on its disposable
// PostgreSQL clone. Every relation below is temporary and rolled back; no
// production fixture, listening history or preference is modified.
func TestExportRankingFixture(t *testing.T) {
	path := os.Getenv("GO_PROBE_SQL_DIR")
	if path == "" {
		t.Skip("set GO_PROBE_SQL_DIR; integration/probe.py executes the SQL fixture")
	}
	const setup = `BEGIN;
SET LOCAL search_path=pg_temp;
CREATE TEMP TABLE libraries (id varchar PRIMARY KEY, status text) ON COMMIT DROP;
CREATE TEMP TABLE release_tracks (id varchar PRIMARY KEY, release_id varchar, recording_id varchar) ON COMMIT DROP;
CREATE TEMP TABLE file_assets (id varchar PRIMARY KEY, release_track_id varchar, library_id varchar, status text, tags jsonb) ON COMMIT DROP;
CREATE TEMP TABLE provider_user_state (instance varchar NOT NULL, user_id varchar, asset_id varchar, "values" jsonb) ON COMMIT DROP;
CREATE TEMP TABLE core_user_state (user_id varchar, recording_id varchar, "values" jsonb) ON COMMIT DROP;
CREATE TEMP TABLE listen_events (user_id varchar, recording_id varchar) ON COMMIT DROP;
INSERT INTO libraries VALUES ('public','available'),('private','available'),('unavailable','unavailable'),('unscanned','not_scanned');
INSERT INTO release_tracks VALUES
 ('m1','merged','r1'),('m2','merged','r1'),('m3','merged','r2'),
 ('z','zero','rz'),('t','tag','rt'),('p','provider','rp'),('n','null','rn'),
 ('a','partial','ra'),('b','blank','rb'),('h','huge','rh'),
 ('s','hidden','rs'),('u','unavailable','ru'),('v','unscanned','rv'),('x','missing','rx');
INSERT INTO file_assets VALUES
 ('m1','m1','public','available','{"favorite":true,"rating":5}'),
 ('m2','m2','public','available','{"favorite":true,"rating":5}'),
 ('m3','m3','public','available','{"favorite":false,"rating":1.5}'),
 ('z','z','public','available','{"favorite":true,"rating":5}'),
 ('t','t','public','available','{"favorite":true,"rating":4}'),
 ('p','p','public','available','{"favorite":true,"rating":5}'),
 ('n','n','public','available','{"favorite":true,"rating":4}'),
 ('a','a','public','available','{"favorite":true,"rating":2}'),
 ('b','b','public','available','{}'),('h','h','public','available','{}'),
 ('s','s','private','available','{"favorite":true,"rating":5}'),
 ('u','u','unavailable','available','{"favorite":true,"rating":5}'),
 ('v','v','unscanned','available','{"favorite":true,"rating":5}'),
 ('x','x','public','missing','{"favorite":true,"rating":5}');
INSERT INTO provider_user_state VALUES
 ('musicbee:first','owner','m1','{"imported_play_count":7,"rating":4.5,"favorite":true}'),
 ('musicbee:alias','owner','m1','{"imported_play_count":9,"rating":4,"favorite":false}'),
 ('navidrome:first','owner','m1','{"imported_play_count":3}'),
 ('navidrome:alias','owner','m1','{"imported_play_count":2}'),
 ('navidrome:encoding','owner','m2','{"imported_play_count":15,"rating":5,"favorite":true}'),
 ('musicbee:first','owner','m3','{"imported_play_count":-7}'),
 ('legacy','owner','m3','{"navidrome_play_count":4}'),
 ('musicbee:first','owner','z','{"imported_play_count":7,"rating":4.5,"favorite":true}'),
 ('musicbee:first','owner','p','{"imported_play_count":0,"navidrome_play_count":90,"rating":0,"favorite":false}'),
 ('navidrome:first','owner','p','{"imported_play_count":null,"navidrome_play_count":2}'),
 ('musicbee:first','owner','a','{"rating":null,"favorite":null}'),
 ('musicbee:first','owner','h','{"imported_play_count":9223372036854775807}'),
 ('legacy','owner','h','{"imported_play_count":9223372036854775807}'),
 ('navidrome:first','other','m1','{"imported_play_count":99,"rating":1.5,"favorite":false}');
INSERT INTO core_user_state VALUES
 ('owner','r1','{"favorite":false,"rating":0}'),
 ('owner','rz','{"favorite":false,"rating":0}'),
 ('owner','rn','{"favorite":null,"rating":null}');
INSERT INTO listen_events VALUES ('owner','r1'),('owner','r1'),('owner','r2'),('other','r1');
`
	type stat struct {
		release  string
		plays    json.Number
		favorite bool
		rating   any
	}
	owner := []stat{
		{"blank", "0", false, nil}, {"huge", "18446744073709551614", false, nil},
		{"merged", "22", false, 1.5}, {"null", "0", false, nil},
		{"partial", "0", false, 2}, {"provider", "2", false, 0},
		{"tag", "0", true, 4}, {"zero", "7", false, 0},
	}
	other := []stat{
		{"blank", "0", false, nil}, {"huge", "0", false, nil},
		{"merged", "100", true, 5}, {"null", "0", true, 4},
		{"partial", "0", true, 2}, {"provider", "0", true, 5},
		{"tag", "0", true, 4}, {"zero", "0", true, 5},
	}
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }
	literals := func(values []string) string {
		result := make([]string, len(values))
		for i, value := range values {
			result[i] = quote(value)
		}
		return strings.Join(result, ",")
	}
	allTargets := []string{"blank", "huge", "merged", "null", "partial", "provider", "tag", "zero", "hidden", "unavailable", "unscanned", "missing"}
	cases := []struct {
		name, user     string
		scope, targets []string
		expected       []stat
	}{
		{"owner", "owner", []string{"public"}, allTargets, owner},
		{"other", "other", []string{"public"}, allTargets, other},
		{"empty-scope", "owner", nil, allTargets, nil},
		{"unavailable-libraries", "owner", []string{"public", "unavailable", "unscanned"}, allTargets, owner},
		{"filtered-targets", "owner", []string{"public"}, []string{"provider", "zero"}, []stat{owner[5], owner[7]}},
	}
	favorite, minimum := false, 0.5
	modes := []struct {
		name  string
		query albumQuery
	}{
		{"hydrate", albumQuery{}},
		{"rating", albumQuery{Sort: "rating"}},
		{"favorite", albumQuery{Sort: "favorite"}},
		{"plays", albumQuery{Sort: "play_count"}},
		{"plays-with-filters", albumQuery{Sort: "play_count", Favorite: &favorite, MinRating: &minimum}},
		{"preferences", albumQuery{Sort: "title", Favorite: &favorite, MinRating: &minimum}},
	}
	var fixture strings.Builder
	fixture.WriteString(setup)
	for _, tc := range cases {
		for _, mode := range modes {
			full := mode.name == "hydrate"
			plays := full || mode.query.Sort == "play_count"
			favorites := full || mode.query.Sort == "favorite" || mode.query.Favorite != nil
			ratings := full || mode.query.Sort == "rating" || mode.query.MinRating != nil
			rows := make([][]any, 0, len(tc.expected))
			for _, expected := range tc.expected {
				var count any = 0
				var stars any = 0
				if plays {
					count = expected.plays
				}
				if ratings {
					stars = expected.rating
				}
				rows = append(rows, []any{expected.release, count, favorites && expected.favorite, stars})
			}
			expected, err := json.Marshal(rows)
			if err != nil {
				t.Fatal(err)
			}
			stats := rankingStats(mode.query)
			if full {
				stats = albumStatsSQL
			}
			stats = strings.NewReplacer("$2", "ARRAY["+literals(tc.scope)+"]::varchar[]", "$3", quote(tc.user)).Replace(stats)
			query := `WITH filtered AS (SELECT unnest(ARRAY[` + literals(tc.targets) + `]::varchar[]) AS release_id),
 stats_targets AS (SELECT release_id FROM filtered), ` + stats + `
 SELECT coalesce(jsonb_agg(jsonb_build_array(release,play_count,favorite,rating) ORDER BY release),'[]'::jsonb) FROM stats`
			fmt.Fprintf(&fixture, "DO $fixture$ BEGIN IF (%s) IS DISTINCT FROM %s::jsonb THEN RAISE EXCEPTION %s; END IF; END $fixture$;\n", query, quote(string(expected)), quote(tc.name+"/"+mode.name+" statistics differ"))
		}
	}
	fixture.WriteString("ROLLBACK;\n")
	if err := os.WriteFile(filepath.Join(path, "ranking-fixture.sql"), []byte(fixture.String()), 0600); err != nil {
		t.Fatal(err)
	}
}
