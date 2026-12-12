package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

func standaloneStorageStatus(ctx context.Context, tx pgx.Tx, actor principal) (map[string]any, error) {
	var libraries, unavailable, available, missing int64
	err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM libraries WHERE id=ANY($1::varchar[])),
 (SELECT count(*) FROM libraries WHERE id=ANY($1::varchar[]) AND status='unavailable'),
 count(*) FILTER (WHERE status='available'),count(*) FILTER (WHERE status='missing')
 FROM file_assets WHERE library_id=ANY($1::varchar[])`, actor.Libraries).Scan(&libraries, &unavailable, &available, &missing)
	state := "ready"
	if libraries == 0 {
		state = "unconfigured"
	} else if unavailable > 0 {
		state = "degraded"
	} else if available == 0 {
		state = "empty"
	}
	return map[string]any{"state": state, "libraries": libraries, "unavailable_libraries": unavailable, "available": available, "missing": missing, "basis": "last_scan"}, err
}

// A manual, authenticated check. Never adopt a replacement mount or change the
// catalog merely because the administrator opened this screen.
func libraryRootStatus(root, identity string) (state string, verificationRequired bool) {
	if strings.HasPrefix(root, "navidrome:") || strings.HasPrefix(root, "subsonic:") {
		return "remote", false
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return "permission_denied", false
		}
		return "unreachable", false
	}
	file, actual, validate, err := standaloneRegistrationRoot(root, canonical)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return "permission_denied", false
		}
		return "unreachable", false
	}
	defer file.Close()
	if validate() != nil {
		return "unreachable", false
	}
	if actual != identity {
		info, err := file.Stat()
		if err != nil {
			return "unreachable", false
		}
		if checkOriginalRootWithDirectory(root, canonical, identity, info, file) != nil {
			return "identity_changed", false
		}
		return "accessible", true
	}
	return "accessible", false
}

const libraryRootCheckTimeout = 2 * time.Second

var diagnosticRootChecks = libraryRootChecks{limit: 4, probe: libraryRootStatus}

type libraryRootCheckKey struct {
	root, identity string
}

type libraryRootCheck struct {
	done                 chan struct{}
	state                string
	verificationRequired bool
}

type libraryRootChecks struct {
	mu       sync.Mutex
	inflight map[libraryRootCheckKey]*libraryRootCheck
	limit    int
	probe    func(string, string) (string, bool)
}

// Cancellation bounds the caller's wait. A blocked filesystem syscall retains
// its slot until it returns. Completed results are never reused by a new check.
func (c *libraryRootChecks) wait(ctx context.Context, root, identity string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, libraryRootCheckTimeout)
	defer cancel()
	key := libraryRootCheckKey{root, identity}
	c.mu.Lock()
	if ctx.Err() != nil {
		c.mu.Unlock()
		return "check_timeout", false
	}
	if strings.HasPrefix(root, "navidrome:") || strings.HasPrefix(root, "subsonic:") {
		c.mu.Unlock()
		return "remote", false
	}
	check := c.inflight[key]
	if check == nil {
		if len(c.inflight) >= c.limit {
			c.mu.Unlock()
			return "check_busy", false
		}
		if c.inflight == nil {
			c.inflight = make(map[libraryRootCheckKey]*libraryRootCheck)
		}
		check = &libraryRootCheck{done: make(chan struct{})}
		c.inflight[key] = check
		go c.run(key, check)
	}
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		return "check_timeout", false
	case <-check.done:
		if ctx.Err() != nil {
			return "check_timeout", false
		}
		return check.state, check.verificationRequired
	}
}

func (c *libraryRootChecks) run(key libraryRootCheckKey, check *libraryRootCheck) {
	state, verification := c.probe(key.root, key.identity)
	c.mu.Lock()
	defer c.mu.Unlock()
	check.state, check.verificationRequired = state, verification
	delete(c.inflight, key)
	close(check.done)
}

type libraryMissingImpact struct {
	Basis                               string `json:"basis"`
	Status                              string `json:"status"`
	Reason                              string `json:"reason,omitempty"`
	FavoriteRecordings                  int64  `json:"favorite_recordings"`
	FavoriteRecordingsWithAvailableCopy int64  `json:"favorite_recordings_with_available_copy"`
	PlaylistEntries                     int64  `json:"playlist_entries"`
	Playlists                           int64  `json:"playlists"`
}

func readLibraryMissingImpact(ctx context.Context, tx pgx.Tx, actor principal, library string) (libraryMissingImpact, error) {
	impact := libraryMissingImpact{Basis: "last_scan", Status: "ready"}
	// Read legacy JSON as text. PostgreSQL's JSON extractors reject escaped
	// NULs/unpaired surrogates even when unrelated to the field being counted.
	favorites, err := tx.Query(ctx, `
WITH missing_recordings AS (
  SELECT DISTINCT rt.recording_id FROM file_assets f JOIN release_tracks rt ON rt.id=f.release_track_id
  WHERE f.library_id=$1 AND f.status='missing'
)
SELECT p."values"::text, EXISTS (
    SELECT 1 FROM release_tracks rt JOIN file_assets f ON f.release_track_id=rt.id
    JOIN libraries l ON l.id=f.library_id
    WHERE rt.recording_id=p.recording_id AND f.status='available'
    AND l.status NOT IN ('unavailable','not_scanned') AND f.library_id=ANY($3::varchar[])
)
FROM missing_recordings m JOIN core_user_state p ON p.recording_id=m.recording_id AND p.user_id=$2
`, library, actor.User, actor.Libraries)
	if err != nil {
		return impact, err
	}
	for favorites.Next() {
		var raw []byte
		var available bool
		if err := favorites.Scan(&raw, &available); err != nil {
			favorites.Close()
			return impact, err
		}
		var values map[string]json.RawMessage
		if json.Unmarshal(raw, &values) == nil && string(values["favorite"]) == "true" {
			impact.FavoriteRecordings++
			if available {
				impact.FavoriteRecordingsWithAvailableCopy++
			}
		}
	}
	favorites.Close()
	if err := favorites.Err(); err != nil {
		return impact, err
	}

	missing, err := tx.Query(ctx, `SELECT id FROM file_assets WHERE library_id=$1 AND status='missing'`, library)
	if err != nil {
		return impact, err
	}
	missingIDs, err := pgx.CollectRows(missing, pgx.RowTo[string])
	if err != nil {
		return impact, err
	}
	missingSet := make(map[string]bool, len(missingIDs))
	for _, id := range missingIDs {
		missingSet[id] = true
	}

	playlists, err := tx.Query(ctx, `SELECT entries::text FROM playlists WHERE owner_id=$1 AND kind IN ('STATIC','static')`, actor.User)
	if err != nil {
		return impact, err
	}
	defer playlists.Close()
	for playlists.Next() {
		var raw []byte
		if err := playlists.Scan(&raw); err != nil {
			return impact, err
		}
		var entries []json.RawMessage
		if json.Unmarshal(raw, &entries) != nil {
			continue
		}
		count := int64(0)
		for _, entry := range entries {
			var id string
			if json.Unmarshal(entry, &id) == nil && id != "" && missingSet[id] {
				count++
			}
		}
		if count > 0 {
			impact.PlaylistEntries += count
			impact.Playlists++
		}
	}
	return impact, playlists.Err()
}

func (s *server) serveLibraryDiagnostics(w http.ResponseWriter, r *http.Request) bool {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if s.lifecycle == nil || len(parts) != 4 || parts[0] != "api" || parts[1] != "libraries" || parts[3] != "diagnostics" {
		return false
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		detail(w, 405, "Method Not Allowed")
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		writeCoreFailure(w, r, err, "저장소 상태를 확인하지 못했습니다.")
		return true
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticateAdmin(ctx, tx, r.Header.Get("Authorization"))
	if err != nil {
		writeCoreFailure(w, r, err, "저장소 상태를 확인하지 못했습니다.")
		return true
	}
	var root, identity, status string
	var scanActive, recentIncomplete bool
	var scanReport []byte
	err = tx.QueryRow(ctx, `SELECT root,root_identity,status,scan_report::text,
 EXISTS(SELECT 1 FROM scan_jobs j WHERE j.library_id=l.id AND j.status IN ('queued','running')),
 EXISTS(SELECT 1 FROM scan_jobs j WHERE j.library_id=l.id AND j.status IN ('partial','failed','interrupted')
  AND j.finished_at IS NOT NULL AND (l.last_scan IS NULL OR j.finished_at::timestamptz > l.last_scan::timestamptz))
 FROM libraries l WHERE id=$1 AND id=ANY($2::varchar[])`, parts[2], actor.Libraries).Scan(&root, &identity, &status, &scanReport, &scanActive, &recentIncomplete)
	if errors.Is(err, pgx.ErrNoRows) {
		detail(w, 404, "저장소를 찾을 수 없습니다.")
		return true
	}
	if err != nil {
		writeCoreFailure(w, r, err, "저장소 상태를 확인하지 못했습니다.")
		return true
	}
	offset := 0
	if raw, present := r.URL.Query()["offset"]; present {
		if len(raw) != 1 {
			detail(w, 422, "페이지 위치를 확인하세요.")
			return true
		}
		offset, err = strconv.Atoi(raw[0])
		if err != nil || offset < 0 || offset > 10000000 {
			detail(w, 422, "페이지 위치를 확인하세요.")
			return true
		}
	}
	var available, missing int64
	err = tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='available'),count(*) FILTER (WHERE status='missing') FROM file_assets WHERE library_id=$1`, parts[2]).Scan(&available, &missing)
	if err != nil {
		writeCoreFailure(w, r, err, "음원 상태를 확인하지 못했습니다.")
		return true
	}
	rows, err := tx.Query(ctx, `SELECT id,relative_path,coalesce(tags->>'title',''),size FROM file_assets WHERE library_id=$1 AND status='missing' ORDER BY relative_path,id LIMIT 50 OFFSET $2`, parts[2], offset)
	if err != nil {
		writeCoreFailure(w, r, err, "누락 음원을 조회하지 못했습니다.")
		return true
	}
	items := []map[string]any{}
	for rows.Next() {
		var id, path, title, size string
		if err = rows.Scan(&id, &path, &title, &size); err != nil {
			break
		}
		items = append(items, map[string]any{"id": id, "path": path, "title": title, "bytes": size})
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	var lastScan struct {
		Errors []json.RawMessage `json:"errors"`
	}
	scanIncomplete := status != "complete" || recentIncomplete || json.Unmarshal(scanReport, &lastScan) != nil || len(lastScan.Errors) != 0
	impact := libraryMissingImpact{Basis: "last_scan", Status: "ready"}
	if err == nil && missing > 0 && !scanIncomplete && !scanActive {
		impact, err = readLibraryMissingImpact(ctx, tx, actor, parts[2])
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeCoreFailure(w, r, err, "누락 음원을 조회하지 못했습니다.")
		return true
	}
	// Release the DB connection before a network filesystem access can wait.
	rootState, verificationRequired := diagnosticRootChecks.wait(ctx, root, identity)
	reason := ""
	switch {
	case rootState != "accessible" || verificationRequired:
		reason = "root_unverified"
	case scanActive:
		reason = "scan_active"
	case scanIncomplete:
		reason = "scan_incomplete"
	}
	if reason != "" {
		impact = libraryMissingImpact{Basis: "last_scan", Status: "unavailable", Reason: reason}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"library_id": parts[2], "catalog_status": status, "root_status": rootState,
		"root_verification_required": verificationRequired && available > 0,
		"checked_at":                 time.Now().UTC().Format(time.RFC3339), "available": available, "missing": missing, "offset": offset, "limit": 50, "items": items, "missing_impact": impact})
	return true
}
