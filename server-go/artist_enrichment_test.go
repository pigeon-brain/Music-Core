package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

//go:embed artist_enrichment_fixture.json
var artistEnrichmentFixture []byte

func TestArtistEnrichmentActualPython(t *testing.T) {
	var fixture struct {
		Cases []struct {
			Name, Hint string
			Assets     []any
			Responses  []struct {
				Entity, ID, Query string
				Value             map[string]any
				Failure           bool
			}
			Expected json.RawMessage
			Failure  bool
		}
		Queries []struct{ Field, Value, Literal, Words string }
	}
	if e := tracksDecode(artistEnrichmentFixture, &fixture); e != nil {
		t.Fatal(e)
	}
	for _, q := range fixture.Queries {
		if artistLiteralQuery(q.Field, q.Value) != q.Literal || artistWordQuery(q.Field, q.Value) != q.Words {
			t.Fatal(q)
		}
	}
	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) {
			index := 0
			cache := map[[3]string]map[string]any{}
			fetch := func(entity, id, query string) (map[string]any, error) {
				key := [3]string{entity, id, query}
				if v, ok := cache[key]; ok {
					return v, nil
				}
				if index >= len(c.Responses) {
					t.Errorf("unexpected fetch %v", key)
					return nil, errors.New("unexpected fetch")
				}
				response := c.Responses[index]
				index++
				if !reflect.DeepEqual(key, [3]string{response.Entity, response.ID, response.Query}) {
					t.Errorf("request %v differs from Python %v", key, response)
				}
				if response.Failure {
					return nil, errors.New("synthetic public failure")
				}
				value := scanArtistCopy(response.Value).(map[string]any)
				cache[key] = value
				return value, nil
			}
			out, e := artistProposalsForAlbum(c.Assets, fetch, c.Hint)
			if c.Failure {
				if e == nil {
					t.Fatal("public failure accepted")
				}
			} else {
				if e != nil {
					t.Fatal(e)
				}
				stateImportTestEqual(t, out, c.Expected)
			}
			if index != len(c.Responses) {
				t.Fatalf("fetch count %d differs from Python %d", index, len(c.Responses))
			}
		})
	}
}
