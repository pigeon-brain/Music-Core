package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

//go:embed remote_media_fixture.json
var remoteMediaFixtureJSON []byte

func remoteMediaAssertFailure(t *testing.T, err error, status int, message string) {
	t.Helper()
	var failure *mediaFailure
	if !errors.As(err, &failure) || failure.status != status || message != "" && failure.message != message {
		t.Fatalf("remote contract error differs: expected status=%d actual type=%T", status, err)
	}
}

func TestRemoteMediaActualPythonValidation(t *testing.T) {
	var fixture struct {
		Validations []struct {
			Name         string            `json:"name"`
			Status       int               `json:"status"`
			Headers      map[string]string `json:"headers"`
			Size         int64             `json:"size"`
			Range        string            `json:"range"`
			ExpectedBody int64             `json:"expected_body"`
			PythonError  string            `json:"python_error"`
			Error        *struct {
				Status  int    `json:"status"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"validations"`
		Ranges []struct {
			Value    string `json:"value"`
			Accepted bool   `json:"accepted"`
			Error    *struct {
				Status  int    `json:"status"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"ranges"`
	}
	if json.Unmarshal(remoteMediaFixtureJSON, &fixture) != nil {
		t.Fatal("synthetic remote-media fixture decode failed")
	}
	for _, test := range fixture.Validations {
		t.Run(test.Name, func(t *testing.T) {
			response := &http.Response{StatusCode: test.Status, Header: make(http.Header)}
			for key, value := range test.Headers {
				response.Header.Set(key, value)
			}
			source := &remoteMedia{size: test.Size}
			expected, err := source.validate(response, test.Range)
			// Go intentionally rejects non-ASCII numeric HTTP headers. Python's
			// Unicode digit acceptance and internal ValueError/AttributeError are
			// preserved in the fixture, rather than relabeled as Python parity.
			if test.Name == "length_٤" || test.Name == "partial_unicode_decimal" || test.Name == "partial_body_over_absolute_cap" || test.PythonError != "" {
				remoteMediaAssertFailure(t, err, 502, "")
				return
			}
			if test.Error != nil {
				remoteMediaAssertFailure(t, err, test.Error.Status, test.Error.Message)
			} else if err != nil || expected != test.ExpectedBody {
				t.Fatalf("remote response body limit differs: expected=%d actual=%d error type=%T", test.ExpectedBody, expected, err)
			}
		})
	}
	for i, test := range fixture.Ranges {
		t.Run("request_range_"+string(rune('A'+i)), func(t *testing.T) {
			err := remoteMediaRange(test.Value)
			if test.Accepted {
				if err != nil {
					t.Fatal("Python accepted single range was rejected")
				}
			} else {
				remoteMediaAssertFailure(t, err, test.Error.Status, test.Error.Message)
			}
		})
	}
	t.Log("actual Python header/range contract; Go explicitly rejects Unicode numeric headers, caps inferred partial bodies at 16GiB, and converts legacy internal exceptions to sanitized 502")
}

const remoteMediaSyntheticUser = "synthetic-media-user"
const remoteMediaSyntheticPassword = "synthetic-media-password"
const remoteMediaSyntheticID = "synthetic-song /? 합성"

func remoteMediaCheckRequest(t *testing.T, request *http.Request, requestedRange string) {
	t.Helper()
	if request.Method != http.MethodPost || request.URL.Path != "/rest/stream.view" || request.URL.RawQuery != "" || request.Header.Get("Authorization") != "" || request.Header.Get("Accept-Encoding") != "identity" || request.Header.Get("Range") != requestedRange || request.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		t.Error("remote original request method/path/headers changed")
		return
	}
	if request.ParseForm() != nil {
		t.Error("remote original form parse failed")
		return
	}
	form := request.PostForm
	salt, err := hex.DecodeString(form.Get("s"))
	expected := md5.Sum([]byte(remoteMediaSyntheticPassword + form.Get("s")))
	if err != nil || len(salt) != 12 || form.Get("t") != hex.EncodeToString(expected[:]) || form.Get("u") != remoteMediaSyntheticUser || form.Get("id") != remoteMediaSyntheticID || form.Get("format") != "raw" || form.Get("v") != "1.16.1" || form.Get("c") != "MusicCore" || form.Get("f") != "json" || len(form) != 8 {
		t.Error("remote original MD5 salt/form contract changed")
	}
	if strings.Contains(request.URL.String(), remoteMediaSyntheticPassword) || strings.Contains(request.Header.Get("Authorization"), remoteMediaSyntheticPassword) || form.Get("p") != "" || form.Get("password") != "" {
		t.Error("remote original request exposed raw credentials")
	}
}

func remoteMediaTestSource(server *httptest.Server, size int64) *remoteMedia {
	return &remoteMedia{base: server.URL, username: remoteMediaSyntheticUser, password: remoteMediaSyntheticPassword,
		externalID: remoteMediaSyntheticID, revision: "synthetic-revision", codec: "FLAC", size: size, client: server.Client()}
}

func TestRemoteMediaOriginalHTTPBytes(t *testing.T) {
	payload := bytes.Repeat([]byte{0, 1, 127, 128, 255, 10, 13, 42}, 4096)
	for _, requestedRange := range []string{"", "bytes=1-2"} {
		t.Run("full_body_range_"+requestedRange, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				remoteMediaCheckRequest(t, r, requestedRange)
				w.Header().Set("Content-Type", "audio/flac")
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("Set-Cookie", "synthetic-secret-cookie")
				w.Header().Set("X-Provider-Private", "synthetic-private-metadata")
				_, _ = w.Write(payload)
			}))
			defer upstream.Close()
			source := remoteMediaTestSource(upstream, int64(len(payload)))
			request := httptest.NewRequest(http.MethodGet, "/synthetic-original", nil)
			request.Header.Set("Range", requestedRange)
			response := httptest.NewRecorder()
			if err := source.serve(response, request); err != nil || calls.Load() != 1 || response.Code != 200 || sha256.Sum256(response.Body.Bytes()) != sha256.Sum256(payload) {
				t.Fatal("remote full original bytes or ignored Range response changed")
			}
			if response.Header().Get("Content-Type") != "audio/flac" || response.Header().Get("Accept-Ranges") != "bytes" || response.Header().Get("Cache-Control") != "private, no-store" || response.Header().Get("Referrer-Policy") != "no-referrer" || response.Header().Get("X-Content-Type-Options") != "nosniff" || response.Header().Get("Set-Cookie") != "" || response.Header().Get("X-Provider-Private") != "" {
				t.Fatal("original response did not retain its restricted public headers")
			}
		})
	}
	t.Run("partial_without_content_length_infers_body_length", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			remoteMediaCheckRequest(t, r, "bytes=2-5")
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Range", "bytes 2-5/9")
			w.WriteHeader(206)
			w.(http.Flusher).Flush()
			_, _ = w.Write([]byte("2345"))
		}))
		defer upstream.Close()
		source := remoteMediaTestSource(upstream, 9)
		request := httptest.NewRequest(http.MethodGet, "/synthetic-original", nil)
		request.Header.Set("Range", "bytes=2-5")
		response := httptest.NewRecorder()
		if source.serve(response, request) != nil || response.Code != 206 || response.Header().Get("Content-Length") != "" || response.Header().Get("Content-Range") != "bytes 2-5/9" || !bytes.Equal(response.Body.Bytes(), []byte("2345")) {
			t.Fatal("chunked partial response was not forwarded with its inferred body bound")
		}
	})
}

func remoteMediaWaitSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(2 * time.Second):
		t.Fatal("remote original did not promptly close/cancel its upstream request")
	}
}

func TestRemoteMediaHEADClosesWithoutBody(t *testing.T) {
	canceled := make(chan struct{})
	abort := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteMediaCheckRequest(t, r, "")
		w.Header().Set("Content-Type", "audio/flac")
		w.Header().Set("Content-Length", "4")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		// No audio byte is made available. A HEAD implementation that tries to
		// consume even its first body chunk cannot complete this test.
		select {
		case <-r.Context().Done():
			close(canceled)
		case <-abort:
		}
	}))
	defer func() { close(abort); upstream.Close() }()
	source := remoteMediaTestSource(upstream, 4)
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodHead, "/synthetic-original", nil).WithContext(ctx)
	if source.serve(response, request) != nil || response.Code != 200 || response.Body.Len() != 0 || response.Header().Get("Content-Length") != "4" {
		t.Fatal("HEAD did not forward headers immediately without reading audio")
	}
	remoteMediaWaitSignal(t, canceled)
}

func TestRemoteMediaRejectsRedirectAndMalformedUpstream(t *testing.T) {
	var redirected atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1) }))
	defer target.Close()
	for _, test := range []struct {
		name, mime, encoding, contentRange string
		status                             int
	}{
		{"redirect", "audio/flac", "", "", 302},
		{"error_document", "text/html", "", "", 200},
		{"encoded_original", "audio/flac", "gzip", "", 200},
		{"unsolicited_partial", "audio/flac", "", "bytes 0-1/2", 206},
	} {
		t.Run(test.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				remoteMediaCheckRequest(t, r, "")
				w.Header().Set("Content-Type", test.mime)
				if test.encoding != "" {
					w.Header().Set("Content-Encoding", test.encoding)
				}
				if test.contentRange != "" {
					w.Header().Set("Content-Range", test.contentRange)
				}
				w.Header().Set("Location", target.URL+"/synthetic-secret")
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, "synthetic upstream error body")
			}))
			defer upstream.Close()
			source := remoteMediaTestSource(upstream, 0)
			response := httptest.NewRecorder()
			err := source.serve(response, httptest.NewRequest(http.MethodGet, "/synthetic-original", nil))
			remoteMediaAssertFailure(t, err, 502, "")
			if response.Body.Len() != 0 || response.Header().Get("Content-Type") != "" || response.Header().Get("Location") != "" || strings.Contains(err.Error(), remoteMediaSyntheticPassword) || strings.Contains(err.Error(), upstream.URL) || strings.Contains(err.Error(), "synthetic upstream error body") {
				t.Fatal("rejected upstream response exposed its body, URL or private metadata")
			}
		})
	}
	if redirected.Load() != 0 {
		t.Fatal("remote original client followed an upstream redirect")
	}
}

type remoteMediaTestWriter struct {
	bytes.Buffer
	closes int
	fail   bool
	cancel context.CancelFunc
}

func (w *remoteMediaTestWriter) Write(data []byte) (int, error) {
	if w.fail {
		return 0, errors.New("synthetic downstream write failure")
	}
	n, err := w.Buffer.Write(data)
	if w.cancel != nil {
		w.cancel()
	}
	return n, err
}

func (w *remoteMediaTestWriter) Close() error { w.closes++; return nil }

func TestRemoteMediaFeedAndBodyIntegrity(t *testing.T) {
	for _, test := range []struct {
		name, payload, length string
		size                  int64
		status                int
		writerFailure, valid  bool
	}{
		{"known_size", "original", "8", 8, 200, false, true},
		{"unknown_size", "original", "", 0, 200, false, true},
		{"truncated_known_size", "tiny", "8", 8, 200, false, false},
		{"truncated_header_length_unknown_size", "tiny", "8", 0, 200, false, false},
		{"oversize_known_without_length", "sixsix", "", 4, 200, false, false},
		{"invalid_mime", "error", "", 0, 500, false, false},
		{"downstream_write_failure", "original", "8", 8, 200, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				remoteMediaCheckRequest(t, r, "")
				w.Header().Set("Content-Type", "audio/flac")
				if test.length != "" {
					w.Header().Set("Content-Length", test.length)
				}
				w.WriteHeader(test.status)
				w.(http.Flusher).Flush()
				_, _ = io.WriteString(w, test.payload)
			}))
			defer upstream.Close()
			source := remoteMediaTestSource(upstream, test.size)
			writer := &remoteMediaTestWriter{fail: test.writerFailure}
			err := source.feed(context.Background(), writer)
			if writer.closes != 1 || test.valid && (err != nil || sha256.Sum256(writer.Bytes()) != sha256.Sum256([]byte(test.payload))) || !test.valid && err == nil || test.size > 0 && int64(writer.Len()) > test.size {
				t.Fatal("feed byte integrity, error or unconditional writer-close contract changed")
			}
			if !test.valid && test.status == 200 && !test.writerFailure {
				response := httptest.NewRecorder()
				err = source.serve(response, httptest.NewRequest(http.MethodGet, "/synthetic-original", nil))
				if !errors.Is(err, errRemoteMediaBody) || response.Code != 200 || response.Header().Get("Content-Type") != "audio/flac" || test.size > 0 && int64(response.Body.Len()) > test.size {
					t.Fatal("invalid original body was accepted or exposed bytes beyond its bound after headers")
				}
			}
		})
	}
}

type remoteMediaRoundTripFunc func(*http.Request) (*http.Response, error)

func (f remoteMediaRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type remoteMediaObservedBody struct {
	io.Reader
	reads, closes int
}

func (b *remoteMediaObservedBody) Read(data []byte) (int, error) {
	b.reads++
	return b.Reader.Read(data)
}
func (b *remoteMediaObservedBody) Close() error { b.closes++; return nil }

func TestRemoteMediaEveryExitClosesUpstreamAndWriter(t *testing.T) {
	for _, test := range []struct {
		name, mime, body string
		length           string
		head, valid      bool
	}{
		{"head_without_body_read", "audio/flac", "four", "4", true, true},
		{"validation_failure_without_body_read", "application/json", "synthetic private error", "", false, false},
		// A test transport can return clean EOF despite a declared length;
		// feed must enforce that length itself even with unknown source.size.
		{"feed_clean_eof_header_truncation", "audio/flac", "tiny", "8", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := &remoteMediaObservedBody{Reader: strings.NewReader(test.body)}
			client := &http.Client{Transport: remoteMediaRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				remoteMediaCheckRequest(t, request, "")
				response := &http.Response{StatusCode: 200, Header: make(http.Header), Body: body, Request: request}
				response.Header.Set("Content-Type", test.mime)
				if test.length != "" {
					response.Header.Set("Content-Length", test.length)
				}
				return response, nil
			})}
			source := &remoteMedia{base: "http://synthetic.invalid", username: remoteMediaSyntheticUser, password: remoteMediaSyntheticPassword, externalID: remoteMediaSyntheticID, client: client}
			var err error
			if test.head {
				response := httptest.NewRecorder()
				err = source.serve(response, httptest.NewRequest(http.MethodHead, "/synthetic-original", nil))
				if response.Body.Len() != 0 {
					t.Fatal("HEAD copied original audio bytes")
				}
			} else {
				writer := &remoteMediaTestWriter{}
				err = source.feed(context.Background(), writer)
				if writer.closes != 1 {
					t.Fatal("feed left its writer open on validation/body failure")
				}
			}
			if body.closes != 1 || test.valid && err != nil || !test.valid && err == nil || (test.head || test.mime == "application/json") && body.reads != 0 {
				t.Fatal("upstream body was read before validation or not closed exactly once")
			}
		})
	}
	t.Run("open_failure_closes_feed_writer", func(t *testing.T) {
		writer := &remoteMediaTestWriter{}
		source := &remoteMedia{base: "http://synthetic.invalid"}
		remoteMediaAssertFailure(t, source.feed(context.Background(), writer), 502, "")
		if writer.closes != 1 {
			t.Fatal("feed open failure left its writer open")
		}
	})
	t.Run("invalid_range_never_opens_client", func(t *testing.T) {
		var calls atomic.Int32
		source := &remoteMedia{base: "http://synthetic.invalid", client: &http.Client{Transport: remoteMediaRoundTripFunc(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			return nil, errors.New("synthetic unexpected upstream access")
		})}}
		request := httptest.NewRequest(http.MethodGet, "/synthetic-original", nil)
		request.Header.Set("Range", "bytes=0-1,2-3")
		remoteMediaAssertFailure(t, source.serve(httptest.NewRecorder(), request), 416, "단일 바이트 범위만 요청할 수 있습니다.")
		if calls.Load() != 0 {
			t.Fatal("invalid downstream range contacted upstream")
		}
	})
}

type remoteMediaCancelResponse struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w *remoteMediaCancelResponse) Write(data []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(data)
	w.cancel()
	return n, err
}

func TestRemoteMediaDownstreamCancellation(t *testing.T) {
	for _, feed := range []bool{false, true} {
		name := "serve"
		if feed {
			name = "feed"
		}
		t.Run(name, func(t *testing.T) {
			canceled := make(chan struct{})
			abort := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				remoteMediaCheckRequest(t, r, "")
				w.Header().Set("Content-Type", "audio/flac")
				w.Header().Set("Content-Length", "8")
				_, _ = io.WriteString(w, "part")
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
					close(canceled)
				case <-abort:
				}
			}))
			defer func() { close(abort); upstream.Close() }()
			source := remoteMediaTestSource(upstream, 8)
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			var err error
			if feed {
				writer := &remoteMediaTestWriter{cancel: stop}
				err = source.feed(ctx, writer)
				if writer.closes != 1 || writer.String() != "part" {
					t.Fatal("canceled feed failed to close the writer or forward authorized prefix")
				}
			} else {
				writer := &remoteMediaCancelResponse{ResponseRecorder: httptest.NewRecorder(), cancel: stop}
				err = source.serve(writer, httptest.NewRequest(http.MethodGet, "/synthetic-original", nil).WithContext(ctx))
				if writer.Body.String() != "part" {
					t.Fatal("canceled original response forwarded unexpected bytes")
				}
			}
			if err == nil {
				t.Fatal("downstream cancellation completed as a valid original body")
			}
			remoteMediaWaitSignal(t, canceled)
		})
	}
}
