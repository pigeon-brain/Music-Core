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
func libraryRootStatus(root, identity string) string {
	if strings.HasPrefix(root, "navidrome:") || strings.HasPrefix(root, "subsonic:") {
		return "remote"
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return "permission_denied"
		}
		return "unreachable"
	}
	file, actual, validate, err := standaloneRegistrationRoot(root, canonical)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return "permission_denied"
		}
		return "unreachable"
	}
	defer file.Close()
	if validate() != nil {
		return "unreachable"
	}
	if actual != identity {
		return "identity_changed"
	}
	return "accessible"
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
	err = tx.QueryRow(ctx, `SELECT root,root_identity,status FROM libraries WHERE id=$1 AND id=ANY($2::varchar[])`, parts[2], actor.Libraries).Scan(&root, &identity, &status)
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
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeCoreFailure(w, r, err, "누락 음원을 조회하지 못했습니다.")
		return true
	}
	// Release the DB connection before a network filesystem access can wait.
	rootState := libraryRootStatus(root, identity)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"library_id": parts[2], "catalog_status": status, "root_status": rootState,
		"checked_at": time.Now().UTC().Format(time.RFC3339), "available": available, "missing": missing, "offset": offset, "limit": 50, "items": items})
	return true
}
