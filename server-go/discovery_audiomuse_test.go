package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAudioMuseDirectProvider(t *testing.T) {
	handler := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/similar_tracks" || r.URL.Query().Get("item_id") != "core-asset" ||
			r.URL.Query().Get("server") != "core-source" || r.URL.Query().Get("n") != "1000" ||
			r.Header.Get("Authorization") != "Bearer synthetic-token" || strings.Contains(r.URL.String(), "synthetic-token") {
			t.Errorf("unexpected direct AudioMuse request")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"item_id":"core-a","distance":0},{"item_id":"core-b","distance":1},{"item_id":"core-a","distance":2},{"item_id":"bad","distance":-1},{"item_id":"bad-type","distance":"1"}]`))
	}))
	defer handler.Close()
	provider, err := newAudioMuseProvider(handler.URL, "synthetic-token", "core-source")
	if err != nil {
		t.Fatal(err)
	}
	defer provider.close()
	candidates, err := provider.sonicCandidates(context.Background(), "core-asset", 5000)
	if err != nil || len(candidates) != 2 || candidates[0].ExternalID != "core-a" || candidates[0].Similarity != 1 || candidates[1].Similarity != 0.5 {
		t.Fatalf("direct candidates: %v, %v", candidates, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = provider.sonicCandidates(ctx, "core-asset", 1000); err == nil {
		t.Fatal("cancelled request succeeded")
	}
	for _, settings := range [][3]string{{handler.URL, "", "core-source"}, {handler.URL, "synthetic-token", ""}, {"file:///tmp", "synthetic-token", "core-source"}} {
		if _, err := newAudioMuseProvider(settings[0], settings[1], settings[2]); err == nil {
			t.Fatal("invalid connection accepted")
		}
	}
}
