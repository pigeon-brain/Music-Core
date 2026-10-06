package main

import (
	"encoding/json"
	"testing"
	"time"
)

// An album scanner publishes redirects under the library lock. A preference
// request that arrives during publication must resolve its target afterwards,
// rather than leave a successful write on the now-obsolete source release.
func TestAlbumPreferenceWaitsForScanRedirect(t *testing.T) {
	ctx, s, fixture := scanJobsPostgresFixture(t)
	scanJobsSQL(t, ctx, s.pool, `
CREATE TABLE releases(id varchar PRIMARY KEY,library_id varchar NOT NULL);
CREATE TABLE release_redirects(source_id varchar PRIMARY KEY,target_id varchar NOT NULL);
CREATE TABLE release_tracks(id varchar PRIMARY KEY,release_id varchar NOT NULL,recording_id varchar NOT NULL);
CREATE TABLE file_assets(id varchar PRIMARY KEY,library_id varchar NOT NULL,release_track_id varchar NOT NULL,status varchar NOT NULL,tags jsonb NOT NULL);
CREATE TABLE album_user_state(user_id varchar,release_id varchar,"values" jsonb,version integer,PRIMARY KEY(user_id,release_id));
CREATE TABLE core_user_state(user_id varchar,recording_id varchar,"values" jsonb);
CREATE TABLE provider_user_state(user_id varchar,asset_id varchar,instance varchar,"values" jsonb);
CREATE TABLE listen_events(user_id varchar,recording_id varchar);`)
	const source = "00000000-0000-4000-8000-000000000501"
	const target = "00000000-0000-4000-8000-000000000502"
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET status='complete' WHERE id=$1`, fixture.SecondLibraryID)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO releases VALUES($1,$3),($2,$3)`, source, target, fixture.SecondLibraryID)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO release_tracks VALUES('track',$1,'recording')`, source)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO file_assets VALUES('asset',$1,'track','available','{}')`, fixture.SecondLibraryID)
	publication, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer publication.Rollback(ctx)
	if _, err = publication.Exec(ctx, `SELECT id FROM libraries WHERE id=$1 FOR UPDATE`, fixture.SecondLibraryID); err != nil {
		t.Fatal(err)
	}
	input, err := parsePreferenceInput([]byte(`{"expected_version":0,"rating":4.5,"favorite":true}`))
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		body json.RawMessage
		err  error
	}
	done := make(chan result, 1)
	go func() {
		body, err := s.writePreference(ctx, "Bearer "+scanJobsRuntimeAdmin, source, true, input)
		done <- result{body, err}
	}()
	// Observe a real PostgreSQL lock wait instead of relying on a scheduling
	// delay to assume that the concurrent request has reached canonicalization.
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
waiting:
	for {
		var blocked bool
		err = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))`, int32(publication.Conn().PgConn().PID())).Scan(&blocked)
		if err != nil {
			t.Fatal(err)
		}
		if blocked {
			break waiting
		}
		select {
		case result := <-done:
			t.Fatalf("preference finished before scan publication: %v", result.err)
		case <-deadline.C:
			t.Fatal("preference did not wait for scan publication")
		case <-tick.C:
		}
	}
	if _, err = publication.Exec(ctx, `INSERT INTO release_redirects VALUES($1,$2)`, source, target); err != nil {
		t.Fatal(err)
	}
	if _, err = publication.Exec(ctx, `UPDATE release_tracks SET release_id=$1 WHERE id='track'`, target); err != nil {
		t.Fatal(err)
	}
	if err = publication.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-done:
		if result.err != nil {
			t.Fatal(result.err)
		}
		var body map[string]any
		if json.Unmarshal(result.body, &body) != nil || body["rating"] != 4.5 || body["favorite"] != true || body["version"] != float64(1) {
			t.Fatalf("unexpected canonical preference: %s", result.body)
		}
	case <-ctx.Done():
		t.Fatal("preference did not finish after publication")
	}
	var saved string
	var count int
	if err = s.pool.QueryRow(ctx, `SELECT min(release_id),count(*) FROM album_user_state WHERE user_id='owner'`).Scan(&saved, &count); err != nil || saved != target || count != 1 {
		t.Fatalf("write was not isolated to canonical target: %s %d %v", saved, count, err)
	}
}
