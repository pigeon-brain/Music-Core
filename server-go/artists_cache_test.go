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
