//go:build linux

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"strings"

	"encoding/binary"
	"errors"
	"github.com/jackc/pgx/v5/pgxpool"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func trackLevelWAV(amplitude float64) []byte {
	const samples = 48000 * 2
	b := make([]byte, 44+samples*2)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(len(b)-8))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], 48000)
	binary.LittleEndian.PutUint32(b[28:], 96000)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], samples*2)
	for i := range samples {
		level := int16(32767 * amplitude * math.Sin(2*math.Pi*1000*float64(i)/48000))
		binary.LittleEndian.PutUint16(b[44+2*i:], uint16(level))
	}
	return b
}

func TestTrackLevelActualFFmpegAndRevisionCache(t *testing.T) {
	binary, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is unavailable")
	}
	root := t.TempDir()
	name := filepath.Join(root, "sample.wav")
	write := func(b []byte) mediaAsset {
		t.Helper()
		if err := os.WriteFile(name, b, 0600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		return mediaAsset{ID: "sample", Root: root, Identity: originalTestIdentity(t, root), Relative: "sample.wav", Size: strconv.FormatInt(info.Size(), 10), Mtime: strconv.FormatInt(info.ModTime().UnixNano(), 10), Revision: info.ModTime().String()}
	}
	runtime := &trackLevelRuntime{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	before := write(trackLevelWAV(.95))
	if !runtime.warm(before, binary) {
		t.Fatal("idle runtime rejected preparation")
	}
	loud, err := runtime.get(ctx, before, "missing-ffmpeg")
	if err != nil || loud <= .1 || loud >= .5 {
		t.Fatalf("actual loud track: %f %v", loud, err)
	}
	hit, err := runtime.get(ctx, before, "missing-ffmpeg")
	if err != nil || hit != loud {
		t.Fatalf("cache did not preserve same revision: %f %v", hit, err)
	}
	after := write(trackLevelWAV(.03))
	if _, err := runtime.get(ctx, before, binary); !errors.Is(err, trackLevelChanged) {
		t.Fatalf("old revision accepted: %v", err)
	}
	quiet, err := runtime.get(ctx, after, binary)
	if err != nil || quiet != 1 {
		t.Fatalf("quiet track boosted or rejected: %f %v", quiet, err)
	}
	silence := write(trackLevelWAV(0))
	if _, err = runtime.get(ctx, silence, binary); !errors.Is(err, trackLevelUnmeasurable) {
		t.Fatalf("silence should remain unmeasured: %v", err)
	}
}

func TestTrackLevelHTTPPostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_TRACK_LEVEL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable database")
	}
	cfg.MaxConns = 1
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	execSQL := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatalf("fixture SQL: %v", err)
		}
	}
	execSQL(`
CREATE TABLE libraries (id text PRIMARY KEY, root text NOT NULL, root_identity text NOT NULL, status text NOT NULL);
CREATE TABLE file_assets (id text PRIMARY KEY, library_id text NOT NULL, relative_path text NOT NULL, size text NOT NULL, mtime_ns text NOT NULL, content_hash text NOT NULL, status text NOT NULL);
CREATE TABLE remote_assets (asset_id text PRIMARY KEY, revision text NOT NULL);
CREATE TABLE api_tokens (digest text PRIMARY KEY, user_id text NOT NULL, library_ids json NOT NULL, revoked boolean NOT NULL);
`)
	root := t.TempDir()
	file := filepath.Join(root, "sample.wav")
	if err := os.WriteFile(file, trackLevelWAV(.95), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	execSQL("INSERT INTO libraries VALUES ('visible',$1,$2,'complete'),('hidden',$1,$2,'complete')", root, originalTestIdentity(t, root))
	execSQL("INSERT INTO file_assets VALUES ('sample','visible','sample.wav',$1,$2,'synthetic-revision','available'),('secret','hidden','sample.wav',$1,$2,'synthetic-revision','available'),('remote','visible','sample.wav',$1,$2,'synthetic-revision','available')", strconv.FormatInt(info.Size(), 10), strconv.FormatInt(info.ModTime().UnixNano(), 10))
	execSQL("INSERT INTO remote_assets VALUES ('remote','synthetic-remote-revision')")
	token := "synthetic-track-level-reader"
	sum := sha256.Sum256([]byte(token))
	execSQL("INSERT INTO api_tokens VALUES ($1,'reader','[\"visible\"]',false)", hex.EncodeToString(sum[:]))
	s := newServer(pool, "synthetic-track-level-owner", nil)
	check := func(id, auth string, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/assets/"+id+"/track-level", nil)
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("unexpected endpoint status: %d, want %d", w.Code, code)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("missing no-store")
		}
		return w
	}
	check("sample", "", 401)
	check("secret", token, 404)
	check("missing", token, 404)
	check("remote", token, 422)
	prepare := func(id string) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		actor, err := s.authenticate(ctx, tx, "Bearer "+token)
		if err != nil {
			t.Fatal(err)
		}
		target := map[string]any{"entry": map[string]any{"asset_id": id}}
		result, err := s.preparePlaybackTrackLevel(ctx, tx, actor, nil, target)
		if err != nil || result["next"] != nil || result["track_level_accepted"] != true {
			t.Fatalf("unexpected level-only preparation: %v, %v", result, err)
		}
	}
	prepare("secret")
	prepare("remote")
	s.trackLevels.mu.Lock()
	unexpected := len(s.trackLevels.flights) != 0 || len(s.trackLevels.cached) != 0
	s.trackLevels.mu.Unlock()
	if unexpected {
		t.Fatal("preparation scheduled an unauthorized or remote asset")
	}
	prepare("sample")
	w := check("sample", token, 200)
	var result map[string]float64
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result) != 1 || result["multiplier"] <= .1 || result["multiplier"] >= .5 {
		t.Fatal("unexpected track measurement")
	}
	execSQL("UPDATE api_tokens SET revoked=true")
	check("sample", token, 401)
}

func TestTrackLevelFLACRecoveryActualDecode(t *testing.T) {
	executable, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("requires FFmpeg")
	}
	root := t.TempDir()
	input, output := filepath.Join(root, "input.wav"), filepath.Join(root, "input.flac")
	if err := os.WriteFile(input, trackLevelWAV(.95), 0600); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command(executable, "-nostdin", "-v", "error", "-i", input, output).Run(); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(output)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	coverage, ok := trackLevelFLACCoverage(f)
	if !ok {
		t.Fatal("missing STREAMINFO")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	value, _, err := runTrackLevel(ctx, executable, f, &coverage)
	if err != nil || value <= 0 || value >= 1 || !coverage.complete() {
		t.Fatalf("actual recovery decode %f %v %d/%d", value, err, coverage.decoded/2, coverage.expected)
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	brokenPath := filepath.Join(root, "truncated.flac")
	if err := os.WriteFile(brokenPath, data[:len(data)/2], 0600); err != nil {
		t.Fatal(err)
	}
	broken, err := os.Open(brokenPath)
	if err != nil {
		t.Fatal(err)
	}
	defer broken.Close()
	coverage, ok = trackLevelFLACCoverage(broken)
	if !ok {
		t.Fatal("invalid test header")
	}
	_, _, err = runTrackLevel(ctx, executable, broken, &coverage)
	if err == nil && coverage.complete() {
		t.Fatal("material truncation accepted")
	}
}
