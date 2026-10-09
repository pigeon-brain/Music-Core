//go:build linux

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// Actual HTTP/PG/original-file contracts for the player. Uses a test-owned schema
// and generated WAV only; no operating database, credential or music is copied.
func TestPlayerContinuityPostgresHTTP(t *testing.T) {
	ctx, s, _ := sourcePlaylistPostgresFixture(t)
	directory := t.TempDir()
	path := filepath.Join(directory, "synthetic.wav")
	transcodeWriteWAV(t, path)
	file, identity, validate, err := standaloneRegistrationRoot(directory, directory)
	if err != nil {
		t.Fatal(err)
	}
	if err = validate(); err != nil {
		file.Close()
		t.Fatal(err)
	}
	file.Close()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(content)
	hash := hex.EncodeToString(digest[:])
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM remote_assets WHERE asset_id=$1`, sourcePlaylistTestAsset)
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM remote_sources WHERE library_id=$1`, sourcePlaylistTestLibrary)
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET root=$2,root_identity=$3 WHERE id=$1`, sourcePlaylistTestLibrary, directory, identity)
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET relative_path='synthetic.wav',size=$2,mtime_ns=$3,content_hash=$4,tags=$5::json WHERE id=$1`, sourcePlaylistTestAsset, strconv.Itoa(len(content)), strconv.FormatInt(info.ModTime().UnixNano(), 10), hash, `{"title":"Synthetic","duration":2,"codec":"WAV","sample_rate":44100,"channels":2,"bit_depth":16,"bitrate":1411200}`)
	runtime := &playbackRuntime{}
	if err = s.startPlaybackOwner(ctx, runtime); err != nil {
		t.Fatal(err)
	}
	defer runtime.close()
	owner := httptest.NewServer(s)
	defer owner.Close()
	request := func(method, path string, body any, want int) map[string]any {
		t.Helper()
		var data io.Reader
		if body != nil {
			raw, e := json.Marshal(body)
			if e != nil {
				t.Fatal(e)
			}
			data = bytes.NewReader(raw)
		}
		req, e := http.NewRequest(method, owner.URL+path, data)
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Authorization", "Bearer "+sourcePlaylistTestReader)
		req.Header.Set("Content-Type", "application/json")
		response, e := owner.Client().Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer response.Body.Close()
		if response.StatusCode != want {
			b, _ := io.ReadAll(response.Body)
			t.Fatalf("%s: %d %s", path, response.StatusCode, string(b))
		}
		var result map[string]any
		if e = json.NewDecoder(response.Body).Decode(&result); e != nil {
			t.Fatal(e)
		}
		return result
	}
	fresh := request("PUT", "/api/playback/current", nil, 200)
	session := fresh["id"].(string)
	base := "/api/playback/sessions/" + session
	command := func(action string, values map[string]any) map[string]any {
		t.Helper()
		body := map[string]any{"command_id": sourcePlaylistTestID(t), "expected_version": fresh["version"], "action": action}
		for key, value := range values {
			body[key] = value
		}
		result := request("POST", base+"/commands", body, 200)
		fresh = result["session"].(map[string]any)
		return result
	}
	command("replace", map[string]any{"source": map[string]any{"asset_ids": []string{sourcePlaylistTestAsset, sourcePlaylistTestAsset}}})
	client := sourcePlaylistTestID(t)
	claimed := request("POST", base+"/output/claim", map[string]any{"command_id": sourcePlaylistTestID(t), "expected_version": fresh["version"], "client_id": client, "label": "Synthetic", "takeover": false}, 200)
	fresh = claimed["session"].(map[string]any)
	output := fresh["output"].(map[string]any)
	lease := map[string]any{"generation": output["generation"], "lease_token": claimed["lease_token"]}
	ticket := request("POST", base+"/output/ticket", lease, 200)
	original := ticket["offline_current"].(map[string]any)
	if original["sha256"] != hash || original["bytes"] != float64(len(content)) {
		t.Fatal("original identity differs")
	}
	prepare := map[string]any{"generation": output["generation"], "lease_token": claimed["lease_token"], "expected_version": fresh["version"]}
	next := request("POST", base+"/output/prepare-next", prepare, 200)["next"].(map[string]any)
	transition := map[string]any{"generation": output["generation"], "lease_token": claimed["lease_token"], "command_id": next["command_id"], "expected_version": fresh["version"], "prepared_token": next["token"], "sequence": 1, "previous_position": 2, "position": 0}
	advanced := request("POST", base+"/output/transition", transition, 200)
	replayed := request("POST", base+"/output/transition", transition, 200)
	if replayed["duplicate"] != true {
		t.Fatal("transition retry was not deduplicated")
	}
	fresh = advanced["session"].(map[string]any)
	if fresh["current_entry_id"] != next["entry_id"] || fresh["playback_id"] != next["playback_id"] || fresh["queue_count"] != float64(2) {
		t.Fatal("occurrence order changed")
	}
	// Converted playback must still describe the saved original without enabling
	// original-stream prefetch or claiming that the converted bytes are original.
	preferences := map[string]any{"mode": "custom", "network_mode": "auto", "custom_kbps": 128, "metered_kbps": 256, "unmetered_kbps": 0, "bluetooth_kbps": 256}
	request("PUT", "/api/stream-settings/"+client, map[string]any{"expected_version": 0, "preferences": preferences}, 200)
	lease["context"] = map[string]any{"profile_id": client, "network": "unmetered", "route": "unknown", "route_verified": false}
	converted := request("POST", base+"/output/ticket", lease, 200)
	if converted["stream"].(map[string]any)["profile"] == nil || converted["cache_current"] != nil || converted["offline_current"].(map[string]any)["sha256"] != hash {
		t.Fatalf("converted original identity/prefetch differs: stream=%v cache=%v original=%v", converted["stream"], converted["cache_current"], converted["offline_current"])
	}
	// Desktop cumulative offline checkpoints are monotone and account-fenced.
	history := map[string]any{"user_id": "synthetic-reader", "asset_id": sourcePlaylistTestAsset, "event_id": sourcePlaylistTestID(t), "session_id": sourcePlaylistTestID(t), "source": "desktop-offline-v2", "played_at": time.Now().UTC().Format(time.RFC3339), "listened_seconds": 1.5}
	request("POST", "/api/offline/history", history, 200)
	history["listened_seconds"] = 1.8
	request("POST", "/api/offline/history", history, 200)
	history["listened_seconds"] = 1.2
	request("POST", "/api/offline/history", history, 200)
	var seconds float64
	if err = s.pool.QueryRow(ctx, `SELECT listened_seconds FROM listen_events WHERE event_id=$1`, history["event_id"]).Scan(&seconds); err != nil || seconds != 1.8 {
		t.Fatal("offline checkpoint replay lost listening progress", err)
	}
	history["user_id"] = "other"
	request("POST", "/api/offline/history", history, 403)
}

func sourcePlaylistTestID(t *testing.T) string {
	t.Helper()
	id, err := documentID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}
