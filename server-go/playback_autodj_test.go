package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"testing"
	"time"
)

//go:embed playback_autodj_fixture.json
var playbackAutoDJFixture []byte

type playbackAutoDJGolden struct {
	Inputs []struct {
		Name, Raw, Digest string
		Expected          map[string]any
		Invalid           bool
	}
	Configurations []struct {
		Name                                   string
		Row, Body, Recipe, Expected, Reference map[string]any
		Now                                    float64
		Status                                 int
		Error                                  string
		InvalidRecipe                          bool `json:"invalid_recipe"`
	}
	Refills []struct {
		Name                                string
		Row, Fresh, Preview, Plan, Expected map[string]any
		Now                                 float64
		SeedTitle                           string `json:"seed_title"`
		Guard                               any
	}
	Errors []struct {
		Row, Expected map[string]any
		Message       string
		Disable       bool
		Now           float64
	}
	Counts []struct {
		Config   map[string]any
		Size     int
		Expected []any
		Error    string
	}
	Targets []struct {
		Weights, Selected []any
		Count             int
		Expected          []int
		Error             string
	}
	Boundaries []struct {
		Stage         string
		Status        int
		Row, Expected map[string]any
		Now           float64
		Message       string
		Disable       bool
		Events        []string
		RaisedStatus  int `json:"raised_status"`
	}
}

func playbackAutoDJFixtures(t *testing.T) playbackAutoDJGolden {
	t.Helper()
	var data playbackAutoDJGolden
	if err := tracksDecode(playbackAutoDJFixture, &data); err != nil {
		t.Fatal(err)
	}
	return data
}
func playbackAutoDJTime(seconds float64) time.Time { return time.Unix(0, int64(seconds*1e9)).UTC() }
func playbackAutoDJEquivalent(a, b any) bool {
	switch a := a.(type) {
	case json.Number:
		return playbackPreparedEqual(a, b)
	case map[string]any:
		b, ok := b.(map[string]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for key, value := range a {
			other, exists := b[key]
			if !exists || !playbackAutoDJEquivalent(value, other) {
				return false
			}
		}
		return true
	case []any:
		b, ok := b.([]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for i, value := range a {
			if !playbackAutoDJEquivalent(value, b[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(a, b)
	}
}
func playbackAutoDJAssert(t *testing.T, actual, expected any) {
	t.Helper()
	data, err := json.Marshal(actual)
	if err != nil {
		t.Fatal(err)
	}
	var normalized any
	if err = tracksDecode(data, &normalized); err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(expected)
	if err != nil {
		t.Fatal(err)
	}
	var normalizedExpected any
	if err = tracksDecode(want, &normalizedExpected); err != nil {
		t.Fatal(err)
	}
	if !playbackAutoDJEquivalent(normalized, normalizedExpected) {
		t.Fatalf("actual=%s\nexpected=%s", data, want)
	}
}

func TestPlaybackAutoDJInputPython(t *testing.T) {
	for _, c := range playbackAutoDJFixtures(t).Inputs {
		t.Run(c.Name, func(t *testing.T) {
			body, err := parsePlaybackAutoDJInput([]byte(c.Raw))
			if c.Invalid {
				if err == nil {
					t.Fatal("accepted invalid Python Configure")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			playbackAutoDJAssert(t, body, c.Expected)
			digest, err := playbackAutoDJIdentityHash(body)
			if err != nil || digest != c.Digest {
				t.Fatalf("digest %s expected %s error %v", digest, c.Digest, err)
			}
			playbackAutoDJAssert(t, body, c.Expected)
		})
	}
}
func TestPlaybackAutoDJConfigurePython(t *testing.T) {
	for _, c := range playbackAutoDJFixtures(t).Configurations {
		t.Run(c.Name, func(t *testing.T) {
			beforeRow := playbackClone(c.Row)
			var beforeRecipe any = c.Recipe
			if c.Recipe != nil {
				beforeRecipe = playbackClone(c.Recipe)
			}
			beforeBody := playbackClone(c.Body)
			var recipe *playbackAutoDJRecipe
			if c.Recipe != nil {
				recipe = &playbackAutoDJRecipe{ID: c.Recipe["id"].(string), Owner: c.Recipe["owner_id"].(string), Name: c.Recipe["name"].(string), Version: c.Recipe["version"], Config: c.Recipe["config"].(map[string]any)}
			}
			state, reference, err := playbackAutoDJConfigureState(c.Row, c.Body, recipe, "owner", "synthetic-actor-digest", playbackAutoDJTime(c.Now))
			if c.Status != 0 {
				var httpErr *coreHTTPError
				if !errors.As(err, &httpErr) || httpErr.Status != c.Status || httpErr.Message != c.Error {
					t.Fatalf("error %v expected %d/%s", err, c.Status, c.Error)
				}
			} else if c.InvalidRecipe {
				if err == nil {
					t.Fatal("accepted invalid Recipe")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				playbackAutoDJAssert(t, state, c.Expected)
				playbackAutoDJAssert(t, reference, c.Reference)
			}
			if !reflect.DeepEqual(beforeRow, c.Row) || !reflect.DeepEqual(beforeRecipe, c.Recipe) || !reflect.DeepEqual(beforeBody, c.Body) {
				t.Fatal("mutated inputs")
			}
		})
	}
}
func TestPlaybackAutoDJBalancePython(t *testing.T) {
	f := playbackAutoDJFixtures(t)
	for i, c := range f.Counts {
		actual, err := playbackAutoDJCounts(c.Config, c.Size)
		if c.Error != "" {
			if err == nil || err.Error() != c.Error {
				t.Fatalf("counts[%d]: %v", i, err)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			playbackAutoDJAssert(t, actual, c.Expected)
		}
	}
	for i, c := range f.Targets {
		actual, err := playbackAutoDJTargets(c.Weights, c.Count, c.Selected)
		if c.Error != "" {
			if err == nil || err.Error() != c.Error {
				t.Fatalf("targets[%d]: %v", i, err)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(actual, c.Expected) {
				t.Fatalf("targets[%d]: %v expected %v", i, actual, c.Expected)
			}
		}
	}
}
func TestPlaybackAutoDJRefillPython(t *testing.T) {
	for _, c := range playbackAutoDJFixtures(t).Refills {
		t.Run(c.Name, func(t *testing.T) {
			beforeRow, beforeFresh, beforePreview := playbackClone(c.Row), playbackClone(c.Fresh), playbackClone(c.Preview)
			now := playbackAutoDJTime(c.Now)
			plan, err := playbackAutoDJRefillSnapshot(c.Row, now)
			var state map[string]any
			if err != nil {
				message := "추천 후보를 불러오지 못했습니다. 잠시 후 다시 시도합니다."
				if err.Error() == "반복과 셔플을 끄면 다시 채웁니다." {
					message = err.Error()
				}
				state, err = playbackAutoDJErrorState(c.Row, message, false, now)
			} else if plan != nil {
				if c.Plan == nil {
					t.Fatal("Python did not request preview")
				}
				playbackAutoDJAssert(t, map[string]any{"settings": plan.Settings, "targets": plan.Targets, "recent": plan.Recent, "exclude": plan.Exclude}, c.Plan)
				ids := []string{"new-entry-1", "new-entry-2", "new-playback"}
				next := 0
				state, err = playbackAutoDJRefillState(c.Fresh, plan, c.Preview, c.SeedTitle, now, func() string { id := ids[next]; next++; return id })
				if err != nil {
					row := c.Fresh
					items := c.Preview["items"].([]any)
					if len(items) == 0 {
						row = c.Row
					}
					state, err = playbackAutoDJErrorState(row, err.Error(), false, now)
				}
			} else if c.Plan != nil {
				t.Fatal("Go skipped Python preview")
			}
			if err != nil {
				t.Fatal(err)
			}
			playbackAutoDJAssert(t, state, c.Expected)
			if !reflect.DeepEqual(beforeRow, c.Row) || !reflect.DeepEqual(beforeFresh, c.Fresh) || !reflect.DeepEqual(beforePreview, c.Preview) {
				t.Fatal("mutated snapshots")
			}
		})
	}
}
func TestPlaybackAutoDJErrorPython(t *testing.T) {
	for _, c := range playbackAutoDJFixtures(t).Errors {
		state, err := playbackAutoDJErrorState(c.Row, c.Message, c.Disable, playbackAutoDJTime(c.Now))
		if err != nil {
			t.Fatal(err)
		}
		playbackAutoDJAssert(t, state, c.Expected)
	}
}

func TestPlaybackAutoDJPermissionBoundaryPython(t *testing.T) {
	for _, c := range playbackAutoDJFixtures(t).Boundaries {
		if c.Stage == "added_assets" {
			if c.RaisedStatus != 409 || c.Expected != nil || !reflect.DeepEqual(c.Events, []string{"resolve", "preview", "resolve", "assets require_available=True"}) {
				t.Fatalf("unexpected actual Python asset boundary %+v", c)
			}
			continue
		}
		state, err := playbackAutoDJErrorState(c.Row, c.Message, c.Disable, playbackAutoDJTime(c.Now))
		if err != nil {
			t.Fatal(err)
		}
		playbackAutoDJAssert(t, state, c.Expected)
		want := []string{"resolve"}
		if c.Stage == "reauthorize" {
			want = []string{"resolve", "preview", "resolve"}
		}
		if !reflect.DeepEqual(c.Events, want) {
			t.Fatalf("actual Python permission order %v expected %v", c.Events, want)
		}
	}
}

func TestPlaybackAutoDJAllocationSplitAndIsolation(t *testing.T) {
	weights := []any{json.Number("7"), json.Number("2"), json.Number("1")}
	zero := []any{json.Number("0"), json.Number("0"), json.Number("0")}
	whole, err := playbackAutoDJTargets(weights, 100, zero)
	if err != nil {
		t.Fatal(err)
	}
	totals := []int{0, 0, 0}
	for _, batch := range []int{1, 7, 3, 39, 50} {
		selected := []any{json.Number(strconv.Itoa(totals[0])), json.Number(strconv.Itoa(totals[1])), json.Number(strconv.Itoa(totals[2]))}
		part, err := playbackAutoDJTargets(weights, batch, selected)
		if err != nil {
			t.Fatal(err)
		}
		for i, n := range part {
			totals[i] += n
		}
	}
	if !reflect.DeepEqual(totals, whole) {
		t.Fatalf("split %v whole %v", totals, whole)
	}
}
