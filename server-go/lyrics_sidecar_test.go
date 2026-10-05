package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"testing"
)

//go:embed lyrics_sidecar_fixture.json
var lyricsSidecarFixture []byte

func TestLyricsActualPythonSidecar(t *testing.T) {
	var fixture struct {
		Cases []struct{ Name, Data, Wire, SHA256 string }
		Names map[string]string
	}
	if err := json.Unmarshal(lyricsSidecarFixture, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, test := range fixture.Cases {
		t.Run(test.Name, func(t *testing.T) {
			data, err := base64.StdEncoding.DecodeString(test.Data)
			if err != nil {
				t.Fatal(err)
			}
			document := emptyLyricsDocument()
			if text, valid := lyricsSidecar(data); valid {
				parsed, err := parseLyrics(text, "sidecar")
				if err != nil {
					t.Fatal(err)
				}
				if parsed["text"] != "" {
					document = parsed
				}
			}
			wire, err := lyricsJSON(document)
			if err != nil || wire != test.Wire {
				t.Fatal("sidecar document differs from actual Python bytes")
			}
			hash := sha256.Sum256([]byte(wire))
			if hex.EncodeToString(hash[:]) != test.SHA256 {
				t.Fatal("sidecar digest differs from actual Python")
			}
		})
	}
	for name, expected := range fixture.Names {
		if lyricsSidecarName(name, ".lrc") != expected {
			t.Fatalf("sidecar filename differs for %q", name)
		}
	}
}
