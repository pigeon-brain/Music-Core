package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	syntheticAnalyzed = "f0000000-0000-4000-8000-000000000001"
	syntheticPending  = "f0000000-0000-4000-8000-000000000002"
	syntheticForeign  = "f0000000-0000-4000-8000-000000000003"
)

func syntheticTrackVector(first float32) string {
	var data [trackEmbeddingBytes]byte
	binary.LittleEndian.PutUint32(data[:], math.Float32bits(first))
	return base64.StdEncoding.EncodeToString(data[:])
}

func TestTrackAnalysisRejectsUntrustedShapes(t *testing.T) {
	valid := `{"asset_ids":["` + syntheticAnalyzed + `"]}`
	if ids, err := parseTrackAnalysisIDs([]byte(valid)); err != nil || len(ids) != 1 || ids[0] != syntheticAnalyzed {
		t.Fatalf("valid request rejected: %v", err)
	}
	for _, raw := range []string{
		`{"asset_ids":[]}`, `{"asset_ids":null}`, `{"asset_ids":[123]}`,
		`{"asset_ids":["` + syntheticAnalyzed + `","` + syntheticAnalyzed + `"]}`,
		`{"asset_ids":["` + strings.ToUpper(syntheticAnalyzed) + `"]}`,
		`{"asset_ids":["` + syntheticAnalyzed + `"],"asset_ids":["` + syntheticPending + `"]}`,
		`{"asset_ids":["` + syntheticAnalyzed + `"],"server":"synthetic"}`, valid + `{}`,
	} {
		if _, err := parseTrackAnalysisIDs([]byte(raw)); err == nil {
			t.Errorf("malformed request accepted: %s", raw)
		}
	}

	maximum := make([]string, trackAnalysisMaxAssets+1)
	for i := range maximum {
		maximum[i] = fmt.Sprintf("f0000000-0000-4000-8000-%012d", i)
	}
	for _, n := range []int{trackAnalysisMaxAssets, len(maximum)} {
		data, _ := json.Marshal(map[string][]string{"asset_ids": maximum[:n]})
		if _, err := parseTrackAnalysisIDs(data); (err == nil) != (n == trackAnalysisMaxAssets) {
			t.Fatalf("max asset boundary failed for %d IDs", n)
		}
	}

	ids := []string{syntheticAnalyzed, syntheticPending}
	embedding := syntheticTrackVector(.125)
	positive := `{"id":"` + syntheticAnalyzed + `","embedding":"` + embedding + `","title":"synthetic provider detail"}`
	pending := `{"id":"` + syntheticPending + `","embedding":null}`
	if result, err := parseTrackEmbeddings([]byte(`{"tracks":[`+positive+`,`+pending+`]}`), ids); err != nil || result[syntheticAnalyzed] == "" || result[syntheticPending] != "" {
		t.Fatalf("valid mixed response rejected: %v", err)
	}
	for name, raw := range map[string]string{
		"duplicate rows": `{"tracks":[` + positive + `,` + positive + `]}`,
		"duplicate key":  `{"tracks":[` + positive + `],"tracks":[]}`,
		"wrong asset":    strings.Replace(`{"tracks":[`+positive+`]}`, syntheticAnalyzed, syntheticForeign, 1),
		"wrong vector":   strings.Replace(`{"tracks":[`+positive+`]}`, embedding, "AQ==", 1),
		"nonfinite":      strings.Replace(`{"tracks":[`+positive+`]}`, embedding, syntheticTrackVector(float32(math.Inf(1))), 1),
		"all zero":       strings.Replace(`{"tracks":[`+positive+`]}`, embedding, syntheticTrackVector(0), 1),
		"missing vector": `{"tracks":[{"id":"` + syntheticAnalyzed + `"}]}`,
		"wrong envelope": `{"tracks":null}`,
	} {
		if _, err := parseTrackEmbeddings([]byte(raw), ids); err == nil {
			t.Errorf("malformed provider response accepted: %s", name)
		}
	}
}

func TestTrackAnalysisProviderLimitAndRedirect(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/api/sync" {
			t.Error("redirect was followed")
			return
		}
		http.Redirect(w, r, "/untrusted", http.StatusFound)
	}))
	defer upstream.Close()
	provider, err := newAudioMuseProvider(upstream.URL, analysisTestToken, "synthetic-core")
	if err != nil {
		t.Fatal(err)
	}
	defer provider.close()
	for range cap(provider.trackChecks) {
		provider.trackChecks <- struct{}{}
	}
	if _, reason := provider.trackEmbeddings(context.Background(), []string{syntheticAnalyzed}); reason != "provider_busy" || hits.Load() != 0 {
		t.Fatal("admission limit did not prevent provider I/O")
	}
	<-provider.trackChecks
	if _, reason := provider.trackEmbeddings(context.Background(), []string{syntheticAnalyzed}); reason != "provider_rejected" || hits.Load() != 1 {
		t.Fatal("redirect was not rejected")
	}
}

func TestTrackAnalysisHTTPPostgres(t *testing.T) {
	ctx, s, fixture := scanJobsPostgresFixture(t)
	scanJobsSQL(t, ctx, s.pool, `CREATE TABLE file_assets(id varchar PRIMARY KEY,library_id varchar NOT NULL,
 content_hash varchar NOT NULL DEFAULT 'synthetic-old',size varchar NOT NULL DEFAULT '4',
 mtime_ns varchar NOT NULL DEFAULT '1',added_at varchar NOT NULL DEFAULT '1',status varchar NOT NULL DEFAULT 'available');
 CREATE TABLE remote_assets(asset_id varchar PRIMARY KEY,source_id varchar,revision varchar);
 UPDATE libraries SET status='complete';`)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO file_assets(id,library_id) VALUES($1,$4),($2,$4),($3,$5)`,
		syntheticAnalyzed, syntheticPending, syntheticForeign, fixture.LibraryID, fixture.SecondLibraryID)
	cfg := s.pool.Config().Copy()
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s.pool, s.upstream, s.proxy = pool, nil, nil
	s.discovery = &discoveryRuntime{}

	var hits atomic.Int32
	var mode atomic.Value
	mode.Store("normal")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.URL.Path == "/plugins/musiccore_revisions/tracks" {
			if r.Header.Get("Authorization") != "Bearer "+analysisTestToken ||
				r.Header.Get("X-MusicCore-Revision-Token") != "synthetic-revision-test" ||
				query.Get("server") != "synthetic-core" || query.Get("ids") != syntheticPending+","+syntheticAnalyzed {
				t.Error("incorrect receipt request")
			}
			digest := trackEmbeddingDigest(syntheticTrackVector(.125))
			if mode.Load() == "wrong_embedding" {
				digest = strings.Repeat("c", 64)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"tracks": []map[string]string{{
				"id": syntheticAnalyzed, "audio_sha256": strings.Repeat("a", 64), "embedding_sha256": digest,
			}}})
			return
		}
		hits.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/api/sync" || r.Header.Get("Authorization") != "Bearer "+analysisTestToken ||
			len(query) != 3 || query.Get("server") != "synthetic-core" || query.Get("include_embeddings") != "true" ||
			query.Get("ids") != syntheticPending+","+syntheticAnalyzed {
			t.Error("unexpected provider request or scope")
			w.WriteHeader(400)
			return
		}
		probeCtx, cancel := context.WithTimeout(r.Context(), 500*time.Millisecond)
		defer cancel()
		lease, err := pool.Acquire(probeCtx)
		if err != nil {
			t.Error("provider I/O started with the authorization DB lease held")
			return
		}
		defer lease.Release()
		switch mode.Load() {
		case "changed":
			if _, err := lease.Exec(probeCtx, `UPDATE file_assets SET content_hash='synthetic-new' WHERE id=$1`, syntheticAnalyzed); err != nil {
				t.Error("synthetic revision update failed")
			}
		case "remote_changed":
			if _, err := lease.Exec(probeCtx, `UPDATE remote_assets SET revision='synthetic-next-revision' WHERE asset_id=$1`, syntheticAnalyzed); err != nil {
				t.Error("synthetic remote revision update failed")
			}
		case "oversized":
			io.WriteString(w, strings.Repeat(" ", analysisStatusMaxBytes+1))
			return
		case "revoked":
			if _, err := lease.Exec(probeCtx, `UPDATE api_tokens SET revoked=true`); err != nil {
				t.Error("synthetic access update failed")
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tracks": []map[string]any{{
			"id": syntheticAnalyzed, "embedding": syntheticTrackVector(.125), "title": "synthetic-private-title",
		}}})
	}))
	defer upstream.Close()
	provider, err := newAudioMuseProvider(upstream.URL, analysisTestToken, "synthetic-core")
	if err != nil {
		t.Fatal(err)
	}
	defer provider.close()

	request := func(token, path, body string, code int) trackAnalysisResult {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/discovery/track-analysis"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		raw := w.Body.String()
		if w.Code != code || w.Header().Get("Cache-Control") != "no-store" ||
			strings.Contains(raw, "synthetic-private") || strings.Contains(raw, "embedding") || strings.Contains(raw, "content_hash") {
			t.Fatalf("invalid public contract: status=%d, body=%s", w.Code, raw)
		}
		var result trackAnalysisResult
		if code == 200 && (json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Scope != "tracks" ||
			result.Provider != "audiomuse" || len(result.Tracks) != 2) {
			t.Fatalf("invalid track response: %s", raw)
		}
		if code == 200 && !strings.Contains(raw, `"revision_verified":false`) {
			t.Fatal("revision uncertainty must be explicit in JSON")
		}
		return result
	}
	user := scanJobsRuntimeReader
	body := `{"asset_ids":["` + syntheticPending + `","` + syntheticAnalyzed + `"]}`
	if value := request(user, "", body, 200); value.Tracks[0].Reason != "not_configured" || value.Tracks[0].State != "unavailable" {
		t.Fatal("unconfigured provider did not expose safe reason")
	}
	s.discovery.provider = provider
	request("", "", body, 401)
	request(user, "?server=wrong", body, 422)
	request(user, "", body+strings.Repeat(" ", trackAnalysisMaxInput), 422)
	request(user, "", strings.Replace(body, syntheticPending, syntheticForeign, 1), 404)
	if hits.Load() != 0 {
		t.Fatal("unavailable or unauthorized ID was sent to provider")
	}
	provider.revisionToken = "synthetic-revision-test"
	for _, tc := range []struct {
		mode, hash, state string
		verified          bool
	}{
		{"normal", strings.Repeat("a", 64), "current_revision", true},
		{"normal", strings.Repeat("b", 64), "previous_revision", false},
		{"wrong_embedding", strings.Repeat("a", 64), "analysis_data_present", false},
		{"normal", "", "analysis_data_present", false},
	} {
		mode.Store(tc.mode)
		scanJobsSQL(t, ctx, pool, `UPDATE file_assets SET content_hash=$1 WHERE id=$2`, tc.hash, syntheticAnalyzed)
		result := request(user, "", body, 200).Tracks[1]
		if result.State != tc.state || result.RevisionVerified != tc.verified {
			t.Fatalf("unexpected revision classification for %s: %#v", tc.mode, result)
		}
	}
	provider.revisionToken = ""
	hits.Store(0)
	mode.Store("normal")

	value := request(user, "", body, 200)
	if value.Tracks[0].AssetID != syntheticPending || value.Tracks[0].State != "unconfirmed" ||
		value.Tracks[1].AssetID != syntheticAnalyzed || value.Tracks[1].State != "analysis_data_present" {
		t.Fatal("evidence does not preserve input order and exact identity")
	}
	mode.Store("changed")
	value = request(user, "", body, 200)
	if value.Tracks[1].State != "unconfirmed" || value.Tracks[1].Reason != "file_changed" || value.Tracks[1].RevisionVerified {
		t.Fatal("evidence survived a concurrent file revision change")
	}
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO remote_assets VALUES($1,$2,'synthetic-remote-revision')`, syntheticAnalyzed, fixture.LibraryID)
	mode.Store("remote_changed")
	value = request(user, "", body, 200)
	if value.Tracks[1].State != "unconfirmed" || value.Tracks[1].Reason != "file_changed" {
		t.Fatal("evidence survived a concurrent remote revision change")
	}
	mode.Store("oversized")
	value = request(user, "", body, 200)
	if value.Tracks[1].State != "unavailable" || value.Tracks[1].Reason != "invalid_response" {
		t.Fatal("oversized provider body was accepted")
	}
	mode.Store("revoked")
	request(user, "", body, 401)
	request(user, "", body, 401)
	if hits.Load() != 5 {
		t.Fatalf("unexpected provider requests: %d", hits.Load())
	}
}

func TestVocalVersionExclusionsUseCoreTitleRulesInPostgres(t *testing.T) {
	ctx, s, _ := scanJobsPostgresFixture(t)
	query, err := parseTracksQuery([]byte(`{"rule":{"kind":"not","children":[{"kind":"any","children":[
		{"kind":"condition","field":"title","op":"contains","value":"off voice"},
		{"kind":"condition","field":"title","op":"contains","value":"off-voice"},
		{"kind":"condition","field":"title","op":"contains","value":"off vocal"},
		{"kind":"condition","field":"title","op":"contains","value":"off-vocal"},
		{"kind":"condition","field":"title","op":"contains","value":"instrumental"}]}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	titles := []string{"Theme", "Theme (OFF VOICE)", "Theme (Off-Voice)", "Theme ＯＦＦ　ＶＯＣＡＬ", "Theme (OFF-VOCAL)", "Theme [INSTRUMENTAL]"}
	for index, title := range titles {
		plan := tracksPlan{joined: make(map[string]bool), args: []any{normalized(title)}}
		where, err := plan.rule(query.Rule)
		if err != nil {
			t.Fatal(err)
		}
		var included bool
		err = s.pool.QueryRow(ctx, `SELECT (`+where+`) FROM (SELECT jsonb_build_object('title',jsonb_build_array($1::text)) AS texts) ci`, plan.args...).Scan(&included)
		if err != nil || included != (index == 0) {
			t.Errorf("%s included=%v (%v)", title, included, err)
		}
	}
}
