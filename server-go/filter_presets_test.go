package main

import (
	"net/url"
	"os"
	"testing"
)

func TestPresetPythonInputAndHash(t *testing.T) {
	raw, err := os.ReadFile("filter_presets_input_fixture.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Label, Raw, Digest string
		Deleting, Valid    bool
		PresetID           string `json:"preset_id"`
		Normalized         map[string]any
	}
	if err = tracksDecode(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, test := range cases {
		t.Run(test.Label, func(t *testing.T) {
			input, err := parsePresetMutation([]byte(test.Raw), test.Deleting)
			if !test.Valid {
				if err == nil {
					t.Fatal("accepted rejected Python input")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			hash, err := input.hash(test.PresetID, test.Deleting)
			if err != nil {
				t.Fatal(err)
			}
			if hash != test.Digest {
				t.Fatalf("receipt hash mismatch: %s != %s", hash, test.Digest)
			}
			got := map[string]any{"operation_id": input.Operation, "user_id": input.User, "expected_version": input.Version}
			if !test.Deleting {
				got["name"] = input.Name
				got["rule"] = input.Rule
			}
			normalized, err := pythonCompactJSON(test.Normalized)
			if err != nil {
				t.Fatal(err)
			}
			actual, err := pythonCompactJSON(got)
			if err != nil {
				t.Fatal(err)
			}
			if actual != normalized {
				t.Fatalf("normalized document mismatch\n%s\n%s", actual, normalized)
			}
		})
	}
}
func TestPresetPagination(t *testing.T) {
	for _, query := range []string{"", "offset=0&limit=100", "offset=100000&limit=1", "q=a%25_b&q=最後"} {
		values, _ := url.ParseQuery(query)
		if _, err := parsePresetQuery(values); err != nil {
			t.Fatal(query, err)
		}
	}
	for _, query := range []string{"offset=-1", "offset=100001", "limit=0", "limit=101", "offset=abc"} {
		values, _ := url.ParseQuery(query)
		if _, err := parsePresetQuery(values); err == nil {
			t.Fatal("accepted", query)
		}
	}
	values, _ := url.ParseQuery("q=first&q=last")
	q, err := parsePresetQuery(values)
	if err != nil || q.Query != "last" {
		t.Fatal(q, err)
	}
}
