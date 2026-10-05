package main

import (
	_ "embed"
	"encoding/json"
	"testing"
)

//go:embed preferences_input_fixture.json
var preferenceInputs []byte

func TestPreferencePythonInputAndReceiptHashes(t *testing.T) {
	var fixture struct {
		Asset string
		Cases []struct {
			Input      json.RawMessage
			Valid      bool
			Hash       string
			Normalized json.RawMessage
		}
	}
	if err := json.Unmarshal(preferenceInputs, &fixture); err != nil {
		t.Fatal(err)
	}
	for i, item := range fixture.Cases {
		input, err := parsePreferenceInput(item.Input)
		if (err == nil) != item.Valid {
			t.Fatalf("case %d validity: %v", i, err)
		}
		if err == nil && input.hash(fixture.Asset) != item.Hash {
			t.Fatalf("case %d Python receipt hash differs", i)
		}
	}
}

func TestPreferenceNullResetAndUnrelatedFields(t *testing.T) {
	input, err := parsePreferenceInput([]byte(`{"expected_version":7,"favorite":null,"rating":0}`))
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]any{"favorite": true, "rating": json.Number("4.5"), "unrelated": "keep"}
	input.apply(values)
	if _, exists := values["favorite"]; exists {
		t.Fatal("null must remove override")
	}
	if values["rating"] != json.Number("0.0") || values["unrelated"] != "keep" {
		t.Fatal("partial preference overwrite")
	}
}
