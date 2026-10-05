package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed remote_source_fixture.json
var remoteSourceFixture []byte

type remoteSourceCase struct {
	Name, Secret string
	Source       struct {
		LibraryID                       string `json:"library_id"`
		Kind, URL, Username, Credential string
		Enabled                         bool
	}
	Asset struct {
		ID, Status, Size string
		LibraryID        string `json:"library_id"`
		Tags             map[string]any
	}
	Remote struct {
		ExternalID string `json:"external_id"`
		Revision   string
	}
	LibraryStatus string `json:"library_status"`
	Status        int
	NativeStatus  int `json:"native_status"`
	Detail        string
	Expected      struct {
		Base, Username, Revision string
		Password, Codec          any
		ExternalID               string `json:"external_id"`
		Size                     int64
	}
}

func remoteSourceFixtures(t *testing.T) []remoteSourceCase {
	t.Helper()
	var data struct{ Cases []remoteSourceCase }
	if err := json.Unmarshal(remoteSourceFixture, &data); err != nil {
		t.Fatal("invalid synthetic source fixture")
	}
	return data.Cases
}

func remoteSourceCaseValues(fixture remoteSourceCase) (mediaAsset, remoteSourceRecord) {
	asset := mediaAsset{ID: fixture.Asset.ID, Library: fixture.Asset.LibraryID, Size: fixture.Asset.Size,
		Revision: fixture.Remote.Revision, Status: fixture.Asset.Status, LibraryStatus: fixture.LibraryStatus, Remote: true}
	codec, _ := json.Marshal(fixture.Asset.Tags["codec"])
	return asset, remoteSourceRecord{library: fixture.Source.LibraryID, kind: fixture.Source.Kind,
		base: fixture.Source.URL, username: fixture.Source.Username, credential: fixture.Source.Credential,
		enabled: fixture.Source.Enabled, externalID: fixture.Remote.ExternalID, revision: fixture.Remote.Revision, codec: codec}
}

func TestRemoteSourceActualPython(t *testing.T) {
	runtime := newRemoteSourcesRuntime()
	defer runtime.close()
	fixtures := remoteSourceFixtures(t)
	for _, fixture := range fixtures {
		t.Run(fixture.Name, func(t *testing.T) {
			asset, record := remoteSourceCaseValues(fixture)
			actual, err := resolveRemoteSource(runtime, []byte(fixture.Secret), asset, record)
			status := fixture.Status
			if fixture.NativeStatus != 0 {
				status = fixture.NativeStatus
			}
			if status != 200 {
				var failure *mediaFailure
				if !errors.As(err, &failure) || failure.status != status {
					t.Fatal("registry failure status differs")
				}
				if fixture.NativeStatus == 0 && fixture.Detail != failure.message {
					t.Fatal("registry failure detail differs from Python")
				}
				for _, private := range []string{fixture.Secret, record.credential, record.base, record.username} {
					if private != "" && strings.Contains(err.Error(), private) {
						t.Fatal("failure exposed a private field")
					}
				}
				return
			}
			codec, _ := fixture.Expected.Codec.(string)
			if err != nil || actual == nil || actual.base != fixture.Expected.Base || actual.username != fixture.Expected.Username ||
				actual.password != fixture.Expected.Password || actual.externalID != fixture.Expected.ExternalID ||
				actual.revision != fixture.Expected.Revision || actual.size != fixture.Expected.Size || actual.codec != codec ||
				actual.client != runtime.client || actual.runtime != runtime {
				t.Fatal("resolved private fields differ from Python")
			}
		})
	}
	t.Logf("actual Python registry cases: %d", len(fixtures))
}

func TestRemoteSourceURLActualPython(t *testing.T) {
	var data struct {
		URLs []struct {
			Name, Value, Expected string
			Invalid, Unsupported  bool
		}
	}
	if err := json.Unmarshal(remoteSourceFixture, &data); err != nil {
		t.Fatal("invalid source URL fixture")
	}
	for _, fixture := range data.URLs {
		t.Run(fixture.Name, func(t *testing.T) {
			actual, err := remoteSourceURL(fixture.Value)
			if (err != nil) != (fixture.Invalid || fixture.Unsupported) || err == nil && actual != fixture.Expected {
				t.Fatal("URL validation or canonicalization differs")
			}
			if err != nil && strings.Contains(err.Error(), fixture.Value) {
				t.Fatal("URL validation exposed the submitted address")
			}
		})
	}
	t.Logf("actual Python URL cases: %d", len(data.URLs))
}

type remoteSourceTestRow struct {
	record remoteSourceRecord
	err    error
}

func (row remoteSourceTestRow) Scan(dest ...any) error {
	if row.err != nil {
		return row.err
	}
	for i, value := range []string{row.record.library, row.record.kind, row.record.base, row.record.username, row.record.credential} {
		*dest[i].(*string) = value
	}
	*dest[5].(*bool) = row.record.enabled
	*dest[6].(*string), *dest[7].(*string) = row.record.externalID, row.record.revision
	*dest[8].(*json.RawMessage) = row.record.codec
	return nil
}

type remoteSourceTestTx struct {
	pgx.Tx
	query func(context.Context, string, ...any) pgx.Row
}

func (tx remoteSourceTestTx) QueryRow(ctx context.Context, query string, arguments ...any) pgx.Row {
	return tx.query(ctx, query, arguments...)
}

func TestRemoteSourceReadBinding(t *testing.T) {
	fixture := remoteSourceFixtures(t)[0]
	asset, record := remoteSourceCaseValues(fixture)
	s := &server{mediaSecret: []byte(fixture.Secret)}
	if _, err := s.readRemoteMedia(context.Background(), nil, asset); !errors.Is(err, errMediaLegacy) {
		t.Fatal("missing native runtime did not retain migration boundary")
	}
	s.remote = newRemoteSourcesRuntime()
	defer s.remote.close()
	rowError := error(nil)
	tx := remoteSourceTestTx{query: func(ctx context.Context, query string, arguments ...any) pgx.Row {
		for _, required := range []string{"FROM remote_assets", "JOIN remote_sources", "source.library_id=remote.source_id", "JOIN file_assets", "WHERE remote.asset_id=$1"} {
			if !strings.Contains(query, required) {
				t.Error("registry query lost a source or asset binding")
			}
		}
		if len(arguments) != 1 || arguments[0] != asset.ID {
			t.Error("registry query did not bind the requested asset")
		}
		return remoteSourceTestRow{record, rowError}
	}}
	if _, err := s.readRemoteMedia(context.Background(), tx, asset); err != nil {
		t.Fatal("valid registry lookup failed")
	}
	for _, scenario := range []struct {
		err    error
		status int
	}{{pgx.ErrNoRows, 409}, {errors.New("private synthetic database connection details"), 503}} {
		rowError = scenario.err
		_, err := s.readRemoteMedia(context.Background(), tx, asset)
		var failure *mediaFailure
		if !errors.As(err, &failure) || failure.status != scenario.status || strings.Contains(err.Error(), "private synthetic") {
			t.Fatal("registry failure was not safely mapped")
		}
	}
	rowError = nil
	for _, change := range []func(*mediaAsset){
		func(a *mediaAsset) { a.Library = "other" }, func(a *mediaAsset) { a.Revision = "changed" },
		func(a *mediaAsset) { a.Size = "-1" }, func(a *mediaAsset) { a.Size = "9223372036854775808" },
	} {
		changed := asset
		change(&changed)
		if _, err := s.readRemoteMedia(context.Background(), tx, changed); err == nil {
			t.Fatal("invalid registry binding or size accepted")
		}
	}
}

func TestRemoteSourceRequestLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runtime := newRemoteSourcesRuntime()
		parent, cancel := context.WithCancel(context.Background())
		ctx, release, err := runtime.requestContext(parent)
		if err != nil {
			t.Fatal("request context failed")
		}
		cancel()
		synctest.Wait()
		if ctx.Err() == nil {
			t.Fatal("parent cancellation not forwarded")
		}
		release()
		release()
		ctx, release, _ = runtime.requestContext(context.Background())
		closed := make(chan struct{})
		go func() { runtime.close(); close(closed) }()
		<-ctx.Done()
		synctest.Wait()
		select {
		case <-closed:
			t.Error("close did not wait for the active response body")
		default:
		}
		var releases sync.WaitGroup
		for range 20 {
			releases.Go(release)
		}
		releases.Wait()
		<-closed
		if _, _, err := runtime.requestContext(context.Background()); !errors.Is(err, context.Canceled) {
			t.Fatal("closed runtime resurrected")
		}
		runtime.close()
	})
}

func TestRemoteSourceIdleDeadlines(t *testing.T) {
	for _, write := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			left, right := net.Pipe()
			defer left.Close()
			defer right.Close()
			wrapped := &remoteIdleConn{Conn: left}
			finished := make(chan error, 1)
			go func() {
				var err error
				if write {
					_, err = wrapped.Write([]byte{1})
				} else {
					_, err = wrapped.Read(make([]byte, 1))
				}
				finished <- err
			}()
			synctest.Wait()
			time.Sleep(30*time.Second - time.Nanosecond)
			synctest.Wait()
			if len(finished) != 0 {
				t.Fatal("idle limit fired early")
			}
			time.Sleep(time.Nanosecond)
			var timeout net.Error
			if err := <-finished; !errors.As(err, &timeout) || !timeout.Timeout() {
				t.Fatal("idle operation did not time out")
			}
		})
	}
}

func TestRemoteSourceHTTPTransport(t *testing.T) {
	runtime := newRemoteSourcesRuntime()
	defer runtime.close()
	transport := runtime.client.Transport.(*http.Transport)
	if runtime.client.Timeout != 0 || !transport.DisableCompression || transport.ForceAttemptHTTP2 || transport.TLSNextProto == nil ||
		transport.TLSHandshakeTimeout != 5*time.Second || transport.ResponseHeaderTimeout != 30*time.Second {
		t.Fatal("remote streaming transport limits changed")
	}
	var followed atomic.Int32
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "" {
			t.Error("transport enabled implicit compression")
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/destination", http.StatusFound)
			return
		}
		followed.Add(1)
	}))
	defer source.Close()
	base, err := remoteSourceURL(source.URL)
	if err != nil {
		t.Fatal("valid test source rejected")
	}
	response, err := runtime.client.Get(base + "/redirect")
	if err != nil {
		t.Fatal("synthetic redirect request failed")
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusFound || followed.Load() != 0 {
		t.Fatal("source redirect followed")
	}
}

func TestRemoteSourceProgressRenewsIdleDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		left, right := net.Pipe()
		defer left.Close()
		defer right.Close()
		wrapped := &remoteIdleConn{Conn: left}
		go func() {
			for range 2 {
				time.Sleep(20 * time.Second)
				_, _ = right.Write([]byte{1})
			}
		}()
		started := time.Now()
		for range 2 {
			if _, err := wrapped.Read(make([]byte, 1)); err != nil {
				t.Fatal("progressing stream incorrectly received a total timeout")
			}
		}
		if time.Since(started) != 40*time.Second {
			t.Fatal("idle deadline test did not cross the thirty-second total")
		}
	})
}
