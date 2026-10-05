package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed playback_session_fixture.json
var playbackSessionFixture []byte

type playbackSessionCase struct {
	Name, Action, Actor, ID string
	SessionName             string `json:"session_name"`
	Existing                []map[string]any
	Row                     map[string]any
	Generated               []string `json:"generated_columns"`
	Constraint              bool     `json:"constraint_error"`
	Count                   int      `json:"stored_count"`
	Error                   *struct {
		Status int
		Detail string
	}
}

type playbackSessionGolden struct {
	Now    string
	Actors map[string]struct {
		User      string   `json:"user_id"`
		Libraries []string `json:"library_ids"`
		Admin     bool
	}
	Cases []playbackSessionCase
}

func readPlaybackSessionFixture(t *testing.T) playbackSessionGolden {
	t.Helper()
	var golden playbackSessionGolden
	if err := tracksDecode(playbackSessionFixture, &golden); err != nil {
		t.Fatal(err)
	}
	return golden
}

func TestPlaybackSessionPythonDefaults(t *testing.T) {
	golden := readPlaybackSessionFixture(t)
	now, err := time.Parse(time.RFC3339Nano, golden.Now)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, tc := range golden.Cases {
		if tc.Row == nil || len(tc.Generated) == 0 {
			continue
		}
		row := playbackNewRow(tc.Row["id"].(string), tc.Row["owner_id"].(string), tc.Row["name"].(string), tc.Row["playback_id"].(string), now)
		raw, _ := json.Marshal(row)
		var actual map[string]any
		if err = tracksDecode(raw, &actual); err != nil {
			t.Fatal(err)
		}
		if !playbackFixtureEqual(actual, tc.Row) {
			t.Fatalf("31 model defaults differ: %s", tc.Name)
		}
		checked++
	}
	for _, tc := range golden.Cases {
		if tc.Action != "create" {
			continue
		}
		stripped := documentStrip(tc.SessionName)
		if tc.Row != nil && stripped != tc.Row["name"] {
			t.Fatal("Python name strip differs")
		}
		if tc.Error != nil && tc.Error.Status == 400 && stripped != "" {
			t.Fatal("Python empty name strip differs")
		}
	}
	t.Logf("%d actual SQLAlchemy default rows and Python Unicode strip cases", checked)
}

func TestPlaybackSessionStorePostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_PLAYBACK_SESSION_TEST_DSN")
	if dsn == "" {
		t.Skip("disposable PostgreSQL session fixture requires MUSIC_GO_PLAYBACK_SESSION_TEST_DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("session fixtures require a musiccore_go_probe_ disposable database")
	}
	cfg.MaxConns = 8
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("session fixture connection failed")
	}
	defer pool.Close()
	identity := func() string {
		id, err := documentID()
		if err != nil {
			t.Fatal("synthetic identity failed")
		}
		return id
	}
	owner, other := "synthetic-session-"+identity(), "synthetic-session-other-"+identity()
	adminToken := "synthetic-session-admin-" + identity()
	upstream, _ := url.Parse("http://127.0.0.1:1")
	s := newServer(pool, adminToken, upstream)
	ownedIDs, tokenIDs, assetIDs, libraryIDs := []string{}, []string{}, []string{}, []string{}
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_, _ = pool.Exec(cleanup, `DELETE FROM playback_sessions WHERE owner_id=ANY($1::varchar[]) OR id=ANY($2::varchar[])`, []string{owner, other}, ownedIDs)
		_, _ = pool.Exec(cleanup, `DELETE FROM api_tokens WHERE id=ANY($1::varchar[])`, tokenIDs)
		_, _ = pool.Exec(cleanup, `DELETE FROM file_assets WHERE id=ANY($1::varchar[])`, assetIDs)
		_, _ = pool.Exec(cleanup, `DELETE FROM libraries WHERE id=ANY($1::varchar[])`, libraryIDs)
	}()
	var libraryRaw, assetRaw []byte
	if err = pool.QueryRow(ctx, `SELECT row_to_json(l) FROM libraries l LIMIT 1`).Scan(&libraryRaw); err != nil {
		t.Fatal("synthetic fixture requires a library template")
	}
	if err = pool.QueryRow(ctx, `SELECT row_to_json(f) FROM file_assets f LIMIT 1`).Scan(&assetRaw); err != nil {
		t.Fatal("synthetic fixture requires an asset template")
	}
	var libraryTemplate, assetTemplate map[string]any
	if err = tracksDecode(libraryRaw, &libraryTemplate); err != nil {
		t.Fatal(err)
	}
	if err = tracksDecode(assetRaw, &assetTemplate); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		id := identity()
		libraryIDs = append(libraryIDs, id)
		values := playbackClone(libraryTemplate).(map[string]any)
		values["id"], values["root"], values["root_identity"], values["name"], values["status"] = id, "synthetic-session:"+id, id, "Synthetic session library", "ready"
		raw, _ := json.Marshal(values)
		if _, err = pool.Exec(ctx, `INSERT INTO libraries SELECT (json_populate_record(NULL::libraries,$1::json)).*`, json.RawMessage(raw)); err != nil {
			t.Fatal("synthetic library insertion failed")
		}
	}
	for i := 0; i < 3; i++ {
		id := identity()
		assetIDs = append(assetIDs, id)
		values := playbackClone(assetTemplate).(map[string]any)
		values["id"], values["library_id"], values["relative_path"], values["status"], values["tags"] = id, libraryIDs[0], "synthetic-session/"+id+".flac", "available", map[string]any{"title": "Synthetic"}
		if i == 1 {
			values["status"] = "missing"
		}
		if i == 2 {
			values["library_id"] = libraryIDs[1]
		}
		raw, _ := json.Marshal(values)
		if _, err = pool.Exec(ctx, `INSERT INTO file_assets SELECT (json_populate_record(NULL::file_assets,$1::json)).*`, json.RawMessage(raw)); err != nil {
			t.Fatal("synthetic asset insertion failed")
		}
	}
	newToken := func(user string, grants []string) string {
		t.Helper()
		id, token := identity(), "synthetic-session-token-"+identity()
		tokenIDs = append(tokenIDs, id)
		digest := sha256.Sum256([]byte(token))
		raw, _ := json.Marshal(grants)
		if _, err = pool.Exec(ctx, `INSERT INTO api_tokens(id,user_id,digest,library_ids,revoked) VALUES($1,$2,$3,$4,false)`, id, user, hex.EncodeToString(digest[:]), json.RawMessage(raw)); err != nil {
			t.Fatal("synthetic token insertion failed")
		}
		return "Bearer " + token
	}
	regularAuth := newToken(owner, []string{libraryIDs[0]})
	narrowAuth := newToken(owner, []string{})
	otherAuth := newToken(other, []string{libraryIDs[0]})
	golden := readPlaybackSessionFixture(t)
	ids := map[string]string{
		"00000000-0000-0000-0000-000000000001": libraryIDs[0], "00000000-0000-0000-0000-000000000002": libraryIDs[1],
		"00000000-0000-0000-0000-00000000000a": assetIDs[0], "00000000-0000-0000-0000-00000000000b": assetIDs[1], "00000000-0000-0000-0000-00000000000c": assetIDs[2],
	}
	var rewrite func(any, string) any
	rewrite = func(value any, currentOwner string) any {
		switch value := value.(type) {
		case string:
			if value == "synthetic-session-owner" {
				return currentOwner
			}
			if value == "synthetic-session-other" {
				return other
			}
			if validUUID(value) {
				if ids[value] == "" {
					ids[value] = identity()
				}
				return ids[value]
			}
			return value
		case map[string]any:
			result := map[string]any{}
			for key, item := range value {
				result[key] = rewrite(item, currentOwner)
			}
			return result
		case []any:
			result := make([]any, len(value))
			for i, item := range value {
				result[i] = rewrite(item, currentOwner)
			}
			return result
		default:
			return value
		}
	}
	for _, tc := range golden.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			actor := golden.Actors[tc.Actor]
			currentOwner, auth := owner, regularAuth
			if tc.Actor == "narrow" {
				auth = narrowAuth
			}
			if tc.Actor == "other" {
				auth = otherAuth
			}
			if actor.Admin {
				currentOwner, auth = "owner", "Bearer "+adminToken
			}
			if actor.Admin {
				var occupied bool
				name := tc.SessionName
				if tc.Action == "current" {
					name = playbackDefaultSessionName
				}
				if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM playback_sessions WHERE owner_id='owner' AND name=$1)`, name).Scan(&occupied); err != nil {
					t.Fatal(err)
				}
				if occupied {
					t.Skip("configured admin name already populated in disposable fixture")
				}
			}
			caseIDs := []string{}
			defer func() {
				cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
				defer done()
				_, _ = pool.Exec(cleanup, `DELETE FROM playback_sessions WHERE id=ANY($1::varchar[])`, caseIDs)
			}()
			for _, original := range tc.Existing {
				row := rewrite(original, currentOwner).(map[string]any)
				id := row["id"].(string)
				caseIDs = append(caseIDs, id)
				ownedIDs = append(ownedIDs, id)
				for key, value := range row {
					if value == nil {
						continue
					}
					if playbackIntegerColumns[key] {
						row[key] = playbackInteger(value)
					} else if playbackFloatColumns[key] {
						number, valid := playbackNumber(value)
						if !valid {
							t.Fatal("fixture floating column invalid")
						}
						row[key] = number
					}
				}
				tx, err := pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if err = playbackInsertSession(ctx, tx, row); err != nil {
					_ = tx.Rollback(ctx)
					t.Fatal("synthetic seed insertion failed")
				}
				if err = tx.Commit(ctx); err != nil {
					t.Fatal(err)
				}
			}
			var row map[string]any
			var err error
			if tc.Action == "current" {
				row, err = s.ensurePlaybackCurrent(ctx, auth)
			} else {
				id := rewrite(tc.ID, currentOwner).(string)
				caseIDs = append(caseIDs, id)
				ownedIDs = append(ownedIDs, id)
				row, err = s.createPlaybackSession(ctx, auth, id, tc.SessionName)
			}
			if tc.Constraint {
				var failure *pgconn.PgError
				if !errors.As(err, &failure) || failure.Code != "23505" {
					t.Fatalf("Python integrity error differs: %T", err)
				}
			} else if tc.Error != nil {
				var failure *coreHTTPError
				if !errors.As(err, &failure) || failure.Status != tc.Error.Status || failure.Error() != tc.Error.Detail {
					t.Fatalf("Python session error differs: %v", err)
				}
			} else {
				if err != nil {
					t.Fatalf("session operation failed: %T", err)
				}
				caseIDs = append(caseIDs, row["id"].(string))
				ownedIDs = append(ownedIDs, row["id"].(string))
				expected := rewrite(tc.Row, currentOwner).(map[string]any)
				for _, key := range tc.Generated {
					text, ok := row[key].(string)
					if !ok {
						t.Fatal("generated session column type differs")
					}
					if key == "id" || key == "playback_id" {
						if !validUUID(text) {
							t.Fatal("generated UUID invalid")
						}
					} else {
						stamp, err := time.Parse(time.RFC3339Nano, text)
						if err != nil || !strings.HasSuffix(text, "+00:00") || time.Since(stamp) < -time.Second || time.Since(stamp) > time.Minute {
							t.Fatal("generated UTC timestamp invalid")
						}
					}
					expected[key] = row[key]
				}
				if len(row) != 31 || !playbackFixtureEqual(row, expected) {
					t.Fatal("stored session differs from actual Python")
				}
			}
			var count int
			if err = pool.QueryRow(ctx, `SELECT count(*) FROM playback_sessions WHERE id=ANY($1::varchar[])`, caseIDs).Scan(&count); err != nil || count != tc.Count {
				t.Fatal("failed/idempotent creation changed stored row count")
			}
		})
	}
	// Twenty concurrent default creators must all return the same winning row.
	var mutex sync.Mutex
	var wait sync.WaitGroup
	winningID := ""
	failures := 0
	start := make(chan struct{})
	for i := 0; i < 20; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			row, err := s.ensurePlaybackCurrent(ctx, regularAuth)
			mutex.Lock()
			defer mutex.Unlock()
			if err != nil {
				failures++
				return
			}
			id, _ := row["id"].(string)
			if winningID == "" {
				winningID = id
			}
			if id != winningID {
				failures++
			}
		}()
	}
	close(start)
	wait.Wait()
	if failures != 0 || winningID == "" {
		t.Fatal("default session race failed to recover unique winner")
	}
	ownedIDs = append(ownedIDs, winningID)
	var count int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM playback_sessions WHERE owner_id=$1 AND name=$2`, owner, playbackDefaultSessionName).Scan(&count); err != nil || count != 1 {
		t.Fatal("default race stored multiple rows")
	}
	// Explicit creation deliberately does not resolve a different ID by name.
	success, constraints, unexpected := 0, 0, 0
	start = make(chan struct{})
	name := "Concurrent " + identity()
	for i := 0; i < 20; i++ {
		id := identity()
		ownedIDs = append(ownedIDs, id)
		wait.Add(1)
		go func(id string) {
			defer wait.Done()
			<-start
			_, err := s.createPlaybackSession(ctx, regularAuth, id, name)
			mutex.Lock()
			defer mutex.Unlock()
			if err == nil {
				success++
			} else {
				var constraint *pgconn.PgError
				if errors.As(err, &constraint) && constraint.Code == "23505" {
					constraints++
				} else {
					unexpected++
				}
			}
		}(id)
	}
	close(start)
	wait.Wait()
	if success != 1 || constraints != 19 || unexpected != 0 {
		t.Fatal("explicit owner/name collision behavior differs from Python")
	}
	// Revocation applies to both reads/creation, including an existing default.
	digest := sha256.Sum256([]byte(strings.TrimPrefix(regularAuth, "Bearer ")))
	if _, err = pool.Exec(ctx, `UPDATE api_tokens SET revoked=true WHERE digest=$1`, hex.EncodeToString(digest[:])); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ensurePlaybackCurrent(ctx, regularAuth); !errors.Is(err, errUnauthorized) {
		t.Fatal("revoked default request succeeded")
	}
	if _, err = s.createPlaybackSession(ctx, regularAuth, identity(), "Revoked"); !errors.Is(err, errUnauthorized) {
		t.Fatal("revoked creation succeeded")
	}
	if _, err = s.createPlaybackSession(ctx, "", identity(), " "); !errors.Is(err, errUnauthorized) {
		t.Fatal("unauthenticated empty name bypassed authentication")
	}
	t.Log("Actual Python session contracts, Unicode names, defaults, current grants, independent owners, 40 concurrent creates and revoke verified")
}
