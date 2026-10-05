package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func sourceRegistrationPrepare(t *testing.T) (context.Context, *server, *scanJobsRuntime) {
	t.Helper()
	ctx, s, _ := scanJobsPostgresFixture(t)
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM remote_sources; DELETE FROM libraries;
ALTER TABLE remote_sources ADD UNIQUE(url,username);
ALTER TABLE libraries ADD UNIQUE(root);`)
	s.remote = newRemoteSourcesRuntime()
	t.Cleanup(s.remote.close)
	owner := scanJobsOwner(t, ctx, s, 0, false)
	return ctx, s, owner
}

func sourceRegistrationSnapshot(t *testing.T, ctx context.Context, s *server, password string) sourceRegistrationState {
	t.Helper()
	state := sourceRegistrationState{Libraries: []sourceRegistrationLibrary{}, Sources: []sourceRegistrationSource{}, Jobs: []scanJobContractData{}}
	rows, err := s.pool.Query(ctx, `SELECT id,name,root,root_identity,status,last_scan,scan_report,catalog_revision FROM libraries ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var v sourceRegistrationLibrary
		var report []byte
		if err = rows.Scan(&v.ID, &v.Name, &v.Root, &v.RootIdentity, &v.Status, &v.LastScan, &report, &v.CatalogRevision); err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(report, &v.ScanReport); err != nil {
			t.Fatal(err)
		}
		state.Libraries = append(state.Libraries, v)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	rows, err = s.pool.Query(ctx, `SELECT library_id,kind,url,username,enabled,generation,credential FROM remote_sources ORDER BY library_id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var v sourceRegistrationSource
		var credential string
		if err = rows.Scan(&v.LibraryID, &v.Kind, &v.URL, &v.Username, &v.Enabled, &v.Generation, &credential); err != nil {
			t.Fatal(err)
		}
		plain, err := remoteSourcePassword(s.mediaSecret, v.LibraryID, credential)
		v.CredentialValid = err == nil && plain == password
		state.Sources = append(state.Sources, v)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	rows, err = s.pool.Query(ctx, `SELECT `+scanJobColumns+` FROM scan_jobs ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		job, err := scanJobRow(rows)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(job)
		if err != nil {
			t.Fatal(err)
		}
		var v scanJobContractData
		if err = json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		state.Jobs = append(state.Jobs, v)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	return state
}

func sourceRegistrationCanonical(t *testing.T, value any, id, job, stamp, fixtureID, fixtureJob, fixtureStamp string) any {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded any
	if err = json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	var replace func(any) any
	replace = func(v any) any {
		switch v := v.(type) {
		case string:
			if id != "" {
				v = strings.ReplaceAll(v, id, fixtureID)
			}
			if job != "" {
				v = strings.ReplaceAll(v, job, fixtureJob)
			}
			if stamp != "" && v == stamp {
				return fixtureStamp
			}
			return v
		case []any:
			for i := range v {
				v[i] = replace(v[i])
			}
			return v
		case map[string]any:
			for k := range v {
				v[k] = replace(v[k])
			}
			return v
		default:
			return v
		}
	}
	return replace(decoded)
}

func TestSourceRegistrationPostgresPythonHTTP(t *testing.T) {
	f := loadSourceRegistrationContracts(t)
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			ctx, s, _ := sourceRegistrationPrepare(t)
			s.mediaSecret = []byte(f.Secret)
			var fields map[string]any
			if err := json.Unmarshal(c.Body, &fields); err != nil {
				t.Fatal(err)
			}
			password, _ := fields["password"].(string)
			var mu sync.Mutex
			methods := []string{}
			providerHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseForm(); err != nil {
					t.Error("provider form")
				}
				method := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/music/rest/"), ".view")
				mu.Lock()
				methods = append(methods, method)
				at := len(methods)
				mu.Unlock()
				digest := md5.Sum([]byte(password + r.Form.Get("s")))
				if r.Method != "POST" || r.URL.RawQuery != "" || r.URL.User != nil || r.Form.Get("u") != f.Username || len(r.Form.Get("s")) != 24 || r.Form.Get("t") != hex.EncodeToString(digest[:]) || r.Form.Get("p") != "" {
					t.Error("registration provider credentials/form changed")
				}
				if method == "ping" && len(r.Form) != 6 || method == "search3" && (len(r.Form) != 10 || r.Form.Get("songCount") != "1" || r.Form.Get("query") != "" || r.Form.Get("albumCount") != "0" || r.Form.Get("artistCount") != "0") {
					t.Error("registration read-probe parameters")
				}
				if s.pool.Stat().AcquiredConns() != 0 {
					t.Error("registration held DB lease during provider I/O")
				}
				before := sourceRegistrationSnapshot(t, ctx, s, password)
				if len(before.Libraries) != 0 || len(before.Sources) != 0 || len(before.Jobs) != 0 {
					t.Error("registration persisted rows before both probes completed")
				}
				mode := c.Provider
				target := 1
				if strings.HasPrefix(mode, "search-") {
					target = 2
					mode = strings.TrimPrefix(mode, "search-")
				}
				if at != target {
					mode = "ok"
				}
				switch mode {
				case "denied":
					io.WriteString(w, `{"subsonic-response":{"status":"failed","error":{"code":40,"message":"synthetic-private-provider-detail"}}}`)
				case "http-error":
					w.WriteHeader(503)
				case "redirect":
					w.Header().Set("Location", "https://other.invalid/")
					w.WriteHeader(302)
				case "timeout":
					<-r.Context().Done()
				case "invalid-json":
					io.WriteString(w, `{`)
				case "missing-root":
					io.WriteString(w, `{}`)
				case "root-null":
					io.WriteString(w, `{"subsonic-response":null}`)
				case "root-list":
					io.WriteString(w, `{"subsonic-response":[]}`)
				case "missing-status":
					io.WriteString(w, `{"subsonic-response":{}}`)
				case "error-list":
					io.WriteString(w, `{"subsonic-response":{"status":"failed","error":[]}}`)
				case "malformed-search-result":
					io.WriteString(w, `{"subsonic-response":{"status":"ok","searchResult3":"malformed"}}`)
				default:
					io.WriteString(w, `{"subsonic-response":{"status":"ok","version":"1.16.1","searchResult3":{"song":[]}}}`)
				}
			})
			provider := httptest.NewTLSServer(providerHandler)
			defer provider.Close()
			plain := httptest.NewServer(providerHandler)
			defer plain.Close()
			s.remote.client = provider.Client()
			logicalURL, _ := fields["url"].(string)
			canonical, err := sourceRegistryURL(logicalURL)
			base := provider.URL
			if strings.HasPrefix(canonical, "http:") {
				base = plain.URL
			}
			if err == nil {
				fields["url"] = base + "/music///"
			}
			if c.Duplicate {
				sealed, err := sealSourceRegistryPassword(s.mediaSecret, f.LibraryID, f.Password)
				if err != nil {
					t.Fatal(err)
				}
				scanJobsSQL(t, ctx, s.pool, `INSERT INTO libraries(id,name,root,root_identity) VALUES($1::text,'Existing synthetic library',$2,$1::text)`, f.LibraryID, "navidrome:"+f.LibraryID)
				scanJobsSQL(t, ctx, s.pool, `INSERT INTO remote_sources(library_id,kind,url,username,credential) VALUES($1,'navidrome',$2,$3,$4)`, f.LibraryID, base+"/music", f.Username, sealed)
			}
			if c.SubmitFailure {
				scanJobsSQL(t, ctx, s.pool, `ALTER TABLE scan_jobs ADD CONSTRAINT reject_registration_job CHECK(status<>'queued')`)
			}
			portal := httptest.NewServer(s)
			defer portal.Close()
			client := portal.Client()
			client.Timeout = 12 * time.Second
			raw, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			request, err := http.NewRequest("POST", portal.URL+"/api/sources/navidrome", bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Content-Type", "application/json")
			switch c.Actor {
			case "admin":
				request.Header.Set("Authorization", "Bearer "+scanJobsRuntimeAdmin)
			case "reader":
				request.Header.Set("Authorization", "Bearer "+scanJobsRuntimeReader)
			case "invalid":
				request.Header.Set("Authorization", "Bearer invalid-synthetic")
			case "bad-format":
				request.Header.Set("Authorization", "Basic synthetic")
			}
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != c.Status {
				t.Fatalf("registration status=%d want=%d: %s", response.StatusCode, c.Status, body)
			}
			if password != "" && strings.Contains(string(body), password) || strings.Contains(string(body), "synthetic-private-provider-detail") || strings.Contains(string(body), "synthetic-private-input-detail") {
				t.Fatal("registration disclosed secret input/provider body")
			}
			var actual any
			if err = json.Unmarshal(body, &actual); err != nil {
				t.Fatal(err)
			}
			var expected any
			if err = json.Unmarshal(c.JSON, &expected); err != nil {
				t.Fatal(err)
			}
			state := sourceRegistrationSnapshot(t, ctx, s, password)
			if c.SubmitFailure {
				if len(state.Libraries)+len(state.Sources)+len(state.Jobs) != 0 {
					t.Fatal("failed queued job left persisted source/library")
				}
				return
			}
			if c.ErrorClass != nil {
				if !reflect.DeepEqual(actual, map[string]any{"detail": "Internal Server Error"}) {
					t.Fatal("malformed provider error response changed")
				}
			}
			id, job, stamp, fixtureJob := "", "", "", ""
			if c.Status == 201 {
				if response.Header.Get("Cache-Control") != "no-store" || response.ContentLength != int64(len(body)) {
					t.Fatal("created response headers emitted after WriteHeader")
				}
				v := actual.(map[string]any)
				id = v["id"].(string)
				j := v["job"].(map[string]any)
				job = j["id"].(string)
				stamp = j["created_at"].(string)
				if _, err = time.Parse(time.RFC3339Nano, stamp); err != nil || !validUUID(id) || !validUUID(job) {
					t.Fatal("created job IDs/time invalid")
				}
				fixtureJob = c.After.Jobs[0].ID
			}
			if c.ErrorClass == nil && !reflect.DeepEqual(sourceRegistrationCanonical(t, actual, id, job, stamp, f.LibraryID, fixtureJob, f.Stamp), expected) {
				t.Fatalf("registration JSON differs from actual Python case %q", c.Name)
			}
			want := c.After
			want.Pending = 0 // Durable SQL queue has no Python RAM pending queue.
			for i := range want.Sources {
				want.Sources[i].URL = base + "/music"
			}
			if !reflect.DeepEqual(sourceRegistrationCanonical(t, state, id, job, stamp, f.LibraryID, fixtureJob, f.Stamp), sourceRegistrationCanonical(t, want, "", "", "", "", "", "")) {
				t.Fatalf("registration stored state differs from actual Python case %q", c.Name)
			}
			mu.Lock()
			calls := append([]string(nil), methods...)
			mu.Unlock()
			if len(calls) != len(c.ProviderCalls) {
				t.Fatal("provider count changed")
			}
			for i, v := range calls {
				if i == 0 && v != "ping" || i == 1 && v != "search3" {
					t.Fatal("provider order changed")
				}
			}
		})
	}
}

func TestSourceRegistrationConcurrentAndRollback(t *testing.T) {
	ctx, s, _ := sourceRegistrationPrepare(t)
	var mu sync.Mutex
	count := 0
	ready, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "search3.view") {
			mu.Lock()
			count++
			if count == 2 {
				close(ready)
			}
			mu.Unlock()
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		io.WriteString(w, `{"subsonic-response":{"status":"ok"}}`)
	}))
	defer func() { unblock(); provider.Close() }()
	input := sourceRegistryInput{Name: "Synthetic", URL: provider.URL, Username: "synthetic", Password: "synthetic", HasPassword: true, AllowHTTP: true}
	done := make(chan error, 2)
	for range 2 {
		go func() { _, err := s.registerSourceRegistry(ctx, "Bearer "+scanJobsRuntimeAdmin, input); done <- err }()
	}
	scanJobsWait(t, ready)
	unblock()
	success, conflict := 0, 0
	for range 2 {
		select {
		case err := <-done:
			if err == nil {
				success++
			} else {
				if c, ok := err.(*coreHTTPError); ok && c.Status == 409 && c.Message == "같은 서버와 계정이 이미 등록됐습니다." {
					conflict++
				} else {
					t.Fatalf("unexpected concurrent registration: %T", err)
				}
			}
		case <-time.After(3 * time.Second):
			t.Fatal("concurrent registration blocked")
		}
	}
	state := sourceRegistrationSnapshot(t, ctx, s, "synthetic")
	if success != 1 || conflict != 1 || len(state.Libraries) != 1 || len(state.Sources) != 1 || len(state.Jobs) != 1 {
		t.Fatal("registration duplicate left orphaned library/source/job")
	}
}

func TestSourceRegistrationCancellationAndLateAuth(t *testing.T) {
	for _, mode := range []string{"request", "owner", "late-auth"} {
		t.Run(mode, func(t *testing.T) {
			ctx, s, owner := sourceRegistrationPrepare(t)
			ready, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "search3.view") {
					close(ready)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				io.WriteString(w, `{"subsonic-response":{"status":"ok"}}`)
			}))
			defer func() { unblock(); provider.Close() }()
			requestCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := s.registerSourceRegistry(requestCtx, "Bearer "+scanJobsRuntimeAdmin, sourceRegistryInput{Name: "Synthetic", URL: provider.URL, Username: "synthetic", Password: "synthetic", HasPassword: true, AllowHTTP: true})
				done <- err
			}()
			scanJobsWait(t, ready)
			switch mode {
			case "request":
				cancel()
			case "owner":
				owner.close()
			case "late-auth":
				s.adminDigest = sha256.Sum256([]byte("replacement-synthetic-admin"))
				unblock()
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("canceled/revoked registration succeeded")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("registration did not cancel")
			}
			state := sourceRegistrationSnapshot(t, ctx, s, "synthetic")
			if len(state.Libraries)+len(state.Sources)+len(state.Jobs) != 0 {
				t.Fatal("canceled/revoked registration persisted rows")
			}
		})
	}
}
