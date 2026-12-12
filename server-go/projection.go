package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

//go:embed projection.sql
var projectionSQL string

type projectionPreparation struct {
	ScopeID string
	Rebuilt bool
	Count   int
}

type projectionCredit struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Key     string `json:"key"`
	Display bool   `json:"display"`
}

type projectionArtist struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// prepareProjection publishes a complete permission scope in the caller's
// read-write REPEATABLE READ transaction. The caller must authenticate in that
// transaction, commit on success and roll back on every error. Serialization
// failures require a fresh transaction, including fresh authentication.
//
// Only the two rebuildable projection tables are written. In particular this
// does not parse original tags into identities, alter credits, or cache user
// state. The same advisory lock as the Python producer serializes publication
// and the eight-scope retention limit across both implementations.
func prepareProjection(ctx context.Context, tx pgx.Tx, permitted []string) (projectionPreparation, error) {
	result := projectionPreparation{ScopeID: scopeID(permitted)}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(714260100)`); err != nil {
		return result, err
	}
	ready, err := projectionReady(ctx, tx, result.ScopeID, permitted)
	if err != nil || ready {
		return result, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO album_projection_scopes(id,libraries,updated_at)
 SELECT $1,coalesce(jsonb_agg(jsonb_build_array(id,last_scan,status,catalog_revision) ORDER BY id),'[]'::jsonb),$3
 FROM libraries WHERE id=ANY($2::varchar[])
 ON CONFLICT(id) DO UPDATE SET libraries=excluded.libraries,updated_at=excluded.updated_at`,
		result.ScopeID, permitted, time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00"))
	if err != nil {
		return result, err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM album_projection_items WHERE scope_id=$1`, result.ScopeID); err != nil {
		return result, err
	}
	// A server cursor lets COPY share the transaction after each FETCH result is
	// closed. Retained Go memory is one batch of summaries, never the full catalog
	// or full source tags. PostgreSQL manages the aggregate's own working memory.
	if _, err = tx.Exec(ctx, "DECLARE album_projection_build NO SCROLL CURSOR FOR "+projectionSQL, permitted); err != nil {
		return result, err
	}
	for {
		batch, err := projectionBatch(ctx, tx, result.ScopeID)
		if err != nil {
			return result, err
		}
		if len(batch) == 0 {
			break
		}
		_, err = tx.CopyFrom(ctx, pgx.Identifier{"album_projection_items"},
			[]string{"scope_id", "release_id", "payload", "title_key", "artist_key", "search_text", "genres", "artist_ids", "artist_names"},
			pgx.CopyFromRows(batch))
		if err != nil {
			return result, err
		}
		result.Count += len(batch)
	}
	if _, err = tx.Exec(ctx, `CLOSE album_projection_build`); err != nil {
		return result, err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM album_projection_scopes WHERE id IN (
 SELECT id FROM album_projection_scopes WHERE id<>$1 ORDER BY updated_at DESC,id OFFSET 7)`, result.ScopeID); err != nil {
		return result, err
	}
	// Bulk replacement, especially the first publication, needs current planner
	// statistics before the subsequent album page joins live user aggregates.
	for _, table := range []string{"album_projection_items", "album_projection_scopes"} {
		if _, err = tx.Exec(ctx, "ANALYZE "+table); err != nil {
			return result, err
		}
	}
	result.Rebuilt = true
	return result, nil
}

func projectionBatch(ctx context.Context, tx pgx.Tx, key string) ([][]any, error) {
	rows, err := tx.Query(ctx, `FETCH FORWARD 200 FROM album_projection_build`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	batch := make([][]any, 0, 200)
	for rows.Next() {
		var id string
		var payload, credits json.RawMessage
		var genres, formats []string
		if err := rows.Scan(&id, &payload, &genres, &formats, &credits); err != nil {
			return nil, err
		}
		row, err := projectionRow(key, id, payload, genres, formats, credits)
		if err != nil {
			return nil, err
		}
		batch = append(batch, row)
	}
	return batch, rows.Err()
}

func projectionRow(key, id string, raw json.RawMessage, genreValues, formatValues []string, rawCredits json.RawMessage) ([]any, error) {
	// Keep PostgreSQL numeric aggregates as JSON numbers. Decoding into float64
	// here would round a large SUM(bigint), unlike Python's arbitrary-size int.
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	var title string
	if err := json.Unmarshal(payload["title"], &title); err != nil {
		return nil, err
	}
	var credits []projectionCredit
	if err := json.Unmarshal(rawCredits, &credits); err != nil {
		return nil, err
	}
	artists, genres, formats := map[string]struct{}{}, map[string]struct{}{}, map[string]struct{}{}
	ids, names := map[string]struct{}{}, map[string]struct{}{}
	byArtist := map[string]string{}
	for _, credit := range credits {
		ids[credit.ID], names[credit.Key] = struct{}{}, struct{}{}
		if credit.Display {
			artists[credit.Name] = struct{}{}
			if name, ok := byArtist[credit.ID]; !ok || credit.Name < name {
				byArtist[credit.ID] = credit.Name
			}
		}
	}
	// An artist can have several aliases on the same release. Choose one
	// deterministic link per identity without merging homonyms.
	refs := make([]projectionArtist, 0, len(byArtist))
	for id, name := range byArtist {
		refs = append(refs, projectionArtist{ID: id, Name: name})
	}
	sort.Slice(refs, func(i, j int) bool {
		first, second := normalized(refs[i].Name), normalized(refs[j].Name)
		if first != second {
			return first < second
		}
		return refs[i].ID < refs[j].ID
	})
	for _, genre := range genreValues {
		if genre == "" {
			continue
		}
		values := []string{genre}
		if strings.HasPrefix(genre, "[") {
			var decoded []any
			if err := json.Unmarshal([]byte(genre), &decoded); err != nil {
				return nil, fmt.Errorf("invalid album genre array: %w", err)
			}
			values = make([]string, 0, len(decoded))
			for _, value := range decoded {
				text, ok := value.(string)
				if !ok {
					return nil, fmt.Errorf("album genre array contains a non-string value")
				}
				values = append(values, text)
			}
		}
		for _, value := range values {
			genres[value] = struct{}{}
		}
	}
	upper := cases.Upper(language.Und)
	for _, format := range formatValues {
		if format != "" {
			formats[upper.String(format)] = struct{}{}
		}
	}
	artistList, genreList := projectionStrings(artists, true), projectionStrings(genres, true)
	for name, value := range map[string]any{"artists": artistList, "genres": genreList,
		"artist_refs": refs, "formats": projectionStrings(formats, false)} {
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		payload[name] = encoded
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	genreKeys := make([]string, 0, len(genreList))
	for _, genre := range genreList {
		genreKeys = append(genreKeys, normalized(genre))
	}
	search := append([]string{title}, artistList...)
	search = append(search, genreList...)
	return []any{key, id, encoded, normalized(title), normalized(strings.Join(artistList, " ")),
		normalized(strings.Join(search, " ")), genreKeys, projectionStrings(ids, false), projectionStrings(names, false)}, nil
}

func projectionStrings(values map[string]struct{}, normalize bool) []string {
	result := make([]string, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	sort.Strings(result)
	if normalize {
		sort.SliceStable(result, func(i, j int) bool { return normalized(result[i]) < normalized(result[j]) })
	}
	return result
}
