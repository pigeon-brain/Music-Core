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
	artistQueries int
	rows          []*playbackViewRows
	failure       error
}

func (tx *playbackViewTx) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	if tx.failure != nil {
		return nil, tx.failure
	}
	ids := args[0].([]string)
	rows := &playbackViewRows{}
	if !strings.Contains(query, "FROM file_assets") {
		return nil, errors.New("unexpected view query")
	}
	joinArtist := strings.Contains(query, "LEFT JOIN artist_indexes")
	if joinArtist {
		tx.artistQueries++
	}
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
		item := []any{asset.ID, asset.LibraryID, raw, status, "available"}
		if joinArtist {
			var rawArtist []byte
			if artist, exists := tx.artists[id]; exists {
				rawArtist, _ = json.Marshal(artist)
			}
			item = append(item, rawArtist)
		}
		rows.items = append(rows.items, item)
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
				assets[key] = playbackAsset{ID: value.ID, LibraryID: value.LibraryID, Metadata: value.Metadata, Available: value.Available}
			}
			tx := &playbackViewTx{assets: assets, artists: caseValue.ArtistValues}
			actual, err := viewPlaybackSession(context.Background(), tx, principal{User: "user", Libraries: []string{"library-a", "library-b"}}, false,
				caseValue.Row, caseValue.KnownVersion, caseValue.KnownQueueVersion, caseValue.Quality, time.Unix(0, int64(caseValue.Now*1e9)), false)
			if caseValue.Error != "" {
				if err == nil || err.Error() != caseValue.Error {
					t.Fatalf("expected %q, got %v", caseValue.Error, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if actual["track_level_preparation"] != transcodeSupported {
				t.Fatal("incorrect Go track-level preparation capability")
			}
			delete(actual, "track_level_preparation")
			if actual["output_reconnect"] != true {
				t.Fatal("Go output reconnect capability missing")
			}
			delete(actual, "output_reconnect")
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
func TestPlaybackViewLoadsArtistIndexInOneAssetQuery(t *testing.T) {
	tx := &playbackViewTx{assets: map[string]playbackAsset{}, artists: map[string]map[string]any{}}
	var entries []map[string]any
	for i := 0; i < 1001; i++ {
		id := fmt.Sprint(i)
		tx.assets[id] = playbackAsset{ID: id, Metadata: map[string]any{"title": "tag title", "artist": "tag artist"}}
		if i > 0 {
			tx.artists[id] = map[string]any{"artist": []any{"credit"}, "composer_ids": []any{}, "title": "do not overlay", "rating": 5}
		}
		entries = append(entries, map[string]any{"asset_id": id})
	}
	ctx := context.Background()
	actual, err := playbackQueryAssets(ctx, tx, principal{}, true, entries, playbackAssetOptions{artistIndex: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(tx.rows) != 1 || tx.artistQueries != 1 || len(actual) != 1001 {
		t.Fatalf("incorrect view query count: %d asset queries, %d joined artist queries, %d assets", len(tx.rows), tx.artistQueries, len(actual))
	}
	want := map[string]any{"title": "tag title", "artist": []any{"credit"}, "composer_ids": []any{}}
	if !reflect.DeepEqual(actual["1"].Metadata, want) || actual["0"].Metadata["artist"] != "tag artist" {
		t.Fatal("artist overlay changed unrelated fields or erased the raw fallback")
	}
	raw, err := playbackLoadAssets(ctx, tx, principal{}, true, entries[:2], false)
	if err != nil || tx.artistQueries != 1 || raw["1"].Metadata["artist"] != "tag artist" {
		t.Fatalf("raw asset lookup applied the artist index: %v", err)
	}
	tx.artists["1"] = nil
	if _, err := playbackQueryAssets(ctx, tx, principal{}, true, entries[:2], playbackAssetOptions{artistIndex: true}); !errors.Is(err, errPlaybackSessionUnsupported) {
		t.Fatalf("invalid index was accepted: %v", err)
	}
}
func TestPlaybackViewHydrationPermissionAndFailure(t *testing.T) {
	row := playbackNewRow("session", "user", "name", "playback", time.Unix(1000, 0))
	row["queue"] = []map[string]any{{"id": "entry", "asset_id": "asset"}}
	row["current_entry_id"] = "entry"
	for _, administrator := range []bool{false, true} {
		tx := &playbackViewTx{assets: map[string]playbackAsset{"asset": {ID: "asset", LibraryID: "private", Metadata: map[string]any{}, Available: true}}}
		_, err := viewPlaybackSession(context.Background(), tx, principal{User: "owner"}, administrator, row, nil, nil, map[string]any{}, time.Unix(1000, 0), false)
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
	_, err := viewPlaybackSession(context.Background(), missing, principal{}, true, row, nil, nil, nil, time.Unix(1000, 0), false)
	var failure *coreHTTPError
	if !errors.As(err, &failure) || failure.Status != 403 {
		t.Fatal("missing hydrated asset accepted", err)
	}
	sentinel := errors.New("isolated artist query failure")
	if _, err = viewPlaybackSession(context.Background(), &playbackViewTx{failure: sentinel}, principal{}, true, row, nil, nil, nil, time.Unix(1000, 0), false); !errors.Is(err, sentinel) {
		t.Fatal("query failure hidden", err)
	}
	row["queue"] = []map[string]any{{"id": "entry", "asset_id": "asset"}, {"id": "later", "asset_id": "restricted"}}
	for _, display := range []bool{false, true} {
		tx := &playbackViewTx{assets: map[string]playbackAsset{
			"asset":      {ID: "asset", LibraryID: "public", Metadata: map[string]any{}},
			"restricted": {ID: "restricted", LibraryID: "private", Metadata: map[string]any{}},
		}}
		_, err = viewPlaybackSession(context.Background(), tx, principal{Libraries: []string{"public"}}, false, row, nil, nil, nil, time.Unix(1000, 0), display)
		if !errors.As(err, &failure) || failure.Status != 403 {
			t.Fatal("fresh snapshot returned a queue with a restricted noncurrent song", err)
		}
	}
}

func TestPlaybackDisplayQueuePreservesOccurrencesAndOfflineMetadata(t *testing.T) {
	now := time.Unix(1000, 0)
	row := playbackNewRow("session", "user", "name", "playback", now)
	row["current_entry_id"] = "second"
	row["queue_version"] = int64(7)
	row["queue"] = []map[string]any{
		{"id": "first", "asset_id": "asset", "origin": map[string]any{"kind": "manual"}},
		{"id": "second", "asset_id": "asset", "origin": map[string]any{"kind": "autodj"}},
		{"id": "third", "asset_id": "unavailable"},
	}
	fullTags := map[string]any{"title": "Song", "duration": 42.0, "replaygain_track_gain": "-3 dB", "r128_album_gain": int64(-2048), "artist": []any{"Artist"}, "artist_ids": []any{"artist-id"}, "raw_fixture_field": strings.Repeat("x", 8192)}
	assets := map[string]playbackAsset{
		"asset":       {ID: "asset", LibraryID: "library", Metadata: fullTags, Available: true},
		"unavailable": {ID: "unavailable", LibraryID: "library", Metadata: map[string]any{"title": "Missing"}},
	}
	getView := func(known *int64, display bool) map[string]any {
		t.Helper()
		queue, err := playbackQueue(row["queue"])
		if err != nil {
			t.Fatal(err)
		}
		value, err := playbackViewData(row, queue, 1, assets, nil, now, playbackViewUnchanged(row, nil, known), display)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	full, reduced := getView(nil, false), getView(nil, true)
	fullQueue := full["queue"].([]map[string]any)
	queue := reduced["queue"].([]map[string]any)
	if len(queue) != 3 || queue[0]["id"] != "first" || queue[1]["id"] != "second" || queue[2]["id"] != "third" {
		t.Fatalf("queue order or duplicate occurrence lost: %v", queue)
	}
	if !reflect.DeepEqual(queue[1], fullQueue[1]) || !reflect.DeepEqual(reduced["current"], full["current"]) {
		t.Fatal("active occurrence lost full metadata")
	}
	track := queue[0]["track"].(playbackViewTrack)
	want := map[string]any{"title": "Song", "duration": 42.0, "replaygain_track_gain": "-3 dB", "r128_album_gain": int64(-2048), "artist": []any{"Artist"}, "artist_ids": []any{"artist-id"}}
	if !reflect.DeepEqual(track.Metadata, want) || track.LibraryID != "library" || !track.Available {
		t.Fatalf("queue or offline metadata changed: %v", track)
	}
	if !reflect.DeepEqual(queue[0]["origin"], fullQueue[0]["origin"]) || queue[2]["track"].(playbackViewTrack).Available {
		t.Fatal("origin or unavailable occurrence was lost")
	}
	known := int64(7)
	if got := getView(&known, true); got["queue"] != nil || got["queue_count"] != 3 {
		t.Fatal("unchanged queue hint did not suppress retransmission")
	}
	if _, exists := fullTags["raw_fixture_field"]; !exists {
		t.Fatal("projection modified source metadata")
	}
}

func TestPlaybackDisplayMetadataPreservesJSONValues(t *testing.T) {
	raw := []byte(`{"title":"曲 < 🎵","duration":9007199254740993,"genre":null,"artist_credits":[{"id":"a","role":"featured"}],"other":{"ignored":[1,2,3]}}`)
	metadata, err := playbackReadMetadataSubset(raw, playbackQueueDisplayFields[:])
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := tracksDecode(raw, &want); err != nil {
		t.Fatal(err)
	}
	delete(want, "other")
	playbackViewEqual(t, metadata, want)
	for _, invalid := range []string{`null`, `{"title":"valid","other":"\ud800"}`, `{"title":"valid"} {}`} {
		if _, err := playbackReadMetadataSubset([]byte(invalid), playbackQueueDisplayFields[:]); err == nil {
			t.Fatalf("invalid stored metadata was accepted: %s", invalid)
		}
	}
}

func TestPlaybackCurrentIndexedCreditsDoNotRepeatAcrossQueue(t *testing.T) {
	now := time.Unix(1000, 0)
	row := playbackNewRow("session", "user", "name", "playback", now)
	row["current_entry_id"] = "active"
	row["queue"] = []map[string]any{{"id": "duplicate", "asset_id": "asset"}, {"id": "active", "asset_id": "asset"}}
	credits := []any{
		map[string]any{"id": "person-a", "name": "Same name", "role": "primary"},
		map[string]any{"id": "person-b", "name": "Same name", "role": "lyricist"},
		map[string]any{"id": "person-c", "name": "Conductor", "role": "conductor"},
	}
	index := map[string]any{"artist": []any{"Same name"}, "artist_credits": credits}
	tx := &playbackViewTx{
		assets:  map[string]playbackAsset{"asset": {ID: "asset", Metadata: map[string]any{"title": "Song"}, Available: true}},
		artists: map[string]map[string]any{"asset": index},
	}
	metadata := func(entry any) map[string]any {
		return entry.(map[string]any)["track"].(playbackViewTrack).Metadata
	}
	for _, display := range []bool{false, true} {
		view, err := viewPlaybackSession(context.Background(), tx, principal{}, true, row, nil, nil, nil, now, display)
		if err != nil {
			t.Fatal(err)
		}
		queue := view["queue"].([]map[string]any)
		if !reflect.DeepEqual(metadata(view["current"])["artist_credits"], credits) ||
			!reflect.DeepEqual(metadata(queue[1])["artist_credits"], credits) {
			t.Fatal("current occurrence lost indexed credits")
		}
		if _, exists := metadata(queue[0])["artist_credits"]; exists {
			t.Fatal("indexed credits were repeated for a noncurrent duplicate")
		}
	}
	known := int64(1)
	index["artist_credits"] = []any{}
	view, err := viewPlaybackSession(context.Background(), tx, principal{}, true, row, nil, &known, nil, now, true)
	if err != nil {
		t.Fatal(err)
	}
	if view["queue"] != nil || !reflect.DeepEqual(metadata(view["current"])["artist_credits"], []any{}) {
		t.Fatal("same-version response did not preserve the empty current credit list")
	}
}

func BenchmarkQueueViewAssembly(b *testing.B) {
	const count = 20000
	now := time.Unix(1000, 0)
	row := playbackNewRow("session", "owner", "synthetic", "playback", now)
	entries := make([]map[string]any, count)
	assets := make(map[string]playbackAsset, count)
	for i := range entries {
		id := fmt.Sprintf("asset-%d", i)
		if i == 1 {
			id = "asset-0"
		}
		entries[i] = map[string]any{"id": fmt.Sprintf("entry-%d", i), "asset_id": id, "origin": map[string]any{"kind": "manual", "position": i, "source": map[string]any{"name": "synthetic"}}}
		assets[id] = playbackAsset{ID: id, LibraryID: "synthetic", Available: true, Metadata: map[string]any{
			"title": id, "album": "Album", "artist": []any{"Lead", "Guest"}, "artist_ids": []any{"lead-id", "guest-id"},
			"artist_credits": []any{map[string]any{"name": "Lead", "role": "primary"}, map[string]any{"name": "Guest", "role": "featured"}},
			"duration":       float64(182), "replaygain_track_gain": "-3 dB", "custom": map[string]any{"extra": []any{"first", "second"}},
		}}
	}
	row["queue"], row["current_entry_id"], row["queue_version"] = entries, entries[count/2]["id"], int64(7)
	raw, err := json.Marshal(row)
	if err != nil {
		b.Fatal(err)
	}
	decoded, err := playbackDecodeRow(raw)
	if err != nil {
		b.Fatal(err)
	}
	known := int64(7)
	for _, variant := range []struct {
		name    string
		version *int64
		display bool
	}{
		{"full", nil, false}, {"display", nil, true}, {"known", &known, true},
	} {
		b.Run(variant.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				queue, err := playbackQueue(decoded["queue"])
				if err != nil {
					b.Fatal(err)
				}
				currentAt := playbackIndex(queue, decoded["current_entry_id"])
				result, err := playbackViewData(decoded, queue, currentAt, assets, nil, now, playbackViewUnchanged(decoded, nil, variant.version), variant.display)
				if err != nil || result["queue_count"] != count {
					b.Fatalf("wrong response: %v", err)
				}
			}
		})
	}
}
