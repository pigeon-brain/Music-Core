package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"reflect"
	"sort"
	"strconv"
	"sync"
	"testing"
)

//go:embed discovery_choose_fixture.json
var discoveryChooseFixture []byte

type discoveryChooseCase struct {
	Name               string
	Recipe             discoveryChooseRecipe
	Pools              [][]map[string]any
	Seed               string
	History            []map[string]any
	ExcludedRecordings []string        `json:"excluded_recordings"`
	SourceTargets      json.RawMessage `json:"source_targets"`
	Expected           map[string]any
	Error              string
}

type discoveryFixtures struct {
	Choose []discoveryChooseCase
	Quotas []struct {
		Weights  []int
		Count    int
		Expected []int
	}
	Artists []struct {
		Name     string
		Track    map[string]any
		Expected []string
		Error    string
	}
	RNG []struct {
		Name, Seed string
		Samples    []struct {
			Width int
			Value uint64
		}
		Shuffles []struct {
			Length   int
			Expected []int
		}
		Bounded []struct {
			Limit, Expected int64
		}
	}
}

func discoveryTestFixtures(t *testing.T) discoveryFixtures {
	t.Helper()
	var fixtures discoveryFixtures
	decoder := json.NewDecoder(bytes.NewReader(discoveryChooseFixture))
	decoder.UseNumber()
	if err := decoder.Decode(&fixtures); err != nil {
		t.Fatal(err)
	}
	return fixtures
}

func discoveryTestJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDiscoveryChoosePythonFixtures(t *testing.T) {
	fixtures := discoveryTestFixtures(t)
	for _, fixture := range fixtures.Choose {
		t.Run(fixture.Name, func(t *testing.T) {
			var targets []int
			// This typed internal API cannot receive Python bool/float targets.
			// Reject their JSON forms instead of coercing them into valid ints.
			err := json.Unmarshal(fixture.SourceTargets, &targets)
			before := discoveryTestJSON(t, []any{fixture.Pools, fixture.History, targets})
			var actual map[string]any
			if err == nil {
				actual, err = chooseDiscovery(fixture.Recipe, fixture.Pools, fixture.Seed, fixture.History, fixture.ExcludedRecordings, targets)
			}
			if (err != nil) != (fixture.Error != "") {
				t.Fatalf("error=%v; Python error=%q", err, fixture.Error)
			}
			if err == nil && !bytes.Equal(discoveryTestJSON(t, actual), discoveryTestJSON(t, fixture.Expected)) {
				t.Fatalf("selection differs\nGo: %s\nPython: %s", discoveryTestJSON(t, actual), discoveryTestJSON(t, fixture.Expected))
			}
			if !bytes.Equal(before, discoveryTestJSON(t, []any{fixture.Pools, fixture.History, targets})) {
				t.Fatal("selection mutated its inputs")
			}
		})
	}
	t.Logf("actual Python selections: %d", len(fixtures.Choose))
}

func TestDiscoveryQuotasPythonFixtures(t *testing.T) {
	fixtures := discoveryTestFixtures(t)
	for index, fixture := range fixtures.Quotas {
		sources := make([]discoveryChooseSource, len(fixture.Weights))
		for i, weight := range fixture.Weights {
			sources[i].Weight = weight
		}
		actual, err := discoveryQuotas(sources, fixture.Count)
		if err != nil || !reflect.DeepEqual(actual, fixture.Expected) {
			t.Fatalf("quota fixture %d: result=%v error=%v expected=%v", index, actual, err, fixture.Expected)
		}
	}
	t.Logf("actual Python quotas: %d", len(fixtures.Quotas))
}

func TestDiscoveryArtistKeysPythonFixtures(t *testing.T) {
	fixtures := discoveryTestFixtures(t)
	for _, fixture := range fixtures.Artists {
		t.Run(fixture.Name, func(t *testing.T) {
			actual, err := discoveryArtistKeys(fixture.Track)
			if (err != nil) != (fixture.Error != "") {
				t.Fatalf("error=%v; Python error=%q", err, fixture.Error)
			}
			if err != nil {
				return
			}
			keys := make([]string, 0, len(actual))
			for key := range actual {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			if !reflect.DeepEqual(keys, fixture.Expected) {
				t.Fatalf("artist keys differ\nGo: %q\nPython: %q", keys, fixture.Expected)
			}
		})
	}
	t.Logf("actual Python artist key cases: %d", len(fixtures.Artists))
}

func TestDiscoveryRandomPythonFixtures(t *testing.T) {
	fixtures := discoveryTestFixtures(t)
	for _, fixture := range fixtures.RNG {
		t.Run(fixture.Name, func(t *testing.T) {
			rng, err := newDiscoveryRandom(fixture.Seed)
			if err != nil {
				t.Fatal(err)
			}
			for i, sample := range fixture.Samples {
				if actual := rng.randbits(sample.Width); actual != sample.Value {
					t.Fatalf("sample %d getrandbits(%d)=%d expected=%d", i, sample.Width, actual, sample.Value)
				}
			}
			rng, _ = newDiscoveryRandom(fixture.Seed)
			for _, shuffle := range fixture.Shuffles {
				values := make([]int, shuffle.Length)
				for i := range values {
					values[i] = i
				}
				for i := len(values) - 1; i > 0; i-- {
					other := rng.below(i + 1)
					values[i], values[other] = values[other], values[i]
				}
				if !reflect.DeepEqual(values, shuffle.Expected) {
					t.Fatalf("sequential shuffle length %d differs", shuffle.Length)
				}
			}
			if strconv.IntSize == 64 {
				rng, _ = newDiscoveryRandom(fixture.Seed)
				for index, bounded := range fixture.Bounded {
					if actual := rng.below(int(bounded.Limit)); int64(actual) != bounded.Expected {
						t.Fatalf("bounded sample %d limit %d: %d expected %d", index, bounded.Limit, actual, bounded.Expected)
					}
				}
			}
		})
	}
	t.Logf("actual Python RNG seeds: %d, 1,313 samples, 140 bounded samples and 8 sequential shuffles each", len(fixtures.RNG))
}

func TestDiscoveryChooseIndependentCalls(t *testing.T) {
	fixture := discoveryTestFixtures(t).Choose[0]
	expected := discoveryTestJSON(t, fixture.Expected)
	var workers sync.WaitGroup
	for range 20 {
		workers.Go(func() {
			actual, err := chooseDiscovery(fixture.Recipe, fixture.Pools, fixture.Seed, fixture.History, fixture.ExcludedRecordings, nil)
			if err != nil || !bytes.Equal(discoveryTestJSON(t, actual), expected) {
				t.Errorf("shared immutable pools produced a different result: %v", err)
			}
		})
	}
	workers.Wait()
}

func TestDiscoveryChooseRejectsUnsupportedInput(t *testing.T) {
	if _, err := newDiscoveryRandom(string([]byte{0xff})); err == nil {
		t.Fatal("invalid UTF-8 seed silently replaced")
	}
	for _, artist := range []any{string([]byte{0xff}), map[string]any{"a": "b"}, []any{[]any{"nested"}}} {
		if _, err := discoveryArtistKeys(map[string]any{"metadata": map[string]any{"artist": artist}}); err == nil {
			t.Fatal("unsupported artist value silently normalized")
		}
	}
	fixture := discoveryTestFixtures(t).Choose[0]
	for _, targets := range [][]int{{}, {-1}, {0}, {501}, {int(^uint(0) >> 1)}} {
		if _, err := chooseDiscovery(fixture.Recipe, fixture.Pools, fixture.Seed, nil, nil, targets); err == nil {
			t.Fatal("invalid target accepted")
		}
	}
	for _, recipe := range []discoveryChooseRecipe{
		{Count: 1}, {Sources: []discoveryChooseSource{{Weight: 0}}, Count: 1},
		{Sources: []discoveryChooseSource{{Weight: 1}}, Count: 501},
		{Sources: []discoveryChooseSource{{Weight: 1}}, Count: 1, ArtistGap: -1},
	} {
		if _, err := chooseDiscovery(recipe, fixture.Pools, fixture.Seed, nil, nil, nil); err == nil {
			t.Fatal("invalid internal recipe accepted")
		}
	}
}

func TestDiscoveryArtistKeysTypedStrings(t *testing.T) {
	for _, ids := range []any{[]string{}, []string{"id", "id"}} {
		actual, err := discoveryArtistKeys(map[string]any{"metadata": map[string]any{"artist_ids": ids, "artist": []string{"ＦＡＬＬＢＡＣＫ"}}})
		if err != nil {
			t.Fatal(err)
		}
		expected := map[string]struct{}{"fallback": {}}
		if len(ids.([]string)) > 0 {
			expected = map[string]struct{}{"id:id": {}}
		}
		if !reflect.DeepEqual(actual, expected) {
			t.Fatalf("typed string slices differ: %v", actual)
		}
	}
}
