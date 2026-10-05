package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

type playbackSessionSummary struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version int64  `json:"version"`
}

var errPlaybackSessionUnsupported = errors.New("unsupported stored playback queue")

var playbackCompressors = sync.Pool{New: func() any {
	writer, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	return writer
}}

// Python authorize_queue checks every distinct physical asset, even for a
// compact response. A missing asset or withdrawn library hides this session.
// Administrator credentials bypass library scope, never session ownership.
// No output lease, quality context, recovery or event publication changes here.
const playbackSessionListSQL = `SELECT p.id,p.name,p.version,
 COALESCE(json_typeof(p.queue)='array',false) AND checked.valid, checked.accessible
 FROM playback_sessions p
 CROSS JOIN LATERAL (
  WITH entries AS MATERIALIZED (
   SELECT entry->>'asset_id' AS asset_id,
          json_typeof(entry)='object' AND COALESCE(json_typeof(entry->'asset_id')='string',false) AS valid
   FROM json_array_elements(CASE WHEN json_typeof(p.queue)='array' THEN p.queue ELSE '[]'::json END) entry
  )
  SELECT (SELECT COALESCE(bool_and(valid),true) FROM entries) AS valid,
         NOT EXISTS (
          SELECT 1 FROM (SELECT DISTINCT asset_id FROM entries) ids
          LEFT JOIN file_assets f ON f.id=ids.asset_id
          WHERE f.id IS NULL OR (NOT $2 AND NOT COALESCE(f.library_id=ANY($3::varchar[]),false))
         ) AS accessible
 ) checked
 WHERE p.owner_id=$1 ORDER BY p.name`

func queryPlaybackSessions(ctx context.Context, tx pgx.Tx, actor principal, administrator bool) ([]playbackSessionSummary, error) {
	rows, err := tx.Query(ctx, playbackSessionListSQL, actor.User, administrator, actor.Libraries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []playbackSessionSummary{}
	for rows.Next() {
		var item playbackSessionSummary
		var valid, accessible bool
		if err := rows.Scan(&item.ID, &item.Name, &item.Version, &valid, &accessible); err != nil {
			return nil, err
		}
		// Legacy malformed DB JSON can raise errors in Python. Do not quietly
		// turn those rows into an apparently successful, shorter session list.
		if !valid {
			return nil, errPlaybackSessionUnsupported
		}
		if accessible {
			result = append(result, item)
		}
	}
	return result, rows.Err()
}

func (s *server) servePlaybackSessions(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet || r.URL.Path != "/api/playback/sessions" {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		writeCoreFailure(w, r, err, "재생 세션 목록을 조회할 수 없습니다.")
		return true
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, r.Header.Get("Authorization"))
	var result []playbackSessionSummary
	if err == nil {
		administrator := actor.Digest == hex.EncodeToString(s.adminDigest[:])
		result, err = queryPlaybackSessions(ctx, tx, actor, administrator)
	}
	if errors.Is(err, errPlaybackSessionUnsupported) {
		return false
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeCoreFailure(w, r, err, "재생 세션 목록을 조회할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Music-Core-Playback-Sessions", "go-postgresql")
	writePlaybackJSON(w, r, result)
	return true
}

// Match PlaybackCompression's 2048-byte threshold and fast gzip level. Only
// finite playback JSON reaches this writer; media and SSE stay unbuffered.
func writePlaybackJSON(w http.ResponseWriter, r *http.Request, value any) {
	writePlaybackJSONStatus(w, r, http.StatusOK, value)
}

func writePlaybackJSONStatus(w http.ResponseWriter, r *http.Request, status int, value any) {
	var raw bytes.Buffer
	encoder := json.NewEncoder(&raw)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		writeCoreFailure(w, r, err, "재생 상태를 반환할 수 없습니다.")
		return
	}
	body := bytes.TrimSuffix(raw.Bytes(), []byte("\n"))
	if len(body) >= 2048 {
		w.Header().Add("Vary", "Accept-Encoding")
	}
	if len(body) >= 2048 && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		var compressed bytes.Buffer
		writer := playbackCompressors.Get().(*gzip.Writer)
		writer.Reset(&compressed)
		_, _ = writer.Write(body)
		_ = writer.Close()
		writer.Reset(io.Discard)
		playbackCompressors.Put(writer)
		body = compressed.Bytes()
		w.Header().Set("Content-Encoding", "gzip")
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
