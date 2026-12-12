package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestProjectionRowPreservesNumbersAndCredits(t *testing.T) {
	row, err := projectionRow("scope", "release", json.RawMessage(`{"id":"release","title":"Ａlbum Straße","year":null,"size_bytes":18446744073709551614,"duration":1.25}`),
		[]string{`["Ｊａｚｚ","Rock"]`, "Rock", "", "Ambient"}, []string{"flac", "FLAC", "mp3"},
		json.RawMessage(`[
 {"id":"group","name":"Group, CV (A, B)","key":"group, cv (a, b)","display":true},
 {"id":"solo","name":"Solo","key":"solo","display":true},
 {"id":"writer","name":"Composer","key":"composer","display":false},
 {"id":"guest","name":"Guest","key":"guest","display":false},
 {"id":"solo","name":"Solo","key":"solo","display":true}]`))
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Artists    []string           `json:"artists"`
		Genres     []string           `json:"genres"`
		Formats    []string           `json:"formats"`
		ArtistRefs []projectionArtist `json:"artist_refs"`
		Size       json.Number        `json:"size_bytes"`
	}
	if err := json.Unmarshal(row[2].([]byte), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Size.String() != "18446744073709551614" {
		t.Fatal("integer aggregate was rounded")
	}
	if !reflect.DeepEqual(payload.Artists, []string{"Group, CV (A, B)", "Solo"}) || len(payload.ArtistRefs) != 2 {
		t.Fatalf("structured display credits changed: %+v", payload)
	}
	if !reflect.DeepEqual(payload.Genres, []string{"Ambient", "Ｊａｚｚ", "Rock"}) ||
		!reflect.DeepEqual(payload.Formats, []string{"FLAC", "MP3"}) {
		t.Fatalf("distinct scalar metadata differs: %+v", payload)
	}
	if row[3] != "album strasse" || row[4] != "group, cv (a, b) solo" ||
		row[5] != "album strasse group, cv (a, b) solo ambient jazz rock" {
		t.Fatalf("search keys differ: %v", row[3:6])
	}
	if !reflect.DeepEqual(row[6], []string{"ambient", "jazz", "rock"}) ||
		!reflect.DeepEqual(row[7], []string{"group", "guest", "solo", "writer"}) ||
		!reflect.DeepEqual(row[8], []string{"composer", "group, cv (a, b)", "guest", "solo"}) {
		t.Fatalf("membership must include non-display participants: %v", row[6:])
	}
}

func TestProjectionRowEmptyListsAndInvalidGenre(t *testing.T) {
	row, err := projectionRow("scope", "release", json.RawMessage(`{"title":"Title"}`), nil, nil, json.RawMessage(`[]`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(row[2].([]byte)), "null") {
		t.Fatalf("empty array became null: %s", row[2])
	}
	for _, invalid := range []string{`[broken`, `["Rock",{}]`, `["Rock",null]`} {
		if _, err := projectionRow("scope", "release", json.RawMessage(`{"title":"Title"}`),
			[]string{invalid}, nil, json.RawMessage(`[]`)); err == nil {
			t.Fatal("malformed genre must fail publication, not silently alter source values")
		}
	}
}

func TestProjectionArtistLinksStayStableAcrossAliasesAndKeepHomonyms(t *testing.T) {
	raw := json.RawMessage(`{"title":"Album"}`)
	const x = `{"id":"one","name":"Z alias","key":"z alias","display":true}`
	const y = `{"id":"one","name":"Same Name","key":"same name","display":true}`
	const z = `{"id":"two","name":"Same Name","key":"same name","display":true}`
	for _, credits := range []string{x + "," + y + "," + z, z + "," + y + "," + x} {
		row, err := projectionRow("scope", "album", raw, nil, nil, json.RawMessage("["+credits+"]"))
		if err != nil {
			t.Fatal(err)
		}
		var payload struct {
			Refs []projectionArtist `json:"artist_refs"`
		}
		if err := json.Unmarshal(row[2].([]byte), &payload); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(payload.Refs, []projectionArtist{{"one", "Same Name"}, {"two", "Same Name"}}) {
			t.Fatalf("unstable artist links or merged homonyms: %v", payload.Refs)
		}
	}
}
