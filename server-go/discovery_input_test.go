package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"testing"
)

//go:embed discovery_input_fixture.json
var discoveryInputFixture []byte

func TestDiscoveryPreviewPythonInputs(t *testing.T) {
	var cases []struct {
		Name          string          `json:"name"`
		Raw           string          `json:"raw"`
		Valid         bool            `json:"valid"`
		Delegate      bool            `json:"delegate"`
		GeneratedSeed bool            `json:"generated_seed"`
		Normalized    json.RawMessage `json:"normalized"`
	}
	if err := json.Unmarshal(discoveryInputFixture, &cases); err != nil {
		t.Fatal(err)
	}
	for _, item := range cases {
		t.Run(item.Name, func(t *testing.T) {
			raw := []byte(item.Raw)
			before := append([]byte(nil), raw...)
			input, err := parseDiscoveryPreviewInput(raw)
			if !bytes.Equal(raw, before) {
				t.Fatal("parser changed original fallback bytes")
			}
			if item.Delegate || !item.Valid {
				if err == nil {
					t.Fatal("input should delegate without normalization")
				}
				return
			}
			if err != nil {
				t.Fatalf("Python valid input rejected: %v", err)
			}
			if item.GeneratedSeed {
				seed, err := playbackUUID(input.Seed)
				if err != nil || seed != input.Seed || seed[14] != '4' || !bytes.ContainsRune([]byte("89ab"), rune(seed[19])) {
					t.Fatal("generated seed is not canonical UUID4")
				}
				input.Seed = "00000000-0000-4000-8000-000000000000"
			}
			encoded, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			var actual, expected any
			if err := tracksDecode(encoded, &actual); err != nil {
				t.Fatal(err)
			}
			if err := tracksDecode(item.Normalized, &expected); err != nil {
				t.Fatal(err)
			}
			// Canonical Python JSON preserves integer/float/bool distinctions and
			// arbitrary precision while treating equivalent float lexemes equally.
			actualJSON, err := pythonCompactJSON(actual)
			if err != nil {
				t.Fatal(err)
			}
			expectedJSON, err := pythonCompactJSON(expected)
			if err != nil {
				t.Fatal(err)
			}
			if actualJSON != expectedJSON {
				t.Fatalf("normalized Preview differs\nactual %s\nexpected %s", actualJSON, expectedJSON)
			}
		})
	}
}

func TestDiscoveryPreviewSeedDefaults(t *testing.T) {
	raw := []byte(`{"recipe":{"sources":[{"name":"合成 🎵"}]}}`)
	first, err := parseDiscoveryPreviewInput(raw)
	if err != nil {
		t.Fatal(err)
	}
	second, err := parseDiscoveryPreviewInput(raw)
	if err != nil {
		t.Fatal(err)
	}
	if first.Seed == second.Seed || first.Seed == "" || first.RecentAssetIDs == nil || len(first.RecentAssetIDs) != 0 {
		t.Fatal("missing seed/history defaults not fresh UUID4 and empty list")
	}
}

func TestDiscoveryPreviewLossyUnicodeAndMalformedJSON(t *testing.T) {
	for _, raw := range [][]byte{[]byte(`{"recipe":{"sources":[{"name":"\udc00"}]}}`), []byte(`{"recipe":{"sources":[{"name":"\ud800\u0020"}]}}`), {'{', '"', 'x', '"', ':', '"', 0xff, '"', '}'}, []byte(`{"recipe":`), []byte(`{"recipe":{"sources":[{"name":"合成"}]}} trailing`)} {
		before := append([]byte(nil), raw...)
		if _, err := parseDiscoveryPreviewInput(raw); err == nil {
			t.Fatal("lossy/malformed input accepted")
		}
		if !bytes.Equal(raw, before) {
			t.Fatal("invalid original bytes changed")
		}
	}
}
