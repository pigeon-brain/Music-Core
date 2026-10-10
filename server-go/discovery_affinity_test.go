package main

import "testing"

func TestDiscoveryMetadataAffinity(t *testing.T) {
	candidate := func(id string, metadata map[string]any) map[string]any {
		return map[string]any{"track": map[string]any{"id": id, "metadata": metadata}}
	}
	seed := []map[string]any{candidate("seed", map[string]any{"artist_ids": []string{"canonical"}, "genre": []any{" Ｊ-Pop "}})}
	library := []map[string]any{
		candidate("unrelated", map[string]any{"artist_ids": []string{"other"}, "genre": "rock"}),
		candidate("genre", map[string]any{"artist_ids": []string{"other"}, "genre": "j-pop"}),
		candidate("artist", map[string]any{"artist_ids": []string{"canonical"}, "artist": "Different credit"}),
		candidate("both", map[string]any{"artist_ids": []string{"canonical"}, "genre": []string{"J-POP"}}),
	}
	pool, err := discoveryMetadataAffinity(seed, library, "synthetic")
	if err != nil || len(pool) != 3 {
		t.Fatalf("affinity failed: %v", err)
	}
	for i, want := range []string{"both", "artist", "genre"} {
		if pool[i]["track"].(map[string]any)["id"] != want {
			t.Fatal("canonical artist/genre ranking changed")
		}
	}
	pool, err = discoveryMetadataAffinity([]map[string]any{candidate("seed", map[string]any{})}, library, "synthetic")
	if err != nil || len(pool) != 0 {
		t.Fatal("empty metadata selected unrelated music")
	}
}

func TestMixRecipeMetadataFallbackExplicit(t *testing.T) {
	for _, test := range []struct {
		raw   string
		valid bool
	}{
		{`{"name":"Song","kind":"sonic","seed_asset_id":"00000000-0000-0000-0000-000000000001","fallback":"metadata"}`, true},
		{`{"name":"Song","kind":"sonic","seed_asset_id":"00000000-0000-0000-0000-000000000001","fallback":"random"}`, false},
		{`{"name":"Library","fallback":"metadata"}`, false},
		{`{"name":"Song","kind":"sonic","seed_asset_id":"00000000-0000-0000-0000-000000000001","fallback":null}`, false},
	} {
		var input any
		if tracksDecode([]byte(test.raw), &input) != nil {
			t.Fatal("synthetic input")
		}
		_, err := normalizeMixSource(input)
		if (err == nil) != test.valid {
			t.Fatalf("fallback validation: %v", err)
		}
	}
	source, err := normalizeMixSource(map[string]any{"name": "Library"})
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := source["fallback"]; exists {
		t.Fatal("legacy recipe shape/hash changed")
	}
}
