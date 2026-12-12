package main

import (
	"context"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type coreCollection struct {
	Kind        string       `json:"kind"`
	ID          string       `json:"id"`
	Name        any          `json:"name"`
	Version     any          `json:"version"`
	Revision    string       `json:"revision"`
	Total       int          `json:"total"`
	Unavailable int          `json:"unavailable_count"`
	Items       []tracksItem `json:"items"`
	Offset      any          `json:"offset"`
	DiscNumber  int64        `json:"disc_number,omitempty"`
}

func collectionQueryInteger(raw string) (*big.Int, error) {
	// Pydantic accepts integral decimal strings in query parameters. Keep the
	// integer prefix unbounded rather than rounding it through a float64.
	if whole, fraction, found := strings.Cut(strings.TrimSpace(raw), "."); found && fraction != "" && strings.Trim(fraction, "0") == "" {
		return playlistInteger(whole)
	}
	return playlistInteger(raw)
}

func (s *server) serveCollections(w http.ResponseWriter, r *http.Request) bool {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) != 5 || parts[0] != "api" || parts[1] != "browse" || parts[2] != "collections" || parts[3] == "" || parts[4] == "" {
		return false
	}
	if r.Method != http.MethodGet {
		return s.rejectCoreMethod(w, r, "GET")
	}
	id, err := tracksUUID(parts[4])
	values, queryErr := url.ParseQuery(r.URL.RawQuery)
	if err != nil || queryErr != nil || parts[3] != "album" && parts[3] != "playlist" {
		return s.rejectCoreValidation(w, r, nil, false)
	}
	offset, err := playlistInteger("0")
	if raw, present := values["offset"]; present {
		offset, err = collectionQueryInteger(raw[len(raw)-1])
	}
	if err != nil || offset.Sign() < 0 {
		return s.rejectCoreValidation(w, r, nil, false)
	}
	limit, err := playlistInteger("100")
	if raw, present := values["limit"]; present {
		limit, err = collectionQueryInteger(raw[len(raw)-1])
	}
	if err != nil || !limit.IsInt64() || limit.Int64() < 1 || limit.Int64() > 100 {
		return s.rejectCoreValidation(w, r, nil, false)
	}
	var disc *big.Int
	if raw, present := values["disc_number"]; present {
		disc, err = collectionQueryInteger(raw[len(raw)-1])
		if err != nil || !disc.IsInt64() || disc.Sign() <= 0 || parts[3] != "album" {
			return s.rejectCoreValidation(w, r, nil, false)
		}
	}
	expected := ""
	if raw, present := values["expected_revision"]; present {
		expected = raw[len(raw)-1]
		if !offlineHash.MatchString(expected) {
			return s.rejectCoreValidation(w, r, nil, false)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		writeCoreFailure(w, r, err, "목록을 불러올 수 없습니다.")
		return true
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, r.Header.Get("Authorization"))
	var collection coreCollection
	if err == nil {
		collection, err = resolveCoreCollection(ctx, tx, actor, parts[3], id, time.Now().UTC())
	}
	if err == nil && expected != "" && expected != collection.Revision {
		err = &coreHTTPError{409, "목록이 변경됐습니다. 다시 여세요."}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeCoreFailure(w, r, err, "목록을 불러올 수 없습니다.")
		return true
	}
	if disc != nil {
		collection.DiscNumber = disc.Int64()
		items := collection.Items[:0]
		for _, item := range collection.Items {
			if playbackCollectionDisc(item.Metadata["disc_number"]).Cmp(disc) == 0 {
				items = append(items, item)
			}
		}
		collection.Items, collection.Total = items, len(items)
	}
	collection.Offset = offset
	start := len(collection.Items)
	if offset.IsInt64() && offset.Int64() < int64(start) {
		start = int(offset.Int64())
	}
	end := min(len(collection.Items), start+int(limit.Int64()))
	collection.Items = collection.Items[start:end]
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	writePlaybackJSONStatus(w, r, http.StatusOK, collection)
	return true
}
