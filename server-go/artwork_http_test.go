package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	execos "os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fernet/fernet-go"
	"github.com/jackc/pgx/v5/pgxpool"
)

func artworkHTTPRaster(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 12, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 12; x++ {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x * 20), uint8(y * 25), 80, 255})
		}
	}
	var output bytes.Buffer
	if err := png.Encode(&output, img); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

// Add legal JPEG comment segments to produce a large source without spending
// time generating a giant image or storing a fixture in Git.
func artworkHTTPPaddedJPEG(t *testing.T, minBytes int) []byte {
	t.Helper()
	var jpegBytes bytes.Buffer
	if err := jpeg.Encode(&jpegBytes, image.NewGray(image.Rect(0, 0, 3000, 3000)), nil); err != nil {
		t.Fatal(err)
	}
	original := jpegBytes.Bytes()
	padding := bytes.Repeat([]byte{'x'}, 65533)
	result := make([]byte, 0, minBytes+len(padding)+len(original))
	result = append(result, original[:2]...)
	for len(result)+len(original)-2 < minBytes {
		result = append(result, 0xff, 0xfe, 0xff, 0xff)
		result = append(result, padding...)
	}
	return append(result, original[2:]...)
}

func artworkHTTPID3(picture []byte) []byte {
	syncsafe := func(n int) []byte {
		return []byte{byte(n>>21) & 127, byte(n>>14) & 127, byte(n>>7) & 127, byte(n) & 127}
	}
	apic := []byte{1, 'i', 'm', 'a', 'g', 'e', '/', 'j', 'p', 'e', 'g', 0, 3, 0xff, 0xfe, 0, 0}
	size := len(apic) + len(picture)
	audio := make([]byte, 0, size+20)
	audio = append(audio, 'I', 'D', '3', 4, 0, 0)
	audio = append(audio, syncsafe(size+10)...)
	audio = append(audio, 'A', 'P', 'I', 'C')
	audio = append(audio, syncsafe(size)...)
	audio = append(audio, 0, 0)
	audio = append(audio, apic...)
	audio = append(audio, picture...)
	return audio
}

func TestArtworkHTTPPostgres(t *testing.T) {
	testArtworkHTTPPostgres(t, "", nil)
}

func TestArtworkNativeHTTPPostgres(t *testing.T) {
	binary := os.Getenv("MUSIC_GO_ARTWORK_NATIVE_WORKER")
	if binary == "" {
		t.Skip("requires explicitly built native artwork worker")
	}
	testArtworkHTTPPostgres(t, binary, nil)
}

type artworkHTTPTestRequest func(method, path, etag string) *httptest.ResponseRecorder

// Both renderers use the same real TCP routes, disposable PostgreSQL state,
// checked local files and synthetic OpenSubsonic provider. A measurement
// callback disables SSD caching without changing the request/auth boundaries.
func testArtworkHTTPPostgres(t *testing.T, nativeBinary string, measure func(artworkHTTPTestRequest, *artworkRuntime, string, string, []byte)) {
	dsn := os.Getenv("MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	if dsn == "" || !transcodeSupported {
		t.Skip("requires Linux disposable PostgreSQL")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable DB")
	}
	cfg.MaxConns, cfg.MinConns = 1, 0
	cfg.MaxConnLifetime, cfg.MaxConnIdleTime = time.Hour, time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("synthetic artwork SQL: %T", err)
		}
	}
	exec(artworkStorageFixtureSQL)
	const local = "00000000-0000-4000-8000-000000004501"
	const remote = "00000000-0000-4000-8000-000000004502"
	const token = "synthetic-artwork-http-user"
	const password = "synthetic-artwork-http-password"
	const revision = "synthetic-remote-revision"
	const remoteSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "synthetic.bin")
	if err := os.WriteFile(path, []byte("WXYZ"), 0600); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	rootInfo, _ := os.Stat(root)
	stat := reflect.Indirect(reflect.ValueOf(rootInfo.Sys()))
	mounts, _ := os.ReadFile("/proc/self/mountinfo")
	identity, err := originalRootIdentity(root, string(mounts), stat.FieldByName("Dev").Uint(), stat.FieldByName("Ino").Uint())
	if err != nil {
		t.Fatal(err)
	}
	raster := artworkHTTPRaster(t)
	if measure != nil {
		for _, example := range artworkRenderCases(t) {
			if example.Name == "png_RGB_384" {
				raster, err = base64.StdEncoding.DecodeString(example.Data)
				if err != nil {
					t.Fatal("synthetic HTTP measurement fixture")
				}
				break
			}
		}
	}
	if err := os.WriteFile(filepath.Join(root, "Front.PNG"), raster, 0600); err != nil {
		t.Fatal(err)
	}
	sha := sha256.Sum256([]byte("WXYZ"))
	localSHA := hex.EncodeToString(sha[:])
	digest := sha256.Sum256([]byte(token))
	exec(`INSERT INTO libraries VALUES('local',$1,$2,'ready'),('remote','navidrome:synthetic','synthetic','ready')`, root, identity)
	exec(`INSERT INTO release_tracks VALUES('local-track','local-release','r1'),('remote-track','remote-release','r2')`)
	exec(`INSERT INTO api_tokens VALUES($1,'viewer','["local","remote"]',false)`, hex.EncodeToString(digest[:]))
	exec(`INSERT INTO file_assets VALUES($1,'local','synthetic.bin','4',$3,$4,'available','{}','local-track'),($2,'remote','external','4','0','','available','{"codec":"FLAC"}','remote-track')`, local, remote, strconv.FormatInt(info.ModTime().UnixNano(), 10), localSHA)
	exec(`INSERT INTO remote_assets VALUES($1,'remote','external',$2,'synthetic cover:/한글')`, remote, revision)
	exec(`INSERT INTO remote_originals VALUES($1,$2,1,$3,4,0)`, remote, revision, remoteSHA)
	var calls atomic.Int32
	var mutation atomic.Bool
	var broken atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/rest/getCoverArt.view" || r.ParseForm() != nil {
			t.Error("provider request contract")
			http.Error(w, "bad", 500)
			return
		}
		form := r.PostForm
		md := md5.Sum([]byte(password + form.Get("s")))
		if form.Get("id") != "synthetic cover:/한글" || form.Get("u") != "viewer" || form.Get("t") != hex.EncodeToString(md[:]) || len(form.Get("s")) != 24 || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("provider credentials/request")
			http.Error(w, "bad", 500)
			return
		}
		// Reacquiring a pool with one connection proves I/O owns no DB lease.
		acquire, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		conn, err := pool.Acquire(acquire)
		if err != nil {
			t.Error("DB connection held during remote I/O")
			http.Error(w, "bad", 500)
			return
		}
		conn.Release()
		if mutation.Load() {
			if _, err := pool.Exec(ctx, `UPDATE api_tokens SET revoked=true`); err != nil {
				t.Error("synthetic late revoke failed")
			}
		}
		w.Header().Set("Content-Type", "text/plain") // Real magic, not provider MIME, selects the image.
		if broken.Load() {
			w.Write([]byte{0xff, 0xd8, 0xff})
			return
		}
		w.Write(raster)
	}))
	defer provider.Close()
	backend, _ := url.Parse("http://127.0.0.1:1")
	s := newServer(pool, "synthetic-artwork-http-admin", backend)
	s.remote = newRemoteSourcesRuntime()
	defer s.remote.close()
	cacheDirectory := filepath.Join(t.TempDir(), "go-webp-v1")
	if measure != nil {
		cacheDirectory = ""
	}
	if nativeBinary == "" {
		s.artwork = newArtworkRuntime(cacheDirectory, 16<<20, artworkResize)
	} else {
		s.artwork = newNativeArtworkRuntime(cacheDirectory, 16<<20, nativeBinary)
	}
	defer s.artwork.close()
	key := fernet.Key(sha256.Sum256(append([]byte("music-core:source-credentials:v1\x00"), s.mediaSecret...)))
	plain, _ := json.Marshal([]string{"remote", password})
	credential, err := fernet.EncryptAndSign(plain, &key)
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO remote_sources VALUES('remote','navidrome',$1,'viewer',$2,true,1)`, provider.URL, string(credential))
	httpServer := httptest.NewServer(s)
	defer httpServer.Close()
	client := httpServer.Client()
	client.Timeout = 10 * time.Second
	request := func(method, path, etag string) *httptest.ResponseRecorder {
		t.Helper()
		r, err := http.NewRequestWithContext(ctx, method, httpServer.URL+path, nil)
		if err != nil {
			t.Fatal("synthetic artwork HTTP request")
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("If-None-Match", etag)
		response, err := client.Do(r)
		if err != nil {
			t.Fatalf("synthetic artwork TCP request: %T", err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(io.LimitReader(response.Body, artworkOriginalMaxBytes+1))
		if err != nil || len(body) > artworkOriginalMaxBytes {
			t.Fatal("synthetic artwork response bounds")
		}
		w := httptest.NewRecorder()
		for key, values := range response.Header {
			w.Header()[key] = append([]string(nil), values...)
		}
		w.WriteHeader(response.StatusCode)
		w.Write(body)
		return w
	}
	if measure != nil {
		measure(request, s.artwork, "/api/assets/"+local+"/artwork", "/api/assets/"+remote+"/artwork", raster)
		return
	}
	t.Run("original_bytes_no_cache_and_conditional_ignored", func(t *testing.T) {
		for i := 0; i < 2; i++ {
			w := request("GET", "/api/assets/"+local+"/artwork", "*")
			if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), raster) || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("ETag") != "" {
				t.Fatal("original response")
			}
		}
		if len(s.artwork.items) != 0 || s.artwork.diskCount != 0 {
			t.Fatal("original retained")
		}
	})
	t.Run("real_thumbnail_and_authorized_304", func(t *testing.T) {
		w := request("GET", "/api/assets/"+local+"/artwork?size=384", "")
		if w.Code != 200 || artworkImageType(w.Body.Bytes()) != "image/webp" {
			t.Fatal("native FFmpeg thumbnail")
		}
		w = request("GET", "/api/assets/"+local+"/artwork?size=384", "W/"+w.Header().Get("ETag"))
		if w.Code != 304 || w.Body.Len() != 0 {
			t.Fatal("304 response")
		}
		exec(`UPDATE api_tokens SET library_ids='["remote"]'`)
		w = request("GET", "/api/assets/"+local+"/artwork?size=384", "*")
		if w.Code != 404 {
			t.Fatal("cache bypassed permission")
		}
		exec(`UPDATE api_tokens SET library_ids='["local","remote"]'`)
	})
	t.Run("embedded_large_original_and_thumbnail", func(t *testing.T) {
		const embedded = "00000000-0000-4000-8000-000000004504"
		if err := os.Mkdir(filepath.Join(root, "embedded"), 0700); err != nil {
			t.Fatal(err)
		}
		mp3 := filepath.Join(root, "embedded", "test.mp3")
		audio, err := execos.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-f", "lavfi", "-i", "anullsrc=r=44100:cl=mono", "-t", "0.25", "-write_id3v2", "0", "-f", "mp3", "pipe:1").Output()
		if err != nil {
			t.Fatalf("synthesize MP3: %v", err)
		}
		picture := artworkHTTPPaddedJPEG(t, 13<<20)
		write := func(picture []byte) {
			t.Helper()
			if err := os.WriteFile(mp3, append(artworkHTTPID3(picture), audio...), 0600); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(mp3)
			if err != nil {
				t.Fatal(err)
			}
			exec(`INSERT INTO file_assets VALUES($1,'local','embedded/test.mp3',$2,$3,'','available','{"has_embedded_art":true}','local-track')
 ON CONFLICT (id) DO UPDATE SET size=EXCLUDED.size,mtime_ns=EXCLUDED.mtime_ns`, embedded, strconv.FormatInt(info.Size(), 10), strconv.FormatInt(info.ModTime().UnixNano(), 10))
		}
		write(picture)
		sidecar := filepath.Join(root, "embedded", "cover.png")
		if err := os.WriteFile(sidecar, raster, 0600); err != nil {
			t.Fatal(err)
		}
		state, err := s.readArtworkState(ctx, "Bearer "+token, embedded, false)
		if err != nil {
			t.Fatal(err)
		}
		local, err := openArtworkLocal(ctx, state.asset, false, 384)
		if err != nil {
			t.Fatal(err)
		}
		// A prior backend selected this smaller sidecar for the identical file
		// identities. Seed the old key before requesting through HTTP.
		oldKey := strings.Replace(local.key, "go-webp-v5-folder-resolution", "go-webp-v4-folder-resolution", 1)
		local.close()
		key, err := json.Marshal(oldKey)
		if err != nil {
			t.Fatal(err)
		}
		sidecarThumb, _, err := s.artwork.render(ctx, raster, 384)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.artwork.get(ctx, string(key), 384, 0, func(context.Context) (artworkBytes, error) {
			return artworkBytes{sidecarThumb, "image/webp"}, nil
		}); err != nil {
			t.Fatal(err)
		}
		endpoint := "/api/assets/" + embedded + "/artwork"
		original := request("GET", endpoint+"?size=0", "")
		if original.Code != 200 || original.Header().Get("Content-Type") != "image/jpeg" || !bytes.Equal(original.Body.Bytes(), picture) {
			t.Fatalf("embedded original changed or unavailable: %d", original.Code)
		}
		thumbnail := request("GET", endpoint+"?size=384", "")
		width, height, err := artworkWebPHeader(thumbnail.Body.Bytes())
		if thumbnail.Code != 200 || err != nil || width != 384 || height != 384 || artworkImageType(thumbnail.Body.Bytes()) != "image/webp" {
			t.Fatalf("embedded thumbnail failed: %d %dx%d", thumbnail.Code, width, height)
		}
		if bytes.Equal(thumbnail.Body.Bytes(), sidecarThumb) {
			t.Fatal("served the persisted pre-policy sidecar thumbnail")
		}
		if err := os.Remove(sidecar); err != nil {
			t.Fatal(err)
		}
		write(artworkHTTPPaddedJPEG(t, artworkOriginalMaxBytes+1))
		for _, size := range []string{"0", "384"} {
			over := request("GET", endpoint+"?size="+size, "")
			if over.Code != 413 {
				t.Fatalf("oversized embedded artwork returned %d", over.Code)
			}
		}
	})
	t.Run("hidden_normal_offline_ignores_and_HEAD", func(t *testing.T) {
		exec(`INSERT INTO artwork_states VALUES('viewer','local-release',true,1)`)
		if w := request("GET", "/api/assets/"+local+"/artwork", ""); w.Code != 204 {
			t.Fatal("hidden response")
		}
		w := request("HEAD", "/api/offline/assets/"+local+"/artwork?revision="+localSHA, "*")
		if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != strconv.Itoa(len(raster)) {
			t.Fatal("offline raw HEAD")
		}
		exec(`DELETE FROM artwork_states`)
	})
	t.Run("custom_bypasses_missing_mount_only_normal", func(t *testing.T) {
		thumb, _, err := s.artwork.render(ctx, raster, 384)
		if err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256(thumb)
		exec(`INSERT INTO artwork_overrides VALUES('viewer','local-release',$1,$2)`, thumb, hex.EncodeToString(hash[:]))
		exec(`UPDATE libraries SET root='/synthetic/nonexistent' WHERE id='local'`)
		w := request("GET", "/api/assets/"+local+"/artwork", "")
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), thumb) {
			t.Fatal("custom normal bypass")
		}
		w = request("GET", "/api/offline/assets/"+local+"/artwork?revision="+localSHA, "")
		if w.Code != 409 {
			t.Fatal("offline checked mount")
		}
		exec(`UPDATE libraries SET root=$1 WHERE id='local'`, root)
		exec(`DELETE FROM artwork_overrides`)
	})
	t.Run("remote_original_not_retained_thumbnail_TTL_and_offline", func(t *testing.T) {
		before := calls.Load()
		for i := 0; i < 2; i++ {
			w := request("GET", "/api/assets/"+remote+"/artwork", "")
			if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), raster) {
				t.Fatal("remote original")
			}
		}
		if calls.Load() != before+2 {
			t.Fatal("remote original was cached")
		}
		w := request("GET", "/api/assets/"+remote+"/artwork?size=960", "")
		if w.Code != 200 {
			t.Fatal("remote thumbnail")
		}
		before = calls.Load()
		w = request("HEAD", "/api/offline/assets/"+remote+"/artwork?revision="+remoteSHA, "*")
		if w.Code != 200 || w.Body.Len() != 0 || calls.Load() != before {
			t.Fatal("offline uses 960 thumbnail cached with verified version")
		}
		exec(`UPDATE remote_sources SET enabled=false`)
		w = request("GET", "/api/assets/"+remote+"/artwork?size=960", "*")
		if w.Code == 200 || w.Code == 304 {
			t.Fatal("cache bypassed disabled source")
		}
		exec(`UPDATE remote_sources SET enabled=true`)
	})
	t.Run("remote_decoder_failure_does_not_hide_repaired_image", func(t *testing.T) {
		broken.Store(true)
		w := request("GET", "/api/assets/"+remote+"/artwork?size=384", "")
		broken.Store(false)
		if w.Code != 502 {
			t.Fatal("broken remote pixels were accepted")
		}
		w = request("GET", "/api/assets/"+remote+"/artwork?size=384", "")
		if w.Code != 200 {
			t.Fatal("negative cache masked repaired remote pixels")
		}
	})
	t.Run("late_revoke_cannot_publish_original", func(t *testing.T) {
		mutation.Store(true)
		w := request("GET", "/api/assets/"+remote+"/artwork", "")
		mutation.Store(false)
		if w.Code != 401 || bytes.Contains(w.Body.Bytes(), raster) {
			t.Fatal("late revoke returned bytes")
		}
		exec(`UPDATE api_tokens SET revoked=false`)
	})
}
