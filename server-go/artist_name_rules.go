package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type artistNamePolicy struct {
	Names   []string `json:"literal_names"`
	Version int      `json:"version"`
	keys    map[string]bool
}

func (p artistNamePolicy) literal(name string) bool {
	return len(p.keys) != 0 && p.keys[normalized(name)]
}

func newArtistNamePolicy(names []string, version int) (artistNamePolicy, error) {
	p := artistNamePolicy{Names: []string{}, Version: version, keys: map[string]bool{}}
	if names == nil || len(names) > 100 || version < 0 {
		return p, artistEditInvalid()
	}
	for _, name := range names {
		name = documentStrip(name)
		key := normalized(name)
		if key == "" || utf8.RuneCountInString(name) > 500 || strings.ContainsFunc(name, unicode.IsControl) || p.keys[key] {
			return p, artistEditInvalid()
		}
		p.Names = append(p.Names, name)
		p.keys[key] = true
	}
	sort.Strings(p.Names)
	return p, nil
}

func readArtistNamePolicy(ctx context.Context, tx pgx.Tx, library string) (artistNamePolicy, error) {
	var names []string
	var version int
	err := tx.QueryRow(ctx, `SELECT literal_names,version FROM library_artist_rules WHERE library_id=$1`, library).Scan(&names, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return artistNamePolicy{Names: []string{}}, nil
	}
	if err != nil {
		return artistNamePolicy{}, err
	}
	return newArtistNamePolicy(names, version)
}

type artistRulesChange struct {
	asset artistEditAsset
	next  *scanArtistIndexRow
}

type artistRulesPreviewItem struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Before any    `json:"before"`
	After  any    `json:"after"`
}

type artistRulesPreview struct {
	Total    int                      `json:"total"`
	Items    []artistRulesPreviewItem `json:"items"`
	PageSize int                      `json:"page_size"`
	Revision string                   `json:"preview_revision"`
}

// Preview and apply use one ordered calculation. Apply runs in a single
// transaction and rolls back all projections if the preview revision differs.
func planArtistNameRules(ctx context.Context, tx pgx.Tx, library string, catalogRevision int, current, proposed artistNamePolicy, offset int, apply bool) (artistRulesPreview, error) {
	result := artistRulesPreview{Items: []artistRulesPreviewItem{}, PageSize: 20}
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	if err := encoder.Encode([]any{library, catalogRevision, current, proposed}); err != nil {
		return result, err
	}
	delta := artistNamePolicy{keys: map[string]bool{}}
	for key := range current.keys {
		if !proposed.keys[key] {
			delta.keys[key] = true
		}
	}
	for key := range proposed.keys {
		if !current.keys[key] {
			delta.keys[key] = true
		}
	}
	if len(delta.keys) == 0 {
		result.Revision = hex.EncodeToString(digest.Sum(nil))
		return result, nil
	}
	resolution, _, err := scanLocalResolutionContext(ctx, tx, "")
	if err != nil {
		return result, err
	}
	const batchSize = 128
	afterID := ""
	for {
		rows, err := tx.Query(ctx, `SELECT f.id,f.release_track_id,f.tags,f.raw_tags,
 i.source_hash,i."values",i.file_credits,i.version
 FROM file_assets f JOIN artist_indexes i ON i.asset_id=f.id
 WHERE f.library_id=$1 AND f.id>$2 AND (i.override IS NULL OR i.override::jsonb='null'::jsonb)
 ORDER BY f.id LIMIT $3`, library, afterID, batchSize)
		if err != nil {
			return result, err
		}
		changes := make([]artistRulesChange, 0)
		read := 0
		for rows.Next() {
			a := artistEditAsset{Library: library, Index: &scanArtistIndexRow{}}
			var tags, raw, values, file []byte
			if err = rows.Scan(&a.ID, &a.Track, &tags, &raw, &a.Index.SourceHash, &values, &file, &a.Index.Version); err != nil {
				break
			}
			for _, field := range []struct {
				data   []byte
				target any
			}{
				{tags, &a.Tags}, {raw, &a.Raw}, {values, &a.Index.Values}, {file, &a.Index.FileCredits},
			} {
				if !documentJSONUnicode(field.data) {
					err = errors.New("invalid stored artist rules JSON")
					break
				}
				if err = tracksDecode(field.data, field.target); err != nil {
					break
				}
			}
			if err != nil {
				break
			}
			read++
			afterID = a.ID
			credits, _, parseErr := scanParseArtists(a.Tags, a.Raw, delta)
			if parseErr != nil {
				err = parseErr
				break
			}
			affected := false
			for _, credit := range credits {
				if delta.literal(credit.(map[string]any)["name"].(string)) {
					affected = true
					break
				}
			}
			if !affected {
				continue
			}
			next, changed, planErr := scanLocalResolveArtistIndex(a.Tags, a.Raw, a.Index, resolution, proposed)
			if planErr != nil {
				err = planErr
				break
			}
			if !changed {
				continue
			}
			if err = encoder.Encode([]any{a.ID, a.Index.Version, next.Values, next.FileCredits}); err != nil {
				break
			}
			if result.Total >= offset && len(result.Items) < result.PageSize {
				title, _ := a.Tags["title"].(string)
				result.Items = append(result.Items, artistRulesPreviewItem{
					ID: a.ID, Title: title, Before: a.Index.Values["artist_credits"], After: next.Values["artist_credits"],
				})
			}
			result.Total++
			if apply {
				changes = append(changes, artistRulesChange{asset: a, next: next})
			}
		}
		rows.Close()
		if err != nil {
			return result, err
		}
		if err = rows.Err(); err != nil {
			return result, err
		}
		for _, change := range changes {
			a := change.asset
			if err = scanLocalStoreArtistIndex(ctx, tx, a.ID, a.Track, a.Index, change.next); err != nil {
				return result, err
			}
			if err = scanRefreshCatalog(ctx, tx, a.ID, a.Tags); err != nil {
				return result, err
			}
		}
		if read < batchSize {
			break
		}
	}
	result.Revision = hex.EncodeToString(digest.Sum(nil))
	return result, nil
}

func (s *server) artistRulesRequest(ctx context.Context, auth, library, method string, body []byte, offset int) (any, error) {
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	apply := method == http.MethodPut
	if apply {
		opts.AccessMode = pgx.ReadWrite
	}
	tx, err := s.pool.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticateAdmin(ctx, tx, auth)
	if err != nil {
		return nil, err
	}
	query := `SELECT l.catalog_revision FROM libraries l WHERE l.id=$1 AND l.id=ANY($2::varchar[])
 AND NOT EXISTS(SELECT 1 FROM remote_sources r WHERE r.library_id=l.id)`
	if apply {
		query += " FOR UPDATE OF l"
	}
	var catalogRevision int
	err = tx.QueryRow(ctx, query, library, actor.Libraries).Scan(&catalogRevision)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, &coreHTTPError{404, "로컬 라이브러리를 찾을 수 없습니다."}
	}
	if err != nil {
		return nil, err
	}
	current, err := readArtistNamePolicy(ctx, tx, library)
	if err != nil || method == http.MethodGet {
		return current, err
	}
	var input struct {
		Names    []string `json:"literal_names"`
		Version  *int     `json:"expected_version"`
		Revision string   `json:"preview_revision"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.DisallowUnknownFields()
	if !documentJSONUnicode(body) || !json.Valid(body) || decoder.Decode(&input) != nil || input.Version == nil ||
		(apply && !desktopValidSHA(input.Revision)) || (!apply && input.Revision != "" && !desktopValidSHA(input.Revision)) {
		return nil, artistEditInvalid()
	}
	if *input.Version != current.Version {
		return nil, artistEditConflict()
	}
	proposed, err := newArtistNamePolicy(input.Names, current.Version)
	if err != nil {
		return nil, err
	}
	result, err := planArtistNameRules(ctx, tx, library, catalogRevision, current, proposed, offset, apply)
	if err != nil {
		return nil, err
	}
	if input.Revision != "" && input.Revision != result.Revision {
		return nil, artistEditConflict()
	}
	if !apply {
		return result, nil
	}
	if !reflect.DeepEqual(proposed.Names, current.Names) {
		proposed.Version++
		if _, err = tx.Exec(ctx, `INSERT INTO library_artist_rules(library_id,literal_names,version) VALUES($1,$2,$3)
 ON CONFLICT(library_id) DO UPDATE SET literal_names=excluded.literal_names,version=excluded.version`, library, proposed.Names, proposed.Version); err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `UPDATE libraries SET catalog_revision=catalog_revision+1 WHERE id=$1`, library); err != nil {
			return nil, err
		}
	}
	if result.Total != 0 {
		if _, err = tx.Exec(ctx, `UPDATE playback_sessions SET version=version+1,queue_version=queue_version+1`); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"literal_names": proposed.Names, "version": proposed.Version, "changed": result.Total}, nil
}

func (s *server) serveArtistNameRules(w http.ResponseWriter, r *http.Request) bool {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if (len(parts) != 4 && len(parts) != 5) || parts[0] != "api" || parts[1] != "libraries" || parts[3] != "artist-rules" {
		return false
	}
	if len(parts) == 5 {
		if parts[4] != "preview" {
			return false
		}
		if r.Method != http.MethodPost {
			return s.rejectCoreMethod(w, r, "POST")
		}
	} else if r.Method != http.MethodGet && r.Method != http.MethodPut {
		return s.rejectCoreMethod(w, r, "GET, PUT")
	}
	library, err := tracksUUID(parts[2])
	params, queryErr := url.ParseQuery(r.URL.RawQuery)
	q, pageErr := parseArtistQuery(params)
	if err != nil || queryErr != nil || pageErr != nil {
		writeCoreFailure(w, r, artistEditInvalid(), "")
		return true
	}
	var body []byte
	if r.Method != http.MethodGet {
		var ok bool
		body, ok = readCoreJSONBodyLimit(r, 128*1024)
		if !ok {
			writeCoreFailure(w, r, artistEditInvalid(), "")
			return true
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	result, err := s.artistRulesRequest(ctx, r.Header.Get("Authorization"), library, r.Method, body, q.Offset)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "40001" || pgErr.Code == "40P01") {
		err = artistEditConflict()
	}
	if err != nil {
		writeCoreFailure(w, r, err, "아티스트 이름 예외를 처리할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
	return true
}
