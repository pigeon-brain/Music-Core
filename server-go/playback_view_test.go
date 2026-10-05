package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed playback_view_fixture.json
var playbackViewFixture []byte

type playbackViewGolden struct {
	Name              string
	Row               map[string]any
	KnownVersion      *int64 `json:"known_version"`
	KnownQueueVersion *int64 `json:"known_queue_version"`
	Assets            map[string]struct {
		ID        string
		LibraryID string `json:"library_id"`
		Metadata  map[string]any
		Available bool
	}
	ArtistValues      map[string]map[string]any `json:"artist_values"`
	Quality, Expected map[string]any
	Now               float64
	Error             string
	LoadedAssets      []string `json:"loaded_assets"`
}
type playbackViewExactNumber string

func playbackViewNormalize(value any) any {
	switch v := value.(type) {
	case json.Number:
		r, ok := new(big.Rat).SetString(string(v))
		if ok {
			return playbackViewExactNumber(r.RatString())
		}
		return v
	case map[string]any:
		out := map[string]any{}
		for key, item := range v {
			out[key] = playbackViewNormalize(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = playbackViewNormalize(item)
		}
		return out
	default:
		return value
	}
}
func playbackViewEqual(t *testing.T, actual, expected any) {
	t.Helper()
	normalize := func(value any) any {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var decoded any
		if err = tracksDecode(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		return playbackViewNormalize(decoded)
	}
	if !reflect.DeepEqual(normalize(actual), normalize(expected)) {
		a, _ := json.Marshal(actual)
		e, _ := json.Marshal(expected)
		t.Fatalf("view differs\nactual: %s\nexpected: %s", a, e)
	}
}

type playbackViewTx struct {
	pgx.Tx
	assets        map[string]playbackAsset
	artists       map[string]map[string]any
	assetIDs      []string
	artistBatches [][]string
	rows          []*playbackViewRows
	failure       error
}

func (tx *playbackViewTx) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	if tx.failure != nil {
		return nil, tx.failure
	}
	ids := args[0].([]string)
	rows := &playbackViewRows{}
	if strings.Contains(query, "FROM file_assets") {
		tx.assetIDs = append(tx.assetIDs, ids...)
		for _, id := range ids {
			asset, ok := tx.assets[id]
			if !ok {
				continue
			}
			raw, _ := json.Marshal(asset.Metadata)
			status := "missing"
			if asset.Available {
				status = "available"
			}
			rows.items = append(rows.items, []any{asset.ID, asset.LibraryID, raw, status, "available"})
		}
	} else if strings.Contains(query, "FROM artist_indexes") {
		tx.artistBatches = append(tx.artistBatches, append([]string{}, ids...))
		for _, id := range ids {
			if artist, ok := tx.artists[id]; ok {
				raw, _ := json.Marshal(artist)
				rows.items = append(rows.items, []any{id, raw})
			}
		}
	} else {
		return nil, errors.New("unexpected view query")
	}
	tx.rows = append(tx.rows, rows)
	return rows, nil
}

type playbackViewRows struct {
	pgx.Rows
	items  [][]any
	index  int
	closed bool
	err    error
}

func (rows *playbackViewRows) Next() bool {
	if rows.index >= len(rows.items) {
		return false
	}
	rows.index++
	return true
}
func (rows *playbackViewRows) Scan(dest ...any) error {
	for i, target := range dest {
		switch v := target.(type) {
		case *string:
			*v = rows.items[rows.index-1][i].(string)
		case *[]byte:
			*v = rows.items[rows.index-1][i].([]byte)
		default:
			return errors.New("unexpected view scan")
		}
	}
	return nil
}
func (rows *playbackViewRows) Close()     { rows.closed = true }
func (rows *playbackViewRows) Err() error { return rows.err }
func TestPlaybackViewActualPython(t *testing.T) {
	var cases []playbackViewGolden
	if err := tracksDecode(playbackViewFixture, &cases); err != nil {
		t.Fatal(err)
	}
	for _, caseValue := range cases {
		t.Run(caseValue.Name, func(t *testing.T) {
			assets := map[string]playbackAsset{}
			for key, value := range caseValue.Assets {
				assets[key] = playbackAsset{value.ID, value.LibraryID, value.Metadata, value.Available}
			}
			tx := &playbackViewTx{assets: assets, artists: caseValue.ArtistValues}
			actual, err := viewPlaybackSession(context.Background(), tx, principal{User: "user", Libraries: []string{"library-a", "library-b"}}, false,
				caseValue.Row, caseValue.KnownVersion, caseValue.KnownQueueVersion, caseValue.Quality, time.Unix(0, int64(caseValue.Now*1e9)))
			if caseValue.Error != "" {
				if err == nil || err.Error() != caseValue.Error {
					t.Fatalf("expected %q, got %v", caseValue.Error, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			playbackViewEqual(t, actual, caseValue.Expected)
			unique := func(ids []string) []string {
				seen := map[string]bool{}
				for _, id := range ids {
					seen[id] = true
				}
				out := []string{}
				for id := range seen {
					out = append(out, id)
				}
				sort.Strings(out)
				return out
			}
			if !reflect.DeepEqual(unique(tx.assetIDs), unique(caseValue.LoadedAssets)) {
				t.Fatalf("wrong asset hydration scope: %v expected %v", tx.assetIDs, caseValue.LoadedAssets)
			}
			for _, rows := range tx.rows {
				if !rows.closed {
					t.Fatal("view left query rows open")
				}
			}
		})
	}
}
func TestPlaybackViewArtistBatchesAndFields(t *testing.T) {
	tx := &playbackViewTx{assets: map[string]playbackAsset{}, artists: map[string]map[string]any{}}
	for i := 0; i < 1001; i++ {
		id := fmt.Sprint(i)
		tx.assets[id] = playbackAsset{ID: id}
		tx.artists[id] = map[string]any{"artist": []any{"credit"}, "composer_ids": []any{}, "title": "do not overlay", "rating": 5}
	}
	actual, err := playbackArtistValues(context.Background(), tx, tx.assets)
	if err != nil {
		t.Fatal(err)
	}
	if len(tx.artistBatches) != 3 || len(actual) != 1001 {
		t.Fatalf("incorrect artist batching: %d batches/%d values", len(tx.artistBatches), len(actual))
	}
	for _, batch := range tx.artistBatches {
		if len(batch) > 500 {
			t.Fatal("artist batch exceeds Python limit")
		}
	}
	for _, value := range actual {
		if len(value) != 2 {
			t.Fatal("artist index copied unrelated metadata", value)
		}
	}
}
func TestPlaybackViewHydrationPermissionAndFailure(t *testing.T) {
	row := playbackNewRow("session", "user", "name", "playback", time.Unix(1000, 0))
	row["queue"] = []map[string]any{{"id": "entry", "asset_id": "asset"}}
	row["current_entry_id"] = "entry"
	for _, administrator := range []bool{false, true} {
		tx := &playbackViewTx{assets: map[string]playbackAsset{"asset": {ID: "asset", LibraryID: "private", Metadata: map[string]any{}, Available: true}}}
		_, err := viewPlaybackSession(context.Background(), tx, principal{User: "owner"}, administrator, row, nil, nil, map[string]any{}, time.Unix(1000, 0))
		if administrator {
			if err != nil {
				t.Fatal(err)
			}
		} else {
			var failure *coreHTTPError
			if !errors.As(err, &failure) || failure.Status != 403 {
				t.Fatal("owner username bypassed grant", err)
			}
		}
	}
	missing := &playbackViewTx{assets: map[string]playbackAsset{}}
	_, err := viewPlaybackSession(context.Background(), missing, principal{}, true, row, nil, nil, nil, time.Unix(1000, 0))
	var failure *coreHTTPError
	if !errors.As(err, &failure) || failure.Status != 403 {
		t.Fatal("missing hydrated asset accepted", err)
	}
	sentinel := errors.New("isolated artist query failure")
	if _, err = playbackArtistValues(context.Background(), &playbackViewTx{failure: sentinel}, map[string]playbackAsset{"asset": {ID: "asset"}}); !errors.Is(err, sentinel) {
		t.Fatal("query failure hidden", err)
	}
}
