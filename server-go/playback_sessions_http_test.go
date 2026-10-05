package main

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPlaybackJSONCompression(t *testing.T) {
	for _, test := range []struct {
		name, accept string
		size         int
		compressed   bool
	}{
		{"below", "gzip", 2045, false}, // JSON quotes add two bytes.
		{"threshold", "gzip", 2046, true},
		{"identity", "identity", 4096, false},
		{"unicode", "gzip, deflate", 4096, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			value := strings.Repeat("a", test.size)
			if test.name == "unicode" {
				value = strings.Repeat("🎵", test.size/4)
			}
			request := httptest.NewRequest("GET", "/api/playback/sessions", nil)
			request.Header.Set("Accept-Encoding", test.accept)
			response := httptest.NewRecorder()
			writePlaybackJSON(response, request, value)
			body := response.Body.Bytes()
			if (response.Header().Get("Content-Encoding") == "gzip") != test.compressed {
				t.Fatal("compression threshold or negotiation differs")
			}
			if (response.Header().Get("Vary") == "Accept-Encoding") != (test.size >= 2046) {
				t.Fatal("identity/compressed response vary differs")
			}
			if test.compressed {
				if response.Header().Get("Vary") != "Accept-Encoding" {
					t.Fatal("missing compressed-response vary")
				}
				reader, err := gzip.NewReader(strings.NewReader(string(body)))
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				body, err = io.ReadAll(reader)
				if err != nil {
					t.Fatal(err)
				}
			}
			var decoded string
			if err := json.Unmarshal(body, &decoded); err != nil || decoded != value {
				t.Fatal("playback JSON was altered")
			}
		})
	}
}

func BenchmarkPlaybackSessionListJSON(b *testing.B) {
	rows := make([]playbackSessionSummary, 50)
	for i := range rows {
		rows[i] = playbackSessionSummary{"00000000-0000-4000-8000-000000000000", "기본 세션 <음악> 🎵", 100}
	}
	request := httptest.NewRequest("GET", "/api/playback/sessions", nil)
	request.Header.Set("Accept-Encoding", "gzip")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		writePlaybackJSON(httptest.NewRecorder(), request, rows)
	}
}
