package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type playlistDocument struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Kind    string          `json:"kind"`
	Rule    json.RawMessage `json:"rule"`
	Entries []string        `json:"entries"`
	SortBy  string          `json:"sort_by"`
	Limit   int             `json:"limit"`
	Version int64           `json:"version"`
	Owner   string          `json:"owner"`
}
type storedPlaylist struct {
	playlistDocument
	User string
}

const playlistColumns = `id,owner_id,name,kind,rule,entries,sort_by,"limit",version`

func playlistMissing() error { return &coreHTTPError{404, "재생 목록을 찾을 수 없습니다."} }
func scanPlaylist(row pgx.Row) (*storedPlaylist, error) {
	var item storedPlaylist
	var entries json.RawMessage
	err := row.Scan(&item.ID, &item.User, &item.Name, &item.Kind, &item.Rule, &entries, &item.SortBy, &item.Limit, &item.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(entries, &item.Entries); err != nil {
		return nil, err
	}
	if len(item.Rule) == 0 {
		item.Rule = json.RawMessage("null")
	}
	item.Owner = "core"
	return &item, nil
}
func ownedPlaylist(ctx context.Context, tx pgx.Tx, user, id string) (*storedPlaylist, error) {
	item, err := scanPlaylist(tx.QueryRow(ctx, `SELECT `+playlistColumns+` FROM playlists WHERE id=$1`, id))
	if err != nil {
		return nil, err
	}
	if item == nil || item.User != user {
		return nil, playlistMissing()
	}
	return item, nil
}
func (s *server) readPlaylist(ctx context.Context, auth, id string, items bool) (any, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, auth)
	if err != nil {
		return nil, err
	}
	var result any
	if id == "" {
		rows, err := tx.Query(ctx, `SELECT `+playlistColumns+` FROM playlists WHERE owner_id=$1 ORDER BY name`, actor.User)
		if err != nil {
			return nil, err
		}
		documents := []playlistDocument{}
		for rows.Next() {
			item, err := scanPlaylist(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			documents = append(documents, item.playlistDocument)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		result = documents
	} else {
		item, err := ownedPlaylist(ctx, tx, actor.User, id)
		if err != nil {
			return nil, err
		}
		if items {
			result, err = playlistItems(ctx, tx, actor, item)
			if err != nil {
				return nil, err
			}
		} else {
			result = item.playlistDocument
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return result, nil
}

// Saving a missing original is allowed. Only ownership/library grants constrain
// references; retain duplicate occurrences, order, and unavailable entries.
func playlistReferences(ctx context.Context, tx pgx.Tx, actor principal, entries []string) error {
	if len(entries) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT id FROM file_assets WHERE id=ANY($1::varchar[]) AND library_id=ANY($2::varchar[])`, entries, actor.Libraries)
	if err != nil {
		return err
	}
	permitted := map[string]bool{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		permitted[id] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range entries {
		if !permitted[id] {
			return &coreHTTPError{404, "곡을 찾을 수 없습니다."}
		}
	}
	return nil
}
func playlistItems(ctx context.Context, tx pgx.Tx, actor principal, item *storedPlaylist) (any, error) {
	if item.Kind == "SMART" {
		// Parse through the same validated query contract as /catalog/query.
		raw, err := json.Marshal(map[string]any{"rule": item.Rule, "sort_by": item.SortBy, "limit": item.Limit, "include_unavailable": false, "descending": item.SortBy == "total_play_count"})
		if err != nil {
			return nil, err
		}
		q, err := parseTracksQuery(raw)
		if err != nil {
			return nil, err
		}
		raw, err = queryTracks(ctx, tx, actor, q)
		if err != nil {
			return nil, err
		}
		var page struct {
			Total int64        `json:"total"`
			Items []tracksItem `json:"items"`
		}
		if err = tracksDecode(raw, &page); err != nil {
			return nil, err
		}
		return map[string]any{"items": page.Items, "total": len(page.Items), "matched_total": page.Total, "version": item.Version}, nil
	}
	if len(item.Entries) == 0 {
		return map[string]any{"items": []tracksItem{}, "total": 0, "version": item.Version}, nil
	}
	if err := playlistReferences(ctx, tx, actor, item.Entries); err != nil {
		return nil, err
	}
	// Explicit IDs include catalog duplicates and unavailable originals. Hydration
	// uses catalog metadata overlays; it does not reopen the underlying music file.
	// The definition already specifies the order: no count or title sort is needed.
	ids := []string{}
	seen := map[string]bool{}
	for _, id := range item.Entries {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	items, err := hydrateTracks(ctx, tx, actor.User, ids)
	if err != nil {
		return nil, err
	}
	byID := map[string]tracksItem{}
	for _, track := range items {
		byID[track.ID] = track
	}
	tracks := []tracksItem{}
	for _, id := range item.Entries {
		if track, ok := byID[id]; ok {
			tracks = append(tracks, track)
		}
	}
	return map[string]any{"items": tracks, "total": len(item.Entries), "version": item.Version}, nil
}
func playlistID() (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	bytes[6] = (bytes[6] & 15) | 64
	bytes[8] = (bytes[8] & 63) | 128
	text := hex.EncodeToString(bytes)
	return text[:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:], nil
}
func playlistWriteError(err error) error {
	var constraint *pgconn.PgError
	if errors.As(err, &constraint) && strings.HasPrefix(constraint.Code, "23") {
		return &coreHTTPError{409, "이미 등록됐거나 다른 요청과 충돌했습니다. 새로고침하세요."}
	}
	return err
}
func (s *server) writePlaylist(ctx context.Context, auth, id string, input playlistInput) (*playlistDocument, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, auth)
	if err != nil {
		return nil, err
	}
	creating := id == ""
	if !creating {
		if _, err = ownedPlaylist(ctx, tx, actor.User, id); err != nil {
			return nil, err
		}
		if input.Version == nil {
			return nil, &coreHTTPError{409, "expected_version이 필요합니다."}
		}
	}
	if err = playlistReferences(ctx, tx, actor, input.Entries); err != nil {
		return nil, err
	}
	rule, err := json.Marshal(input.Rule)
	if err != nil {
		return nil, err
	}
	entries, err := json.Marshal(input.Entries)
	if err != nil {
		return nil, err
	}
	if creating {
		if id, err = playlistID(); err != nil {
			return nil, err
		}
		_, err = tx.Exec(ctx, `INSERT INTO playlists (id,owner_id,name,kind,rule,entries,sort_by,"limit",version) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,1)`, id, actor.User, input.Name, input.Kind, rule, entries, input.SortBy, input.Limit)
	} else {
		changed, cause := tx.Exec(ctx, `UPDATE playlists SET name=$3,kind=$4,rule=$5,entries=$6,sort_by=$7,"limit"=$8,version=version+1 WHERE id=$1 AND owner_id=$2 AND version=$9`, id, actor.User, input.Name, input.Kind, rule, entries, input.SortBy, input.Limit, input.Version.Int64())
		err = cause
		if err == nil && changed.RowsAffected() != 1 {
			return nil, &coreHTTPError{409, "다른 화면에서 목록을 변경했습니다. 새로고침하세요."}
		}
	}
	if err != nil {
		return nil, playlistWriteError(err)
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, playlistWriteError(err)
	}
	stored, err := scanPlaylist(s.pool.QueryRow(ctx, `SELECT `+playlistColumns+` FROM playlists WHERE id=$1`, id))
	if err != nil {
		return nil, err
	}
	if stored == nil || stored.User != actor.User {
		return nil, playlistMissing()
	}
	return &stored.playlistDocument, nil
}
func (s *server) removePlaylist(ctx context.Context, auth, id string, version *big.Int) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, auth)
	if err != nil {
		return err
	}
	if _, err = ownedPlaylist(ctx, tx, actor.User, id); err != nil {
		return err
	}
	changed, err := tx.Exec(ctx, `DELETE FROM playlists WHERE id=$1 AND version=$2`, id, version.Int64())
	if err != nil {
		return playlistWriteError(err)
	}
	if changed.RowsAffected() != 1 {
		return &coreHTTPError{409, "목록이 변경됐습니다. 새로고침하세요."}
	}
	return playlistWriteError(tx.Commit(ctx))
}
func (s *server) servePlaylists(w http.ResponseWriter, r *http.Request) bool {
	id := ""
	items := false
	if r.URL.Path == "/api/playlists" {
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			return false
		}
	} else {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if len(parts) != 3 && len(parts) != 4 {
			return false
		}
		if parts[0] != "api" || parts[1] != "playlists" || parts[2] == "" {
			return false
		}
		id = parts[2]
		if len(parts) == 4 {
			if parts[3] != "items" || r.Method != http.MethodGet {
				return false
			}
			items = true
		} else if r.Method != http.MethodGet && r.Method != http.MethodPut && r.Method != http.MethodDelete {
			return false
		}
	}
	var input playlistInput
	var version *big.Int
	if r.Method == http.MethodPost || r.Method == http.MethodPut {
		raw, ok := readCoreJSONBody(r)
		if !ok {
			return false
		}
		var err error
		input, err = parsePlaylistInput(raw)
		if err != nil || input.Version != nil && !input.Version.IsInt64() {
			return false
		}
	} else if r.Method == http.MethodDelete {
		values := r.URL.Query()["expected_version"]
		if len(values) == 0 {
			return false
		}
		var err error
		version, err = tracksInteger(values[len(values)-1], true)
		if err != nil || !version.IsInt64() {
			return false
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	var result any
	var err error
	switch r.Method {
	case http.MethodGet:
		result, err = s.readPlaylist(ctx, r.Header.Get("Authorization"), id, items)
	case http.MethodPost, http.MethodPut:
		result, err = s.writePlaylist(ctx, r.Header.Get("Authorization"), id, input)
	case http.MethodDelete:
		err = s.removePlaylist(ctx, r.Header.Get("Authorization"), id, version)
		result = map[string]bool{"deleted": true}
	}
	if err != nil {
		writeCoreFailure(w, r, err, "재생목록을 처리할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Music-Core-Playlists", "go-postgresql")
	if r.Method == http.MethodPost {
		w.WriteHeader(201)
	}
	_ = json.NewEncoder(w).Encode(result)
	return true
}
