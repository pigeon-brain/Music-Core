//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type artworkActionHTTPResult struct {
	status int
	value  map[string]any
	raw    []byte
	header http.Header
	err    error
}

func TestArtworkActionsPostgres(t *testing.T) {
	dsn, worker := os.Getenv("MUSIC_GO_REMOTE_MEDIA_TEST_DSN"), os.Getenv("MUSIC_GO_ARTWORK_NATIVE_WORKER")
	ffmpeg := os.Getenv("MUSIC_GO_ARTWORK_TEST_FFMPEG")
	if dsn == "" || worker == "" && ffmpeg == "" {
		t.Skip("requires disposable PostgreSQL and an artwork renderer")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable database")
	}
	const schema = "probe_artwork_actions"
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.MaxConns, cfg.MinConns = 4, 0
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("pool: %T", err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("synthetic SQL: %T", err)
		}
	}
	exec(`CREATE SCHEMA ` + schema)
	defer pool.Exec(context.Background(), `DROP SCHEMA `+schema+` CASCADE`)
	exec(strings.ReplaceAll(strings.ReplaceAll(artworkStorageFixtureSQL, "CREATE TEMP TABLE", "CREATE TABLE"), " ON COMMIT PRESERVE ROWS", ""))
	exec(`ALTER TABLE libraries ADD COLUMN catalog_revision bigint NOT NULL DEFAULT 1`)
	asset, parent := artworkLocalFixture(t, true, []byte("synthetic audio"))
	const id = "synthetic-action-local"
	const remote = "synthetic-action-remote"
	const duplicate = "synthetic-action-duplicate"
	const token = "synthetic-action-token"
	const other = "synthetic-action-other-token"
	raster := artworkHTTPRaster(t)
	coverFile := filepath.Join(parent, "cover.png")
	if err := os.WriteFile(coverFile, raster, 0600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(token))
	otherDigest := sha256.Sum256([]byte(other))
	exec(`INSERT INTO libraries VALUES('local',$1,$2,'ready'),('remote','remote:synthetic','','unavailable'),('private',$1,$2,'ready')`, asset.Root, asset.Identity)
	exec(`INSERT INTO release_tracks VALUES('track','release','recording'),('remote-track','remote-release','r2')`)
	exec(`INSERT INTO file_assets VALUES($1,'local',$4,$5,$6,$7,'available','{}','track'),($2,'remote','remote','4','0','','unavailable','{}','remote-track'),($3,'local',$4,$5,$6,$7,'available','{}','track'),('private-asset','private',$4,$5,$6,$7,'available','{}','track')`, id, remote, duplicate, asset.Relative, asset.Size, asset.Mtime, asset.Revision)
	exec(`INSERT INTO remote_assets VALUES($1,'remote','external','revision','cover')`, remote)
	exec(`INSERT INTO api_tokens VALUES($1,'viewer','["local","remote"]',false),($2,'other','["local","remote"]',false)`, hex.EncodeToString(digest[:]), hex.EncodeToString(otherDigest[:]))
	var fallback atomic.Int32
	var fallbackBody atomic.Value
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallback.Add(1)
		raw, _ := io.ReadAll(r.Body)
		fallbackBody.Store(raw)
		w.WriteHeader(599)
	}))
	defer backend.Close()
	upstream, _ := url.Parse(backend.URL)
	s := newServer(pool, "synthetic-action-admin", upstream)
	if worker != "" {
		s.artwork = newNativeArtworkRuntime("", 0, worker)
	} else {
		s.artwork = newArtworkRuntime("", 0, func(ctx context.Context, data []byte, size int) ([]byte, string, error) {
			return artworkResizeWithBinary(ctx, ffmpeg, data, size)
		})
	}
	defer s.artwork.close()
	native := s.artwork.render
	var renderer atomic.Value
	renderer.Store(native)
	s.artwork.render = func(ctx context.Context, data []byte, size int) ([]byte, string, error) {
		return renderer.Load().(func(context.Context, []byte, int) ([]byte, string, error))(ctx, data, size)
	}
	web := httptest.NewServer(s)
	defer web.Close()
	client := &http.Client{Timeout: 12 * time.Second}
	request := func(method, operation, assetID, auth string, body any) artworkActionHTTPResult {
		var raw []byte
		if value, ok := body.([]byte); ok {
			raw = value
		} else if body != nil {
			raw, _ = json.Marshal(body)
		}
		r, _ := http.NewRequest(method, web.URL+"/api/assets/"+assetID+"/"+operation, bytes.NewReader(raw))
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		response, err := client.Do(r)
		if err != nil {
			return artworkActionHTTPResult{err: err}
		}
		defer response.Body.Close()
		data, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
		result := artworkActionHTTPResult{status: response.StatusCode, raw: data, header: response.Header, err: err}
		_ = json.Unmarshal(data, &result.value)
		return result
	}
	assert := func(result artworkActionHTTPResult, status int) {
		t.Helper()
		if result.err != nil || result.status != status {
			t.Fatalf("HTTP status=%d expected=%d err=%T body=%s", result.status, status, result.err, result.raw)
		}
	}
	reset := func() {
		renderer.Store(native)
		exec(`DELETE FROM artwork_states;DELETE FROM artwork_overrides;UPDATE api_tokens SET revoked=false,library_ids='["local","remote"]';UPDATE libraries SET status='ready' WHERE id='local';UPDATE release_tracks SET release_id='release' WHERE id='track'`)
	}
	put := func(expected int64) map[string]any {
		return map[string]any{"expected_version": expected, "content_base64": base64.StdEncoding.EncodeToString(raster)}
	}
	readState := func() artworkActionHTTPResult { return request("GET", "artwork-state", id, token, nil) }
	count := func(table string) int {
		t.Helper()
		var n int
		if pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n) != nil {
			t.Fatal("count failed")
		}
		return n
	}

	t.Run("identity-grants-release-isolation", func(t *testing.T) {
		assert(request("GET", "album-identity", id, token, nil), 200)
		assert(readState(), 200)
		assert(request("GET", "artwork-state", "private-asset", token, nil), 404)
		assert(request("GET", "artwork-state", id, "", nil), 401)
		result := request("PATCH", "artwork-state", id, token, map[string]any{"hidden": true, "expected_version": 0})
		assert(result, 200)
		if result.value["version"] != float64(1) || result.value["hidden"] != true || result.header.Get("Cache-Control") != "no-store" {
			t.Fatal("state/header contract")
		}
		shared := request("GET", "artwork-state", duplicate, token, nil)
		assert(shared, 200)
		if shared.value["version"] != float64(1) {
			t.Fatal("same release not shared")
		}
		isolated := request("GET", "artwork-state", duplicate, other, nil)
		assert(isolated, 200)
		if isolated.value["version"] != float64(0) {
			t.Fatal("different user state leaked")
		}
		assert(request("PATCH", "artwork-state", id, token, map[string]any{"hidden": false, "expected_version": 0}), 409)
	})
	t.Run("upload-original-thumbnails-selected-file-reset", func(t *testing.T) {
		reset()
		renderer.Store(func(ctx context.Context, data []byte, size int) ([]byte, string, error) {
			if pool.Stat().AcquiredConns() != 0 {
				return nil, "", errors.New("DB lease held during image validation")
			}
			return native(ctx, data, size)
		})
		var upload bytes.Buffer
		if err := jpeg.Encode(&upload, image.NewGray(image.Rect(0, 0, 3000, 3000)), nil); err != nil {
			t.Fatal(err)
		}
		result := request("PUT", "artwork-override", id, token, map[string]any{
			"expected_version": 0, "content_base64": base64.StdEncoding.EncodeToString(upload.Bytes()),
		})
		assert(result, 200)
		if result.value["custom_artwork"] != true || result.value["hidden"] != false || result.value["version"] != float64(1) {
			t.Fatal("upload contract")
		}
		var data []byte
		var storedDigest string
		if pool.QueryRow(ctx, `SELECT data,digest FROM artwork_overrides WHERE user_id='viewer' AND release_id='release'`).Scan(&data, &storedDigest) != nil {
			t.Fatal("override missing")
		}
		hash := sha256.Sum256(upload.Bytes())
		if !bytes.Equal(data, upload.Bytes()) || storedDigest != hex.EncodeToString(hash[:]) {
			t.Fatal("stored override changed the original bytes")
		}
		original := request("GET", "artwork?size=0", id, token, nil)
		assert(original, 200)
		if original.header.Get("Content-Type") != "image/jpeg" || !bytes.Equal(original.raw, upload.Bytes()) {
			t.Fatal("original response did not preserve the 3000×3000 JPEG")
		}
		if s.artwork.bytes != 0 || len(s.artwork.items) != 0 {
			t.Fatal("original response was cached")
		}
		var cover384 artworkActionHTTPResult
		for _, size := range []int{384, 960} {
			thumbnail := request("GET", fmt.Sprintf("artwork?size=%d", size), duplicate, token, nil)
			assert(thumbnail, 200)
			width, height, err := artworkWebPHeader(thumbnail.raw)
			if err != nil || width != uint64(size) || height != uint64(size) || thumbnail.header.Get("Content-Type") != "image/webp" {
				t.Fatalf("thumbnail %d dimensions/type incorrect: %d×%d, %v", size, width, height, err)
			}
			if size == 384 {
				cover384 = thumbnail
			}
		}
		var oversized bytes.Buffer
		if err := jpeg.Encode(&oversized, largeJPEGTestImage{width: 13001, height: 2000}, nil); err != nil {
			t.Fatal(err)
		}
		assert(request("PUT", "artwork-override", id, token, map[string]any{
			"expected_version": 1, "content_base64": base64.StdEncoding.EncodeToString(oversized.Bytes()),
		}), 413)
		retained := request("GET", "artwork", id, token, nil)
		assert(retained, 200)
		if !bytes.Equal(retained.raw, upload.Bytes()) {
			t.Fatal("oversized upload replaced the existing original")
		}
		result = request("PUT", "artwork-override", id, token, map[string]any{"expected_version": 1, "filename": "cover.png"})
		assert(result, 200)
		selected := request("GET", "artwork", id, token, nil)
		assert(selected, 200)
		if selected.header.Get("Content-Type") != "image/png" || !bytes.Equal(selected.raw, raster) {
			t.Fatal("folder selection did not preserve its original PNG")
		}
		thumbnail := request("GET", "artwork?size=384", duplicate, token, nil)
		assert(thumbnail, 200)
		if thumbnail.header.Get("ETag") == cover384.header.Get("ETag") || bytes.Equal(thumbnail.raw, cover384.raw) {
			t.Fatal("replacing the override returned the cached previous thumbnail")
		}
		result = request("PUT", "artwork-override", id, token, map[string]any{"expected_version": 2, "reset": true})
		assert(result, 200)
		if result.value["version"] != float64(3) || result.value["custom_artwork"] != false || count("artwork_overrides") != 0 {
			t.Fatal("reset contract")
		}
	})
	t.Run("large-baseline-jpeg-override-preserves-original", func(t *testing.T) {
		reset()
		var upload bytes.Buffer
		if err := jpeg.Encode(&upload, largeJPEGTestImage{width: 4500, height: 4500}, nil); err != nil {
			t.Fatal(err)
		}
		assert(request("PUT", "artwork-override", id, token, map[string]any{
			"expected_version": 0, "content_base64": base64.StdEncoding.EncodeToString(upload.Bytes()),
		}), 200)
		original := request("GET", "artwork?size=0", id, token, nil)
		assert(original, 200)
		if original.header.Get("Content-Type") != "image/jpeg" || !bytes.Equal(original.raw, upload.Bytes()) {
			t.Fatal("large baseline override did not preserve the original JPEG bytes")
		}
		thumbnail := request("GET", "artwork?size=384", id, token, nil)
		assert(thumbnail, 200)
		width, height, err := artworkWebPHeader(thumbnail.raw)
		if err != nil || width != 384 || height != 384 || thumbnail.header.Get("Content-Type") != "image/webp" {
			t.Fatalf("large baseline override thumbnail: %d×%d, %v", width, height, err)
		}
	})
	t.Run("large-upload-and-missing-mount", func(t *testing.T) {
		reset()
		large := append(append([]byte{}, raster...), make([]byte, (1<<20)+17)...)
		body := map[string]any{"expected_version": 0, "content_base64": base64.StdEncoding.EncodeToString(large)}
		assert(request("PUT", "artwork-override", id, token, body), 200)
		exec(`UPDATE libraries SET status='unavailable',root='/missing-synthetic-root' WHERE id='local'`)
		assert(request("PUT", "artwork-override", id, token, put(1)), 200)
		assert(request("PUT", "artwork-override", id, token, map[string]any{"expected_version": 2, "reset": true}), 200)
		exec(`UPDATE libraries SET root=$1,status='ready' WHERE id='local'`, asset.Root)
		assert(request("PUT", "artwork-override", remote, token, put(0)), 200)
		assert(request("PUT", "artwork-override", remote, token, map[string]any{"expected_version": 1, "filename": "cover.png"}), 409)
	})
	t.Run("invalid-input-replay-and-error-order", func(t *testing.T) {
		reset()
		raw := []byte(`{"expected_version":0,"reset":true,"unknown":"synthetic"}`)
		assert(request("PUT", "artwork-override", id, token, raw), 599)
		if !bytes.Equal(fallbackBody.Load().([]byte), raw) {
			t.Fatal("compatibility body changed")
		}
		for _, body := range []any{map[string]any{"expected_version": 0}, map[string]any{"expected_version": 0, "reset": true, "content_base64": ""}, map[string]any{"expected_version": 0, "content_base64": "YW Jj"}, map[string]any{"expected_version": 0, "content_base64": "YmFk"}} {
			assert(request("PUT", "artwork-override", id, token, body), 422)
		}
		assert(request("PUT", "artwork-override", id, token, map[string]any{"expected_version": 7}), 409)
		if count("artwork_states") != 0 || count("artwork_overrides") != 0 {
			t.Fatal("invalid request wrote state")
		}
	})
	t.Run("late-revocation-scope-release-and-file-change", func(t *testing.T) {
		for _, mutation := range []struct {
			name   string
			status int
			change func() error
		}{
			{"revoked", 401, func() error {
				_, err := pool.Exec(ctx, `UPDATE api_tokens SET revoked=true WHERE user_id='viewer'`)
				return err
			}},
			{"grants", 404, func() error {
				_, err := pool.Exec(ctx, `UPDATE api_tokens SET library_ids='[]' WHERE user_id='viewer'`)
				return err
			}},
			{"release", 409, func() error {
				_, err := pool.Exec(ctx, `UPDATE release_tracks SET release_id='changed-release' WHERE id='track'`)
				return err
			}},
			{"selected-file", 409, func() error { return os.WriteFile(coverFile, append(append([]byte{}, raster...), 0), 0600) }},
		} {
			t.Run(mutation.name, func(t *testing.T) {
				reset()
				renderer.Store(func(c context.Context, d []byte, size int) ([]byte, string, error) {
					if err := mutation.change(); err != nil {
						return nil, "", err
					}
					return native(c, d, size)
				})
				body := put(0)
				if mutation.name == "selected-file" {
					body = map[string]any{"expected_version": 0, "filename": "cover.png"}
				}
				assert(request("PUT", "artwork-override", id, token, body), mutation.status)
				if count("artwork_states") != 0 || count("artwork_overrides") != 0 {
					t.Fatal("late change published bytes")
				}
				_ = os.WriteFile(coverFile, raster, 0600)
			})
		}
	})
	t.Run("concurrent-first-and-existing-write", func(t *testing.T) {
		for _, version := range []int64{0, 4} {
			reset()
			if version > 0 {
				exec(`INSERT INTO artwork_states VALUES('viewer','release',true,$1)`, version)
			}
			arrived := make(chan struct{}, 2)
			release := make(chan struct{})
			renderer.Store(func(c context.Context, d []byte, size int) ([]byte, string, error) {
				arrived <- struct{}{}
				select {
				case <-release:
				case <-c.Done():
					return nil, "", c.Err()
				}
				return native(c, d, size)
			})
			results := make(chan artworkActionHTTPResult, 2)
			for range 2 {
				go func() { results <- request("PUT", "artwork-override", id, token, put(version)) }()
			}
			for range 2 {
				select {
				case <-arrived:
				case <-time.After(3 * time.Second):
					close(release)
					t.Fatal("both uploads did not reach renderer")
				}
			}
			close(release)
			first, second := <-results, <-results
			if first.status+second.status != 609 || first.err != nil || second.err != nil {
				t.Fatalf("CAS statuses %d / %d", first.status, second.status)
			}
			state := readState()
			assert(state, 200)
			if state.value["version"] != float64(version+1) || count("artwork_overrides") != 1 {
				t.Fatal("CAS wrote twice")
			}
		}
	})
	t.Run("decoder-and-storage-rollback", func(t *testing.T) {
		reset()
		renderer.Store(func(context.Context, []byte, int) ([]byte, string, error) {
			return nil, "", errors.New("synthetic encoder infrastructure failure")
		})
		assert(request("PUT", "artwork-override", id, token, put(0)), 503)
		if count("artwork_states") != 0 {
			t.Fatal("failed encoder changed version")
		}
		renderer.Store(native)
		exec(`CREATE FUNCTION reject_cover() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'synthetic rollback' USING ERRCODE='23514'; END $$; CREATE TRIGGER reject_cover BEFORE INSERT OR UPDATE ON artwork_overrides FOR EACH ROW EXECUTE FUNCTION reject_cover()`)
		assert(request("PUT", "artwork-override", id, token, put(0)), 409)
		exec(`DROP TRIGGER reject_cover ON artwork_overrides;DROP FUNCTION reject_cover()`)
		if count("artwork_states") != 0 || count("artwork_overrides") != 0 {
			t.Fatal("override failure committed version")
		}
	})
	t.Run("actual-Python-route-contracts", func(t *testing.T) {
		fixture := loadArtworkActionContracts(t)
		png, err := base64.StdEncoding.DecodeString(fixture.PNGBase64)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.Mkdir(filepath.Join(parent, "sub"), 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{filepath.Join(asset.Root, "outside.png"), filepath.Join(parent, "sub", "inside.png")} {
			if err = os.WriteFile(name, png, 0600); err != nil {
				t.Fatal(err)
			}
		}
		folder := ""
		for _, item := range fixture.Cases {
			t.Run(item.Name, func(t *testing.T) {
				reset()
				if folder != item.Folder {
					_ = os.Remove(coverFile)
					for index := range 129 {
						name := filepath.Join(parent, fmt.Sprintf("%03d.png", index))
						if item.Folder == "limited" {
							if err = os.WriteFile(name, png, 0600); err != nil {
								t.Fatal(err)
							}
						} else {
							_ = os.Remove(name)
						}
					}
					if item.Folder == "simple" {
						if err = os.WriteFile(coverFile, png, 0600); err != nil {
							t.Fatal(err)
						}
					}
					folder = item.Folder
				}
				assetID, releaseID := id, "release"
				if item.Remote {
					assetID, releaseID = remote, "remote-release"
				}
				if item.InitialState != nil {
					exec(`INSERT INTO artwork_states VALUES('viewer',$1,$2,$3)`, releaseID, item.InitialState.Hidden, item.InitialState.Version)
				}
				if item.InitialOverride {
					exec(`INSERT INTO artwork_overrides VALUES('viewer',$1,$2,'synthetic-digest')`, releaseID, png)
				}
				var body any
				if len(item.Body) != 0 {
					body = []byte(item.Body)
				}
				result := request(item.Method, item.Operation, assetID, token, body)
				assert(result, item.Status)
				want := make(map[string]any, len(item.JSON))
				for key, value := range item.JSON {
					want[key] = value
				}
				if _, ok := want["release_id"]; ok {
					want["release_id"] = releaseID
				}
				if !reflect.DeepEqual(result.value, want) {
					t.Fatalf("Python response differs: got %v, want %v", result.value, want)
				}
				var state artworkActionContractState
				rowErr := pool.QueryRow(ctx, `SELECT hidden,version FROM artwork_states WHERE user_id='viewer' AND release_id=$1`, releaseID).Scan(&state.Hidden, &state.Version)
				if rowErr != nil && !errors.Is(rowErr, pgx.ErrNoRows) {
					t.Fatal(rowErr)
				}
				if state != item.AfterState || (count("artwork_overrides") != 0) != item.AfterOverride {
					t.Fatalf("Python stored state differs: got %+v", state)
				}
			})
		}
	})
	t.Run("shutdown-interrupts-partial-upload", func(t *testing.T) {
		reset()
		reader, writer := io.Pipe()
		defer reader.Close()
		defer writer.Close()
		r, _ := http.NewRequest("PUT", web.URL+"/api/assets/"+id+"/artwork-override", reader)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		done := make(chan error, 1)
		go func() {
			response, err := client.Do(r)
			if err == nil {
				io.Copy(io.Discard, response.Body)
				response.Body.Close()
			}
			done <- err
		}()
		if _, err := writer.Write([]byte(`{"expected_version":0,"content_base64":"`)); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for len(s.artwork.jobs) == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if len(s.artwork.jobs) == 0 {
			t.Fatal("partial upload not admitted")
		}
		closed := make(chan struct{})
		go func() { s.artwork.close(); close(closed) }()
		select {
		case <-closed:
		case <-time.After(2 * time.Second):
			t.Fatal("shutdown retained a blocked upload")
		}
		writer.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("partial upload client retained")
		}
		if count("artwork_states") != 0 || count("artwork_overrides") != 0 {
			t.Fatal("canceled upload committed")
		}
	})
	original, err := os.ReadFile(filepath.Join(asset.Root, filepath.FromSlash(asset.Relative)))
	if err != nil || string(original) != "synthetic audio" {
		t.Fatal("music original changed")
	}
	if fallback.Load() != 1 {
		t.Fatalf("unexpected compatibility requests: %s", strconv.Itoa(int(fallback.Load())))
	}
}
