package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

func (s *server) readProvenance(ctx context.Context, authorization, asset string) (any, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return nil, err
	}
	var raw, tags, user, state json.RawMessage
	var fetched *string
	err = tx.QueryRow(ctx, `SELECT f.raw_tags,f.tags,coalesce(u."values",'{}'::json),s."values",s.fetched_at
 FROM file_assets f JOIN release_tracks rt ON rt.id=f.release_track_id
 LEFT JOIN user_tags u ON u.recording_id=rt.recording_id AND u.user_id=$2
 LEFT JOIN provider_user_state s ON s.asset_id=f.id AND s.user_id=$2 AND s.instance=$3
 WHERE f.id=$1 AND f.library_id=ANY($4::varchar[])`, asset, actor.User, discoveryInstance, actor.Libraries).Scan(&raw, &tags, &user, &state, &fetched)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, preferenceMissing(false)
	}
	if err != nil {
		return nil, err
	}
	mappings := []map[string]string{}
	rows, err := tx.Query(ctx, `SELECT instance,external_id,method FROM provider_mappings WHERE asset_id=$1`, asset)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var instance, external, method string
		if err = rows.Scan(&instance, &external, &method); err != nil {
			rows.Close()
			return nil, err
		}
		mappings = append(mappings, map[string]string{"instance": instance, "external_id": external, "method": method})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var imported any
	if fetched != nil {
		imported = map[string]any{"values": state, "fetched_at": fetched}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"file_tags": raw, "normalized": tags, "user_tags": user, "identity": "provisional_tag_import", "navidrome_user_state": imported, "mappings": mappings}, nil
}

type providerMappingInput struct{ Instance, External, Asset string }

func parseProviderMapping(raw []byte) (providerMappingInput, error) {
	var in providerMappingInput
	var fields map[string]any
	bad := errors.New("invalid provider mapping")
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || len(fields) != 3 {
		return in, bad
	}
	var ok bool
	in.Instance, ok = fields["instance"].(string)
	if !ok || utf8.RuneCountInString(in.Instance) < 1 || utf8.RuneCountInString(in.Instance) > 200 {
		return in, bad
	}
	in.External, ok = fields["external_id"].(string)
	if !ok || utf8.RuneCountInString(in.External) < 1 || utf8.RuneCountInString(in.External) > 200 {
		return in, bad
	}
	in.Asset, ok = fields["asset_id"].(string)
	if !ok {
		return in, bad
	}
	return in, nil
}

func (s *server) writeProviderMapping(ctx context.Context, authorization string, in providerMappingInput) (any, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticateAdmin(ctx, tx, authorization)
	if err != nil {
		return nil, err
	}
	if _, err = accessibleRecording(ctx, tx, actor, in.Asset); err != nil {
		return nil, err
	}
	id, err := documentID()
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO provider_mappings(id,instance,external_id,asset_id,method) VALUES($1,$2,$3,$4,'manual')`, id, in.Instance, in.External, in.Asset); err != nil {
		return nil, documentWriteError(err)
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, documentWriteError(err)
	}
	return map[string]string{"id": id}, nil
}

func (s *server) serveProvenance(w http.ResponseWriter, r *http.Request) bool {
	mapping := r.URL.Path == "/api/provider-mappings"
	asset := ""
	if mapping {
		if r.Method != http.MethodPost {
			return s.rejectCoreMethod(w, r, "POST")
		}
	} else {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if len(parts) != 4 || parts[0] != "api" || parts[1] != "assets" || parts[2] == "" || parts[3] != "provenance" {
			return false
		}
		if r.Method != http.MethodGet {
			return s.rejectCoreMethod(w, r, "GET")
		}
		asset = parts[2]
	}
	var in providerMappingInput
	if mapping {
		raw, ok := readCoreJSONBody(r)
		var err error
		in, err = parseProviderMapping(raw)
		if !ok || err != nil {
			return s.rejectCoreValidation(w, r, raw, true)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	var result any
	var err error
	if mapping {
		result, err = s.writeProviderMapping(ctx, r.Header.Get("Authorization"), in)
	} else {
		result, err = s.readProvenance(ctx, r.Header.Get("Authorization"), asset)
	}
	if err != nil {
		writeCoreFailure(w, r, err, "메타데이터 출처·외부 곡 연결을 처리할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if mapping {
		w.WriteHeader(http.StatusCreated)
	}
	_ = json.NewEncoder(w).Encode(result)
	return true
}
