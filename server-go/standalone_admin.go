package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

func standalonePathWithin(root, candidate string) bool {
	relative, err := filepath.Rel(root, candidate)
	return err == nil && relative != ".." && !filepath.IsAbs(relative) && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func (s *server) standaloneRootAllowed(root string) bool {
	for _, configured := range s.standaloneAllowedRoots() {
		resolved, err := filepath.EvalSymlinks(configured)
		if err == nil {
			resolved, err = filepath.Abs(resolved)
			if err == nil && standalonePathWithin(resolved, root) {
				return true
			}
		}
	}
	return false
}

func (s *server) standaloneStatus(ctx context.Context, tx pgx.Tx, actor principal) (map[string]any, error) {
	var libraries, files int64
	if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM libraries WHERE id=ANY($1::varchar[])),(SELECT count(*) FROM file_assets WHERE library_id=ANY($1::varchar[]))`, actor.Libraries).Scan(&libraries, &files); err != nil {
		return nil, err
	}
	c := s.lifecycle.config
	storage, err := standaloneStorageStatus(ctx, tx, actor)
	if err != nil {
		return nil, err
	}
	mode := "token"
	if trusted, ok := ctx.Value(trustedModeKey{}).(string); ok {
		mode = trusted
	}
	var analysisRetry bool
	if actor.Digest == hex.EncodeToString(s.adminDigest[:]) && s.analysisProvider() != nil {
		if err := tx.QueryRow(ctx, `SELECT to_regclass('analysis_retry_receipts') IS NOT NULL
			AND to_regclass('ix_analysis_retry_failure_fence') IS NOT NULL`).Scan(&analysisRetry); err != nil {
			return nil, err
		}
	}
	return map[string]any{"user_id": actor.User, "admin": actor.Digest == hex.EncodeToString(s.adminDigest[:]), "auth_mode": mode, "library_count": libraries, "file_count": files, "storage": storage,
		"protocols":            map[string]any{"core": map[string]any{"version": 1, "base": "/api"}, "opensubsonic": map[string]any{"version": "1.16.1", "base": "/rest"}},
		"capabilities":         map[string]bool{"catalog": true, "catalog_selection_storage": true, "artist_role_filter": true, "artist_album_role_filter": true, "album_edition_review": true, "nested_rules": true, "user_tags": true, "playback_sessions": s.playback != nil, "standard_saved_queue": true, "shared_queue": s.playback != nil, "direct_player_required": false, "server_playback": false, "dsp": false, "endpoints": false, "sonic_recommendations": s.discovery != nil && s.discovery.provider != nil, "discovery_track_analysis": true, "discovery_analysis_retry": analysisRetry, "playlist_mixer": true, "filter_presets": true, "autodj": s.playback != nil && s.playback.autodj != nil, "autodj_addition_history": s.playback != nil && s.playback.autodj != nil, "offline_manifest": s.offline != nil, "offline_artist_selection": s.offline != nil, "offline_genre_selection": s.offline != nil, "offline_favorites_selection": s.offline != nil, "offline_history_progress": true, "library_root_recovery": s.scans != nil && s.localScanEnabled(), "library_verify_contents": s.scans != nil && s.localScanEnabled(), "library_folder_scan": s.scans != nil && s.localScanEnabled()},
		"navidrome_configured": c.navidromeURL != "", "full_core_migrated": false}, nil
}

func standaloneLibraries(ctx context.Context, tx pgx.Tx, actor principal, admin bool) ([]map[string]any, error) {
	rows, err := tx.Query(ctx, `SELECT l.id,l.name,l.status,l.last_scan,l.root,l.scan_report,
 (SELECT j.finished_at FROM scan_jobs j
  WHERE j.library_id=l.id AND j.status='complete' AND j.finished_at IS NOT NULL
  AND j.finished_at ~ $2
  AND j.progress->>'status'='complete' AND j.progress->>'finished_at' IS NOT NULL
  AND coalesce(j.progress->>'folder_path','')='' AND coalesce(j.progress->>'recovery','')=''
  ORDER BY j.finished_at::timestamptz DESC,j.id DESC LIMIT 1)
 FROM libraries l WHERE l.id=ANY($1::varchar[]) ORDER BY l.id`, actor.Libraries,
		`^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []map[string]any{}
	for rows.Next() {
		var id, name, state, root string
		var last, lastSuccessful *string
		var report json.RawMessage
		if err = rows.Scan(&id, &name, &state, &last, &root, &report, &lastSuccessful); err != nil {
			return nil, err
		}
		kind := "folder"
		if strings.HasPrefix(root, "navidrome:") {
			kind = "navidrome"
		}
		item := map[string]any{"id": id, "name": name, "status": state, "last_scan": last, "last_successful_scan": lastSuccessful, "kind": kind, "path": nil, "scan_report": nil}
		if admin {
			item["path"] = root
			item["scan_report"] = report
		}
		values = append(values, item)
	}
	return values, rows.Err()
}

func standaloneRuleFields() map[string]any {
	return map[string]any{"fields": tracksFieldTypes, "operators": map[string][]string{
		"text":    {"contains", "eq", "exists", "missing", "ne", "not_contains"},
		"number":  {"eq", "exists", "gt", "gte", "lt", "lte", "missing", "ne"},
		"boolean": {"eq", "exists", "missing", "ne"},
		"date":    {"exists", "missing", "newer_than_days", "older_than_days"},
	}, "custom_prefix": "user.", "missing_semantics": "unknown; NOT unknown stays unknown. Use missing/exists explicitly."}
}

func (s *server) standaloneScanSettings() map[string]any {
	c := s.lifecycle.config
	var scheduleError *string
	if s.scans != nil {
		s.scans.mu.Lock()
		if s.scans.scheduleError != nil {
			v := *s.scans.scheduleError
			scheduleError = &v
		}
		s.scans.mu.Unlock()
	}
	warmer := map[string]any{"enabled": false, "configured": c.artworkPrecache, "implemented": true, "active": false, "pending_libraries": 0, "completed": 0, "failed": 0, "workers": 0}
	if s.warmer != nil {
		warmer = s.warmer.status()
	}
	return map[string]any{"interval_seconds": int64(c.scanInterval / time.Second), "scan_on_startup": c.scanStartup, "worker_count": 1, "schedule_error": scheduleError, "artwork_precache": warmer}
}

type standaloneLibraryInput struct{ Name, Path string }

func parseStandaloneLibrary(raw []byte) (standaloneLibraryInput, error) {
	var value map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &value) != nil || len(value) != 2 {
		return standaloneLibraryInput{}, errors.New("invalid library input")
	}
	name, ok := value["name"].(string)
	if !ok || utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 200 {
		return standaloneLibraryInput{}, errors.New("invalid library name")
	}
	root, ok := value["path"].(string)
	if !ok || utf8.RuneCountInString(root) < 1 || utf8.RuneCountInString(root) > 2000 || strings.ContainsRune(root, 0) {
		return standaloneLibraryInput{}, errors.New("invalid library path")
	}
	return standaloneLibraryInput{Name: strings.TrimSpace(name), Path: root}, nil
}

// Registration shares the scanner's root_identity contract. The returned
// directory remains open until a final identity check immediately before commit.
func (s *server) registerStandaloneLibrary(ctx context.Context, auth string, input standaloneLibraryInput) (map[string]any, error) {
	// Authorize before inspecting the administrator's requested filesystem path.
	read, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	_, err = s.authenticateAdmin(ctx, read, auth)
	_ = read.Rollback(ctx)
	if err != nil {
		return nil, err
	}
	root, err := filepath.EvalSymlinks(input.Path)
	if err != nil {
		return nil, &coreHTTPError{400, "음악 폴더에 접근할 수 없습니다."}
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, &coreHTTPError{400, "음악 폴더에 접근할 수 없습니다."}
	}
	if !s.standaloneRootAllowed(root) {
		return nil, &coreHTTPError{403, "서버의 MUSIC_ALLOWED_ROOTS에 등록된 경로만 추가할 수 있습니다."}
	}
	directory, identity, validate, err := standaloneRegistrationRoot(input.Path, root)
	if err != nil {
		return nil, &coreHTTPError{400, "음악 폴더에 접근할 수 없습니다."}
	}
	defer directory.Close()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	// All local registrations serialize ancestor checks through the same lock.
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(714260103)`); err != nil {
		return nil, err
	}
	if _, err = s.authenticateAdmin(ctx, tx, auth); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT root FROM libraries`)
	if err != nil {
		return nil, err
	}
	overlap := false
	for rows.Next() {
		var old string
		if err = rows.Scan(&old); err != nil {
			break
		}
		if strings.HasPrefix(old, "navidrome:") {
			continue
		}
		old, err = filepath.Abs(old)
		if err != nil {
			break
		}
		if resolved, e := filepath.EvalSymlinks(old); e == nil {
			old = resolved
		}
		if standalonePathWithin(old, root) || standalonePathWithin(root, old) {
			overlap = true
			break
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return nil, err
	}
	if overlap {
		return nil, &coreHTTPError{409, "이미 등록된 라이브러리와 경로가 겹칩니다."}
	}
	id, err := documentID()
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO libraries(id,name,root,root_identity,status,last_scan,scan_report,catalog_revision) VALUES($1,$2,$3,$4,'not_scanned',NULL,'{}',1)`, id, input.Name, root, identity); err != nil {
		return nil, err
	}
	if !s.standaloneRootAllowed(root) || validate() != nil {
		return nil, &coreHTTPError{409, "음악 폴더 연결이 변경됐습니다. 다시 등록하세요."}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"id": id}, nil
}

func (s *server) serveStandaloneAdmin(w http.ResponseWriter, r *http.Request) bool {
	if s.lifecycle == nil {
		return false
	}
	path := r.URL.Path
	if path != "/api/status" && path != "/api/libraries" && path != "/api/scan-settings" && path != "/api/rule-fields" && path != "/api/openapi.json" {
		return false
	}
	if r.Method != http.MethodGet && (path != "/api/libraries" || r.Method != http.MethodPost) {
		allow := "GET"
		if path == "/api/libraries" {
			allow = "GET, POST"
		}
		w.Header().Set("Allow", allow)
		detail(w, 405, "Method Not Allowed")
		return true
	}
	ctx, stop := context.WithTimeout(r.Context(), 10*time.Second)
	defer stop()
	var value any
	var err error
	status := http.StatusOK
	if r.Method == http.MethodPost {
		raw, ok := readCoreJSONBody(r)
		input, parseErr := parseStandaloneLibrary(raw)
		if !ok || parseErr != nil {
			return s.rejectCoreValidation(w, r, raw, true)
		}
		value, err = s.registerStandaloneLibrary(ctx, r.Header.Get("Authorization"), input)
		status = http.StatusCreated
	} else {
		tx, beginErr := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		err = beginErr
		if err == nil {
			defer tx.Rollback(ctx)
			var actor principal
			if path == "/api/scan-settings" || path == "/api/openapi.json" {
				actor, err = s.authenticateAdmin(ctx, tx, r.Header.Get("Authorization"))
			} else {
				actor, err = s.authenticate(ctx, tx, r.Header.Get("Authorization"))
			}
			if err == nil {
				switch path {
				case "/api/status":
					value, err = s.standaloneStatus(ctx, tx, actor)
				case "/api/libraries":
					admin := actor.Digest == hex.EncodeToString(s.adminDigest[:])
					var libraries []map[string]any
					libraries, err = standaloneLibraries(ctx, tx, actor, admin)
					if err == nil && admin && s.scans != nil {
						stamp := time.Now()
						for _, library := range libraries {
							library["auto_scan"], err = s.scans.autoScanState(ctx, tx, library["id"].(string), stamp, scanScheduled)
							if err != nil {
								break
							}
						}
					}
					value = libraries
				case "/api/rule-fields":
					value = standaloneRuleFields()
				case "/api/scan-settings":
					value = s.standaloneScanSettings()
				case "/api/openapi.json":
					value = json.RawMessage(originalAPIContract)
				}
			}
			if err == nil {
				err = tx.Commit(ctx)
			}
		}
	}
	if err != nil {
		writeCoreFailure(w, r, err, "Core 정보를 처리하지 못했습니다.")
	} else {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		writePlaybackJSONStatus(w, r, status, value)
	}
	return true
}
