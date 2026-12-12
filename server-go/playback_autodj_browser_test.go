package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
)

type autoDJBrowserFixture struct {
	HistoryID string            `json:"history_id"`
	StaleID   string            `json:"stale_id"`
	AssetID   string            `json:"asset_id"`
	EntryIDs  []string          `json:"entry_ids"`
	Tokens    map[string]string `json:"tokens"`
}

func runAutoDJHistoryBrowser(t *testing.T, ctx context.Context, core *server, node string, fixture autoDJBrowserFixture) {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/playback/sessions/" + fixture.HistoryID + "/autodj/history",
			"/api/playback/sessions/" + fixture.StaleID + "/autodj/history", "/api/catalog/query":
			core.ServeHTTP(w, r)
		default:
			t.Error("browser requested an unrelated API")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer api.Close()
	encoded, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, node, "tests/recommendation-history-live-browser-check.mjs")
	cmd.Dir = "../controller"
	cmd.Env = append(os.Environ(), "MUSIC_GO_AUTODJ_BROWSER_ORIGIN="+api.URL, "MUSIC_GO_AUTODJ_BROWSER_FIXTURE="+string(encoded))
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("real history browser checks failed: %v\n%s", err, output)
	}
	t.Log(strings.TrimSpace(string(output)))
}
