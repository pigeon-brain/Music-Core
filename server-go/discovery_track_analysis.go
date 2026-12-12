package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

const (
	trackAnalysisMaxAssets = 20
	trackAnalysisMaxInput  = 4 << 10
	trackEmbeddingBytes    = 200 * 4
)

type trackAnalysisEvidence struct {
	AssetID          string `json:"asset_id"`
	State            string `json:"state"`
	RevisionVerified bool   `json:"revision_verified"`
	Reason           string `json:"reason,omitempty"`
}

type trackAnalysisResult struct {
	Provider  string                  `json:"provider"`
	Scope     string                  `json:"scope"`
	CheckedAt string                  `json:"checked_at"`
	Tracks    []trackAnalysisEvidence `json:"tracks"`
}

// Reject duplicate keys while allowing AudioMuse to include other fields.
func trackAnalysisObject(raw []byte) (map[string]json.RawMessage, error) {
	if !utf8.Valid(raw) {
		return nil, errors.New("invalid JSON encoding")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return nil, errors.New("expected a JSON object")
	}
	fields := make(map[string]json.RawMessage)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, ok := token.(string)
		if _, exists := fields[key]; !ok || exists {
			return nil, errors.New("invalid or duplicate field")
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		fields[key] = value
	}
	end, err := decoder.Token()
	if err != nil || end != json.Delim('}') || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("expected one JSON object")
	}
	return fields, nil
}

func parseTrackAnalysisIDs(raw []byte) ([]string, error) {
	fields, err := trackAnalysisObject(raw)
	var ids []string
	if err != nil || len(fields) != 1 || json.Unmarshal(fields["asset_ids"], &ids) != nil ||
		len(ids) == 0 || len(ids) > trackAnalysisMaxAssets {
		return nil, errors.New("invalid track analysis input")
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		canonical, err := tracksUUID(id)
		if err != nil || canonical != id || seen[id] {
			return nil, errors.New("invalid or duplicate asset ID")
		}
		seen[id] = true
	}
	return ids, nil
}

func trackEmbeddingDigest(value string) string {
	if len(value) != base64.StdEncoding.EncodedLen(trackEmbeddingBytes) {
		return ""
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(value)
	if err != nil || len(raw) != trackEmbeddingBytes {
		return ""
	}
	nonzero := false
	for offset := 0; offset < len(raw); offset += 4 {
		v := math.Float32frombits(binary.LittleEndian.Uint32(raw[offset:]))
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return ""
		}
		nonzero = nonzero || v != 0
	}
	if !nonzero {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func parseTrackEmbeddings(raw []byte, ids []string) (map[string]string, error) {
	fields, err := trackAnalysisObject(raw)
	var rows []json.RawMessage
	if err != nil || json.Unmarshal(fields["tracks"], &rows) != nil || rows == nil || len(rows) > len(ids) {
		return nil, errors.New("invalid provider tracks")
	}
	allowed, present := make(map[string]bool, len(ids)), make(map[string]string, len(rows))
	for _, id := range ids {
		allowed[id] = true
	}
	for _, row := range rows {
		item, err := trackAnalysisObject(row)
		var id string
		if err != nil || json.Unmarshal(item["id"], &id) != nil || !allowed[id] {
			return nil, errors.New("unexpected provider track")
		}
		if _, duplicate := present[id]; duplicate {
			return nil, errors.New("duplicate provider track")
		}
		var embedding *string
		if json.Unmarshal(item["embedding"], &embedding) != nil {
			return nil, errors.New("invalid provider vector")
		}
		present[id] = ""
		if embedding != nil {
			present[id] = trackEmbeddingDigest(*embedding)
			if present[id] == "" {
				return nil, errors.New("invalid provider vector")
			}
		}
	}
	return present, nil
}

func (p *audioMuseProvider) trackEmbeddings(parent context.Context, ids []string) (map[string]string, string) {
	ctx, cancel := context.WithTimeout(parent, analysisStatusTimeout)
	defer cancel()
	select {
	case p.trackChecks <- struct{}{}:
		defer func() { <-p.trackChecks }()
	default:
		return nil, "provider_busy"
	}
	query := url.Values{"server": {p.server}, "ids": {strings.Join(ids, ",")}, "include_embeddings": {"true"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.transport.base+"/api/sync?"+query.Encode(), nil)
	if err != nil {
		return nil, "provider_unreachable"
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Accept", "application/json")
	response, err := p.transport.client.Do(req)
	if err != nil {
		return nil, "provider_unreachable"
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, "provider_rejected"
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, analysisStatusMaxBytes+1))
	if err != nil {
		return nil, "provider_unreachable"
	}
	if len(raw) > analysisStatusMaxBytes {
		return nil, "invalid_response"
	}
	present, err := parseTrackEmbeddings(raw, ids)
	if err != nil {
		return nil, "invalid_response"
	}
	return present, ""
}

type trackAnalysisRevision struct {
	library, contentHash, size, modified, added, remoteRevision string
	sourceGeneration                                            int64
}

func (s *server) trackAnalysisSnapshot(ctx context.Context, authorization string, ids []string) (map[string]trackAnalysisRevision, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT f.id,f.library_id,f.content_hash,f.size,f.mtime_ns,f.added_at,
       COALESCE(remote.revision,''),COALESCE(source.generation,0)
  FROM file_assets f JOIN libraries l ON l.id=f.library_id
  LEFT JOIN remote_assets remote ON remote.asset_id=f.id
  LEFT JOIN remote_sources source ON source.library_id=remote.source_id
 WHERE f.id=ANY($1::varchar[]) AND f.library_id=ANY($2::varchar[])
   AND f.status='available' AND l.status NOT IN ('unavailable','not_scanned')`, ids, actor.Libraries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	snapshot := make(map[string]trackAnalysisRevision, len(ids))
	for rows.Next() {
		var id string
		var revision trackAnalysisRevision
		if err := rows.Scan(&id, &revision.library, &revision.contentHash, &revision.size, &revision.modified,
			&revision.added, &revision.remoteRevision, &revision.sourceGeneration); err != nil {
			return nil, err
		}
		snapshot[id] = revision
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(snapshot) != len(ids) {
		return nil, &coreHTTPError{404, "곡을 찾을 수 없습니다."}
	}
	return snapshot, tx.Commit(ctx)
}

func (s *server) serveTrackAnalysis(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		detail(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	reader := http.NewResponseController(w)
	_ = reader.SetReadDeadline(time.Now().Add(2 * time.Second))
	r.Body = http.MaxBytesReader(w, r.Body, trackAnalysisMaxInput)
	raw, valid := readCoreJSONBodyLimit(r, trackAnalysisMaxInput)
	if valid {
		_ = reader.SetReadDeadline(time.Time{})
	}
	ids, err := parseTrackAnalysisIDs(raw)
	if !valid || err != nil || r.URL.RawQuery != "" {
		detail(w, http.StatusUnprocessableEntity, "서버 곡 ID를 중복 없이 1개부터 20개까지 입력하세요.")
		return
	}
	authorization := r.Header.Get("Authorization")
	before, err := s.trackAnalysisSnapshot(ctx, authorization, ids)
	if err != nil {
		writeCoreFailure(w, r, err, "곡의 분석 데이터를 확인할 수 없습니다.")
		return
	}

	after := before
	var present map[string]string
	var receipts map[string]trackAnalysisReceipt
	reason := "not_configured"
	if s.discovery != nil {
		if provider, ok := s.discovery.provider.(*audioMuseProvider); ok {
			present, reason = provider.trackEmbeddings(ctx, ids)
			if reason == "" {
				receipts = provider.trackAnalysisReceipts(ctx, ids)
			}
			// Provider I/O owns no DB connection; recheck the active scope before responding.
			after, err = s.trackAnalysisSnapshot(ctx, authorization, ids)
			if err != nil {
				writeCoreFailure(w, r, err, "곡의 분석 데이터를 확인할 수 없습니다.")
				return
			}
		}
	}
	value := trackAnalysisResult{Provider: "audiomuse", Scope: "tracks", CheckedAt: playbackStamp(time.Now()),
		Tracks: make([]trackAnalysisEvidence, 0, len(ids))}
	for _, id := range ids {
		evidence := trackAnalysisEvidence{AssetID: id, State: "unconfirmed", Reason: reason}
		if before[id] != after[id] {
			evidence.Reason = "file_changed"
		} else if reason != "" {
			evidence.State = "unavailable"
		} else if present[id] != "" {
			evidence.State = "analysis_data_present"
			receipt := receipts[id]
			if receipt.Embedding == present[id] && trackReceiptDigest.MatchString(after[id].contentHash) {
				if receipt.Audio == after[id].contentHash {
					evidence.State, evidence.RevisionVerified = "current_revision", true
				} else {
					evidence.State = "previous_revision"
				}
			}
		}
		value.Tracks = append(value.Tracks, evidence)
	}
	_ = json.NewEncoder(w).Encode(value)
}
