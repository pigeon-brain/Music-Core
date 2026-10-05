package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/fernet/fernet-go"
	"github.com/jackc/pgx/v5"
)

type sourceRegistryRecord struct {
	id, kind, base, username, credential, name string
	enabled                                    bool
	generation                                 int64
}

func sourceRegistryConflict() error {
	return &coreHTTPError{409, "저장소 설정이 변경됐습니다. 새로고침한 뒤 다시 저장하세요."}
}

func sealSourceRegistryPassword(secret []byte, library, password string) (string, error) {
	if !sourceRegistryPasswordValid(password) {
		return "", &coreHTTPError{400, "비밀번호 길이를 확인하세요."}
	}
	hash := sha256.New()
	hash.Write([]byte("music-core:source-credentials:v1\x00"))
	hash.Write(secret)
	var key fernet.Key
	copy(key[:], hash.Sum(nil))
	plain, err := json.Marshal([]string{library, password})
	if err != nil {
		return "", err
	}
	sealed, err := fernet.EncryptAndSign(plain, &key)
	return string(sealed), err
}

func (s *server) listSourceRegistry(parent context.Context, authorization string) ([]map[string]any, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err = s.authenticateAdmin(ctx, tx, authorization); err != nil {
		return nil, err
	}
	// List metadata only; credentials are not selected, decrypted or serialized.
	rows, err := tx.Query(ctx, `SELECT s.library_id,s.kind,l.name,s.url,s.username,s.enabled,l.status,l.last_scan,l.scan_report FROM remote_sources s JOIN libraries l ON l.id=s.library_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var id, kind, name, base, username, status string
		var enabled bool
		var lastScan *string
		var report json.RawMessage
		if err = rows.Scan(&id, &kind, &name, &base, &username, &enabled, &status, &lastScan, &report); err != nil {
			return nil, err
		}
		result = append(result, map[string]any{"id": id, "kind": kind, "name": name, "url": base, "username": username, "enabled": enabled, "status": status, "last_scan": lastScan, "scan_report": report})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return result, tx.Commit(ctx)
}

func readSourceRegistry(ctx context.Context, tx pgx.Tx, id string, locked bool) (sourceRegistryRecord, error) {
	value := sourceRegistryRecord{id: id}
	query := `SELECT s.kind,s.url,s.username,s.credential,s.enabled,s.generation,l.name FROM remote_sources s JOIN libraries l ON l.id=s.library_id WHERE s.library_id=$1`
	if locked {
		query += ` FOR UPDATE OF s,l`
	}
	err := tx.QueryRow(ctx, query, id).Scan(&value.kind, &value.base, &value.username, &value.credential, &value.enabled, &value.generation, &value.name)
	if errors.Is(err, pgx.ErrNoRows) {
		return value, &coreHTTPError{404, "저장소를 찾을 수 없습니다."}
	}
	if err != nil {
		return value, err
	}
	var active bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM scan_jobs WHERE library_id=$1 AND status IN ('queued','running'))`, id).Scan(&active)
	if err == nil && active {
		err = &coreHTTPError{409, "목록 갱신이 끝난 뒤 연결 설정을 변경하세요."}
	}
	return value, err
}

func (s *server) updateSourceRegistry(parent context.Context, authorization, id string, input sourceRegistryInput) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	before, err := func() (sourceRegistryRecord, error) {
		readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		tx, err := s.pool.BeginTx(readCtx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			return sourceRegistryRecord{}, err
		}
		defer tx.Rollback(readCtx)
		if _, err = s.authenticateAdmin(readCtx, tx, authorization); err != nil {
			return sourceRegistryRecord{}, err
		}
		value, err := readSourceRegistry(readCtx, tx, id, false)
		if err == nil {
			err = tx.Commit(readCtx)
		}
		return value, err
	}()
	if err != nil {
		return nil, err
	}
	name := documentStrip(input.Name)
	if name == "" {
		return nil, &coreHTTPError{400, "저장소 이름을 입력하세요."}
	}
	if before.generation >= math.MaxInt32 {
		return nil, sourceRegistryConflict()
	}
	credential := before.credential
	if input.HasPassword {
		credential, err = sealSourceRegistryPassword(s.mediaSecret, id, input.Password)
		if err != nil {
			return nil, err
		}
	}
	if input.Enabled {
		if s.remote == nil || before.kind != "navidrome" {
			return nil, errMediaLegacy
		}
		base, err := sourceRegistryURL(before.base)
		if err != nil {
			return nil, errMediaLegacy
		}
		password, err := remoteSourcePassword(s.mediaSecret, id, credential)
		if err != nil {
			return nil, err
		}
		// Neither a DB connection nor a row lock survives network verification.
		if _, err = sourceRegistryCall(ctx, s.remote, base, before.username, password, "ping", nil); err != nil {
			return nil, err
		}
	}
	writeCtx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	tx, err := s.pool.BeginTx(writeCtx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(writeCtx)
	if _, err = s.authenticateAdmin(writeCtx, tx, authorization); err != nil {
		return nil, err
	}
	current, err := readSourceRegistry(writeCtx, tx, id, true)
	if err != nil {
		return nil, err
	}
	if current != before {
		return nil, sourceRegistryConflict()
	}
	if _, err = tx.Exec(writeCtx, `UPDATE remote_sources SET credential=$2,enabled=$3,generation=generation+1 WHERE library_id=$1`, id, credential, input.Enabled); err != nil {
		return nil, documentWriteError(err)
	}
	if _, err = tx.Exec(writeCtx, `UPDATE libraries SET name=$2 WHERE id=$1`, id, name); err != nil {
		return nil, documentWriteError(err)
	}
	if err = tx.Commit(writeCtx); err != nil {
		return nil, documentWriteError(err)
	}
	return map[string]any{"id": id, "enabled": input.Enabled}, nil
}

func (s *server) serveSourceRegistry(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/api/sources" && r.Method == http.MethodGet {
		values, err := s.listSourceRegistry(r.Context(), r.Header.Get("Authorization"))
		if err != nil {
			writeCoreFailure(w, r, err, "음악 저장소 목록을 불러오지 못했습니다.")
		} else {
			writeSourceRegistryJSON(w, r, values)
		}
		return true
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) != 3 || parts[0] != "api" || parts[1] != "sources" || parts[2] == "" || r.Method != http.MethodPut {
		return false
	}
	// Normal CLI still uses the pilot until the independent owner is configured.
	if s.remote == nil {
		return false
	}
	raw, ok := readCoreJSONBody(r)
	if !ok {
		return false
	}
	input, err := parseSourceRegistryInput(raw, true)
	if err != nil {
		detail(w, 422, "저장소 설정 항목과 입력 형식을 확인하세요.")
		return true
	}
	value, err := s.updateSourceRegistry(r.Context(), r.Header.Get("Authorization"), parts[2], input)
	if errors.Is(err, errMediaLegacy) {
		return false
	}
	if err != nil {
		var media *mediaFailure
		if errors.As(err, &media) {
			detail(w, media.status, media.message)
		} else {
			writeCoreFailure(w, r, err, "음악 저장소 설정을 저장하지 못했습니다.")
		}
	} else {
		writeSourceRegistryJSON(w, r, value)
	}
	return true
}

func writeSourceRegistryJSON(w http.ResponseWriter, r *http.Request, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	writePlaybackJSON(w, r, value)
}
