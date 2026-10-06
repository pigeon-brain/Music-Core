package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"math/big"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed offline_playlists_input_fixture.json
var offlinePlaylistInputs []byte

func TestOfflinePlaylistActualPythonInputs(t *testing.T) {
	var cases []struct {
		Name, Raw, Digest string
		Valid             bool
		Normalized        json.RawMessage
	}
	if err := json.Unmarshal(offlinePlaylistInputs, &cases); err != nil {
		t.Fatal(err)
	}
	for _, item := range cases {
		t.Run(item.Name, func(t *testing.T) {
			in, err := parseOfflinePlaylistInput([]byte(item.Raw))
			if (err == nil) != item.Valid {
				t.Fatalf("actual Python validity %v differs: %v", item.Valid, err)
			}
			if err != nil {
				return
			}
			hash, err := offlinePlaylistDigest(sourcePlaylistTestPlaylist, in)
			if err != nil || hash != item.Digest {
				t.Fatalf("Python receipt digest differs: %s != %s (%v)", hash, item.Digest, err)
			}
		})
	}
}

func offlinePlaylistTestInput() offlinePlaylistInput {
	return offlinePlaylistInput{User: "synthetic-reader", Operation: sourcePlaylistTestOperation, Version: big.NewInt(0), Definition: playlistInput{Name: "Synthetic durable draft", Kind: "STATIC", Entries: []string{sourcePlaylistTestAsset, sourcePlaylistTestAsset}, SortBy: "title", Limit: 100}}
}

func TestOfflinePlaylistPostgres(t *testing.T) {
	t.Run("missing originals duplicate order and immutable replay", func(t *testing.T) {
		ctx, s, _ := sourcePlaylistPostgresFixture(t)
		scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET status='missing'`)
		in := offlinePlaylistTestInput()
		first, err := s.offlinePlaylistRequest(ctx, "Bearer "+sourcePlaylistTestReader, sourcePlaylistTestPlaylist, in)
		if err != nil {
			t.Fatal(err)
		}
		saved := first.(playlistDocument)
		if saved.Version != 1 || len(saved.Entries) != 2 || saved.Entries[0] != saved.Entries[1] {
			t.Fatal("draft order/defaults differ", saved)
		}
		scanJobsSQL(t, ctx, s.pool, `UPDATE playlists SET entries='[]',name='Later local edit',version=2 WHERE id=$1`, sourcePlaylistTestPlaylist)
		replay, err := s.offlinePlaylistRequest(ctx, "Bearer "+sourcePlaylistTestReader, sourcePlaylistTestPlaylist, in)
		if err != nil || replay.(map[string]any)["name"] != saved.Name {
			t.Fatal("immutable replay changed", replay, err)
		}
		var version int64
		if err = s.pool.QueryRow(ctx, `SELECT version FROM playlists WHERE id=$1`, sourcePlaylistTestPlaylist).Scan(&version); err != nil || version != 2 {
			t.Fatal("replay overwrote later edit", version, err)
		}
		in.Definition.Name = "Changed immutable operation"
		if _, err = s.offlinePlaylistRequest(ctx, "Bearer "+sourcePlaylistTestReader, sourcePlaylistTestPlaylist, in); coreStatus(err) != 409 {
			t.Fatal("receipt hash collision accepted", err)
		}
		in.User = "other-user"
		if _, err = s.offlinePlaylistRequest(ctx, "Bearer "+sourcePlaylistTestReader, sourcePlaylistTestPlaylist, in); coreStatus(err) != 403 {
			t.Fatal("wrong draft account accepted", err)
		}
		in = offlinePlaylistTestInput()
		in.Operation = "00000000-0000-4000-8000-000000000105"
		in.Definition.Entries = []string{in.Operation}
		if _, err = s.offlinePlaylistRequest(ctx, "Bearer "+sourcePlaylistTestReader, sourcePlaylistTestPlaylist, in); coreStatus(err) != 404 {
			t.Fatal("unknown draft asset accepted", err)
		}
	})
	t.Run("smart commit CAS and kind protection", func(t *testing.T) {
		ctx, s, _ := sourcePlaylistPostgresFixture(t)
		raw := `{"operation_id":"00000000-0000-4000-8000-000000000104","user_id":"synthetic-reader","expected_version":0,"name":"Synthetic smart draft","kind":"SMART","rule":{"kind":"condition","field":"title","op":"contains","value":"Synthetic"}}`
		in, err := parseOfflinePlaylistInput([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		value, err := s.offlinePlaylistRequest(ctx, "Bearer "+sourcePlaylistTestReader, sourcePlaylistTestPlaylist, in)
		if err != nil {
			t.Fatal(err)
		}
		if d := value.(playlistDocument); d.Kind != "SMART" || d.Limit != 500 || d.SortBy != "title" {
			t.Fatal("smart defaults differ", d)
		}
		in.Operation = "00000000-0000-4000-8000-000000000105"
		in.Version = big.NewInt(1)
		in.Definition.Limit = 20
		in.Definition.SortBy = "added_at"
		value, err = s.offlinePlaylistRequest(ctx, "Bearer "+sourcePlaylistTestReader, sourcePlaylistTestPlaylist, in)
		if err != nil || value.(playlistDocument).Version != 2 || value.(playlistDocument).Limit != 20 {
			t.Fatal("smart CAS failed", value, err)
		}
		in.Operation = "00000000-0000-4000-8000-000000000106"
		if _, err = s.offlinePlaylistRequest(ctx, "Bearer "+sourcePlaylistTestReader, sourcePlaylistTestPlaylist, in); coreStatus(err) != 409 {
			t.Fatal("stale draft accepted", err)
		}
		in = offlinePlaylistTestInput()
		in.Operation = "00000000-0000-4000-8000-000000000106"
		in.Version = big.NewInt(2)
		if _, err = s.offlinePlaylistRequest(ctx, "Bearer "+sourcePlaylistTestReader, sourcePlaylistTestPlaylist, in); coreStatus(err) != 409 {
			t.Fatal("draft changed kind", err)
		}
	})
	t.Run("concurrent retry publishes once and failed receipt rolls back", func(t *testing.T) {
		ctx, s, _ := sourcePlaylistPostgresFixture(t)
		config := s.pool.Config().Copy()
		config.MaxConns = 3
		concurrent, err := pgxpool.NewWithConfig(ctx, config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(concurrent.Close)
		s.pool = concurrent
		in := offlinePlaylistTestInput()
		done := make(chan error, 2)
		for i := 0; i < 2; i++ {
			go func() {
				_, e := s.offlinePlaylistRequest(ctx, "Bearer "+sourcePlaylistTestReader, sourcePlaylistTestPlaylist, in)
				done <- e
			}()
		}
		for i := 0; i < 2; i++ {
			select {
			case e := <-done:
				if e != nil {
					t.Fatal("concurrent immutable retry failed", e)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("retry deadlocked")
			}
		}
		var count int
		var version int64
		if err = s.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM playlist_receipts),version FROM playlists WHERE id=$1`, sourcePlaylistTestPlaylist).Scan(&count, &version); err != nil || count != 1 || version != 1 {
			t.Fatal("retry published twice", count, version, err)
		}
		scanJobsSQL(t, ctx, s.pool, `CREATE FUNCTION reject_synthetic_receipt() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'synthetic receipt failure'; END $$`)
		scanJobsSQL(t, ctx, s.pool, `CREATE TRIGGER reject_synthetic_receipt BEFORE INSERT ON playlist_receipts FOR EACH ROW EXECUTE FUNCTION reject_synthetic_receipt()`)
		in.Operation = "00000000-0000-4000-8000-000000000105"
		in.Version = big.NewInt(1)
		in.Definition.Name = "Failed save"
		if _, err = s.offlinePlaylistRequest(context.Background(), "Bearer "+sourcePlaylistTestReader, sourcePlaylistTestPlaylist, in); err == nil {
			t.Fatal("receipt failure accepted")
		}
		var name string
		if err = s.pool.QueryRow(ctx, `SELECT version,name FROM playlists WHERE id=$1`, sourcePlaylistTestPlaylist).Scan(&version, &name); err != nil || version != 1 || name != "Synthetic durable draft" {
			t.Fatal("failed receipt left partial save", version, name, err)
		}
	})
}

func coreStatus(err error) int {
	if e, ok := err.(*coreHTTPError); ok {
		return e.Status
	}
	return 0
}
