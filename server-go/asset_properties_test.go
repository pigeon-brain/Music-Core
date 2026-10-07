//go:build linux

package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed asset_properties_fixture.sql
var assetPropertiesFixtureSQL string

//go:embed asset_properties_fixture.json
var assetPropertiesFixtureJSON []byte

//go:embed asset_properties_helpers_fixture.json
var assetPropertiesHelpersJSON []byte

func propertyTestFiles(t *testing.T) mediaAsset {
	t.Helper()
	asset, parent := artworkLocalFixture(t, true, []byte("synthetic audio"))
	if err := os.Rename(parent, filepath.Join(asset.Root, "Album")); err != nil {
		t.Fatal(err)
	}
	parent = filepath.Join(asset.Root, "Album")
	if err := os.Rename(filepath.Join(parent, "synthetic.flac"), filepath.Join(parent, "a.flac")); err != nil {
		t.Fatal(err)
	}
	asset.Relative = "Album/a.flac"
	asset.Mtime = "1234567891234567890"
	stamp := time.Unix(0, 1234567891234567890)
	if err := os.Chtimes(filepath.Join(parent, "a.flac"), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"cover.PNG": "synthetic cover", "booklet.jpg": "booklet"} {
		if err := os.WriteFile(filepath.Join(parent, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(parent, "cover.PNG"), filepath.Join(parent, "link.png")); err != nil {
		t.Fatal(err)
	}
	return asset
}

func propertiesPostgresFixture(t *testing.T) (context.Context, *server, mediaAsset) {
	t.Helper()
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	asset := propertyTestFiles(t)
	quotedRoot := strings.ReplaceAll(asset.Root, "'", "''")
	query := strings.ReplaceAll(assetPropertiesFixtureSQL, "$SYNTHETIC_ROOT", quotedRoot)
	query = strings.ReplaceAll(query, "$ROOT_IDENTITY", asset.Identity)
	query = strings.ReplaceAll(query, "$PRIVATE_ROOT", quotedRoot+"/private")
	scanJobsSQL(t, ctx, pool, query)
	return ctx, newServer(pool, "synthetic-properties-owner", nil), asset
}

func TestAssetPropertiesOriginalContractsPostgres(t *testing.T) {
	ctx, s, asset := propertiesPostgresFixture(t)
	var cases []struct {
		Actor, Asset, Operation, Query string
		Status                         int
		Result                         json.RawMessage
	}
	if err := json.Unmarshal(assetPropertiesFixtureJSON, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/api/assets/"+c.Asset+"/"+c.Operation+c.Query, nil).WithContext(ctx)
		r.Header.Set("Authorization", "Bearer synthetic-properties-"+c.Actor)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != c.Status {
			t.Fatalf("%s %s %s: %d expected %d: %s", c.Actor, c.Asset, c.Operation, w.Code, c.Status, w.Body.String())
		}
		if c.Status == 200 && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("private metadata cacheable")
		}
		if c.Status == 422 {
			continue
		}
		var actual, expected any
		if err := tracksDecode([]byte(strings.ReplaceAll(w.Body.String(), asset.Root, "$SYNTHETIC_ROOT")), &actual); err != nil {
			t.Fatal(err)
		}
		if err := tracksDecode(c.Result, &expected); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(actual, expected) {
			t.Fatalf("%s %s %s differs from original: got %s want %s", c.Actor, c.Asset, c.Operation, w.Body.String(), c.Result)
		}
	}
	for _, operation := range []string{"properties", "file-location"} {
		for _, method := range []string{"POST", "PUT", "DELETE"} {
			w := httptest.NewRecorder()
			s.ServeHTTP(w, httptest.NewRequest(method, "/api/assets/a/"+operation, nil))
			if w.Code != 405 || w.Header().Get("Allow") != "GET" {
				t.Fatal("method boundary missing")
			}
		}
	}
}

func TestAssetPropertyHelperOriginalContracts(t *testing.T) {
	var fixture struct {
		Mounts []struct{ Root, Snapshot, Result string }
		Times  []struct {
			NS     string
			Result any
		}
	}
	if err := tracksDecode(assetPropertiesHelpersJSON, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, c := range fixture.Mounts {
		got, err := propertyWindowsRootSnapshot(c.Root, c.Snapshot)
		if err != nil || got != c.Result {
			t.Fatalf("mount oracle mismatch: %q %q %v", got, c.Result, err)
		}
	}
	for _, c := range fixture.Times {
		got, err := propertyModifiedAt(c.NS, false)
		if err != nil || got != c.Result {
			t.Fatalf("time %s differs: %v %v %v", c.NS, got, c.Result, err)
		}
	}
	if value, err := propertyModifiedAt("not-local", true); err != nil || value != nil {
		t.Fatal("remote modification timestamp should be absent")
	}
}

type propertyRecheckTracer struct {
	calls  atomic.Int32
	mutate func()
}

func (tr *propertyRecheckTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "FROM api_tokens WHERE digest=") && tr.calls.Add(1) == 2 {
		tr.mutate()
	}
	return ctx
}
func (*propertyRecheckTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestAssetPropertiesLateAuthorizationPostgres(t *testing.T) {
	for _, kind := range []string{"revoke", "remove-grant", "change-tags", "change-path"} {
		t.Run(kind, func(t *testing.T) {
			ctx, s, _ := propertiesPostgresFixture(t)
			base := s.pool
			tr := &propertyRecheckTracer{mutate: func() {
				query := map[string]string{"revoke": `UPDATE api_tokens SET revoked=true WHERE user_id='reader'`, "remove-grant": `UPDATE api_tokens SET library_ids='[]' WHERE user_id='reader'`, "change-tags": `UPDATE user_tags SET version=version+1,"values"='{}' WHERE user_id='reader'`, "change-path": `UPDATE file_assets SET relative_path='Album/replaced.flac' WHERE id='a'`}[kind]
				scanJobsSQL(t, ctx, base, query)
			}}
			cfg := base.Config().Copy()
			cfg.ConnConfig.Tracer = tr
			cfg.MaxConns = 1
			pool, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			s.pool = pool
			r := httptest.NewRequest("GET", "/api/assets/a/properties?album=true", nil).WithContext(ctx)
			r.Header.Set("Authorization", "Bearer synthetic-properties-reader")
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			want := 409
			if kind == "revoke" {
				want = 401
			}
			if kind == "remove-grant" {
				want = 404
			}
			if w.Code != want || tr.calls.Load() != 2 {
				t.Fatalf("late %s boundary got %d wanted %d; calls=%d body=%s", kind, w.Code, want, tr.calls.Load(), w.Body.String())
			}
			if strings.Contains(w.Body.String(), "ENCODER") || strings.Contains(w.Body.String(), "classification") {
				t.Fatal("stale snapshot escaped")
			}
		})
	}
}

func TestAssetPropertiesFilesReplacement(t *testing.T) {
	for _, kind := range []string{"candidate", "parent", "audio", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			asset := propertyTestFiles(t)
			ctx := context.Background()
			files, err := openPropertyFiles(ctx, asset)
			if err != nil {
				t.Fatal(err)
			}
			defer files.close()
			if len(files.candidates()) != 2 {
				t.Fatal("symlink entered candidates")
			}
			parent := filepath.Join(asset.Root, "Album")
			switch kind {
			case "candidate":
				if err := os.WriteFile(filepath.Join(parent, "cover.PNG"), []byte("changed size"), 0600); err != nil {
					t.Fatal(err)
				}
			case "parent":
				if err := os.Rename(parent, parent+"-old"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(parent, 0700); err != nil {
					t.Fatal(err)
				}
			case "audio":
				if err := os.WriteFile(filepath.Join(parent, "a.flac"), []byte("changed audio"), 0600); err != nil {
					t.Fatal(err)
				}
			case "cancel":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			if files.revalidate(ctx, asset) == nil {
				t.Fatal("changed or canceled property source accepted")
			}
		})
	}
}
