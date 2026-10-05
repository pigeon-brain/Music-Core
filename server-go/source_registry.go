package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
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

func (s *server) registerSourceRegistry(parent context.Context, authorization string, input sourceRegistryInput) (map[string]any, error) {
	if s.remote == nil || s.scans == nil {
		return nil, errMediaLegacy
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	stopOwner := context.AfterFunc(s.scans.ctx, cancel)
	defer stopOwner()
	if s.scans.ctx.Err() != nil {
		return nil, s.scans.ctx.Err()
	}
	// Authenticate before normalization/probes, matching the existing route.
	read, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer read.Rollback(ctx)
	if _, err = s.authenticateAdmin(ctx, read, authorization); err != nil {
		return nil, err
	}
	base, err := sourceRegistryURL(input.URL)
	if errors.Is(err, errSourceRegistryURLUnsupported) {
		return nil, errMediaLegacy
	}
	if err != nil {
		return nil, &coreHTTPError{400, "서버 주소에는 http(s) 주소와 설치 경로만 입력하세요. 계정·쿼리는 넣지 마세요."}
	}
	if strings.HasPrefix(base, "http:") && !input.AllowHTTP {
		return nil, &coreHTTPError{400, "HTTP 연결을 사용하려면 암호화되지 않은 연결 허용을 선택하세요."}
	}
	name, username := documentStrip(input.Name), documentStrip(input.Username)
	if name == "" || username == "" {
		return nil, &coreHTTPError{400, "저장소 이름과 계정을 입력하세요."}
	}
	duplicate := func(tx pgx.Tx) (bool, error) {
		var found bool
		err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM remote_sources WHERE url=$1 AND username=$2)`, base, username).Scan(&found)
		return found, err
	}
	found, err := duplicate(read)
	if err != nil {
		return nil, err
	}
	if found {
		return nil, sourceRegistryDuplicate()
	}
	if err = read.Commit(ctx); err != nil {
		return nil, err
	}
	id, err := documentID()
	if err != nil {
		return nil, err
	}
	credential, err := sealSourceRegistryPassword(s.mediaSecret, id, input.Password)
	if err != nil {
		return nil, err
	}
	// Neither probe holds a DB lease; both must succeed before creating rows.
	if _, err = sourceRegistryCall(ctx, s.remote, base, username, input.Password, "ping", nil); err != nil {
		return nil, err
	}
	if _, err = sourceRegistryCall(ctx, s.remote, base, username, input.Password, "search3", url.Values{"query": {""}, "songCount": {"1"}, "albumCount": {"0"}, "artistCount": {"0"}}); err != nil {
		return nil, err
	}
	writeCtx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	write, err := s.pool.BeginTx(writeCtx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer write.Rollback(writeCtx)
	if _, err = s.authenticateAdmin(writeCtx, write, authorization); err != nil {
		return nil, err
	}
	var exists bool
	if err = write.QueryRow(writeCtx, `SELECT EXISTS(SELECT 1 FROM remote_sources WHERE url=$1 AND username=$2)`, base, username).Scan(&exists); err != nil {
		return nil, err
	}
	if exists {
		return nil, sourceRegistryDuplicate()
	}
	if _, err = write.Exec(writeCtx, `INSERT INTO libraries(id,name,root,root_identity,status,last_scan,scan_report,catalog_revision) VALUES($1::text,$2,$3,$1::text,'not_scanned',NULL,'{}',1)`, id, name, "navidrome:"+id); err != nil {
		return nil, documentWriteError(err)
	}
	// The unique source key also fences two requests which finish probes together.
	inserted, err := write.Exec(writeCtx, `INSERT INTO remote_sources(library_id,kind,url,username,credential,enabled,generation) VALUES($1,'navidrome',$2,$3,$4,true,1) ON CONFLICT(url,username) DO NOTHING`, id, base, username, credential)
	if err != nil {
		return nil, documentWriteError(err)
	}
	if inserted.RowsAffected() != 1 {
		return nil, sourceRegistryDuplicate()
	}
	job, err := insertQueuedScanJob(writeCtx, write, id)
	if err != nil {
		return nil, documentWriteError(err)
	}
	if s.scans.ctx.Err() != nil {
		return nil, s.scans.ctx.Err()
	}
	if err = write.Commit(writeCtx); err != nil {
		return nil, documentWriteError(err)
	}
	s.scans.notify()
	return map[string]any{"id": id, "job": job}, nil
}

func sourceRegistryDuplicate() error {
	return &coreHTTPError{409, "같은 서버와 계정이 이미 등록됐습니다."}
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
	register := r.Method == http.MethodPost && len(parts) == 3 && parts[2] == "navidrome"
	if len(parts) != 3 || parts[0] != "api" || parts[1] != "sources" || parts[2] == "" || r.Method != http.MethodPut && !register {
		return false
	}
	// Normal CLI still uses the pilot until the independent owner is configured.
	if s.remote == nil || register && s.scans == nil {
		return false
	}
	raw, ok := readCoreJSONBody(r)
	if !ok {
		return false
	}
	input, err := parseSourceRegistryInput(raw, !register)
	if err != nil {
		// FastAPI dependencies authenticate a parsed JSON body before model
		// validation. Syntax errors still precede dependency evaluation.
		if register && json.Valid(raw) && documentJSONUnicode(raw) {
			ctx, stop := context.WithTimeout(r.Context(), 10*time.Second)
			defer stop()
			tx, authErr := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
			if authErr == nil {
				defer tx.Rollback(ctx)
				_, authErr = s.authenticateAdmin(ctx, tx, r.Header.Get("Authorization"))
			}
			if authErr != nil {
				writeCoreFailure(w, r, authErr, "음악 저장소 설정을 저장하지 못했습니다.")
				return true
			}
		}
		detail(w, 422, "저장소 설정 항목과 입력 형식을 확인하세요.")
		return true
	}
	var value map[string]any
	if register {
		value, err = s.registerSourceRegistry(r.Context(), r.Header.Get("Authorization"), input)
	} else {
		value, err = s.updateSourceRegistry(r.Context(), r.Header.Get("Authorization"), parts[2], input)
	}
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
		if register {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			writePlaybackJSONStatus(w, r, http.StatusCreated, value)
		} else {
			writeSourceRegistryJSON(w, r, value)
		}
	}
	return true
}

func writeSourceRegistryJSON(w http.ResponseWriter, r *http.Request, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	writePlaybackJSON(w, r, value)
}
