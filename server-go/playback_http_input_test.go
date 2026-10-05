package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"testing"
)

//go:embed playback_http_input_fixture.json
var playbackHTTPInputFixture []byte

type playbackHTTPGolden struct {
	Bodies []struct {
		Kind, Name, Raw      string
		Status               int
		Response, Normalized map[string]any
	}
	Queries []struct {
		Key      string
		Values   []string
		Status   int
		Response map[string]any
	}
	Profiles []struct {
		Value    string
		Status   int
		Response map[string]any
	}
	Compatibility []struct {
		Name, Kind, Raw string
		Status          int
		Response        map[string]any
		NativeStatus    int `json:"native_status"`
	}
}

func playbackHTTPFixtures(t *testing.T) playbackHTTPGolden {
	t.Helper()
	var data playbackHTTPGolden
	if err := tracksDecode(playbackHTTPInputFixture, &data); err != nil {
		t.Fatal(err)
	}
	return data
}
func playbackHTTPAssert(t *testing.T, actual, expected any) {
	t.Helper()
	raw, err := json.Marshal(actual)
	if err != nil {
		t.Fatal(err)
	}
	var normalized any
	if err = tracksDecode(raw, &normalized); err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(expected)
	if err != nil {
		t.Fatal(err)
	}
	var expectedNormalized any
	if err = tracksDecode(want, &expectedNormalized); err != nil {
		t.Fatal(err)
	}
	if !playbackAutoDJEquivalent(normalized, expectedNormalized) {
		t.Fatalf("actual=%s\nexpected=%s", raw, want)
	}
}
func playbackHTTPFixtureParse(kind string, raw []byte) (map[string]any, error) {
	switch kind {
	case "new":
		id, name, err := parsePlaybackNewSession(raw)
		return map[string]any{"id": id, "name": name}, err
	case "command":
		input, err := parsePlaybackCommand(raw)
		return input.Payload, err
	case "autodj":
		return parsePlaybackAutoDJInput(raw)
	case "preferences_save":
		var value any
		if err := tracksDecode(raw, &value); err != nil {
			return nil, err
		}
		if value == nil || len(playbackHTTPModelIssues(kind, value, []any{"body"})) > 0 {
			return nil, errors.New("invalid saved preferences")
		}
		return value.(map[string]any), nil
	default:
		return parsePlaybackOutputInput(kind, raw)
	}
}
func TestPlaybackHTTPBodyValidationPython(t *testing.T) {
	for _, c := range playbackHTTPFixtures(t).Bodies {
		t.Run(c.Kind+"/"+c.Name, func(t *testing.T) {
			parsed, err := playbackHTTPFixtureParse(c.Kind, []byte(c.Raw))
			if c.Status == 422 {
				if err == nil {
					t.Fatalf("native parser accepted actual HTTP 422 %s", c.Raw)
				}
				playbackHTTPAssert(t, playbackHTTPBodyValidation(c.Kind, []byte(c.Raw), err), c.Response)
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if c.Kind != "preferences_save" {
					playbackHTTPAssert(t, parsed, c.Normalized)
				}
			}
		})
	}
}
func TestPlaybackHTTPKnownQueryPython(t *testing.T) {
	for _, c := range playbackHTTPFixtures(t).Queries {
		values := url.Values{}
		if len(c.Values) > 0 {
			values[c.Key] = c.Values
		}
		known, err := parsePlaybackKnownQuery(values, c.Key)
		if c.Status == 422 {
			if err == nil {
				t.Fatalf("accepted %s=%v", c.Key, c.Values)
			}
			playbackHTTPAssert(t, playbackHTTPQueryValidation(values, c.Key), c.Response)
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		expected := c.Response[c.Key]
		if expected == nil {
			if known != nil {
				t.Fatal("missing query should return nil")
			}
			continue
		}
		n, ok := playbackAutoDJCount(expected)
		if !ok {
			t.Fatalf("invalid fixture version %v", expected)
		}
		want := int64(-1)
		if n.IsInt64() {
			want = n.Int64()
		}
		if known == nil || *known != want {
			t.Fatalf("query %s=%v got %v expected %d", c.Key, c.Values, known, want)
		}
	}
}
func TestPlaybackHTTPProfileUUIDPython(t *testing.T) {
	for _, c := range playbackHTTPFixtures(t).Profiles {
		id, err := parsePlaybackProfileUUID(c.Value)
		if c.Status == 422 {
			if err == nil {
				t.Fatalf("accepted %s", c.Value)
			}
			playbackHTTPAssert(t, playbackHTTPPathValidation("profile_id", c.Value), c.Response)
		} else if err != nil || id != c.Response["profile_id"] {
			t.Fatalf("profile %s got %s %v", c.Value, id, err)
		}
	}
}
func TestPlaybackHTTPUnsupportedDetailNative(t *testing.T) {
	for _, kind := range []string{"command", "claim", "autodj", "unknown"} {
		body := []byte(`{"command_id":"abcdef01-2345-4678-9abc-0123456789ab","expected_version":1,"action":"pause"}`)
		result := playbackHTTPBodyValidation(kind, body, errors.New("synthetic unsupported input"))
		issues, ok := result["detail"].([]map[string]any)
		if !ok || len(issues) == 0 {
			t.Fatal("missing native validation detail")
		}
	}
	values := url.Values{"known_version": {"9223372036854775808"}}
	before := url.Values{"known_version": {"9223372036854775808"}}
	known, err := parsePlaybackKnownQuery(values, "known_version")
	if err != nil || known == nil || *known != -1 || !reflect.DeepEqual(values, before) {
		t.Fatalf("overflow query changed semantics %v %v", known, err)
	}
}

func TestPlaybackHTTPCommandVersionOverflow(t *testing.T) {
	for _, c := range playbackHTTPFixtures(t).Compatibility {
		if c.Status != 200 {
			t.Fatal("actual route compatibility fixture changed")
		}
		command, err := parsePlaybackCommand([]byte(c.Raw))
		if err != nil || command.ExpectedVersion != -1 || playbackIntegerEqual(command.Payload["expected_version"], json.Number("1")) {
			t.Fatal("valid overflow rejected or wrapped into a DB version")
		}
		if _, err := playbackCommandHash(command); err != nil {
			t.Fatal(err)
		}
	}
}
