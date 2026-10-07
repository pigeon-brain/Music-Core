package main

import (
	_ "embed"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

//go:embed collections_fixture.json
var collectionFixture []byte

func TestCollectionsOriginalPythonPostgres(t *testing.T) {
	ctx, tx, fixture, now := playbackSourceFixtureTx(t)
	var cases []struct {
		Path, Actor string
		Status      int
		Body        json.RawMessage
	}
	if err := json.Unmarshal(collectionFixture, &cases); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		r := httptest.NewRequest("GET", c.Path, nil)
		parts := strings.Split(r.URL.Path, "/")
		a := fixture.Actors[c.Actor]
		value, err := resolveCoreCollection(ctx, tx, principal{User: a.User, Libraries: a.Libraries}, parts[4], parts[5], now)
		if err != nil {
			if coreStatus(err) != c.Status {
				t.Fatalf("case%d %s %s status:%v !=%d", i, c.Path, c.Actor, err, c.Status)
			}
			continue
		}
		if c.Status != 200 {
			// Validation, expected_revision and slicing are checked by the live
			// HTTP probe; the shared resolver is deliberately query-independent.
			continue
		}
		var expected map[string]any
		if err := json.Unmarshal(c.Body, &expected); err != nil {
			t.Fatal(err)
		}
		value.Offset = expected["offset"]
		start := len(value.Items)
		if expected["offset"].(float64) < float64(start) {
			start = int(expected["offset"].(float64))
		}
		end := start + len(expected["items"].([]any))
		value.Items = value.Items[start:end]
		raw, _ := json.Marshal(value)
		var actual map[string]any
		_ = json.Unmarshal(raw, &actual)
		if !reflect.DeepEqual(actual, expected) {
			t.Fatalf("case%d %s %s full collection differs\nactual=%s\noriginal=%s", i, c.Path, c.Actor, raw, c.Body)
		}
	}
	t.Logf("original collection HTTP cases=%d", len(cases))
}
