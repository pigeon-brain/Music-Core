package main

import (
	"encoding/json"
	"testing"
)

func TestArtistCacheRevisionAndBudget(t *testing.T) {
	var c artistCache
	first := [32]byte{1}
	second := [32]byte{2}
	c.put(artistCacheEntry{"a", first, []json.RawMessage{json.RawMessage(`{"id":"old"}`)}, 10})
	if _, ok := c.get("private", first); ok {
		t.Fatal("permission scope leak")
	}
	if _, ok := c.get("a", second); ok {
		t.Fatal("revision leak")
	}
	c.put(artistCacheEntry{"a", second, []json.RawMessage{json.RawMessage(`{"id":"new"}`)}, 20})
	if _, ok := c.get("a", first); ok {
		t.Fatal("obsolete revision retained")
	}
	if c.Bytes != 20 {
		t.Fatal(c.Bytes)
	}
	for _, key := range []string{"b", "c", "d", "e"} {
		c.put(artistCacheEntry{key, first, []json.RawMessage{}, artistCacheBytes / 4})
	}
	if len(c.Entries) != 4 || c.Bytes != artistCacheBytes {
		t.Fatal("cache budget", c.Bytes)
	}
	c.get("b", first)
	c.put(artistCacheEntry{"f", first, []json.RawMessage{}, artistCacheBytes / 4})
	if _, ok := c.get("c", first); ok {
		t.Fatal("LRU not evicted")
	}
	if _, ok := c.get("b", first); !ok {
		t.Fatal("recent scope evicted")
	}
	c.put(artistCacheEntry{"f", second, nil, artistCacheBytes + 1})
	if c.Bytes > artistCacheBytes {
		t.Fatal("large scope retained")
	}
	if _, ok := c.get("b", first); !ok {
		t.Fatal("oversized scope evicted unrelated cached rows")
	}
}

func TestArtistCacheEvictionReleasesRows(t *testing.T) {
	var c artistCache
	revision := [32]byte{1}
	c.put(artistCacheEntry{"a", revision, []json.RawMessage{json.RawMessage(`{"id":"a"}`)}, artistCacheBytes})
	backing := c.Entries[:cap(c.Entries)]
	c.put(artistCacheEntry{"b", revision, []json.RawMessage{json.RawMessage(`{"id":"b"}`)}, artistCacheBytes})
	if backing[0].Rows != nil || backing[0].Scope != "" {
		t.Fatal("evicted rows retained in the backing array")
	}
}

func TestArtistBrowseCacheKeepsRequestedPageAndScope(t *testing.T) {
	ctx, s, _, _ := artistEditFixture(t)
	const additional = "00000000-0000-4000-8000-000000000232"
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO artists(id,name,name_key) VALUES($1,'Synthetic Z','synthetic z')`, additional)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO track_artists(asset_id,release_track_id,artist_id,role,position,credited_name,name_key,source)
VALUES($1,$1,$2,'featured',0,'Synthetic Z','synthetic z','artists_tag')`, sourcePlaylistTestAsset, additional)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	actor := principal{Libraries: []string{sourcePlaylistTestLibrary}}
	q := artistQuery{Offset: 1, Limit: 1}
	page, err := queryArtistPage(ctx, tx, actor, q, 1)
	if err != nil || page.total != 2 || len(page.cache) != 0 {
		t.Fatalf("oversized cache page = %v, %v", page, err)
	}
	var items []struct{ ID string }
	if err = json.Unmarshal(page.items, &items); err != nil || len(items) != 1 || items[0].ID != additional {
		t.Fatalf("oversized cache lost the requested page: %v, %v", items, err)
	}
	for _, state := range []string{"cold", "warm"} {
		result, err := s.artistList(ctx, tx, actor, q)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"total": page.total, "items": page.items}
		actualJSON, _ := json.Marshal(result)
		wantJSON, _ := json.Marshal(want)
		if string(actualJSON) != string(wantJSON) {
			t.Fatalf("%s cache page = %s, want %s", state, actualJSON, wantJSON)
		}
		if len(s.artists.Entries) != 1 {
			t.Fatalf("%s cache entry missing", state)
		}
	}
	result, err := s.artistList(ctx, tx, principal{}, q)
	if err != nil || result["total"] != int64(0) {
		t.Fatalf("artist page escaped scope: %v, %v", result, err)
	}
}

func TestArtistBrowseMarksHomonymsBeforePaginationWithinScope(t *testing.T) {
	ctx, s, otherAsset, original := artistEditFixture(t)
	const otherLibrary = "synthetic-other-library"
	const otherArtist = "00000000-0000-4000-8000-000000000233"
	const name = "Synthetic A & Synthetic B"
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report,catalog_revision)
VALUES($1,'Synthetic other','synthetic:other','synthetic-other','complete','{}',1)`, otherLibrary)
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET library_id=$1 WHERE id=$2`, otherLibrary, otherAsset)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO artists(id,name,name_key) VALUES($1,$2,$3)`, otherArtist, name, normalized(name))
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO track_artists(asset_id,release_track_id,artist_id,role,position,credited_name,name_key,source)
VALUES($1,$1,$2,'featured',0,$3,$4,'artists_tag')`, otherAsset, otherArtist, name, normalized(name))
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	full := principal{Libraries: []string{sourcePlaylistTestLibrary, otherLibrary}}
	type item struct {
		ID      string
		Homonym bool
	}
	seen := map[string]bool{}
	for offset := range 2 {
		page, err := s.artistList(ctx, tx, full, artistQuery{Offset: offset, Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(page["items"])
		if err != nil {
			t.Fatal(err)
		}
		var items []item
		if err = json.Unmarshal(encoded, &items); err != nil || len(items) != 1 || !items[0].Homonym {
			t.Fatalf("homonym lost on page %d: %s, %v", offset, encoded, err)
		}
		seen[items[0].ID] = true
	}
	if !seen[original] || !seen[otherArtist] {
		t.Fatal("same-name artists did not retain separate identities", seen)
	}
	restricted := principal{Libraries: []string{sourcePlaylistTestLibrary}}
	page, err := queryArtistPage(ctx, tx, restricted, artistQuery{Query: name, Limit: 1}, 0)
	var items []item
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(page.items, &items); err != nil || len(items) != 1 || items[0].ID != original || items[0].Homonym {
		t.Fatalf("homonym escaped library scope: %s, %v", page.items, err)
	}
}
