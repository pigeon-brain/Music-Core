package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"sync"

	"github.com/jackc/pgx/v5"
)

// Only the small, unfiltered scalar artist list is retained. Search aliases and
// detail metadata stay in SQL. Auth and the revision key are read on each request.
const artistCacheBytes = 4 * 1024 * 1024

type artistCacheEntry struct {
	Scope    string
	Revision [32]byte
	Rows     []json.RawMessage
	Size     int
}

type artistCache struct {
	mu      sync.Mutex
	Entries []artistCacheEntry // oldest first, at most four permission scopes
	Bytes   int
}

func (c *artistCache) get(scope string, revision [32]byte) ([]json.RawMessage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, entry := range c.Entries {
		if entry.Scope != scope || entry.Revision != revision {
			continue
		}
		copy(c.Entries[i:], c.Entries[i+1:])
		c.Entries[len(c.Entries)-1] = entry
		return entry.Rows, true
	}
	return nil, false
}

func (c *artistCache) put(entry artistCacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := 0; i < len(c.Entries); {
		old := c.Entries[i]
		if old.Scope != entry.Scope {
			i++
			continue
		}
		c.Bytes -= old.Size
		copy(c.Entries[i:], c.Entries[i+1:])
		c.Entries[len(c.Entries)-1] = artistCacheEntry{}
		c.Entries = c.Entries[:len(c.Entries)-1]
	}
	if entry.Size > artistCacheBytes {
		return
	}
	for len(c.Entries) > 0 && (c.Bytes+entry.Size > artistCacheBytes || len(c.Entries) >= 4) {
		c.Bytes -= c.Entries[0].Size
		c.Entries[0] = artistCacheEntry{}
		c.Entries = c.Entries[1:]
	}
	c.Entries = append(c.Entries, entry)
	c.Bytes += entry.Size
}

func (s *server) artistList(ctx context.Context, tx pgx.Tx, actor principal, q artistQuery) (map[string]any, error) {
	if normalized(q.Query) != "" {
		return queryArtists(ctx, tx, actor, q)
	}
	var state []byte
	err := tx.QueryRow(ctx, `SELECT coalesce(json_agg(state),'[]'::json) FROM
 (SELECT id,catalog_revision,status FROM libraries WHERE id=ANY($1::varchar[]) ORDER BY id) state`, actor.Libraries).Scan(&state)
	if err != nil {
		return nil, err
	}
	key, revision := scopeID(actor.Libraries), sha256.Sum256(state)
	rows, ok := s.artists.get(key, revision)
	if !ok {
		result, err := queryArtists(ctx, tx, actor, artistQuery{Limit: 20001})
		if err != nil {
			return nil, err
		}
		raw := result["items"].(json.RawMessage)
		// A count cap and encoded-size check reject large scopes before retaining
		// decoded rows. Add per-row overhead to the byte budget conservatively.
		if result["total"].(int64) > 20000 || len(raw) > artistCacheBytes {
			return queryArtists(ctx, tx, actor, q)
		}
		if err = json.Unmarshal(raw, &rows); err != nil {
			return nil, err
		}
		size := len(raw) + len(rows)*96 + len(key) + len(state) + 256
		s.artists.put(artistCacheEntry{key, revision, rows, size})
	}
	start := min(q.Offset, len(rows))
	end := min(start+q.Limit, len(rows))
	return map[string]any{"total": len(rows), "items": rows[start:end]}, nil
}
