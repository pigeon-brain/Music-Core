//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Invoked inside the disposable PostgreSQL fixture, while its synthetic library
// and token are still alive. It never writes an indexed user file.
func testPlaybackHTTPStorage(t *testing.T, s *server, ctx context.Context, authorization, sessionID, assetID, tokenID, sourcePath string, read func() map[string]any, identity func() string) {
	t.Helper()
	transcodeWriteWAV(t, sourcePath)
	data, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(data)
	tags, _ := json.Marshal(map[string]any{"title": "Synthetic HTTP", "codec": "WAV", "duration": 2, "sample_rate": 44100, "bit_depth": 16, "channels": 2})
	if _, err = s.pool.Exec(ctx, `UPDATE file_assets SET size=$2,mtime_ns=$3,content_hash=$4,tags=$5 WHERE id=$1`, assetID, strconv.Itoa(len(data)), strconv.FormatInt(info.ModTime().UnixNano(), 10), hex.EncodeToString(hash[:]), json.RawMessage(tags)); err != nil {
		t.Fatal(err)
	}
	encoder, err := newTranscoder(transcodeConfig{Directory: filepath.Join(t.TempDir(), "cache"), Binary: "ffmpeg", CacheBytes: 16 << 20, MaxJobs: 2})
	if err != nil {
		t.Fatal(err)
	}
	runtime := &playbackRuntime{transcode: encoder}
	if err = s.startPlaybackOwner(ctx, runtime); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = runtime.close(); s.playback = nil }()
	server := httptest.NewServer(s)
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Second
	request := func(method, path string, value any, expected int, headers map[string]string) ([]byte, map[string]any) {
		t.Helper()
		var raw []byte
		if value != nil {
			raw, _ = json.Marshal(value)
		}
		r, err := http.NewRequest(method, server.URL+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", authorization)
		if value != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		for key, value := range headers {
			r.Header.Set(key, value)
		}
		response, err := client.Do(r)
		if err != nil {
			t.Fatalf("HTTP %s %s failed: %T", method, strings.Split(path, "?")[0], err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(io.LimitReader(response.Body, 2<<20))
		if err != nil || response.StatusCode != expected {
			t.Fatalf("HTTP %s %s status=%d expected=%d err=%T", method, strings.Split(path, "?")[0], response.StatusCode, expected, err)
		}
		var result map[string]any
		if strings.HasPrefix(response.Header.Get("Content-Type"), "application/json") && len(body) > 0 {
			if err = tracksDecode(body, &result); err != nil {
				t.Fatal("invalid native HTTP JSON")
			}
		}
		return body, result
	}
	base := "/api/playback/sessions/" + sessionID
	_, current := request("PUT", "/api/playback/current", nil, 200, nil)
	if current["id"] == nil {
		t.Fatal("native ensure_current missing public session")
	}
	_, created := request("POST", "/api/playback/sessions", map[string]any{"id": identity(), "name": "Synthetic HTTP created"}, 201, nil)
	if created["name"] != "Synthetic HTTP created" {
		t.Fatal("native create response")
	}
	request("GET", base+"?known_version=0", nil, 422, nil)
	request("POST", base+"/commands", map[string]any{"action": "replace"}, 422, nil)
	row := read()
	_, replaced := request("POST", base+"/commands", map[string]any{"action": "replace", "command_id": identity(), "expected_version": row["version"], "source": map[string]any{"asset_ids": []string{assetID, assetID}}, "play_when_ready": true}, 200, nil)
	view := replaced["session"].(map[string]any)
	profile := identity()
	_, claimed := request("POST", base+"/output/claim", map[string]any{"command_id": identity(), "expected_version": view["version"], "client_id": profile, "label": "Synthetic HTTP output", "takeover": true}, 200, nil)
	view = claimed["session"].(map[string]any)
	output := view["output"].(map[string]any)
	lease := map[string]any{"generation": output["generation"], "lease_token": claimed["lease_token"], "context": map[string]any{"profile_id": profile, "network": "unmetered", "route": "speaker"}}
	before := read()
	_, ticket := request("POST", base+"/output/ticket", lease, 200, nil)
	if ticket["cache_current"] == nil || len(ticket["cache_next"].([]any)) != 0 || !playbackJSONEqual(before, read()) {
		t.Fatal("ticket changed state or duplicate asset was prefetched")
	}
	raw, _ := request("GET", ticket["url"].(string), nil, 206, map[string]string{"Range": "bytes=0-9"})
	if !bytes.Equal(raw, data[:10]) {
		t.Fatal("native original Range mismatch")
	}
	request("PUT", "/api/stream-settings/"+profile, map[string]any{"expected_version": 0, "preferences": map[string]any{"mode": "custom", "custom_kbps": 96}}, 200, nil)
	lease["start"] = .125
	_, converted := request("POST", base+"/output/ticket", lease, 200, nil)
	stream := converted["stream"].(map[string]any)
	selectedProfile, ok := stream["profile"].(map[string]any)
	if !ok || selectedProfile["codec"] != "mp3" || playbackQualityNumber(stream["start"]) != .125 || converted["cache_current"] != nil {
		t.Fatal("native conversion policy/ticket mismatch")
	}
	encoded, _ := request("GET", converted["url"].(string), nil, 200, nil)
	if len(encoded) < 100 || bytes.Equal(encoded, data) {
		t.Fatal("transformed ticket served original or empty encode")
	}
	part, _ := request("GET", converted["url"].(string), nil, 206, map[string]string{"Range": "bytes=0-15"})
	if !bytes.Equal(part, encoded[:16]) || encoder.started != 1 {
		t.Fatal("completed transform Range re-encoded or changed bytes")
	}
	request("HEAD", converted["url"].(string), nil, 200, nil)
	if _, err = s.pool.Exec(ctx, `UPDATE file_assets SET content_hash='' WHERE id=$1`, assetID); err != nil {
		t.Fatal(err)
	}
	_, unhashed := request("POST", base+"/output/ticket", lease, 200, nil)
	if unhashed["cache_current"] != nil {
		t.Fatal("unhashed file offered persistent original cache")
	}
	unhashedURL, err := http.NewRequest("GET", server.URL+unhashed["url"].(string), nil)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := s.decodeMediaTicket(unhashedURL.URL.Query().Get("ticket"), assetID, float64(time.Now().Unix()))
	if err != nil || string(claims.Revision) != `""` {
		t.Fatal("empty source revision changed")
	}
	unhashedData, _ := request("GET", unhashed["url"].(string), nil, 200, nil)
	if len(unhashedData) < 100 {
		t.Fatal("unhashed native conversion failed")
	}
	if _, err = s.pool.Exec(ctx, `UPDATE file_assets SET content_hash=$2 WHERE id=$1`, assetID, hex.EncodeToString(hash[:])); err != nil {
		t.Fatal(err)
	}
	_, negotiated := request("POST", base+"/output/quality", lease, 200, nil)
	if negotiated["quality_version"] == nil {
		t.Fatal("native quality view missing preference version")
	}
	report := map[string]any{"generation": output["generation"], "lease_token": claimed["lease_token"], "sequence": 1, "transport_revision": view["transport_revision"], "entry_id": view["current_entry_id"], "state": "playing", "position": .25, "context": lease["context"]}
	_, reported := request("POST", base+"/output/report", report, 200, nil)
	if reported["accepted"] != true {
		t.Fatal("native report not accepted")
	}
	_, duplicate := request("POST", base+"/output/report", report, 200, nil)
	if duplicate["accepted"] != false {
		t.Fatal("native duplicate report accepted")
	}
	credits := []any{map[string]any{"id": "synthetic-writer", "name": "Synthetic Writer", "role": "lyricist"}}
	artistIndex, err := json.Marshal(map[string]any{"artist_credits": credits})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.pool.Exec(ctx, `INSERT INTO artist_indexes(asset_id,source_hash,"values",file_credits,version) VALUES($1,'synthetic',$2,'[]',1)`, assetID, json.RawMessage(artistIndex)); err != nil {
		t.Fatal(err)
	}
	_, unchanged := request("GET", base+"?queue_metadata=display&known_queue_version="+strconv.FormatInt(playbackInteger(read()["queue_version"]), 10), nil, 200, nil)
	metadata := unchanged["current"].(map[string]any)["track"].(map[string]any)["metadata"].(map[string]any)
	if unchanged["queue"] != nil || !playbackJSONEqual(metadata["artist_credits"], credits) {
		t.Fatal("same-version response lost the current indexed artist role")
	}
	bad := playbackClone(lease).(map[string]any)
	bad["lease_token"] = strings.Repeat("wrong", 10)
	request("POST", base+"/output/ticket", bad, 409, nil)
	configure := map[string]any{"command_id": identity(), "expected_version": read()["version"], "enabled": false}
	_, configured := request("PUT", base+"/autodj", configure, 200, nil)
	if configured["duplicate"] != false || read()["auto_dj"].(map[string]any)["enabled"] != false {
		t.Fatal("native AutoDJ configuration was not committed")
	}
	_, replayed := request("PUT", base+"/autodj", configure, 200, nil)
	if replayed["duplicate"] != true {
		t.Fatal("native AutoDJ receipt was not replayed")
	}
	request("PUT", base+"/autodj", map[string]any{}, 422, nil)
	request("POST", base+"/autodj", configure, 405, nil)
	request("PUT", "/api/playback/sessions/invalid/autodj", configure, 422, nil)
	request("PUT", base+"/autodj", map[string]any{"command_id": identity(), "expected_version": json.Number("9223372036854775808"), "enabled": false}, 409, nil)
	request("POST", base+"/auto-dj", map[string]any{}, 404, nil)
	request("POST", base+"/commands", map[string]any{}, 401, map[string]string{"Authorization": "Bearer synthetic-invalid"})
	request("POST", base+"/commands", map[string]any{"action": "pause", "command_id": identity(), "expected_version": json.Number("9223372036854775808")}, 409, nil)
	phone := identity()
	phonePoll := map[string]any{"deviceId": phone, "deviceName": "Synthetic phone", "deviceKind": "android", "volume": 0.5}
	request("GET", base+"/outputs", nil, 401, map[string]string{"Authorization": "Bearer synthetic-invalid"})
	request("POST", base+"/outputs/select", map[string]any{"deviceId": phone}, 409, nil)
	_, registered := request("POST", base+"/outputs/poll", phonePoll, 200, nil)
	if registered["selectionId"] != nil {
		t.Fatal("unsolicited selection")
	}
	beforeSwitch := read()
	_, offered := request("POST", base+"/outputs/select", map[string]any{"deviceId": phone}, 200, nil)
	if offered["pendingDeviceId"] != phone || offered["outputs"].([]any)[0].(map[string]any)["connected"] != false {
		t.Fatal("select reported a connected output before the device accepted")
	}
	paused := read()
	if paused["desired_state"] != "paused" || paused["current_entry_id"] != beforeSwitch["current_entry_id"] || paused["lease_digest"] != nil ||
		!playbackIntegerEqual(paused["queue_version"], beforeSwitch["queue_version"]) || !playbackJSONEqual(playbackPosition(paused), playbackPosition(beforeSwitch)) {
		t.Fatal("handoff altered the queue or kept the old lease")
	}
	request("POST", base+"/output/claim", map[string]any{"command_id": identity(), "expected_version": paused["version"], "client_id": profile, "label": "Old output", "paused_only": true}, 409, nil)
	_, ready := request("POST", base+"/outputs/poll", phonePoll, 200, nil)
	_, phoneClaim := request("POST", base+"/output/claim", map[string]any{"command_id": identity(), "expected_version": paused["version"], "client_id": phone, "label": "Synthetic phone", "selection_id": ready["selectionId"], "paused_only": true}, 200, nil)
	phoneSession := phoneClaim["session"].(map[string]any)
	if phoneSession["desired_state"] != "paused" || phoneSession["output"].(map[string]any)["id"] != phone ||
		phoneSession["playback_id"] != paused["playback_id"] || !playbackIntegerEqual(phoneSession["queue_version"], paused["queue_version"]) {
		t.Fatal("accepted handoff lost the paused session")
	}
	request("POST", base+"/outputs/volume", map[string]any{"deviceId": profile, "volume": 0.25}, 409, nil)
	request("POST", base+"/outputs/volume", map[string]any{"deviceId": phone, "volume": 0.25}, 200, nil)
	_, offerVolume := request("POST", base+"/outputs/poll", phonePoll, 200, nil)
	if offeredVolume, _ := playbackNumber(offerVolume["requestedVolume"]); offeredVolume != 0.25 || offerVolume["volumeRevision"] == nil {
		t.Fatal("active device did not receive the volume request")
	}
	phonePoll["volumeRevision"], phonePoll["volume"] = offerVolume["volumeRevision"], 0.25
	_, ackedVolume := request("POST", base+"/outputs/poll", phonePoll, 200, nil)
	if ackedVolume["requestedVolume"] != nil {
		t.Fatal("acknowledged volume was repeated")
	}
	// The real SSE route must leave on owner shutdown, before HTTP drain waits.
	sseRequest, _ := http.NewRequest("GET", server.URL+"/api/playback/events", nil)
	sseRequest.Header.Set("Authorization", authorization)
	sseClient := &http.Client{Timeout: 5 * time.Second}
	sse, err := sseClient.Do(sseRequest)
	if err != nil || sse.StatusCode != 200 {
		t.Fatal("native SSE connection")
	}
	defer sse.Body.Close()
	scanner := bufio.NewScanner(sse.Body)
	if !scanner.Scan() || scanner.Text() != "event: ready" {
		t.Fatal("native SSE ready event")
	}
	drained := make(chan struct{})
	go func() {
		for scanner.Scan() {
		}
		close(drained)
	}()
	if err = runtime.close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-drained:
	case <-time.After(2 * time.Second):
		t.Fatal("native SSE shutdown did not drain")
	}
	if _, err = s.pool.Exec(ctx, `UPDATE api_tokens SET revoked=true WHERE id=$1`, tokenID); err != nil {
		t.Fatal(err)
	}
	request("GET", converted["url"].(string), nil, 403, nil)
	if _, err = s.pool.Exec(ctx, `UPDATE api_tokens SET revoked=false WHERE id=$1`, tokenID); err != nil {
		t.Fatal(err)
	}
	t.Log("native HTTP owner: create/current, command/claim/report, policy/ticket, original Range, actual MP3 conversion/cache Range/HEAD, native422/401/409, revocation and SSE shutdown; no Python playback HTTP process")
}
