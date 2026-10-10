package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Every table shadows the persistent schema on the sole fixture connection.
// Unlike the catalog snapshot fixture, these tables survive service commits.
const playbackAutoDJRefillFixtureSQL = `
CREATE TEMP TABLE api_tokens(digest varchar PRIMARY KEY,user_id varchar,library_ids json,revoked boolean) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE provider_mappings(instance varchar,external_id varchar,asset_id varchar) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE playback_sessions(
 id varchar PRIMARY KEY,owner_id varchar,name varchar,queue json,queue_version integer,
 repeat_mode varchar,shuffled boolean,ordered_ids json,auto_dj json,version integer,
 transport_revision integer,seek_revision integer,current_entry_id varchar,
 desired_state varchar,desired_position double precision,playback_id varchar,
 playback_started_at varchar,listened_seconds double precision,output_id varchar,
 output_label varchar,output_generation integer,lease_digest varchar,lease_until double precision,
 report_sequence integer,reported_entry_id varchar,reported_revision integer,
 reported_state varchar,reported_position double precision,reported_at double precision,
 reported_error varchar,updated_at varchar
) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE playback_command_receipts(session_id varchar,command_id varchar,request_hash varchar,result json,created_at varchar,PRIMARY KEY(session_id,command_id)) ON COMMIT PRESERVE ROWS;
`

type playbackAutoDJRefillProviderFunc func(context.Context, string, int) ([]sonicCandidate, error)

func (f playbackAutoDJRefillProviderFunc) sonicCandidates(ctx context.Context, external string, maximum int) ([]sonicCandidate, error) {
	return f(ctx, external, maximum)
}

func TestPlaybackAutoDJRefillPostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_PLAYBACK_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL MUSIC_GO_PLAYBACK_TEST_DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable musiccore_go_probe_ database")
	}
	cfg.MaxConns, cfg.MinConns = 1, 0
	cfg.MaxConnLifetime, cfg.MaxConnIdleTime = time.Hour, time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("disposable refill pool failed")
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("synthetic refill SQL failed: %T", err)
		}
	}
	exec(strings.ReplaceAll(tracksFixtureSQL, "ON COMMIT DROP", "ON COMMIT PRESERVE ROWS"))
	exec(playbackAutoDJRefillFixtureSQL)
	const sessionID = "00000000-0000-0000-0000-000000004001"
	const seedID = "00000000-0000-0000-0000-000000004002"
	const entryID = "00000000-0000-0000-0000-000000004003"
	const playbackID = "00000000-0000-0000-0000-000000004004"
	const outputID = "00000000-0000-0000-0000-000000004005"
	const recipeID = "00000000-0000-0000-0000-000000004006"
	const token = "synthetic-refill-stored-token"
	digest := sha256.Sum256([]byte(token))
	credential := hex.EncodeToString(digest[:])
	exec(`INSERT INTO api_tokens VALUES($1,'owner','["public"]',false)`, credential)
	exec(`INSERT INTO file_assets SELECT $1,library_id,release_track_id,'synthetic/seed.flac',status,tags,added_at,search_text,catalog_duplicate FROM file_assets WHERE id='a'`, seedID)
	exec(`INSERT INTO catalog_index SELECT $1,title,artist,album,texts FROM catalog_index WHERE asset_id='a'`, seedID)
	exec(`INSERT INTO release_tracks VALUES('tc','release','rc')`)
	exec(`INSERT INTO file_assets SELECT 'c',library_id,'tc','synthetic/c.flac',status,'{"title":"Candidate C"}'::jsonb,added_at,'candidate c',false FROM file_assets WHERE id='b'`)
	exec(`INSERT INTO catalog_index VALUES('c','candidate c','artist','album','{}')`)
	readOn := func(conn *pgxpool.Conn) map[string]any {
		t.Helper()
		var raw []byte
		if err := conn.QueryRow(ctx, `SELECT row_to_json(p) FROM playback_sessions p WHERE id=$1`, sessionID).Scan(&raw); err != nil {
			t.Fatalf("synthetic refill row read failed: %T", err)
		}
		row, err := playbackDecodeRow(raw)
		if err != nil {
			t.Fatal("synthetic refill row decode failed")
		}
		return row
	}
	read := func() map[string]any {
		t.Helper()
		conn, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal("synthetic refill acquire failed")
		}
		defer conn.Release()
		return readOn(conn)
	}
	reset := func(kind string, waiting bool) map[string]any {
		t.Helper()
		exec(`UPDATE api_tokens SET user_id='owner',revoked=false,library_ids='["public"]'::json`)
		exec(`UPDATE file_assets SET status='available' WHERE id IN ('b','c')`)
		exec(`UPDATE file_assets SET tags=(SELECT tags FROM file_assets WHERE id='a') WHERE id=$1`, seedID)
		exec(`DELETE FROM provider_mappings`)
		exec(`INSERT INTO provider_mappings VALUES($1,'seed-before',$2),($1,'candidate-b','b'),($1,'candidate-c','c')`, discoveryInstance, seedID)
		exec(`DELETE FROM playback_sessions`)
		now := time.Now()
		row := playbackNewRow(sessionID, "owner", "Synthetic refill", playbackID, now)
		row["queue"] = []map[string]any{{"id": entryID, "asset_id": seedID, "custom": map[string]any{"big": json.Number("18446744073709551615")}}}
		row["current_entry_id"], row["desired_state"] = entryID, "playing"
		row["version"], row["queue_version"], row["transport_revision"], row["seek_revision"] = int64(7), int64(5), int64(4), int64(2)
		row["output_id"], row["output_generation"], row["lease_digest"], row["lease_until"] = outputID, int64(3), "synthetic-output-lease", float64(now.UnixNano())/1e9+3600
		source := map[string]any{"name": "Synthetic source", "kind": kind, "weight": 100}
		if kind == "sonic" {
			source["seed_asset_id"] = seedID
		}
		config := map[string]any{
			"enabled": true, "recipe_id": recipeID, "recipe_name": "Synthetic recipe", "recipe_version": 6,
			"credential_digest": credential, "target": 2, "low_water": 0, "sonic_seed_mode": "fixed", "message": "사용 중",
			"added": json.Number("9007199254740993"), "custom": map[string]any{"big": json.Number("18446744073709551615")},
			"recipe":       map[string]any{"sources": []map[string]any{source}, "count": 20, "artist_gap": 0, "album_gap": 0, "exclude_recent": 0},
			"distribution": map[string]any{"version": 1, "counts": []int{7}, "since": "synthetic-distribution-start"},
		}
		if waiting {
			row["desired_state"] = "stopped"
			config["continuation"] = map[string]any{"entry_id": entryID, "playback_id": playbackID, "transport_revision": 4, "output_generation": 3, "expires_at": float64(now.UnixNano())/1e9 + 3600}
		}
		row["auto_dj"] = config
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal("synthetic refill insert transaction")
		}
		if err = playbackInsertSession(ctx, tx, row); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatalf("synthetic refill insert failed: %T", err)
		}
		if err = tx.Commit(ctx); err != nil {
			t.Fatal("synthetic refill insert commit")
		}
		return read()
	}
	upstream, _ := url.Parse("http://synthetic.invalid")
	s := newServer(pool, "synthetic-refill-admin", upstream)
	s.discovery = &discoveryRuntime{}
	var calls int
	var during func(context.Context, *pgxpool.Conn) error
	var emptyCandidates bool
	s.discovery.provider = playbackAutoDJRefillProviderFunc(func(providerCtx context.Context, external string, maximum int) ([]sonicCandidate, error) {
		calls++
		if external != "seed-before" || maximum != 1000 || pool.Stat().AcquiredConns() != 0 {
			t.Error("refill provider boundary retained a transaction or used the wrong seed")
		}
		acquireCtx, done := context.WithTimeout(providerCtx, 2*time.Second)
		defer done()
		conn, err := pool.Acquire(acquireCtx)
		if err != nil {
			t.Error("refill provider cannot acquire the sole pool connection")
			return nil, err
		}
		defer conn.Release()
		if during != nil {
			if err := during(providerCtx, conn); err != nil {
				return nil, err
			}
		}
		if emptyCandidates {
			return []sonicCandidate{}, nil
		}
		return []sonicCandidate{{ExternalID: "candidate-b", Similarity: 0.8}, {ExternalID: "candidate-c", Similarity: 0.7}}, nil
	})
	refill := func(expected time.Duration) map[string]any {
		t.Helper()
		delay, err := s.refillPlaybackAutoDJ(ctx, sessionID)
		if err != nil || delay != expected {
			t.Fatalf("refill expected backoff=%s got=%s error=%T", expected, delay, err)
		}
		return read()
	}
	assertUnchanged := func(expected map[string]any) {
		t.Helper()
		got := refill(0)
		if !playbackJSONEqual(expected, got) {
			t.Fatal("stale/no-op refill altered stored session")
		}
	}
	t.Run("unmapped_current_song_metadata_continuation", func(t *testing.T) {
		before := reset("sonic", true)
		calls, during = 0, nil
		exec(`DELETE FROM provider_mappings`)
		// Real failure shape: no genre tag, only canonical artist matches.
		exec(`INSERT INTO artist_indexes SELECT id,'{"artist":["Synthetic"],"artist_ids":["same-artist"]}'::json FROM file_assets WHERE id IN ($1,'b','c','p','d','m')`, seedID)
		defer exec(`DELETE FROM artist_indexes WHERE asset_id IN ($1,'b','c','p','d','m')`, seedID)
		exec(`UPDATE playback_sessions SET auto_dj=jsonb_set(jsonb_set(auto_dj::jsonb,'{recipe,sources,0,fallback}','"metadata"'),'{sonic_seed_mode}','"current"')::json WHERE id=$1`, sessionID)
		row := refill(2 * time.Second)
		queue, err := playbackQueue(row["queue"])
		if err != nil || len(queue) != 3 || calls != 0 || !playbackJSONEqual(queue[0], before["queue"].([]any)[0]) {
			t.Fatal("metadata continuation changed original entry or required Navidrome")
		}
		for _, entry := range queue[1:] {
			origin := entry["origin"].(map[string]any)
			if origin["method"] != "metadata" || origin["similarity"] != nil || origin["seed_asset_id"] != seedID || origin["seed_mode"] != "current" {
				t.Fatal("metadata origin or current seed provenance missing")
			}
			if entry["asset_id"] != "b" && entry["asset_id"] != "c" {
				t.Fatal("unavailable/duplicate/private/unrelated candidate selected")
			}
		}
		if row["desired_state"] != "playing" || row["current_entry_id"] == entryID || !strings.Contains(row["auto_dj"].(map[string]any)["message"].(string), "아티스트·장르") {
			t.Fatal("waiting continuation did not resume or concealed recommendation method")
		}
		// Existing queue exclusions still apply, including metadata fallback.
		if got := refill(0); !playbackJSONEqual(row, got) {
			t.Fatal("refill repeated existing queue music")
		}
	})
	for _, kind := range []string{"library", "sonic"} {
		t.Run("successful_"+kind+"_fill", func(t *testing.T) {
			before := reset(kind, false)
			s.playback = &playbackRuntime{}
			defer s.playback.events.close()
			ownerEvents, err := s.playback.events.subscribe("owner")
			if err != nil {
				t.Fatal("synthetic owner subscription")
			}
			otherEvents, err := s.playback.events.subscribe("other")
			if err != nil {
				t.Fatal("synthetic other-owner subscription")
			}
			calls, during = 0, nil
			row := refill(2 * time.Second)
			queue, err := playbackQueue(row["queue"])
			if err != nil || len(queue) != 3 || playbackInteger(row["version"]) != 8 || playbackInteger(row["queue_version"]) != 6 || row["current_entry_id"] != entryID || row["playback_id"] != playbackID || playbackInteger(row["transport_revision"]) != 4 {
				t.Fatal("fill did not append atomically while retaining playback fences")
			}
			if !playbackJSONEqual(queue[0], before["queue"].([]any)[0]) {
				t.Fatal("fill changed the current/manual queue entry")
			}
			found := map[string]bool{}
			for _, entry := range queue[1:] {
				id, err := playbackUUID(entry["id"])
				if err != nil || id == entryID {
					t.Fatal("background fill did not create fresh entry identities")
				}
				found[entry["asset_id"].(string)] = true
				origin := entry["origin"].(map[string]any)
				if origin["kind"] != "autodj" || origin["recipe_id"] != recipeID || origin["recipe_name"] != "Synthetic recipe" || playbackInteger(origin["recipe_version"]) != 6 || origin["method"] != kind || origin["reason"] != "Synthetic source" || playbackInteger(origin["source_index"]) != 0 || !tracksTruth(origin["evaluated_at"]) {
					t.Fatal("background fill origin is incomplete")
				}
				if kind == "sonic" && (origin["seed_asset_id"] != seedID || origin["seed_mode"] != "fixed" || origin["similarity"] == nil) || kind == "library" && (origin["seed_asset_id"] != nil || origin["seed_mode"] != nil) {
					t.Fatal("source seed provenance differs")
				}
			}
			config := row["auto_dj"].(map[string]any)
			balance := config["distribution"].(map[string]any)
			if !found["b"] || !found["c"] || !playbackPreparedEqual(config["added"], json.Number("9007199254740995")) || playbackInteger(balance["counts"].([]any)[0]) != 9 || balance["since"] != "synthetic-distribution-start" || config["message"] != "2곡 추가" || !tracksTruth(config["last_fill"]) || !playbackJSONEqual(config["custom"], before["auto_dj"].(map[string]any)["custom"]) || kind == "sonic" && calls != 1 || kind == "library" && calls != 0 {
				t.Fatal("fill allocation, large counter or private config was not preserved")
			}
			var receipts int
			if pool.QueryRow(ctx, `SELECT count(*) FROM playback_command_receipts`).Scan(&receipts) != nil || receipts != 0 {
				t.Fatal("background refill fabricated a command receipt")
			}
			select {
			case event := <-ownerEvents.pending:
				var data map[string]any
				if event == nil || tracksDecode([]byte(event.data), &data) != nil || len(data) != 6 || data["session_id"] != sessionID || playbackInteger(data["version"]) != 8 || playbackInteger(data["queue_version"]) != 6 || playbackInteger(data["transport_revision"]) != 4 || data["output_id"] != outputID {
					t.Fatal("successful refill did not publish the compact committed queue/version event")
				}
			default:
				t.Fatal("successful refill did not notify its owner subscription")
			}
			select {
			case <-otherEvents.pending:
				t.Fatal("refill event crossed owner boundary")
			default:
			}
		})
	}
	s.playback = nil
	for _, title := range []struct {
		name string
		json string
	}{
		{"numeric", `18446744073709551615`},
		{"list", `[17,true,null,"합성 🎵"]`},
	} {
		t.Run("dynamic_seed_preserves_"+title.name+"_title", func(t *testing.T) {
			reset("sonic", false)
			exec(`UPDATE file_assets SET tags=jsonb_set(tags,'{title}',$2::jsonb) WHERE id=$1`, seedID, title.json)
			exec(`UPDATE playback_sessions SET auto_dj=jsonb_set(auto_dj::jsonb,'{sonic_seed_mode}','"current"')::json`)
			calls, during = 0, nil
			row := refill(2 * time.Second)
			var expected any
			if tracksDecode([]byte(title.json), &expected) != nil {
				t.Fatal("synthetic raw title decode")
			}
			config := row["auto_dj"].(map[string]any)
			lastSeed, ok := config["last_seed"].(map[string]any)
			if !ok || calls != 1 || lastSeed["asset_id"] != seedID || !playbackJSONEqual(lastSeed["title"], expected) {
				t.Fatal("dynamic seed converted the original raw title type or bigint")
			}
			queue, _ := playbackQueue(row["queue"])
			for _, entry := range queue[1:] {
				if entry["origin"].(map[string]any)["seed_mode"] != "current" {
					t.Fatal("dynamic seed mode was not recorded on added entries")
				}
			}
		})
	}
	t.Run("same_version_output_report_survives_fill", func(t *testing.T) {
		reset("sonic", false)
		calls = 0
		var report map[string]any
		during = func(providerCtx context.Context, conn *pgxpool.Conn) error {
			_, err := conn.Exec(providerCtx, `UPDATE playback_sessions SET report_sequence=91,reported_entry_id=current_entry_id,reported_revision=transport_revision,reported_state='playing',reported_position=37.25,reported_at=1234.5,listened_seconds=19.75,desired_position=4.5`)
			if err == nil {
				report = readOn(conn)
			}
			return err
		}
		row := refill(2 * time.Second)
		if calls != 1 || report == nil {
			t.Fatal("synthetic report callback did not run")
		}
		for _, key := range []string{"report_sequence", "reported_entry_id", "reported_revision", "reported_state", "reported_position", "reported_at", "listened_seconds", "desired_position"} {
			if !playbackJSONEqual(row[key], report[key]) {
				t.Fatalf("refill overwrote newer same-version output report field %s", key)
			}
		}
	})
	t.Run("waiting_fill_selects_first_added_entry", func(t *testing.T) {
		reset("sonic", true)
		calls, during = 0, nil
		row := refill(2 * time.Second)
		queue, _ := playbackQueue(row["queue"])
		if len(queue) != 3 || row["current_entry_id"] != queue[1]["id"] || row["desired_state"] != "playing" || row["playback_id"] == playbackID || playbackInteger(row["transport_revision"]) != 5 || playbackInteger(row["seek_revision"]) != 3 || row["auto_dj"].(map[string]any)["continuation"] != nil {
			t.Fatal("waiting continuation did not resume with a new playback identity")
		}
	})
	for _, test := range []struct {
		name, sql string
		waiting   bool
	}{
		{"version_change", `UPDATE playback_sessions SET version=version+1`, false},
		{"queue_command", `UPDATE playback_sessions SET version=version+1,queue_version=queue_version+1,queue=(queue::jsonb||'[{"id":"manual-entry","asset_id":"b","origin":{"kind":"manual"}}]'::jsonb)::json`, false},
		{"pause", `UPDATE playback_sessions SET desired_state='paused'`, false},
		{"clear_queue", `UPDATE playback_sessions SET version=version+1,queue_version=queue_version+1,queue='[]',current_entry_id=NULL`, false},
		{"lease_expired", `UPDATE playback_sessions SET lease_until=1`, false},
		{"output_released", `UPDATE playback_sessions SET output_id=NULL,lease_digest=NULL,lease_until=NULL`, false},
		{"waiting_generation_changed", `UPDATE playback_sessions SET output_generation=output_generation+1`, true},
		{"waiting_transport_changed", `UPDATE playback_sessions SET transport_revision=transport_revision+1`, true},
		{"waiting_playback_changed", `UPDATE playback_sessions SET playback_id='00000000-0000-0000-0000-000000004099'`, true},
		{"waiting_continuation_expired", `UPDATE playback_sessions SET auto_dj=jsonb_set(auto_dj::jsonb,'{continuation,expires_at}','1')::json`, true},
	} {
		t.Run("discard_after_"+test.name, func(t *testing.T) {
			reset("sonic", test.waiting)
			calls = 0
			var expected map[string]any
			during = func(providerCtx context.Context, conn *pgxpool.Conn) error {
				if _, err := conn.Exec(providerCtx, test.sql); err != nil {
					return err
				}
				expected = readOn(conn)
				return nil
			}
			row := refill(0)
			if calls != 1 || expected == nil || !playbackJSONEqual(expected, row) {
				t.Fatal("concurrent session/output edit was overwritten by stale preview")
			}
		})
	}
	for _, test := range []struct{ name, sql string }{
		{"token_revoked", `UPDATE api_tokens SET revoked=true`},
		{"token_owner_changed", `UPDATE api_tokens SET user_id='other'`},
		{"grants_revoked", `UPDATE api_tokens SET library_ids='[]'::json`},
		{"whole_queue_forbidden", `UPDATE playback_sessions SET queue=(queue::jsonb||'[{"id":"forbidden-entry","asset_id":"p"}]'::jsonb)::json`},
	} {
		t.Run("disable_after_"+test.name, func(t *testing.T) {
			before := reset("sonic", false)
			calls = 0
			var expectedQueue any = before["queue"]
			during = func(providerCtx context.Context, conn *pgxpool.Conn) error {
				if _, err := conn.Exec(providerCtx, test.sql); err != nil {
					return err
				}
				expectedQueue = readOn(conn)["queue"]
				return nil
			}
			row := refill(30 * time.Second)
			config := row["auto_dj"].(map[string]any)
			if calls != 1 || tracksTruth(config["enabled"]) || !playbackJSONEqual(expectedQueue, row["queue"]) || playbackInteger(row["version"]) != 8 || playbackInteger(row["queue_version"]) != 5 || !playbackPreparedEqual(config["added"], before["auto_dj"].(map[string]any)["added"]) {
				t.Fatal("fresh stored-digest/whole-queue authorization failed to disable without adding")
			}
		})
	}
	t.Run("candidate_availability_changes_during_provider", func(t *testing.T) {
		before := reset("sonic", false)
		calls = 0
		during = func(providerCtx context.Context, conn *pgxpool.Conn) error {
			_, err := conn.Exec(providerCtx, `UPDATE file_assets SET status='missing' WHERE id IN ('b','c')`)
			return err
		}
		row := refill(30 * time.Second)
		config := row["auto_dj"].(map[string]any)
		if calls != 1 || !tracksTruth(config["enabled"]) || !playbackJSONEqual(before["queue"], row["queue"]) || playbackInteger(row["queue_version"]) != 5 || !playbackPreparedEqual(config["added"], before["auto_dj"].(map[string]any)["added"]) || !strings.Contains(config["message"].(string), "후보") {
			t.Fatal("fresh catalog availability produced stale appended candidates")
		}
	})
	t.Run("stored_digest_owner_mismatch_before_preview", func(t *testing.T) {
		reset("sonic", true)
		exec(`UPDATE api_tokens SET user_id='other'`)
		calls, during = 0, nil
		row := refill(30 * time.Second)
		config := row["auto_dj"].(map[string]any)
		if calls != 0 || tracksTruth(config["enabled"]) || config["continuation"] != nil || playbackInteger(row["version"]) != 8 {
			t.Fatal("initial credential owner mismatch did not disable waiting AutoDJ")
		}
	})
	for _, test := range []struct{ name, sql string }{
		{"paused", `UPDATE playback_sessions SET desired_state='paused'`},
		{"lease_expired", `UPDATE playback_sessions SET lease_until=1`},
		{"disabled", `UPDATE playback_sessions SET auto_dj=jsonb_set(auto_dj::jsonb,'{enabled}','false')::json`},
		{"above_low_water", `UPDATE playback_sessions SET queue=(queue::jsonb||'[{"id":"future-entry","asset_id":"b"}]'::jsonb)::json`},
	} {
		t.Run("initial_noop_"+test.name, func(t *testing.T) {
			reset("sonic", false)
			exec(test.sql)
			calls, during = 0, nil
			assertUnchanged(read())
			if calls != 0 {
				t.Fatal("no-op refill contacted provider")
			}
		})
	}
	t.Run("repeat_error_precedes_revoked_credential", func(t *testing.T) {
		before := reset("sonic", false)
		exec(`UPDATE api_tokens SET revoked=true`)
		exec(`UPDATE playback_sessions SET repeat_mode='all'`)
		calls, during = 0, nil
		row := refill(30 * time.Second)
		config := row["auto_dj"].(map[string]any)
		if calls != 0 || !tracksTruth(config["enabled"]) || !strings.Contains(config["message"].(string), "반복과 셔플") || playbackInteger(row["version"]) != 8 || !playbackJSONEqual(before["queue"], row["queue"]) {
			t.Fatal("repeat policy error incorrectly reached credentials or disabled AutoDJ")
		}
	})
	t.Run("sufficient_remaining_queue_precedes_revoked_credential", func(t *testing.T) {
		reset("sonic", false)
		exec(`UPDATE api_tokens SET revoked=true`)
		exec(`UPDATE playback_sessions SET queue=(queue::jsonb||'[{"id":"future-entry","asset_id":"b"}]'::jsonb)::json`)
		calls, during = 0, nil
		assertUnchanged(read())
		if calls != 0 {
			t.Fatal("not-due refill checked a remote provider")
		}
	})
	t.Run("revoked_token_disables_even_when_provider_returns_no_candidates", func(t *testing.T) {
		before := reset("sonic", true)
		calls, emptyCandidates = 0, true
		defer func() { emptyCandidates = false }()
		during = func(providerCtx context.Context, conn *pgxpool.Conn) error {
			_, err := conn.Exec(providerCtx, `UPDATE api_tokens SET revoked=true`)
			return err
		}
		row := refill(30 * time.Second)
		config := row["auto_dj"].(map[string]any)
		if calls != 1 || tracksTruth(config["enabled"]) || config["continuation"] != nil || playbackInteger(row["version"]) != 8 || !playbackJSONEqual(before["queue"], row["queue"]) || !playbackPreparedEqual(config["added"], before["auto_dj"].(map[string]any)["added"]) {
			t.Fatal("empty provider result bypassed fresh credential revocation")
		}
	})
	t.Run("two_refills_commit_allocation_exactly_once", func(t *testing.T) {
		reset("sonic", false)
		previous := s.discovery.provider
		defer func() { s.discovery.provider = previous }()
		arrived := make(chan struct{}, 2)
		proceed := make(chan struct{})
		s.discovery.provider = playbackAutoDJRefillProviderFunc(func(providerCtx context.Context, external string, maximum int) ([]sonicCandidate, error) {
			if external != "seed-before" || maximum != 1000 {
				return nil, errors.New("unexpected synthetic concurrent provider request")
			}
			conn, err := pool.Acquire(providerCtx)
			if err != nil {
				return nil, err
			}
			// Both callers must reach the provider and relinquish the sole
			// connection before either may perform preview/final transactions.
			conn.Release()
			arrived <- struct{}{}
			select {
			case <-proceed:
			case <-providerCtx.Done():
				return nil, providerCtx.Err()
			}
			return []sonicCandidate{{ExternalID: "candidate-b", Similarity: 0.8}, {ExternalID: "candidate-c", Similarity: 0.7}}, nil
		})
		type refillResult struct {
			delay time.Duration
			err   error
		}
		results := make(chan refillResult, 2)
		for i := 0; i < 2; i++ {
			go func() {
				delay, err := s.refillPlaybackAutoDJ(ctx, sessionID)
				results <- refillResult{delay, err}
			}()
		}
		for i := 0; i < 2; i++ {
			select {
			case <-arrived:
			case <-ctx.Done():
				close(proceed)
				t.Fatal("concurrent refill did not release its transaction at provider boundary")
			}
		}
		close(proceed)
		commits, discarded := 0, 0
		for i := 0; i < 2; i++ {
			select {
			case result := <-results:
				if result.err != nil {
					t.Fatalf("concurrent refill failed: %T", result.err)
				}
				if result.delay == 2*time.Second {
					commits++
				} else if result.delay == 0 {
					discarded++
				}
			case <-ctx.Done():
				t.Fatal("concurrent refill failed to finish")
			}
		}
		row := read()
		queue, _ := playbackQueue(row["queue"])
		config := row["auto_dj"].(map[string]any)
		counts := config["distribution"].(map[string]any)["counts"].([]any)
		if commits != 1 || discarded != 1 || len(queue) != 3 || playbackInteger(row["version"]) != 8 || playbackInteger(row["queue_version"]) != 6 || playbackInteger(counts[0]) != 9 || !playbackPreparedEqual(config["added"], json.Number("9007199254740995")) {
			t.Fatal("concurrent refills consumed the queue or source allocation more than once")
		}
	})
	t.Run("cancellation_during_provider_never_writes_error_or_queue", func(t *testing.T) {
		before := reset("sonic", false)
		requestCtx, stop := context.WithCancel(ctx)
		defer stop()
		calls = 0
		during = func(providerCtx context.Context, conn *pgxpool.Conn) error {
			stop()
			<-providerCtx.Done()
			return providerCtx.Err()
		}
		delay, err := s.refillPlaybackAutoDJ(requestCtx, sessionID)
		if !errors.Is(err, context.Canceled) || delay != 0 || calls != 1 || !playbackJSONEqual(before, read()) {
			t.Fatal("canceled refill wrote an error CAS/queue or ignored provider cancellation")
		}
	})
	t.Run("owner_recovery_without_discovery_does_not_start_scheduler", func(t *testing.T) {
		reset("sonic", false)
		s.playback, s.discovery = nil, nil
		runtime := &playbackRuntime{}
		if err := s.startPlaybackOwner(ctx, runtime); err != nil {
			t.Fatalf("isolated owner recovery failed: %T", err)
		}
		defer func() { _ = runtime.close(); s.playback = nil }()
		row := read()
		if runtime.autodj != nil || row["lease_digest"] != nil || row["lease_until"] != nil || row["desired_state"] != "paused" || row["reported_state"] != "interrupted" || playbackInteger(row["output_generation"]) != 4 {
			t.Fatal("owner started AutoDJ without discovery or skipped output recovery")
		}
	})
	t.Run("owner_poll_and_close_cancel_active_refill_before_events_close", func(t *testing.T) {
		exec(`DELETE FROM playback_sessions`)
		arrived, exited := make(chan struct{}), make(chan struct{})
		s.discovery = &discoveryRuntime{provider: playbackAutoDJRefillProviderFunc(func(providerCtx context.Context, _ string, _ int) ([]sonicCandidate, error) {
			close(arrived)
			<-providerCtx.Done()
			close(exited)
			return nil, providerCtx.Err()
		})}
		runtime := &playbackRuntime{}
		if err := s.startPlaybackOwner(ctx, runtime); err != nil {
			t.Fatalf("isolated AutoDJ owner startup failed: %T", err)
		}
		defer func() { _ = runtime.close(); s.playback = nil }()
		before := reset("sonic", false)
		select {
		case <-arrived:
		case <-ctx.Done():
			t.Fatal("owner poll did not select the eligible session")
		}
		if err := runtime.close(); err != nil {
			t.Fatalf("owner close failed: %T", err)
		}
		select {
		case <-exited:
		default:
			t.Fatal("owner close returned before active provider cancellation")
		}
		if _, err := runtime.events.subscribe("owner"); err == nil {
			t.Fatal("owner close left events accepting subscriptions")
		}
		if !playbackJSONEqual(before, read()) {
			t.Fatal("owner shutdown wrote an error or queue after cancellation")
		}
	})
	t.Log("native library/sonic fills; stored credential and whole queue authorization; provider connection release; stale edits and waiting fences; candidate availability; owner scheduler lifecycle")
}
