package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

//go:embed native_boundary_fixture.json
var nativeBoundaryFixture []byte

func TestNativeRegisteredAPIBoundariesPostgres(t *testing.T) {
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	s, err := newStandaloneServer(ctx, pool, "synthetic-boundary-owner", standaloneSettings{
		transcode:    transcodeConfig{Directory: filepath.Join(cache, "transcodes"), Binary: "ffmpeg", CacheBytes: 16 << 20, MaxJobs: 2},
		offlineBytes: 64 << 20, artworkDirectory: filepath.Join(cache, "artwork"), artworkBytes: 16 << 20, artworkJobs: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.closeRuntime)
	digest := sha256.Sum256([]byte("synthetic-boundary-reader"))
	scanJobsSQL(t, ctx, pool, `INSERT INTO api_tokens(id,user_id,digest,library_ids,revoked) VALUES('reader','reader',$1,'[]',false)`, hex.EncodeToString(digest[:]))
	var cases []struct {
		Method, Path, Raw, Actor string
		Status                   int
	}
	if err := json.Unmarshal(nativeBoundaryFixture, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.Method, c.Path, strings.NewReader(c.Raw)).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		if c.Actor != "absent" {
			r.Header.Set("Authorization", "Bearer synthetic-boundary-"+c.Actor)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != c.Status {
			t.Errorf("%s %s %s: native%d original%d", c.Method, c.Path, c.Actor, w.Code, c.Status)
		}
	}
	t.Logf("original registered boundaries=%d", len(cases))
}
