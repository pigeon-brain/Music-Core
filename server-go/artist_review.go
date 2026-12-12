package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed artist_review.sql
var artistReviewSQL string

func queryArtistReview(ctx context.Context, tx pgx.Tx, actor principal, q artistQuery, reason string) (map[string]any, error) {
	var total int64
	var items json.RawMessage
	err := tx.QueryRow(ctx, artistReviewSQL, actor.Libraries, normalized(q.Query), q.Offset, q.Limit, reason).Scan(&total, &items)
	return map[string]any{"total": total, "items": items}, err
}

func (s *server) serveArtistReview(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/api/browse/artists/review" {
		return false
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeCoreFailure(w, r, &coreHTTPError{405, "조회만 지원합니다."}, "")
		return true
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	q, parseErr := parseArtistQuery(values)
	reason := values.Get("reason")
	if err != nil || parseErr != nil || (reason != "" && reason != "separator" && reason != "different_ids" && reason != "unresolved") {
		writeCoreFailure(w, r, &coreHTTPError{422, "검토 목록 조회 조건이 올바르지 않습니다."}, "")
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		writeCoreFailure(w, r, err, "검토 목록을 조회할 수 없습니다.")
		return true
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticateAdmin(ctx, tx, r.Header.Get("Authorization"))
	var result map[string]any
	if err == nil {
		result, err = queryArtistReview(ctx, tx, actor, q, reason)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeCoreFailure(w, r, err, "검토 목록을 조회할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
	return true
}
