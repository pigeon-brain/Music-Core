package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed playback_quality_fixture.json
var playbackQualityFixture []byte

type qualityGolden struct {
	ServiceDecisions []struct {
		Asset       playbackQualityAsset
		Preferences playbackQualityPreferences
		Context     *playbackQualityContext
		Expected    map[string]any
	} `json:"service_decisions"`
	Preferences []struct {
		Input    json.RawMessage
		Expected map[string]any
		Invalid  bool
	}
	Decisions []struct {
		Name        string
		Asset       playbackQualityAsset
		Preferences playbackQualityPreferences
		Context     *playbackQualityContext
		Override    float64
		Expected    map[string]any
		ErrorStatus int    `json:"error_status"`
		ErrorDetail string `json:"error_detail"`
	}
	Runtime []struct {
		Session                   string
		Generation                int64
		Playback                  string
		At                        float64
		Read                      bool
		Context, Stream, Expected map[string]any
	}
	Views []struct {
		Name, Owner       string
		Output            *string
		Runtime, Expected map[string]any
		Stored            *struct {
			Version     int64
			Preferences json.RawMessage
		}
		QueriedProfile string `json:"queried_profile"`
	}
}

func TestPlaybackQualityPythonServiceDecisions(t *testing.T) {
	for _, caseValue := range qualityFixtures(t).ServiceDecisions {
		actual, err := playbackQualityDecision(caseValue.Asset, caseValue.Preferences, caseValue.Context, 0)
		if err != nil {
			t.Fatal(err)
		}
		qualityEqual(t, actual, caseValue.Expected)
	}
}

func TestPlaybackQualityPythonStoredPreferences(t *testing.T) {
	for _, caseValue := range qualityFixtures(t).Preferences {
		actual, err := playbackQualityDecodePreferences(caseValue.Input)
		if caseValue.Invalid {
			if err == nil {
				t.Fatal("invalid stored preferences accepted", string(caseValue.Input))
			}
			continue
		}
		if err != nil {
			t.Fatal(err, string(caseValue.Input))
		}
		qualityEqual(t, playbackQualityPreferencesMap(actual), caseValue.Expected)
	}
}
func qualityFixtures(t *testing.T) qualityGolden {
	t.Helper()
	var fixture qualityGolden
	if err := json.Unmarshal(playbackQualityFixture, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}
func qualityJSON(t *testing.T, value any) any {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded any
	if err = json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}
func qualityEqual(t *testing.T, actual, expected any) {
	t.Helper()
	if !reflect.DeepEqual(qualityJSON(t, actual), qualityJSON(t, expected)) {
		t.Fatalf("quality contract differs\nactual: %#v\nexpected: %#v", actual, expected)
	}
}
func TestPlaybackQualityPythonDecisions(t *testing.T) {
	for _, caseValue := range qualityFixtures(t).Decisions {
		t.Run(caseValue.Name, func(t *testing.T) {
			actual, err := playbackQualityDecide(caseValue.Asset, caseValue.Preferences, caseValue.Context, caseValue.Override)
			if caseValue.ErrorStatus != 0 {
				var failure *coreHTTPError
				if !errors.As(err, &failure) || failure.Status != caseValue.ErrorStatus || failure.Message != caseValue.ErrorDetail {
					t.Fatalf("expected %d %s; got %v", caseValue.ErrorStatus, caseValue.ErrorDetail, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			qualityEqual(t, actual, caseValue.Expected)
		})
	}
}
func TestPlaybackQualityPythonRuntime(t *testing.T) {
	var runtime playbackQualityRuntime
	for _, step := range qualityFixtures(t).Runtime {
		now := time.Unix(0, int64(step.At*1e9))
		if !step.Read {
			runtime.remember(step.Session, step.Generation, step.Playback, step.Context, step.Stream, now)
		}
		actual := runtime.runtime(step.Session, step.Generation, step.Playback, now)
		qualityEqual(t, actual, step.Expected)
	}
	if len(runtime.outputs) != 1 {
		t.Fatalf("expired runtime entries retained after remember: %d", len(runtime.outputs))
	}
}

type qualityViewTx struct {
	pgx.Tx
	owner, profile string
	version        int64
	prefs          []byte
	err            error
}

func (tx *qualityViewTx) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	tx.owner = args[0].(string)
	tx.profile = args[1].(string)
	return qualityViewRow{tx}
}

type qualityViewRow struct{ tx *qualityViewTx }

func (row qualityViewRow) Scan(dest ...any) error {
	if row.tx.err != nil {
		return row.tx.err
	}
	*dest[0].(*int64) = row.tx.version
	*dest[1].(*[]byte) = row.tx.prefs
	return nil
}
func TestPlaybackQualityPythonViews(t *testing.T) {
	for _, caseValue := range qualityFixtures(t).Views {
		t.Run(caseValue.Name, func(t *testing.T) {
			tx := &qualityViewTx{}
			if caseValue.Stored == nil {
				tx.err = pgx.ErrNoRows
			} else {
				tx.version = caseValue.Stored.Version
				tx.prefs = caseValue.Stored.Preferences
			}
			actual, err := playbackQualityView(context.Background(), tx, caseValue.Owner, caseValue.Output, caseValue.Runtime)
			if err != nil {
				t.Fatal(err)
			}
			if tx.owner != caseValue.Owner || tx.profile != caseValue.QueriedProfile {
				t.Fatalf("incorrect preference scope: %q/%q", tx.owner, tx.profile)
			}
			qualityEqual(t, actual, caseValue.Expected)
		})
	}
}
func TestPlaybackQualityRuntimeIsolationAndConcurrentAccess(t *testing.T) {
	var runtime playbackQualityRuntime
	now := time.Unix(1000, 0)
	context := map[string]any{"profile_id": "profile", "nested": map[string]any{"value": "original"}}
	stream := map[string]any{"profile": map[string]any{"codec": "mp3"}}
	runtime.remember("session", 1, "song", context, stream, now)
	context["nested"].(map[string]any)["value"] = "changed"
	stream["profile"].(map[string]any)["codec"] = "changed"
	got := runtime.runtime("session", 1, "song", now)
	if got["context"].(map[string]any)["nested"].(map[string]any)["value"] != "original" {
		t.Fatal("runtime aliases caller context")
	}
	got["stream"].(map[string]any)["profile"].(map[string]any)["codec"] = "changed"
	if runtime.runtime("session", 1, "song", now)["stream"].(map[string]any)["profile"].(map[string]any)["codec"] != "mp3" {
		t.Fatal("returned runtime aliases storage")
	}
	var workers sync.WaitGroup
	for i := 0; i < 16; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for j := 0; j < 100; j++ {
				runtime.remember("session", 1, "song", nil, nil, now)
				_ = runtime.runtime("session", 1, "song", now)
			}
		}()
	}
	workers.Wait()
}
func TestPlaybackQualityViewFailures(t *testing.T) {
	for _, raw := range []string{`null`, `{"mode":null}`, `{"mode":"bad"}`, `{"custom_kbps":0}`, `{"extra":1}`} {
		if _, err := playbackQualityDecodePreferences([]byte(raw)); err == nil {
			t.Fatal("invalid stored preferences accepted", raw)
		}
	}
	sentinel := errors.New("isolated query error")
	if _, err := playbackQualityView(context.Background(), &qualityViewTx{err: sentinel}, "user", nil, nil); !errors.Is(err, sentinel) {
		t.Fatal("SQL failure replaced with defaults", err)
	}
}
