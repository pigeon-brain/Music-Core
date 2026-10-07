package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type presetMutation struct {
	Operation, User, Name string
	Version               int64
	Rule                  map[string]any
}
type presetQuery struct {
	Query         string
	Offset, Limit int64
}

func parsePresetMutation(raw []byte, removing bool) (presetMutation, error) {
	input := presetMutation{}
	var fields map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
		return input, errors.New("invalid filter document")
	}
	for key, value := range fields {
		switch key {
		case "operation_id":
			text, ok := value.(string)
			if !ok {
				return input, errors.New("invalid operation")
			}
			id, err := tracksUUID(text)
			if err != nil {
				return input, err
			}
			input.Operation = id
		case "user_id":
			text, ok := value.(string)
			if !ok || utf8.RuneCountInString(text) < 1 || utf8.RuneCountInString(text) > 100 {
				return input, errors.New("invalid user")
			}
			input.User = text
		case "expected_version":
			number, err := tracksInteger(value, true)
			if err != nil || !number.IsInt64() || number.Sign() < 0 || removing && number.Sign() == 0 {
				return input, errors.New("invalid version")
			}
			input.Version = number.Int64()
		case "name":
			text, ok := value.(string)
			if removing || !ok || utf8.RuneCountInString(text) < 1 || utf8.RuneCountInString(text) > 200 || documentStrip(text) == "" {
				return input, errors.New("invalid name")
			}
			input.Name = documentStrip(text)
		case "rule":
			if removing {
				return input, errors.New("unknown delete field")
			}
			rule, err := normalizedRuleDocument(value)
			if err != nil {
				return input, err
			}
			input.Rule = rule
		default:
			return input, errors.New("unknown filter field")
		}
	}
	if input.Operation == "" || input.User == "" || fields["expected_version"] == nil || !removing && (input.Name == "" || input.Rule == nil) {
		return input, errors.New("missing filter field")
	}
	return input, nil
}
func (input presetMutation) hash(id string, removing bool) (string, error) {
	fields := map[string]any{"preset_id": id, "deleting": removing, "operation_id": input.Operation, "user_id": input.User, "expected_version": input.Version}
	if !removing {
		fields["name"] = input.Name
		fields["rule"] = input.Rule
	}
	raw, err := pythonCompactJSON(fields)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(digest[:]), nil
}
func parsePresetQuery(v url.Values) (presetQuery, error) {
	q := presetQuery{Limit: 50}
	if values := v["q"]; len(values) > 0 {
		q.Query = values[len(values)-1]
	}
	if utf8.RuneCountInString(q.Query) > 200 {
		return q, errors.New("query too long")
	}
	for key, target := range map[string]*int64{"offset": &q.Offset, "limit": &q.Limit} {
		if values, ok := v[key]; ok {
			n, err := tracksInteger(values[len(values)-1], true)
			if err != nil || !n.IsInt64() {
				return q, errors.New("invalid pagination")
			}
			*target = n.Int64()
		}
	}
	if q.Offset < 0 || q.Offset > 100000 || q.Limit < 1 || q.Limit > 100 {
		return q, errors.New("invalid pagination")
	}
	return q, nil
}
func presetMissing() error { return &coreHTTPError{404, "저장 필터를 찾을 수 없습니다."} }
func presetConflict() error {
	return &coreHTTPError{409, "필터가 변경되거나 삭제됐습니다. 새로 불러와 비교하거나 새 필터로 저장하세요."}
}
func presetReceipt(ctx context.Context, tx pgx.Tx, user, operation, digest string) (json.RawMessage, error) {
	var oldHash string
	var result json.RawMessage
	err := tx.QueryRow(ctx, `SELECT request_hash,result FROM filter_preset_receipts WHERE user_id=$1 AND operation_id=$2`, user, operation).Scan(&oldHash, &result)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if oldHash != digest {
		return nil, &coreHTTPError{409, "같은 필터 변경 ID의 내용이 다릅니다."}
	}
	return result, nil
}
func (s *server) readPresets(ctx context.Context, auth, id string, q presetQuery) (json.RawMessage, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, auth)
	if err != nil {
		return nil, err
	}
	if id != "" {
		var name string
		var version int64
		var rule json.RawMessage
		err = tx.QueryRow(ctx, `SELECT name,version,rule FROM filter_presets WHERE id=$1 AND owner_id=$2`, id, actor.User).Scan(&name, &version, &rule)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, presetMissing()
		}
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"id": id, "name": name, "version": version, "rule": rule})
	}
	pattern := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(documentStrip(q.Query)) + "%"
	var total int64
	err = tx.QueryRow(ctx, `SELECT count(*) FROM filter_presets WHERE owner_id=$1 AND ($2='' OR name ILIKE $3 ESCAPE '\')`, actor.User, documentStrip(q.Query), pattern).Scan(&total)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT id,name,version FROM filter_presets WHERE owner_id=$1 AND ($2='' OR name ILIKE $3 ESCAPE '\') ORDER BY name,id OFFSET $4 LIMIT $5`, actor.User, documentStrip(q.Query), pattern, q.Offset, q.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []any{}
	for rows.Next() {
		var id, name string
		var version int64
		if err = rows.Scan(&id, &name, &version); err != nil {
			return nil, err
		}
		items = append(items, map[string]any{"id": id, "name": name, "version": version})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"items": items, "total": total, "offset": q.Offset})
}
func (s *server) writePreset(ctx context.Context, auth, id string, input presetMutation, removing bool) (json.RawMessage, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, auth)
	if err != nil {
		return nil, err
	}
	if actor.User != input.User {
		return nil, &coreHTTPError{403, "편집한 계정과 현재 계정이 다릅니다."}
	}
	digest, err := input.hash(id, removing)
	if err != nil {
		return nil, err
	}
	if result, err := presetReceipt(ctx, tx, actor.User, input.Operation, digest); err != nil || result != nil {
		return result, err
	}
	var owner string
	err = tx.QueryRow(ctx, `SELECT owner_id FROM filter_presets WHERE id=$1`, id).Scan(&owner)
	exists := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if exists && owner != actor.User {
		return nil, presetMissing()
	}
	recoverReceipt := func() (json.RawMessage, error) {
		_ = tx.Rollback(ctx)
		retry, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadOnly})
		if err != nil {
			return nil, err
		}
		defer retry.Rollback(ctx)
		fresh, err := s.authenticate(ctx, retry, auth)
		if err != nil {
			return nil, err
		}
		if fresh.User != input.User {
			return nil, &coreHTTPError{403, "편집한 계정과 현재 계정이 다릅니다."}
		}
		result, err := presetReceipt(ctx, retry, fresh.User, input.Operation, digest)
		if err != nil || result != nil {
			return result, err
		}
		return nil, presetConflict()
	}
	var changed pgconn.CommandTag
	if removing {
		changed, err = tx.Exec(ctx, `DELETE FROM filter_presets WHERE id=$1 AND owner_id=$2 AND version=$3`, id, actor.User, input.Version)
	} else if input.Version == 0 {
		if exists {
			return recoverReceipt()
		}
		raw, e := json.Marshal(input.Rule)
		if e != nil {
			return nil, e
		}
		changed, err = tx.Exec(ctx, `INSERT INTO filter_presets (id,owner_id,name,rule,version) VALUES ($1,$2,$3,$4,1) ON CONFLICT(id) DO NOTHING`, id, actor.User, input.Name, raw)
	} else {
		raw, e := json.Marshal(input.Rule)
		if e != nil {
			return nil, e
		}
		changed, err = tx.Exec(ctx, `UPDATE filter_presets SET name=$3,rule=$4,version=version+1 WHERE id=$1 AND owner_id=$2 AND version=$5`, id, actor.User, input.Name, raw, input.Version)
	}
	if err != nil {
		return nil, err
	}
	if changed.RowsAffected() != 1 {
		return recoverReceipt()
	}
	var result map[string]any
	if removing {
		result = map[string]any{"id": id, "deleted": true, "version": input.Version}
	} else {
		result = map[string]any{"id": id, "name": input.Name, "rule": input.Rule, "version": input.Version + 1}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO filter_preset_receipts (user_id,operation_id,request_hash,result,created_at) VALUES ($1,$2,$3,$4,$5)`, actor.User, input.Operation, digest, raw, time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00"))
	if err != nil {
		var conflict *pgconn.PgError
		if errors.As(err, &conflict) && conflict.Code == "23505" {
			return recoverReceipt()
		}
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return raw, nil
}
func (s *server) serveFilterPresets(w http.ResponseWriter, r *http.Request) bool {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) < 2 || parts[0] != "api" || parts[1] != "filter-presets" || len(parts) > 3 {
		return false
	}
	var id string
	var err error
	if len(parts) == 3 {
		id = parts[2]
	}
	if id == "" && r.Method != http.MethodGet || id != "" && r.Method != http.MethodGet && r.Method != http.MethodPut && r.Method != http.MethodDelete {
		if id == "" {
			return s.rejectCoreMethod(w, r, "GET")
		}
		return s.rejectCoreMethod(w, r, "GET, PUT, DELETE")
	}
	var input presetMutation
	var query presetQuery
	var raw []byte
	if r.Method != http.MethodGet {
		var ok bool
		raw, ok = readCoreJSONBody(r)
		if !ok {
			return s.rejectCoreValidation(w, r, raw, false)
		}
	}
	if id != "" {
		id, err = tracksUUID(id)
		if err != nil {
			return s.rejectCoreValidation(w, r, raw, false)
		}
	}
	if r.Method == http.MethodGet {
		if id == "" {
			v, e := url.ParseQuery(r.URL.RawQuery)
			if e != nil {
				return s.rejectCoreValidation(w, r, nil, false)
			}
			query, err = parsePresetQuery(v)
		}
	} else {
		input, err = parsePresetMutation(raw, r.Method == http.MethodDelete)
		if err == nil {
			_, err = input.hash(id, r.Method == http.MethodDelete)
		}
	}
	if err != nil {
		return s.rejectCoreValidation(w, r, raw, false)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	var response json.RawMessage
	if r.Method == http.MethodGet {
		response, err = s.readPresets(ctx, r.Header.Get("Authorization"), id, query)
	} else {
		response, err = s.writePreset(ctx, r.Header.Get("Authorization"), id, input, r.Method == http.MethodDelete)
	}
	if err != nil {
		writeCoreFailure(w, r, err, "저장 필터를 처리할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Music-Core-Filter-Presets", "go-postgresql")
	_, _ = w.Write(response)
	return true
}
