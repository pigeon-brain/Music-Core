package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func (s *server) serveTracks(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/api/catalog/query" || r.Method != http.MethodPost {
		return false
	}
	contentType := r.Header.Get("Content-Type")
	if contentType != "" {
		kind, _, err := mime.ParseMediaType(contentType)
		if err != nil || (kind != "application/json" && !(strings.HasPrefix(kind, "application/") && strings.HasSuffix(kind, "+json"))) {
			return false
		}
	}
	// Preserve the original body for legacy validation. Large or unsupported
	// payloads use the compatibility route without retaining an unbounded body.
	original := r.Body
	raw, err := io.ReadAll(io.LimitReader(original, (1<<20)+1))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(raw), original), original}
	if err != nil || len(raw) > 1<<20 {
		return false
	}
	q, err := parseTracksQuery(raw)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		detail(w, 503, "곡 조회를 처리할 수 없습니다.")
		return true
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, r.Header.Get("Authorization"))
	if errors.Is(err, errUnauthorized) {
		detail(w, 401, "토큰이 유효하지 않거나 폐기됐습니다.")
		return true
	}
	if err != nil {
		detail(w, 503, "곡 조회를 처리할 수 없습니다.")
		return true
	}
	result, err := queryTracks(ctx, tx, actor, q)
	if errors.Is(err, errTracksForbidden) {
		detail(w, 403, err.Error())
		return true
	}
	if errors.Is(err, errTracksReleaseCycle) {
		return false
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		detail(w, 503, "곡 조회를 처리할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Music-Core-Catalog", "go-postgresql")
	_, _ = w.Write(result)
	return true
}
