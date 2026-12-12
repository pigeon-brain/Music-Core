package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTracksQueryValidation(t *testing.T) {
	q, err := parseTracksQuery([]byte(`{"limit":"50.0","offset":2.0,"descending":"yes","include_unavailable":0,"artist_id":"urn:uuid:AAAAAAAA-AAAA-AAAA-AAAA-AAAAAAAAAAAA"}`))
	if err != nil || q.Limit != 50 || q.Offset != 2 || !q.Descending || q.IncludeUnavailable || q.ArtistID != "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa" {
		t.Fatalf("valid Python coercions: %+v %v", q, err)
	}
	for _, raw := range []string{`null`, `[]`, `{} {}`, `{"limit":0}`, `{"offset":-1}`, `{"limit":1.5}`, `{"cursor":"x"}`, `{"sort_by":"rating"}`,
		`{"library_ids":null}`, `{"asset_ids":[1]}`, `{"artist_id":"invalid"}`, `{"query":null}`, `{"include_unavailable":null}`,
		`{"artist_role":"composer"}`, `{"artist_name":"Same name","artist_role":"composer"}`,
		`{"artist_id":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa","artist_role":"producer"}`,
		`{"artist_id":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa","artist_role":null}`,
		`{"rule":{"kind":"condition","field":"year","op":"gt","value":true}}`,
		`{"rule":{"kind":"not","children":[]}}`, `{"rule":{"kind":"condition","field":"user.x';SELECT","op":"exists"}}`,
		`{"rule":{"kind":"condition","field":"added_at","op":"newer_than_days","value":-1}}`} {
		if _, err := parseTracksQuery([]byte(raw)); err == nil {
			t.Errorf("accepted invalid query %s", raw)
		}
	}
	rule := `{"kind":"condition","field":"user.기분","op":"eq","value":"ＣＡＬＭ"}`
	for range 8 {
		rule = `{"kind":"not","children":[` + rule + `]}`
	}
	if _, err := parseTracksQuery([]byte(`{"rule":` + rule + `}`)); err != nil {
		t.Fatal("eight nested levels must be accepted", err)
	}
	if _, err := parseTracksQuery([]byte(`{"rule":{"kind":"not","children":[` + rule + `]}}`)); err == nil {
		t.Fatal("ninth nested level accepted")
	}
}

func TestTracksRulesKeepUnknownAndBoundParameters(t *testing.T) {
	q, err := parseTracksQuery([]byte(`{"rule":{"kind":"not","children":[{"kind":"condition","field":"user.기분","op":"contains","value":"100%_' OR true--"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	p, err := newTracksPlan(principal{User: "u"}, []string{"a"}, q, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	statement := p.statement("count(*)", "")
	if !strings.Contains(statement, "THEN NULL") || !strings.Contains(statement, "NOT (") || strings.Contains(statement, "OR true--") || !strings.Contains(statement, "strpos(") {
		t.Fatal("NULL semantics or parameter binding changed", statement)
	}
	if !reflect.DeepEqual(p.args[2:], []any{"기분", "100%_' or true--"}) {
		t.Fatal(p.args)
	}
}

func TestTracksImportedStateMergesServicesAndNullPresence(t *testing.T) {
	var rows []tracksProvider
	if err := tracksDecode([]byte(`[
 {"instance":"musicbee:a","values":{"imported_play_count":9007199254740993,"favorite":false,"rating":-1,"imported_last_played":"2026-02-03T09:00:00+09:00"}},
 {"instance":"musicbee:b","values":{"imported_play_count":2,"favorite":true,"rating":4.5}},
 {"instance":"navidrome:x","values":{"imported_play_count":null,"navidrome_play_count":999,"imported_last_played":null,"navidrome_last_played":"2027-01-01"}},
 {"instance":"another-provider","values":{"navidrome_play_count":3,"navidrome_last_played":"invalid"}}
]`), &rows); err != nil {
		t.Fatal(err)
	}
	got, err := tracksMergedProviders(rows)
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]any{"musicbee_play_count": json.Number("9007199254740993"), "navidrome_play_count": json.Number("3"),
		"imported_play_count": json.Number("9007199254740996"), "favorite": true, "rating": json.Number("4.5"),
		"musicbee_last_played": "2026-02-03T00:00:00+00:00", "navidrome_last_played": nil, "imported_last_played": "2026-02-03T00:00:00+00:00"}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("merged state differs: %#v", got)
	}
}

func TestTracksTimestampPythonISOForms(t *testing.T) {
	cases := map[string]any{
		"2026-02-03T09:15:02.12+09:00":   "2026-02-03T00:15:02.120000+00:00",
		"2026-02-03T00:15:02.123456789Z": "2026-02-03T00:15:02.123456+00:00",
		"20260203T001502":                "2026-02-03T00:15:02+00:00",
		"2026-02-03":                     "2026-02-03T00:00:00+00:00",
		"2026-W06-2T00:15:02":            "2026-02-03T00:15:02+00:00",
		"2026W062T00:15":                 "2026-02-03T00:15:00+00:00",
		"2026-02-03 00,5-01":             "2026-02-03T01:00:00.500000+00:00",
		"2026-02-03T01:00:00+00:60":      "2026-02-03T00:00:00+00:00",
		"2026-02-30":                     nil, "2026-01-01T24:00": nil, "2026-01-01T12:34:60": nil,
		"2026-01-01T12:3456": nil, "2026-01-01T12:00+24:00": nil, "0000-01-01": nil, "bad": nil,
	}
	for input, expected := range cases {
		if got := tracksTimestamp(input); got != expected {
			t.Errorf("%q = %v, want %v", input, got, expected)
		}
	}
}
