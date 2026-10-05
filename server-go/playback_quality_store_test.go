package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed playback_quality_store_fixture.json
var playbackQualityStoreFixture []byte

type playbackQualityStoredFixture struct {
	Owner, Profile string
	Version        int64
	Preferences    map[string]any
}
type playbackQualityDecisionFixture struct {
	Name    string
	At      float64
	Recover bool
	Row     map[string]any
	Asset   struct {
		ID, Size    string
		ContentHash *string `json:"content_hash"`
		Tags        map[string]any
	}
	Context, Stream, Expected, Runtime, View map[string]any
	RequiresProbe                            bool    `json:"requires_probe"`
	ProbeBitrate                             float64 `json:"probe_bitrate"`
	ErrorStatus                              int     `json:"error_status"`
	ErrorDetail                              string  `json:"error_detail"`
}
type playbackQualityStoreGolden struct {
	CRUD []struct {
		Name, Method, Owner, Profile string
		ExpectedVersion              int64 `json:"expected_version"`
		Preferences, Expected        map[string]any
		Stored                       []playbackQualityStoredFixture
		ErrorStatus                  int    `json:"error_status"`
		ErrorDetail                  string `json:"error_detail"`
	}
	Decisions struct {
		Stored []playbackQualityStoredFixture
		Steps  []playbackQualityDecisionFixture
	}
}

func playbackQualityStoreFixtures(t *testing.T) playbackQualityStoreGolden {
	t.Helper()
	var result playbackQualityStoreGolden
	decoder := json.NewDecoder(bytes.NewReader(playbackQualityStoreFixture))
	decoder.UseNumber()
	if err := decoder.Decode(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

type playbackQualityStoreRow func(...any) error

func (row playbackQualityStoreRow) Scan(dest ...any) error { return row(dest...) }

type playbackQualityStoreTx struct {
	pgx.Tx
	stored             []playbackQualityStoredFixture
	size               string
	contentHash        *string
	owner, profile, id string
	err                error
}

func (tx *playbackQualityStoreTx) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	return playbackQualityStoreRow(func(dest ...any) error {
		if tx.err != nil {
			return tx.err
		}
		if strings.Contains(query, "FROM stream_preferences") {
			tx.owner, tx.profile = args[0].(string), args[1].(string)
			for _, row := range tx.stored {
				if row.Owner == tx.owner && row.Profile == tx.profile {
					*dest[0].(*int64) = row.Version
					*dest[1].(*[]byte), _ = json.Marshal(row.Preferences)
					return nil
				}
			}
			return pgx.ErrNoRows
		}
		if strings.Contains(query, "FROM file_assets") {
			tx.id = args[0].(string)
			*dest[0].(*string) = tx.size
			*dest[1].(**string) = tx.contentHash
			return nil
		}
		return errors.New("unexpected quality fixture query")
	})
}

func playbackQualityStoreAssertFailure(t *testing.T, err error, status int, detail string) {
	t.Helper()
	var failure *coreHTTPError
	if !errors.As(err, &failure) || failure.Status != status || failure.Message != detail {
		t.Fatalf("expected quality status %d, got %T", status, err)
	}
}

func playbackQualityStoreDecisionSteps(t *testing.T, ctx context.Context, fixture playbackQualityStoreGolden, tx pgx.Tx, prepare func(*testing.T, playbackQualityDecisionFixture) playbackAsset, ownerMap map[string]string) {
	t.Helper()
	runtime := &playbackQualityRuntime{}
	native, probe := 0, 0
	for _, item := range fixture.Decisions.Steps {
		t.Run(item.Name, func(t *testing.T) {
			if item.Recover {
				runtime = &playbackQualityRuntime{}
			}
			row := playbackQualityMap(item.Row)
			if owner, ok := ownerMap[row["owner_id"].(string)]; ok {
				row["owner_id"] = owner
			}
			now := time.Unix(0, int64(item.At*1e9))
			if item.Stream != nil {
				runtime.remember(row["id"].(string), playbackInteger(row["output_generation"]), row["playback_id"].(string), nil, item.Stream, now)
			}
			asset := prepare(t, item)
			if item.RequiresProbe {
				_, err := runtime.bitrates.load(ctx, playbackBitrateKey{asset.ID, *item.Asset.ContentHash}, func(context.Context) (float64, error) { return item.ProbeBitrate, nil })
				if err != nil {
					t.Fatal(err)
				}
			}
			actual, err := decisionPlaybackQuality(ctx, tx, row, asset, item.Context, runtime, now)
			if item.RequiresProbe {
				probe++
			}
			native++
			if item.ErrorStatus != 0 {
				playbackQualityStoreAssertFailure(t, err, item.ErrorStatus, item.ErrorDetail)
			} else {
				if err != nil {
					t.Fatal(err)
				}
				qualityEqual(t, actual, item.Expected)
			}
			remembered := runtime.runtime(row["id"].(string), playbackInteger(row["output_generation"]), row["playback_id"].(string), now)
			qualityEqual(t, remembered, item.Runtime)
			var output *string
			if value, ok := row["output_id"].(string); ok {
				output = &value
			}
			view, err := playbackQualityView(ctx, tx, row["owner_id"].(string), output, remembered)
			if err != nil {
				t.Fatal(err)
			}
			qualityEqual(t, view, item.View)
		})
	}
	t.Logf("actual Python quality service: %d native decisions, %d codec cache decisions, %d runtime/views", native, probe, len(fixture.Decisions.Steps))
}

func TestPlaybackQualityStorePythonDecisions(t *testing.T) {
	fixture := playbackQualityStoreFixtures(t)
	tx := &playbackQualityStoreTx{stored: fixture.Decisions.Stored}
	playbackQualityStoreDecisionSteps(t, context.Background(), fixture, tx, func(t *testing.T, item playbackQualityDecisionFixture) playbackAsset {
		tx.size, tx.contentHash = item.Asset.Size, item.Asset.ContentHash
		return playbackAsset{ID: item.Asset.ID, Metadata: item.Asset.Tags, Available: true}
	}, nil)
	for _, row := range fixture.Decisions.Stored {
		value, err := readPlaybackPreferences(context.Background(), tx, row.Owner, row.Profile)
		if err != nil || value["version"] != row.Version || tx.owner != row.Owner || tx.profile != row.Profile {
			t.Fatal("stored preference owner/profile mismatch")
		}
	}
	defaults, err := readPlaybackPreferences(context.Background(), tx, "unrelated-owner", fixture.Decisions.Stored[0].Profile)
	if err != nil {
		t.Fatal(err)
	}
	qualityEqual(t, defaults, map[string]any{"version": 0, "preferences": playbackQualityPreferencesMap(playbackQualityDefaults())})
}

func TestPlaybackQualityStoreInvalidState(t *testing.T) {
	fixture := playbackQualityStoreFixtures(t)
	item := fixture.Decisions.Steps[0]
	tx := &playbackQualityStoreTx{stored: []playbackQualityStoredFixture{{Owner: item.Row["owner_id"].(string), Profile: item.Row["output_id"].(string), Version: 1, Preferences: map[string]any{"unknown": true}}}}
	asset := playbackAsset{ID: item.Asset.ID, Metadata: item.Asset.Tags}
	if _, err := decisionPlaybackQuality(context.Background(), tx, item.Row, asset, nil, &playbackQualityRuntime{}, time.Unix(1000, 0)); err == nil {
		t.Fatal("legacy mode must still reject corrupt stored preferences")
	}
	tx.stored = nil
	runtime := &playbackQualityRuntime{}
	if _, err := decisionPlaybackQuality(context.Background(), tx, item.Row, asset, map[string]any{"profile_id": "invalid"}, runtime, time.Unix(1000, 0)); err == nil || len(runtime.outputs) != 0 {
		t.Fatal("invalid explicit context changed runtime")
	}
	tx.err = errors.New("synthetic storage failure")
	if _, err := readPlaybackPreferences(context.Background(), tx, "owner", "profile"); !errors.Is(err, tx.err) {
		t.Fatal("storage failure became default preferences")
	}
}

func TestPlaybackQualityStorePostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_PLAYBACK_QUALITY_TEST_DSN")
	if dsn == "" {
		t.Skip("disposable PostgreSQL quality fixture requires MUSIC_GO_PLAYBACK_QUALITY_TEST_DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("quality fixtures require a musiccore_go_probe_ disposable database")
	}
	cfg.MaxConns = 10
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("quality fixture pool failed")
	}
	defer pool.Close()
	identity := func() string {
		id, err := documentID()
		if err != nil {
			t.Fatal("quality fixture identity failed")
		}
		return id
	}
	fixture := playbackQualityStoreFixtures(t)
	owners, tokens := map[string]string{}, map[string]string{}
	tokenIDs := []string{}
	assetID := identity()
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		for _, owner := range owners {
			_, _ = pool.Exec(cleanup, `DELETE FROM stream_preferences WHERE owner_id=$1`, owner)
		}
		_, _ = pool.Exec(cleanup, `DELETE FROM api_tokens WHERE id=ANY($1::varchar[])`, tokenIDs)
		_, _ = pool.Exec(cleanup, `DELETE FROM file_assets WHERE id=$1`, assetID)
	}()
	for _, item := range fixture.CRUD {
		if _, exists := owners[item.Owner]; exists {
			continue
		}
		owner, tokenID, token := "synthetic-go-quality-"+identity(), identity(), "synthetic-quality-token-"+identity()
		owners[item.Owner], tokens[item.Owner] = owner, "Bearer "+token
		tokenIDs = append(tokenIDs, tokenID)
		digest := sha256.Sum256([]byte(token))
		if _, err = pool.Exec(ctx, `INSERT INTO api_tokens(id,user_id,digest,library_ids,revoked) VALUES($1,$2,$3,'["synthetic-library-grant"]'::json,false)`, tokenID, owner, hex.EncodeToString(digest[:])); err != nil {
			t.Fatal("quality fixture token insertion failed")
		}
	}
	upstream, _ := url.Parse("http://127.0.0.1:1")
	s := newServer(pool, "synthetic-quality-administrator", upstream)
	read := func(t *testing.T, owner, profile string) map[string]any {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		actor, err := s.authenticate(ctx, tx, tokens[owner])
		if err != nil || actor.User != owners[owner] {
			t.Fatal("quality fixture authentication failed")
		}
		result, err := readPlaybackPreferences(ctx, tx, actor.User, profile)
		if err != nil {
			t.Fatal("quality fixture preference read failed")
		}
		return result
	}
	for _, item := range fixture.CRUD {
		t.Run("Python route "+item.Name, func(t *testing.T) {
			var actual map[string]any
			var err error
			if item.Method == "get" {
				actual = read(t, item.Owner, item.Profile)
			} else {
				actual, err = s.savePlaybackPreferences(ctx, tokens[item.Owner], item.Profile, item.ExpectedVersion, item.Preferences)
			}
			if item.ErrorStatus != 0 {
				playbackQualityStoreAssertFailure(t, err, item.ErrorStatus, item.ErrorDetail)
			} else {
				if err != nil {
					t.Fatalf("quality save failed: %T", err)
				}
				qualityEqual(t, actual, item.Expected)
			}
			count := 0
			for original, owner := range owners {
				var owned int
				if err = pool.QueryRow(ctx, `SELECT count(*) FROM stream_preferences WHERE owner_id=$1`, owner).Scan(&owned); err != nil {
					t.Fatal("quality fixture row count failed")
				}
				count += owned
				for _, stored := range item.Stored {
					if stored.Owner == original {
						qualityEqual(t, read(t, original, stored.Profile), map[string]any{"version": stored.Version, "preferences": stored.Preferences})
					}
				}
			}
			if count != len(item.Stored) {
				t.Fatal("failed CAS left unexpected rows")
			}
		})
	}

	// Use a synthetic indexed asset while preserving all schema constraints.
	var raw []byte
	if err = pool.QueryRow(ctx, `SELECT row_to_json(f) FROM file_assets f LIMIT 1`).Scan(&raw); err != nil {
		t.Fatal("quality fixture needs one indexed asset template")
	}
	var template map[string]any
	if err = tracksDecode(raw, &template); err != nil {
		t.Fatal("quality fixture template decode failed")
	}
	template["id"], template["relative_path"], template["catalog_duplicate"] = assetID, "synthetic-quality/"+assetID+".flac", true
	raw, _ = json.Marshal(template)
	if _, err = pool.Exec(ctx, `INSERT INTO file_assets SELECT (json_populate_record(NULL::file_assets,$1::json)).*`, json.RawMessage(raw)); err != nil {
		t.Fatal("quality fixture asset insertion failed")
	}
	for _, owner := range owners {
		if _, err = pool.Exec(ctx, `DELETE FROM stream_preferences WHERE owner_id=$1`, owner); err != nil {
			t.Fatal(err)
		}
	}
	for _, stored := range fixture.Decisions.Stored {
		raw, _ := json.Marshal(stored.Preferences)
		if _, err = pool.Exec(ctx, `INSERT INTO stream_preferences(owner_id,profile_id,version,preferences) VALUES($1,$2,$3,$4)`, owners[stored.Owner], stored.Profile, stored.Version, json.RawMessage(raw)); err != nil {
			t.Fatal("quality decision preference seed failed")
		}
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	playbackQualityStoreDecisionSteps(t, ctx, fixture, tx, func(t *testing.T, item playbackQualityDecisionFixture) playbackAsset {
		hash := ""
		if item.Asset.ContentHash != nil {
			hash = *item.Asset.ContentHash
		}
		if _, err := tx.Exec(ctx, `UPDATE file_assets SET size=$2,content_hash=$3 WHERE id=$1`, assetID, item.Asset.Size, hash); err != nil {
			t.Fatal("quality fixture asset update failed")
		}
		return playbackAsset{ID: assetID, Metadata: item.Asset.Tags, Available: true}
	}, owners)
	_ = tx.Rollback(ctx)

	ownerKey, profile := fixture.CRUD[0].Owner, fixture.CRUD[0].Profile
	if _, err = pool.Exec(ctx, `UPDATE api_tokens SET library_ids='[]'::json WHERE user_id=$1`, owners[ownerKey]); err != nil {
		t.Fatal(err)
	}
	// Stream settings belong to the user, so an empty music grant still permits
	// their own settings. Token revocation must be re-read on the next write.
	if result, err := s.savePlaybackPreferences(ctx, tokens[ownerKey], profile, 7, map[string]any{"mode": "original"}); err != nil || result["version"] != int64(8) {
		t.Fatal("changed library grants incorrectly revoked own preferences")
	}
	if _, err = pool.Exec(ctx, `UPDATE api_tokens SET revoked=true WHERE user_id=$1`, owners[ownerKey]); err != nil {
		t.Fatal(err)
	}
	if _, err = s.savePlaybackPreferences(ctx, tokens[ownerKey], profile, 8, map[string]any{}); !errors.Is(err, errUnauthorized) {
		t.Fatal("revoked token changed preferences")
	}
	var version int64
	if err = pool.QueryRow(ctx, `SELECT version FROM stream_preferences WHERE owner_id=$1 AND profile_id=$2`, owners[ownerKey], profile).Scan(&version); err != nil || version != 8 {
		t.Fatal("revoked write changed saved version")
	}
	if _, err = pool.Exec(ctx, `UPDATE api_tokens SET revoked=false WHERE user_id=$1`, owners[ownerKey]); err != nil {
		t.Fatal(err)
	}
	parallelProfile := identity()
	for expected := int64(0); expected < 2; expected++ {
		var workers sync.WaitGroup
		results := make(chan error, 8)
		for i := 0; i < 8; i++ {
			workers.Add(1)
			go func() {
				defer workers.Done()
				_, err := s.savePlaybackPreferences(ctx, tokens[ownerKey], parallelProfile, expected, map[string]any{"mode": "original"})
				results <- err
			}()
		}
		workers.Wait()
		close(results)
		successes := 0
		for err := range results {
			if err == nil {
				successes++
			} else {
				playbackQualityStoreAssertFailure(t, err, 409, "전송 설정이 변경됐습니다. 다시 불러오세요.")
			}
		}
		if successes != 1 || read(t, ownerKey, parallelProfile)["version"] != expected+1 {
			t.Fatal("parallel quality CAS did not select exactly one writer")
		}
	}
	t.Logf("PostgreSQL actual Python CRUD=%d decision/runtime steps=%d plus grant/revocation and 16 concurrent CAS writes", len(fixture.CRUD), len(fixture.Decisions.Steps))
}
