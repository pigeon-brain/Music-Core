package main

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
)

//go:embed source_registry_input_fixture.json
var sourceRegistryInputs []byte

func TestSourceRegistryActualPythonInputs(t *testing.T) {
	var fixture struct {
		Cases []struct {
			Name, Raw                  string
			RawB64                     string `json:"raw_b64"`
			Update, Valid, Unsupported bool
			Normalized                 struct {
				Name, URL, Username, Password string
				Enabled                       bool
				HasPassword                   bool `json:"has_password"`
				AllowHTTP                     bool `json:"allow_http"`
			}
		}
		URLs []struct {
			Name, Value, Expected string
			Invalid, Unsupported  bool
		}
		Passwords []struct {
			Name, Value string
			Valid       bool
		}
	}
	if err := json.Unmarshal(sourceRegistryInputs, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, item := range fixture.Cases {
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
			input, err := parseSourceRegistryInput(raw, item.Update)
			if !bytes.Equal(before, raw) {
				t.Fatal("parser changed request bytes")
			}
			if (err == nil) != (item.Valid && !item.Unsupported) {
				t.Fatalf("Python validity %v, unsupported %v differs: %v", item.Valid, item.Unsupported, err)
			}
			if err == nil {
				expected := item.Normalized
				if input.Name != expected.Name || input.URL != expected.URL || input.Username != expected.Username ||
					input.Password != expected.Password || input.Enabled != expected.Enabled ||
					input.AllowHTTP != expected.AllowHTTP || input.HasPassword != expected.HasPassword {
					t.Fatal("Python model values differ")
				}
				encoded, err := json.Marshal(input)
				if err != nil || string(encoded) != "{}" {
					t.Fatal("request input must not serialize plaintext credentials")
				}
			} else if input.Password != "" || input.HasPassword {
				t.Fatal("invalid result retained credentials")
			}
		})
	}
	for _, item := range fixture.URLs {
		t.Run(item.Name, func(t *testing.T) {
			actual, err := sourceRegistryURL(item.Value)
			if item.Unsupported {
				if !errors.Is(err, errSourceRegistryURLUnsupported) {
					t.Fatal("Python-valid transport spelling needs distinct hold")
				}
			} else if item.Invalid {
				if !errors.Is(err, errSourceRegistryURL) {
					t.Fatal("Python-invalid URL classification differs")
				}
			} else if err != nil || actual != item.Expected {
				t.Fatalf("Python normalization differs: %v", err)
			}
		})
	}
	for _, item := range fixture.Passwords {
		t.Run("seal "+item.Name, func(t *testing.T) {
			if sourceRegistryPasswordValid(item.Value) != item.Valid {
				t.Fatal("Python seal length differs")
			}
		})
	}
}
