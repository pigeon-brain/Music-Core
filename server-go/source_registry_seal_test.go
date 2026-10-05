package main

import (
	"encoding/json"
	"os"
	"testing"
)

func TestSourceRegistrySealInteroperability(t *testing.T) {
	var fixture struct {
		Library string `json:"library_id"`
		Secret  string `json:"secret"`
		Old     string `json:"old_password"`
		New     string `json:"new_password"`
		Sealed  string `json:"sealed_old_password"`
	}
	raw, err := os.ReadFile("source_registry_contract_fixture.json")
	if err != nil || json.Unmarshal(raw, &fixture) != nil {
		t.Fatal("actual Python fixture")
	}
	if old, err := remoteSourcePassword([]byte(fixture.Secret), fixture.Library, fixture.Sealed); err != nil || old != fixture.Old {
		t.Fatal("Python sealed credential must decrypt in Go")
	}
	sealed, err := sealSourceRegistryPassword([]byte(fixture.Secret), fixture.Library, fixture.New)
	if err != nil {
		t.Fatal("Go seal failed")
	}
	if value, err := remoteSourcePassword([]byte(fixture.Secret), fixture.Library, sealed); err != nil || value != fixture.New {
		t.Fatal("Go sealed round trip")
	}
	if _, err := remoteSourcePassword([]byte(fixture.Secret), "different-library", sealed); err == nil {
		t.Fatal("credential library binding")
	}
	if _, err := remoteSourcePassword([]byte("different-secret"), fixture.Library, sealed); err == nil {
		t.Fatal("credential key binding")
	}
	// The isolated harness decrypts this SYNTHETIC credential with actual Python.
	// It is unrelated to production credentials and is removed from proof logs.
	t.Log("SYNTHETIC_SEALED", sealed)
}
