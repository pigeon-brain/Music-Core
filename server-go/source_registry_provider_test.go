package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

//go:embed source_registry_provider_fixture.json
var sourceRegistryProviderFixture []byte

const sourceRegistryTestUser = "synthetic-user-계정"
const sourceRegistryTestPassword = "synthetic-password-🔒"
const sourceRegistryTestOK = `{"subsonic-response":{"status":"ok","version":"1.16.1","serverVersion":"synthetic"}}`

func TestSourceRegistryProviderPythonTCP(t *testing.T) {
	var fixture struct {
		Cases []struct {
			Name      string         `json:"name"`
			Raw       []byte         `json:"raw_b64"`
			Status    int            `json:"status"`
			Encoding  string         `json:"encoding"`
			Method    string         `json:"method"`
			Expected  map[string]any `json:"expected"`
			Detail    string         `json:"detail"`
			GoDetail  string         `json:"go_detail"`
			ErrorType string         `json:"error_type"`
		}
		Routes []struct {
			Operation string `json:"operation"`
			Status    int    `json:"status"`
			Calls     []struct {
				Method     string              `json:"method"`
				Parameters map[string][]string `json:"read_parameters"`
			} `json:"calls"`
			Libraries int `json:"libraries"`
			Sources   int `json:"sources"`
			Scans     int `json:"scans"`
		} `json:"routes"`
	}
	if err := tracksDecode(sourceRegistryProviderFixture, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) != 42 || len(fixture.Routes) != 5 {
		t.Fatal("synthetic Python fixture coverage changed")
	}
	for _, item := range fixture.Cases {
		t.Run(item.Name, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "POST" || r.URL.Path != "/music/rest/"+item.Method+".view" || r.URL.RawQuery != "" {
					t.Error("probe path, method or credential placement differs")
				}
				if r.ParseForm() != nil {
					t.Error("cannot decode synthetic probe")
				}
				salt := r.Form.Get("s")
				digest := md5.Sum([]byte(sourceRegistryTestPassword + salt))
				if r.Form.Get("u") != sourceRegistryTestUser || len(salt) != 24 || r.Form.Get("t") != hex.EncodeToString(digest[:]) || r.Form.Get("p") != "" {
					t.Error("salted authentication differs")
				}
				if r.Form.Get("v") != "1.16.1" || r.Form.Get("c") != "MusicCore" || r.Form.Get("f") != "json" {
					t.Error("probe protocol differs")
				}
				if item.Method == "search3" && (r.Form.Get("songCount") != "1" || r.Form.Get("artistCount") != "0" || r.Form.Get("albumCount") != "0" || r.Form.Get("query") != "") {
					t.Error("registry read probe differs")
				}
				if item.Encoding != "" {
					w.Header().Set("Content-Encoding", item.Encoding)
				}
				if item.Status == 302 {
					w.Header().Set("Location", "/credential-sink")
				}
				w.WriteHeader(item.Status)
				_, _ = w.Write(item.Raw)
			}))
			defer upstream.Close()
			runtime := newRemoteSourcesRuntime()
			defer runtime.close()
			var fields url.Values
			if item.Method == "search3" {
				fields = url.Values{"query": {""}, "songCount": {"1"}, "artistCount": {"0"}, "albumCount": {"0"}}
			}
			got, err := sourceRegistryCall(context.Background(), runtime, upstream.URL+"/music", sourceRegistryTestUser, sourceRegistryTestPassword, item.Method, fields)
			detail := item.Detail
			if item.GoDetail != "" {
				detail = item.GoDetail
			}
			if detail == "" {
				if err != nil || !reflect.DeepEqual(got, item.Expected) {
					t.Fatalf("provider response differs from Python: error=%v", err)
				}
			} else {
				var failure *coreHTTPError
				if !errors.As(err, &failure) || failure.Message != detail {
					t.Fatalf("provider failure differs: got %v, want %s", err, detail)
				}
				status := 400
				if item.ErrorType == "AttributeError" {
					status = 500
				}
				if failure.Status != status {
					t.Fatalf("error status got %d want %d", failure.Status, status)
				}
			}
			if calls.Load() != 1 {
				t.Fatal("redirect was followed or probe repeated")
			}
		})
	}
	// These records come from install_routes itself, rather than a reconstructed
	// sequence: denied search leaves no rows and successful registration scans.
	for _, route := range fixture.Routes {
		switch route.Operation {
		case "add-deny-ping":
			if route.Status != 400 || len(route.Calls) != 1 || route.Libraries != 0 || route.Sources != 0 || route.Scans != 0 {
				t.Fatal("Python denied ping registration contract differs")
			}
		case "add-deny-search":
			if route.Status != 400 || len(route.Calls) != 2 || route.Libraries != 0 || route.Sources != 0 || route.Scans != 0 {
				t.Fatal("Python denied read access registration contract differs")
			}
		case "add-ok":
			if route.Status != 201 || len(route.Calls) != 2 || route.Calls[0].Method != "ping.view" || route.Calls[1].Method != "search3.view" || route.Sources != 1 || route.Libraries != 1 || route.Scans != 1 {
				t.Fatal("Python registration sequence differs")
			}
			if !reflect.DeepEqual(route.Calls[1].Parameters, map[string][]string{"query": {""}, "songCount": {"1"}, "albumCount": {"0"}, "artistCount": {"0"}}) {
				t.Fatal("Python registration read parameters differ")
			}
		case "update-enabled-True":
			if route.Status != 200 || len(route.Calls) != 1 || route.Calls[0].Method != "ping.view" {
				t.Fatal("Python enabled update probe differs")
			}
		case "update-enabled-False":
			if route.Status != 200 || len(route.Calls) != 0 {
				t.Fatal("Python disabled update contacted source")
			}
		}
	}
}

func TestSourceRegistryProviderByteLimitTCP(t *testing.T) {
	for _, compressed := range []bool{false, true} {
		for _, extra := range []int{0, 1} {
			t.Run(strings.Join([]string{map[bool]string{false: "identity", true: "gzip"}[compressed], map[int]string{0: "exact", 1: "exceeded"}[extra]}, "/"), func(t *testing.T) {
				data := []byte(sourceRegistryTestOK + strings.Repeat(" ", sourceRegistryResponseLimit-len(sourceRegistryTestOK)+extra))
				if compressed {
					var buffer bytes.Buffer
					writer := gzip.NewWriter(&buffer)
					_, _ = writer.Write(data)
					_ = writer.Close()
					data = buffer.Bytes()
				}
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if compressed {
						w.Header().Set("Content-Encoding", "gzip")
					}
					_, _ = w.Write(data)
				}))
				defer upstream.Close()
				runtime := newRemoteSourcesRuntime()
				defer runtime.close()
				_, err := sourceRegistryCall(context.Background(), runtime, upstream.URL, "synthetic", "synthetic", "ping", nil)
				if extra == 0 && err != nil {
					t.Fatal(err)
				}
				if extra == 1 && (err == nil || err.Error() != "추천 응답 크기 한도를 초과했습니다.") {
					t.Fatalf("response bound not enforced: %v", err)
				}
			})
		}
	}
	// Check the compressed-byte limiter independently of expansion: it must not
	// consume a second byte after its exact wire budget, even on unknown lengths.
	reader := &sourceRegistryLimitReader{reader: strings.NewReader("12345"), remaining: 4}
	if _, err := io.ReadAll(reader); !errors.Is(err, errSourceRegistrySize) {
		t.Fatal("compressed wire bound missing")
	}
}

func TestSourceRegistryProviderCancellationTCP(t *testing.T) {
	for _, phase := range []string{"headers", "body"} {
		for _, shutdown := range []bool{false, true} {
			t.Run(phase+map[bool]string{false: "/parent", true: "/shutdown"}[shutdown], func(t *testing.T) {
				entered := make(chan struct{})
				gate := make(chan struct{})
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.Copy(io.Discard, r.Body)
					if phase == "body" {
						w.WriteHeader(200)
						_, _ = w.Write([]byte("{"))
						w.(http.Flusher).Flush()
					}
					close(entered)
					select {
					case <-r.Context().Done():
					case <-gate:
					}
				}))
				defer upstream.Close()
				defer close(gate)
				runtime := newRemoteSourcesRuntime()
				defer runtime.close()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				finished := make(chan error, 1)
				go func() {
					_, err := sourceRegistryCall(ctx, runtime, upstream.URL, "synthetic", "synthetic", "ping", nil)
					finished <- err
				}()
				<-entered
				if shutdown {
					runtime.close()
				} else {
					cancel()
				}
				select {
				case err := <-finished:
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("cancellation flattened: %v", err)
					}
				case <-time.After(time.Second):
					t.Fatal("probe did not release canceled network work")
				}
				if shutdown {
					if _, err := sourceRegistryCall(context.Background(), runtime, upstream.URL, "synthetic", "synthetic", "ping", nil); !errors.Is(err, context.Canceled) {
						t.Fatal("closed runtime accepted request")
					}
				}
			})
		}
	}
}

func TestSourceRegistryProviderIdleTimeoutTCP(t *testing.T) {
	for _, phase := range []string{"headers", "body"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			entered := make(chan struct{})
			gate := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if phase == "body" {
					w.WriteHeader(200)
					_, _ = w.Write([]byte("{"))
					w.(http.Flusher).Flush()
				}
				close(entered)
				select {
				case <-r.Context().Done():
				case <-gate:
				}
			}))
			defer upstream.Close()
			defer close(gate)
			runtime := newRemoteSourcesRuntime()
			defer runtime.close()
			start := time.Now()
			_, err := sourceRegistryCall(context.Background(), runtime, upstream.URL, "synthetic", "synthetic", "ping", nil)
			<-entered
			if err == nil || err.Error() != "Navidrome 연결 실패 (ReadTimeout)" {
				t.Fatalf("idle timeout differs: %v", err)
			}
			if elapsed := time.Since(start); elapsed < 5*time.Second || elapsed > 7*time.Second {
				t.Fatalf("idle bound: %s", elapsed)
			}
		})
	}
}

type sourceRegistryRoundTrip func(*http.Request) (*http.Response, error)

func (fn sourceRegistryRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

type sourceRegistryTrickle struct{ ctx context.Context }

func (reader *sourceRegistryTrickle) Read(buffer []byte) (int, error) {
	select {
	case <-reader.ctx.Done():
		return 0, reader.ctx.Err()
	case <-time.After(4 * time.Second):
		buffer[0] = ' '
		return 1, nil
	}
}
func (reader *sourceRegistryTrickle) Close() error { return nil }

func TestSourceRegistryProviderTotalDeadline(t *testing.T) {
	// Virtual time verifies the total cap even when every network read completes
	// below the 5s idle limit; the TCP tests above exercise actual cancellation.
	synctest.Test(t, func(t *testing.T) {
		runtime := newRemoteSourcesRuntime()
		defer runtime.close()
		runtime.client.Transport = sourceRegistryRoundTrip(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: &sourceRegistryTrickle{ctx: r.Context()}}, nil
		})
		start := time.Now()
		_, err := sourceRegistryCall(context.Background(), runtime, "http://synthetic.invalid", "synthetic", "synthetic", "ping", nil)
		if err == nil || err.Error() != "추천 요청 대기 시간이 끝났습니다." || time.Since(start) != 15*time.Second {
			t.Fatalf("total deadline differs: %v after %s", err, time.Since(start))
		}
	})
}

func TestSourceRegistryProviderRejectUnsafeInput(t *testing.T) {
	var calls atomic.Int32
	runtime := newRemoteSourcesRuntime()
	defer runtime.close()
	runtime.client.Transport = sourceRegistryRoundTrip(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("synthetic transport must not run")
	})
	for _, method := range []string{"stream", "createPlaylist", "deletePlaylist", "ping/../stream", ""} {
		if _, err := sourceRegistryCall(context.Background(), runtime, "http://synthetic.invalid", "synthetic", "synthetic", method, nil); err == nil {
			t.Fatal("unsupported method accepted")
		}
	}
	for _, key := range []string{"u", "t", "s", "v", "c", "f"} {
		if _, err := sourceRegistryCall(context.Background(), runtime, "http://synthetic.invalid", "synthetic", "synthetic", "ping", url.Values{key: {"override"}}); err == nil {
			t.Fatal("authentication override accepted")
		}
	}
	for _, base := range []string{"http://user:synthetic-password@synthetic.invalid", "http://synthetic.invalid/?secret=synthetic-password", "file:///synthetic", "http://synthetic.invalid/#synthetic-password", "http://synthetic.invalid/?", "http://synthetic.invalid/#"} {
		_, err := sourceRegistryCall(context.Background(), runtime, base, "synthetic", "synthetic", "ping", nil)
		if err == nil || strings.Contains(err.Error(), "synthetic-password") {
			t.Fatal("unsafe URL accepted or echoed")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid probe contacted source")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := sourceRegistryCall(ctx, runtime, "http://synthetic.invalid", "synthetic", "synthetic", "ping", nil); !errors.Is(err, context.Canceled) {
		t.Fatal("pre-canceled context flattened")
	}
	// Metadata numeric values retain JSON numbers rather than float precision.
	root, err := sourceRegistryDecode([]byte(`{"subsonic-response":{"status":"ok","number":9007199254740993}}`))
	if err != nil || root["number"] != json.Number("9007199254740993") {
		t.Fatal("JSON number precision lost")
	}
}

func TestSourceRegistryProviderConcurrencyAndQueuedShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runtime := newRemoteSourcesRuntime()
		defer runtime.close()
		var started atomic.Int32
		runtime.client.Transport = sourceRegistryRoundTrip(func(r *http.Request) (*http.Response, error) {
			started.Add(1)
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		results := make(chan error, 6)
		for i := 0; i < 6; i++ {
			go func() {
				_, err := sourceRegistryCall(context.Background(), runtime, "http://synthetic.invalid", "synthetic", "synthetic", "ping", nil)
				results <- err
			}()
		}
		synctest.Wait()
		if started.Load() != 2 {
			t.Errorf("probe concurrency=%d, expected 2", started.Load())
		}
		runtime.close()
		for i := 0; i < 6; i++ {
			if err := <-results; !errors.Is(err, context.Canceled) {
				t.Errorf("queued shutdown: %T", err)
			}
		}
		if len(runtime.probes) != 0 {
			t.Error("probe slot leak")
		}
	})
}
