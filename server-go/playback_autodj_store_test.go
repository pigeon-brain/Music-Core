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
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed playback_autodj_store_fixture.json
var playbackAutoDJStoreFixture []byte

type playbackAutoDJStoreGolden struct {
	Name                                                                 string
	Row, Recipe, Actor, Assets, Playlists, Body, Saved, Expected, Stored map[string]any
	RequestHash                                                          string   `json:"request_hash"`
	StoreEvents                                                          []string `json:"store_events"`
	Now                                                                  float64
	Status                                                               int
	Error                                                                string
	PythonError                                                          string `json:"python_error"`
	ReceiptFailure                                                       bool   `json:"receipt_failure"`
}

func playbackAutoDJStoreFixtures(t *testing.T) []playbackAutoDJStoreGolden {
	t.Helper()
	var cases []playbackAutoDJStoreGolden
	if err := tracksDecode(playbackAutoDJStoreFixture, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

type playbackAutoDJStoreRow struct {
	Values []any
	Err    error
}

func (row playbackAutoDJStoreRow) Scan(targets ...any) error {
	if row.Err != nil {
		return row.Err
	}
	if len(targets) != len(row.Values) {
		return errors.New("fixture SQL column count")
	}
	for i, target := range targets {
		value := row.Values[i]
		switch target := target.(type) {
		case *string:
			*target = value.(string)
		case *int64:
			*target = playbackInteger(value)
		case *bool:
			*target = value.(bool)
		case *[]byte:
			*target = append([]byte{}, value.([]byte)...)
		case *json.RawMessage:
			*target = append(json.RawMessage{}, value.([]byte)...)
		default:
			return errors.New("fixture SQL scan type")
		}
	}
	return nil
}

type playbackAutoDJStoreTx struct {
	pgx.Tx
	Case    playbackAutoDJStoreGolden
	Row     map[string]any
	Receipt map[string]any
	Events  []string
}

func (tx *playbackAutoDJStoreTx) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	result := func(values ...any) pgx.Row { return playbackAutoDJStoreRow{Values: values} }
	missing := func() pgx.Row { return playbackAutoDJStoreRow{Err: pgx.ErrNoRows} }
	switch {
	case strings.Contains(sql, "row_to_json(p)"):
		tx.Events = append(tx.Events, "owned")
		if args[0] != tx.Row["id"] || args[1] != tx.Row["owner_id"] {
			return missing()
		}
		raw, _ := json.Marshal(tx.Row)
		return result(raw)
	case strings.Contains(sql, "SELECT count(*) FROM file_assets"):
		var count int64
		ids := args[0].([]string)
		admin := args[1].(bool)
		libraries := args[2].([]string)
		for _, id := range ids {
			asset, _ := tx.Case.Assets[id].(map[string]any)
			if asset == nil {
				continue
			}
			permitted := admin
			for _, library := range libraries {
				permitted = permitted || library == asset["library_id"]
			}
			if permitted {
				count++
			}
		}
		return result(count)
	case strings.Contains(sql, "FROM playback_command_receipts"):
		tx.Events = append(tx.Events, "receipt_read")
		if tx.Case.Saved == nil {
			return missing()
		}
		raw, _ := json.Marshal(tx.Case.Saved["result"])
		return result(tx.Case.Saved["request_hash"], raw)
	case strings.Contains(sql, "FROM mix_recipes"):
		tx.Events = append(tx.Events, "recipe_read")
		recipe := tx.Case.Recipe
		if recipe == nil {
			return missing()
		}
		raw, _ := json.Marshal(recipe["config"])
		return result(recipe["id"], recipe["owner_id"], recipe["name"], raw, recipe["version"])
	case strings.Contains(sql, "FROM playlists"):
		tx.Events = append(tx.Events, "playlist_reference")
		item, _ := tx.Case.Playlists[args[0].(string)].(map[string]any)
		return result(item != nil && item["owner_id"] == args[1])
	case strings.Contains(sql, "SELECT library_id FROM file_assets"):
		tx.Events = append(tx.Events, "sonic_reference")
		asset, _ := tx.Case.Assets[args[0].(string)].(map[string]any)
		if asset == nil {
			return missing()
		}
		return result(asset["library_id"])
	default:
		return playbackAutoDJStoreRow{Err: errors.New("unexpected fixture SQL query")}
	}
}

var playbackAutoDJStoreAssignment = regexp.MustCompile(`"([a-z_]+)"=\$([0-9]+)`)

func (tx *playbackAutoDJStoreTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if strings.HasPrefix(sql, "UPDATE playback_sessions SET") {
		tx.Events = append(tx.Events, "update")
		if !playbackIntegerEqual(tx.Row["version"], args[1]) {
			return pgconn.NewCommandTag("UPDATE 0"), nil
		}
		for _, match := range playbackAutoDJStoreAssignment.FindAllStringSubmatch(sql, -1) {
			index, _ := strconv.Atoi(match[2])
			value := args[index-1]
			if raw, ok := value.(json.RawMessage); ok {
				var decoded any
				if err := tracksDecode(raw, &decoded); err != nil {
					return pgconn.CommandTag{}, err
				}
				value = decoded
			}
			tx.Row[match[1]] = playbackClone(value)
		}
		return pgconn.NewCommandTag("UPDATE 1"), nil
	}
	if strings.HasPrefix(sql, "INSERT INTO playback_command_receipts") {
		tx.Events = append(tx.Events, "receipt_insert")
		if tx.Case.ReceiptFailure {
			return pgconn.CommandTag{}, &pgconn.PgError{Code: "23505", Message: "synthetic receipt failure"}
		}
		if err := tracksDecode(args[3].(json.RawMessage), &tx.Receipt); err != nil {
			return pgconn.CommandTag{}, err
		}
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}
	return pgconn.CommandTag{}, errors.New("unexpected fixture SQL write")
}

func TestPlaybackAutoDJStorePython(t *testing.T) {
	for _, c := range playbackAutoDJStoreFixtures(t) {
		t.Run(c.Name, func(t *testing.T) {
			tx := &playbackAutoDJStoreTx{Case: c, Row: playbackClone(c.Row).(map[string]any)}
			libraries := []string{}
			for _, library := range c.Actor["library_ids"].([]any) {
				libraries = append(libraries, library.(string))
			}
			actor := principal{User: c.Actor["user_id"].(string), Digest: c.Actor["credential_digest"].(string), Libraries: libraries}
			hash, err := playbackAutoDJIdentityHash(c.Body)
			if err != nil || hash != c.RequestHash {
				t.Fatal("Python receipt identity differs")
			}
			result, err := configurePlaybackAutoDJTx(context.Background(), tx, actor, c.Actor["admin"].(bool), c.Row["id"].(string), c.Body, playbackAutoDJTime(c.Now))
			if c.Status != 0 {
				var failure *coreHTTPError
				if !errors.As(err, &failure) || failure.Status != c.Status || failure.Message != c.Error {
					t.Fatalf("error %v expected %d/%s", err, c.Status, c.Error)
				}
			} else if c.PythonError != "" {
				if err == nil {
					t.Fatal("expected storage failure")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				playbackAutoDJAssert(t, result.Row, c.Expected["session"])
				playbackAutoDJAssert(t, result.Receipt, c.Expected["receipt"])
				if result.Duplicate != c.Expected["duplicate"].(bool) {
					t.Fatal("duplicate differs")
				}
			}
			if err != nil {
				tx.Row = playbackClone(c.Row).(map[string]any)
				tx.Receipt = nil
			} // caller rolls back this transaction
			playbackAutoDJAssert(t, tx.Row, c.Stored)
			if !reflect.DeepEqual(tx.Events, c.StoreEvents) {
				t.Fatalf("SQL phase order %v expected actual Python %v", tx.Events, c.StoreEvents)
			}
		})
	}
}

func TestPlaybackAutoDJStorePostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_PLAYBACK_TEST_DSN")
	if dsn == "" {
		t.Skip("disposable PostgreSQL AutoDJ fixture requires MUSIC_GO_PLAYBACK_TEST_DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("AutoDJ fixture requires musiccore_go_probe_ disposable database")
	}
	cfg.MaxConns = 8
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	id := func() string {
		value, err := documentID()
		if err != nil {
			t.Fatal("fixture identity failed")
		}
		return value
	}
	owner, sessionID, tokenID := "synthetic-autodj-"+id(), id(), id()
	token := "synthetic-autodj-token-" + id()
	digest := sha256.Sum256([]byte(token))
	credential := hex.EncodeToString(digest[:])
	var template []byte
	if err = pool.QueryRow(ctx, `SELECT row_to_json(f) FROM file_assets f JOIN libraries l ON l.id=f.library_id LIMIT 1`).Scan(&template); err != nil {
		t.Fatal("disposable fixture requires indexed asset")
	}
	var asset map[string]any
	if tracksDecode(template, &asset) != nil {
		t.Fatal("fixture asset template decode")
	}
	assetID, seedID, foreignSeed, recipeID, playlistID := id(), id(), id(), id(), id()
	library := asset["library_id"].(string)
	var libraryTemplate []byte
	if err = pool.QueryRow(ctx, `SELECT row_to_json(l) FROM libraries l WHERE id=$1`, library).Scan(&libraryTemplate); err != nil {
		t.Fatal("fixture library template")
	}
	var otherLibrary map[string]any
	if tracksDecode(libraryTemplate, &otherLibrary) != nil {
		t.Fatal("fixture library decode")
	}
	foreignLibrary := id()
	otherLibrary["id"] = foreignLibrary
	otherLibrary["name"] = "Synthetic AutoDJ seed"
	otherLibrary["root"] = "synthetic-autodj/" + foreignLibrary
	cleanup := func() {
		clean, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_, _ = pool.Exec(clean, `DELETE FROM playback_sessions WHERE id=$1`, sessionID)
		_, _ = pool.Exec(clean, `DELETE FROM api_tokens WHERE id=$1`, tokenID)
		_, _ = pool.Exec(clean, `DELETE FROM mix_recipes WHERE id=$1`, recipeID)
		_, _ = pool.Exec(clean, `DELETE FROM playlists WHERE id=$1`, playlistID)
		_, _ = pool.Exec(clean, `DELETE FROM file_assets WHERE id=ANY($1::varchar[])`, []string{assetID, seedID, foreignSeed})
		_, _ = pool.Exec(clean, `DELETE FROM libraries WHERE id=$1`, foreignLibrary)
	}
	defer cleanup()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("fixture SQL failed: %T", err)
		}
	}
	marshal := func(value any) json.RawMessage {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	exec(`INSERT INTO libraries SELECT (json_populate_record(NULL::libraries,$1::json)).*`, marshal(otherLibrary))
	for _, entry := range []struct{ ID, Library, Status string }{{assetID, library, "available"}, {seedID, library, "missing"}, {foreignSeed, foreignLibrary, "missing"}} {
		copy := playbackClone(asset).(map[string]any)
		copy["id"], copy["library_id"], copy["relative_path"], copy["catalog_duplicate"], copy["status"] = entry.ID, entry.Library, "synthetic-autodj/"+entry.ID+".flac", true, entry.Status
		copy["tags"] = map[string]any{"title": "Synthetic AutoDJ", "duration": 120, "codec": "FLAC"}
		exec(`INSERT INTO file_assets SELECT (json_populate_record(NULL::file_assets,$1::json)).*`, marshal(copy))
	}
	grants := marshal([]string{library})
	exec(`INSERT INTO api_tokens(id,user_id,digest,library_ids,revoked) VALUES($1,$2,$3,$4,false)`, tokenID, owner, credential, grants)
	exec(`INSERT INTO playlists(id,owner_id,name,kind,rule,entries,sort_by,"limit",version) VALUES($1,$2,'Synthetic AutoDJ','static',NULL,'[]'::json,'title',100,1)`, playlistID, owner)
	rawRecipe := map[string]any{"sources": []any{map[string]any{"name": "전체"}, map[string]any{"name": "목록", "kind": "playlist", "playlist_id": playlistID}, map[string]any{"name": "음향", "kind": "sonic", "seed_asset_id": seedID}}, "exclude_asset_ids": []any{id()}}
	exec(`INSERT INTO mix_recipes(id,owner_id,name,config,version) VALUES($1,$2,'Synthetic mix',$3,6)`, recipeID, owner, marshal(rawRecipe))
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	row := playbackNewRow(sessionID, owner, "Synthetic AutoDJ", id(), time.Now())
	row["queue"] = []map[string]any{{"id": id(), "asset_id": assetID, "custom": map[string]any{"big": json.Number("18446744073709551615")}}}
	row["current_entry_id"] = row["queue"].([]map[string]any)[0]["id"]
	row["desired_state"] = "paused"
	if err = playbackInsertSession(ctx, tx, row); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal("fixture session insert")
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	upstream, _ := url.Parse("http://127.0.0.1:1")
	adminToken := "synthetic-autodj-admin-" + id()
	s := newServer(pool, adminToken, upstream)
	read := func() map[string]any {
		t.Helper()
		var raw []byte
		if err := pool.QueryRow(ctx, `SELECT row_to_json(p) FROM playback_sessions p WHERE id=$1`, sessionID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		value, err := playbackDecodeRow(raw)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	body := func(enabled bool, version any, changes map[string]any) map[string]any {
		raw := map[string]any{"command_id": id(), "expected_version": version, "enabled": enabled, "recipe_id": recipeID}
		for key, value := range changes {
			raw[key] = value
		}
		parsed, err := parsePlaybackAutoDJInput(marshal(raw))
		if err != nil {
			t.Fatal("fixture AutoDJ body normalization")
		}
		return parsed
	}
	code := func(err error, status int) {
		t.Helper()
		var failure *coreHTTPError
		if !errors.As(err, &failure) || failure.Status != status {
			t.Fatalf("expected %d got %T", status, err)
		}
	}
	configure := func(input map[string]any) (playbackMutation, error) {
		return s.executePlaybackAutoDJConfigure(ctx, "Bearer "+token, sessionID, input)
	}
	version := func() int64 { return playbackInteger(read()["version"]) }
	unchanged := func(before map[string]any, input map[string]any, status int) {
		t.Helper()
		_, err := configure(input)
		code(err, status)
		if !playbackJSONEqual(before, read()) {
			t.Fatal("failed configure changed stored row")
		}
		var count int64
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM playback_command_receipts WHERE session_id=$1 AND command_id=$2`, sessionID, input["command_id"]).Scan(&count); err != nil || count != 0 {
			t.Fatal("failed configure inserted receipt")
		}
	}
	firstBody := body(true, 1, nil)
	first, err := configure(firstBody)
	if err != nil {
		t.Fatalf("configure failed %T", err)
	}
	config := first.Row["auto_dj"].(map[string]any)
	if config["credential_digest"] != credential || !tracksTruth(config["enabled"]) || first.Row["lease_until"] != nil || playbackInteger(first.Row["queue_version"]) != 1 || playbackInteger(first.Row["transport_revision"]) != 1 {
		t.Fatal("initial configure altered output/queue fences")
	}
	playbackAutoDJAssert(t, config["recipe"], rawRecipe)
	replay, err := configure(firstBody)
	if err != nil || !replay.Duplicate {
		t.Fatal("replay failed")
	}
	collision := playbackClone(firstBody).(map[string]any)
	collision["target"] = json.Number("21")
	_, err = configure(collision)
	code(err, 409)
	before := read()
	unchanged(before, body(true, 1, nil), 409)
	unchanged(before, body(true, version(), map[string]any{"recipe_id": id()}), 404)
	exec(`UPDATE mix_recipes SET owner_id='synthetic-foreign' WHERE id=$1`, recipeID)
	unchanged(read(), body(true, version(), nil), 404)
	exec(`UPDATE mix_recipes SET owner_id=$2 WHERE id=$1`, recipeID, owner)
	exec(`UPDATE playlists SET owner_id='synthetic-foreign' WHERE id=$1`, playlistID)
	unchanged(read(), body(true, version(), nil), 404)
	exec(`UPDATE playlists SET owner_id=$2 WHERE id=$1`, playlistID, owner)
	missingPlaylist := playbackClone(rawRecipe).(map[string]any)
	missingPlaylist["sources"].([]any)[1].(map[string]any)["playlist_id"] = id()
	exec(`UPDATE mix_recipes SET config=$2 WHERE id=$1`, recipeID, marshal(missingPlaylist))
	unchanged(read(), body(true, version(), nil), 404)
	missingSeed := playbackClone(rawRecipe).(map[string]any)
	missingSeed["sources"].([]any)[2].(map[string]any)["seed_asset_id"] = id()
	exec(`UPDATE mix_recipes SET config=$2 WHERE id=$1`, recipeID, marshal(missingSeed))
	unchanged(read(), body(true, version(), nil), 404)
	foreignRecipe := playbackClone(rawRecipe).(map[string]any)
	foreignRecipe["sources"].([]any)[2].(map[string]any)["seed_asset_id"] = foreignSeed
	exec(`UPDATE mix_recipes SET config=$2 WHERE id=$1`, recipeID, marshal(foreignRecipe))
	unchanged(read(), body(true, version(), nil), 404)
	// The actual admin authenticate path grants every library, but still requires
	// playlist/session ownership. Temporarily give those rows to the admin user.
	exec(`UPDATE playback_sessions SET owner_id='owner' WHERE id=$1`, sessionID)
	exec(`UPDATE mix_recipes SET owner_id='owner' WHERE id=$1`, recipeID)
	_, err = s.executePlaybackAutoDJConfigure(ctx, "Bearer "+adminToken, sessionID, body(true, version(), nil))
	code(err, 404)
	exec(`UPDATE playlists SET owner_id='owner' WHERE id=$1`, playlistID)
	adminResult, err := s.executePlaybackAutoDJConfigure(ctx, "Bearer "+adminToken, sessionID, body(true, version(), nil))
	if err != nil || adminResult.Duplicate {
		t.Fatalf("actual admin grant failed %T", err)
	}
	exec(`UPDATE playback_sessions SET owner_id=$2 WHERE id=$1`, sessionID, owner)
	exec(`UPDATE mix_recipes SET owner_id=$2,config=$3 WHERE id=$1`, recipeID, owner, marshal(rawRecipe))
	exec(`UPDATE playlists SET owner_id=$2 WHERE id=$1`, playlistID, owner)
	// Disable preserves accumulated/private fields and removes only continuation.
	config = read()["auto_dj"].(map[string]any)
	config["custom"] = map[string]any{"big": json.Number("18446744073709551615")}
	config["continuation"] = map[string]any{"expires_at": float64(time.Now().Unix() + 60)}
	config["added"] = json.Number("9007199254740993")
	exec(`UPDATE playback_sessions SET auto_dj=$2 WHERE id=$1`, sessionID, marshal(config))
	disabled, err := configure(body(false, version(), nil))
	if err != nil {
		t.Fatal(err)
	}
	disabledConfig := disabled.Row["auto_dj"].(map[string]any)
	if tracksTruth(disabledConfig["enabled"]) || disabledConfig["continuation"] != nil || disabledConfig["custom"] == nil || !playbackPreparedEqual(disabledConfig["added"], json.Number("9007199254740993")) {
		t.Fatal("disable lost snapshot")
	}
	// Duplicate commands continue to authorize current queue and token.
	exec(`UPDATE api_tokens SET library_ids='[]'::json WHERE id=$1`, tokenID)
	_, err = configure(firstBody)
	code(err, 403)
	exec(`UPDATE api_tokens SET library_ids=$2 WHERE id=$1`, tokenID, grants)
	// Real receipt primary-key failure after UPDATE must roll back the state.
	before = read()
	failed, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	state, _, err := playbackAutoDJConfigureState(before, body(false, version(), nil), nil, owner, credential, time.Now())
	if err != nil {
		_ = failed.Rollback(ctx)
		t.Fatal(err)
	}
	hash, _ := playbackAutoDJIdentityHash(firstBody)
	_, err = playbackCommitCommand(ctx, failed, before, state, firstBody["command_id"].(string), hash, "autodj", time.Now())
	if err == nil {
		_ = failed.Rollback(ctx)
		t.Fatal("duplicate receipt should fail")
	}
	_ = failed.Rollback(ctx)
	if !playbackJSONEqual(before, read()) {
		t.Fatal("receipt failure did not roll back settings")
	}
	// The SQL guard rejects a row snapshot changed by another writer.
	stale := read()
	exec(`UPDATE playback_sessions SET version=version+1 WHERE id=$1`, sessionID)
	guarded, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = playbackCommitCommand(ctx, guarded, stale, playbackClone(stale).(map[string]any), id(), strings.Repeat("a", 64), "autodj", time.Now())
	code(err, 409)
	_ = guarded.Rollback(ctx)
	concurrent := func(same bool) {
		t.Helper()
		oldVersion := version()
		common := body(false, oldVersion, nil)
		inputs := make([]map[string]any, 8)
		for i := range inputs {
			inputs[i] = common
			if !same {
				inputs[i] = body(false, oldVersion, nil)
			}
		}
		start := make(chan struct{})
		var wait sync.WaitGroup
		var mu sync.Mutex
		applied, duplicates, conflicts, unexpected := 0, 0, 0, 0
		for _, input := range inputs {
			wait.Add(1)
			go func(input map[string]any) {
				defer wait.Done()
				<-start
				result, err := configure(input)
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					if result.Duplicate {
						duplicates++
					} else {
						applied++
					}
				} else {
					var failure *coreHTTPError
					if errors.As(err, &failure) && failure.Status == 409 {
						conflicts++
					} else {
						unexpected++
					}
				}
			}(input)
		}
		close(start)
		wait.Wait()
		if applied != 1 || unexpected != 0 || same && duplicates != 7 || !same && conflicts != 7 || version() != oldVersion+1 {
			t.Fatalf("concurrent applied=%d duplicate=%d conflicts=%d unexpected=%d", applied, duplicates, conflicts, unexpected)
		}
	}
	concurrent(true)
	concurrent(false)
	exec(`UPDATE api_tokens SET revoked=true WHERE id=$1`, tokenID)
	_, err = configure(firstBody)
	if !errors.Is(err, errUnauthorized) {
		t.Fatal("revoked token replay succeeded")
	}
	t.Log("AutoDJ PostgreSQL: recipe snapshot, unavailable seed, references/admin grants, receipts, rollback, CAS/concurrency, grants/revocation; scheduler/backoff not connected")
}
