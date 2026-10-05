package main

import (
	_ "embed"
	"encoding/json"
	"math"
	"reflect"
	"sort"
	"testing"
	"time"
)

//go:embed discovery_rules_fixture.json
var discoveryRulesFixture []byte

func TestDiscoveryRulesActualPython(t *testing.T) {
	var fixtures struct {
		Cases []struct {
			Name        string
			Rule        map[string]any
			Values      map[string]any
			Now         string
			Expected    *bool
			Error       string
			Unsupported bool
			Fields      []string
			Special     struct{ Field, Value string }
		}
	}
	if err := tracksDecode(discoveryRulesFixture, &fixtures); err != nil {
		t.Fatal(err)
	}
	errors, unsupported := 0, 0
	for _, fixture := range fixtures.Cases {
		t.Run(fixture.Name, func(t *testing.T) {
			nodes := 0
			rule, err := tracksParseRule(fixture.Rule, 0, &nodes)
			if err != nil {
				t.Fatalf("fixture did not contain an already validated rule: %v", err)
			}
			now, err := time.Parse(time.RFC3339Nano, fixture.Now)
			if err != nil {
				t.Fatal(err)
			}
			if fixture.Special.Field != "" {
				switch fixture.Special.Value {
				case "nan":
					fixture.Values[fixture.Special.Field] = math.NaN()
				case "inf":
					fixture.Values[fixture.Special.Field] = math.Inf(1)
				case "-inf":
					fixture.Values[fixture.Special.Field] = math.Inf(-1)
				}
			}
			actual, err := evaluateDiscoveryRule(rule, fixture.Values, now)
			if fixture.Unsupported {
				unsupported++
			}
			if fixture.Error != "" {
				errors++
			}
			wantError := fixture.Error != "" || fixture.Unsupported
			if (err != nil) != wantError {
				t.Fatalf("Go error=%v; Python error=%q; unsupported=%v", err, fixture.Error, fixture.Unsupported)
			}
			if !wantError && !reflect.DeepEqual(actual, fixture.Expected) {
				got, _ := json.Marshal(actual)
				want, _ := json.Marshal(fixture.Expected)
				t.Fatalf("Go=%s Python=%s", got, want)
			}
			fields := make([]string, 0)
			for field := range discoveryRuleFields(rule) {
				fields = append(fields, field)
			}
			sort.Strings(fields)
			if !reflect.DeepEqual(fields, fixture.Fields) {
				t.Fatalf("fields=%v want=%v", fields, fixture.Fields)
			}
		})
	}
	t.Logf("actual Python cases: %d; Python evaluation errors: %d; delegated representations: %d", len(fixtures.Cases), errors, unsupported)
}

func TestDiscoveryRulesNativeBoundaries(t *testing.T) {
	now := time.Date(2026, 2, 3, 0, 0, 0, 0, time.UTC)
	value, err := evaluateDiscoveryRule(nil, nil, now)
	if err != nil || value == nil || !*value || len(discoveryRuleFields(nil)) != 0 {
		t.Fatal("absent rule should impose no filter")
	}
	rule := &tracksRule{Kind: "condition", Field: "title", Op: "eq", Value: "1"}
	for _, raw := range []any{int(1), int64(1), uint64(1), []string{"1"}} {
		actual, err := evaluateDiscoveryRule(rule, map[string]any{"title": raw}, now)
		if err != nil || actual == nil || !*actual {
			t.Fatalf("supported native scalar representation failed: %T %v", raw, err)
		}
	}
	for _, raw := range []any{string([]byte{0xff}), struct{}{}, []byte{1}, json.Number("not-a-number")} {
		if _, err := evaluateDiscoveryRule(rule, map[string]any{"title": raw}, now); err == nil {
			t.Fatalf("unsupported representation silently matched: %T", raw)
		}
	}
	rule = &tracksRule{Kind: "condition", Field: "added_at", Op: "older_than_days", Value: json.Number("0")}
	// Python datetime does not preserve nanoseconds below a microsecond.
	actual, err := evaluateDiscoveryRule(rule, map[string]any{"added_at": "2026-02-03T00:00:00Z"}, now.Add(999*time.Nanosecond))
	if err != nil || actual == nil || *actual {
		t.Fatal("sub-microsecond now precision changed the Python boundary")
	}
}
