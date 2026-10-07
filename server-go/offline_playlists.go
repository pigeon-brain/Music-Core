package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type offlinePlaylistInput struct {
	User, Operation string
	Version         *big.Int
	Definition      playlistInput
	Origin          map[string]any
}

func parseOfflinePlaylistInput(raw []byte) (offlinePlaylistInput, error) {
	var in offlinePlaylistInput
	var fields map[string]any
	invalid := errors.New("invalid offline playlist")
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
		return in, invalid
	}
	allowed := map[string]bool{"operation_id": true, "user_id": true, "expected_version": true, "name": true, "entries": true, "kind": true, "rule": true, "sort_by": true, "limit": true, "origin": true}
	for key := range fields {
		if !allowed[key] {
			return in, invalid
		}
	}
	operation, ok := fields["operation_id"].(string)
	var err error
	if !ok {
		return in, invalid
	}
	if in.Operation, err = tracksUUID(operation); err != nil {
		return in, invalid
	}
	in.User, ok = fields["user_id"].(string)
	if !ok || utf8.RuneCountInString(in.User) < 1 || utf8.RuneCountInString(in.User) > 100 {
		return in, invalid
	}
	in.Version, err = playlistInteger(fields["expected_version"])
	if err != nil || in.Version.Sign() < 0 {
		return in, invalid
	}
	delete(fields, "operation_id")
	delete(fields, "user_id")
	delete(fields, "expected_version")
	if value := fields["origin"]; value != nil {
		origin, ok := value.(map[string]any)
		if !ok || len(origin) != 4 {
			return in, invalid
		}
		for key := range origin {
			if key != "source_id" && key != "external_id" && key != "preview_revision" && key != "skip_unmatched" {
				return in, invalid
			}
		}
		source, ok := origin["source_id"].(string)
		if !ok {
			return in, invalid
		}
		source, err = tracksUUID(source)
		if err != nil {
			return in, invalid
		}
		external, ok := origin["external_id"].(string)
		if !ok || utf8.RuneCountInString(external) < 1 || utf8.RuneCountInString(external) > 500 {
			return in, invalid
		}
		revision, ok := origin["preview_revision"].(string)
		if !ok || len(revision) != 64 {
			return in, invalid
		}
		for _, c := range revision {
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return in, invalid
			}
		}
		skip, err := tracksBool(origin["skip_unmatched"])
		if err != nil {
			return in, invalid
		}
		in.Origin = map[string]any{"source_id": source, "external_id": external, "preview_revision": revision, "skip_unmatched": skip}
	}
	delete(fields, "origin")
	if _, exists := fields["kind"]; !exists {
		fields["kind"] = "STATIC"
	}
	if fields["kind"] == "STATIC" {
		if fields["rule"] != nil || fields["sort_by"] != nil || fields["limit"] != nil {
			return in, invalid
		}
	} else {
		if fields["sort_by"] == nil {
			fields["sort_by"] = "title"
		}
		if fields["limit"] == nil {
			fields["limit"] = json.Number("500")
		}
	}
	for _, key := range []string{"sort_by", "limit"} {
		if fields[key] == nil {
			delete(fields, key)
		}
	}
	if values, exists := fields["entries"]; exists {
		entries, ok := values.([]any)
		if !ok || len(entries) > 5000 {
			return in, invalid
		}
		for i, v := range entries {
			id, ok := v.(string)
			if !ok {
				return in, invalid
			}
			id, err = tracksUUID(id)
			if err != nil {
				return in, invalid
			}
			entries[i] = id
		}
	}
	normalized, err := json.Marshal(fields)
	if err != nil {
		return in, invalid
	}
	in.Definition, err = parsePlaylistInput(normalized)
	if err != nil || in.Definition.Name == "" {
		return in, invalid
	}
	return in, nil
}

func offlinePlaylistDigest(id string, in offlinePlaylistInput) (string, error) {
	entries := make([]any, len(in.Definition.Entries))
	for i, v := range in.Definition.Entries {
		entries[i] = v
	}
	payload := map[string]any{"playlist_id": id, "operation_id": in.Operation, "user_id": in.User, "expected_version": json.Number(in.Version.String()), "name": in.Definition.Name, "entries": entries}
	if in.Definition.Kind == "SMART" {
		payload["kind"] = "SMART"
		payload["rule"] = in.Definition.Rule
		payload["sort_by"] = in.Definition.SortBy
		payload["limit"] = int64(in.Definition.Limit)
	}
	if in.Origin != nil {
		payload["origin"] = in.Origin
	}
	raw, err := pythonCompactJSON(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]), nil
}

// Source imports and durable device drafts share the same immutable receipt.
func commitOfflinePlaylist(ctx context.Context, tx pgx.Tx, actor principal, id string, in offlinePlaylistInput) (any, error) {
	if actor.User != in.User {
		return nil, &coreHTTPError{403, "편집본의 계정과 현재 계정이 다릅니다."}
	}
	if err := playlistReferences(ctx, tx, actor, in.Definition.Entries); err != nil {
		return nil, err
	}
	hash, err := offlinePlaylistDigest(id, in)
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(714260103,hashtext($1))`, actor.User+"\x1f"+in.Operation); err != nil {
		return nil, err
	}
	old, stored, err := sourcePlaylistReceipt(ctx, tx, actor.User, in.Operation)
	if err != nil {
		return nil, err
	}
	if old != nil {
		if hash != stored {
			return nil, &coreHTTPError{409, "같은 목록 변경 ID의 내용이 다릅니다."}
		}
		return old, nil
	}
	item, err := scanPlaylist(tx.QueryRow(ctx, `SELECT `+playlistColumns+` FROM playlists WHERE id=$1`, id))
	if err != nil {
		return nil, err
	}
	if item != nil && item.User != actor.User {
		return nil, playlistMissing()
	}
	conflict := &coreHTTPError{409, "Core 목록이 변경되거나 삭제됐습니다. 내용을 비교한 뒤 선택하세요."}
	if !in.Version.IsInt64() {
		return nil, conflict
	}
	entries, err := json.Marshal(in.Definition.Entries)
	if err != nil {
		return nil, err
	}
	rule, err := json.Marshal(in.Definition.Rule)
	if err != nil {
		return nil, err
	}
	if in.Version.Sign() == 0 {
		if item != nil {
			return nil, conflict
		}
		_, err = tx.Exec(ctx, `INSERT INTO playlists(id,owner_id,name,kind,rule,entries,sort_by,"limit",version) VALUES($1,$2,$3,$4,$5,$6,$7,$8,1)`, id, actor.User, in.Definition.Name, in.Definition.Kind, rule, entries, in.Definition.SortBy, in.Definition.Limit)
	} else {
		changed, e := tx.Exec(ctx, `UPDATE playlists SET name=$3,entries=$4,rule=CASE WHEN kind='SMART' THEN $5::json ELSE rule END,sort_by=CASE WHEN kind='SMART' THEN $6 ELSE sort_by END,"limit"=CASE WHEN kind='SMART' THEN $7 ELSE "limit" END,version=version+1 WHERE id=$1 AND owner_id=$2 AND kind=$8 AND version=$9`, id, actor.User, in.Definition.Name, entries, rule, in.Definition.SortBy, in.Definition.Limit, in.Definition.Kind, in.Version.Int64())
		err = e
		if err == nil && changed.RowsAffected() != 1 {
			return nil, conflict
		}
	}
	if err != nil {
		return nil, documentWriteError(err)
	}
	saved, err := scanPlaylist(tx.QueryRow(ctx, `SELECT `+playlistColumns+` FROM playlists WHERE id=$1`, id))
	if err != nil {
		return nil, err
	}
	if saved == nil {
		return nil, playlistMissing()
	}
	result, err := json.Marshal(saved.playlistDocument)
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO playlist_receipts(user_id,operation_id,request_hash,result,created_at) VALUES($1,$2,$3,$4,$5)`, actor.User, in.Operation, hash, result, playbackStamp(time.Now())); err != nil {
		return nil, documentWriteError(err)
	}
	return saved.playlistDocument, nil
}

func (s *server) offlinePlaylistRequest(ctx context.Context, authorization, id string, in offlinePlaylistInput) (any, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return nil, err
	}
	result, err := commitOfflinePlaylist(ctx, tx, actor, id, in)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, documentWriteError(err)
	}
	return result, nil
}

func (s *server) serveOfflinePlaylists(w http.ResponseWriter, r *http.Request) bool {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) != 5 || parts[0] != "api" || parts[1] != "offline" || parts[2] != "playlists" || parts[3] == "" || parts[4] != "commit" {
		return false
	}
	if r.Method != http.MethodPost {
		return s.rejectCoreMethod(w, r, "POST")
	}
	raw, ok := readCoreJSONBody(r)
	in, err := parseOfflinePlaylistInput(raw)
	if !ok || err != nil {
		return s.rejectCoreValidation(w, r, raw, false)
	}
	id, err := tracksUUID(parts[3])
	if err != nil {
		return s.rejectCoreValidation(w, r, raw, false)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	result, err := s.offlinePlaylistRequest(ctx, r.Header.Get("Authorization"), id, in)
	if err != nil {
		writeCoreFailure(w, r, err, "목록 편집본을 저장할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
	return true
}
