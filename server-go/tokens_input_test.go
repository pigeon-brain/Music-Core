package main

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"testing"
)

//go:embed tokens_input_fixture.json
var tokenInputs []byte

func TestTokenPythonInputs(t *testing.T) {
	var cases []struct {
		Name, Raw        string
		RawB64           string `json:"raw_b64"`
		Valid, Delegated bool
		Normalized       struct {
			User      string   `json:"user_id"`
			Libraries []string `json:"library_ids"`
		}
	}
	if err := json.Unmarshal(tokenInputs, &cases); err != nil {
		t.Fatal(err)
	}
	for _, item := range cases {
		t.Run(item.Name, func(t *testing.T) {
			raw := []byte(item.Raw)
			if item.RawB64 != "" {
				var err error
				raw, err = base64.StdEncoding.DecodeString(item.RawB64)
				if err != nil {
					t.Fatal(err)
				}
			}
			before := bytes.Clone(raw)
			input, err := parseTokenInput(raw)
			if !bytes.Equal(before, raw) {
				t.Fatal("parser changed the body retained for Python fallback")
			}
			if (err == nil) != (item.Valid && !item.Delegated) {
				t.Fatalf("Python validity %v, delegated %v differs: %v", item.Valid, item.Delegated, err)
			}
			if err == nil && (input.User != item.Normalized.User || !reflect.DeepEqual(input.Libraries, item.Normalized.Libraries)) {
				t.Fatal("Python user or ordered library strings differ")
			}
		})
	}
}
