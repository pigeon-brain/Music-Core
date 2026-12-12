package main

import (
	"context"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const playbackPresenceTTL = 30 * time.Second

type playbackOutputKey struct{ session, device string }
type playbackPresence struct {
	ID        string   `json:"deviceId"`
	Name      string   `json:"deviceName"`
	Kind      string   `json:"deviceKind"`
	Connected bool     `json:"connected"`
	Volume    *float64 `json:"volume"`
	expires   time.Time
}
type playbackSelection struct {
	device, id string
	expires    time.Time
}
type playbackVolumeRequest struct {
	volume     float64
	revision   string
	generation int64
	expires    time.Time
}

// The playback owner is a single process. Presence and short-lived requests
// disappear on restart, while the fenced lease and queue stay in PostgreSQL.
type playbackOutputRegistry struct {
	mu         sync.Mutex
	devices    map[playbackOutputKey]playbackPresence
	selections map[string]playbackSelection
	volumes    map[playbackOutputKey]playbackVolumeRequest
}
type playbackOutputRequest struct {
	id, name, kind, revision string
	volume                   *float64
}

func parsePlaybackOutputRequest(raw []byte, action string) (playbackOutputRequest, error) {
	var req playbackOutputRequest
	var fields map[string]any
	invalid := errors.New("invalid output request")
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
		return req, invalid
	}
	var err error
	if req.id, err = playbackUUID(fields["deviceId"]); err != nil {
		return req, invalid
	}
	for field, value := range fields {
		switch field {
		case "deviceId":
		case "deviceName":
			if action != "poll" {
				return req, invalid
			}
			req.name, err = playbackOutputText(value, 1, 100, true)
			if err != nil {
				return req, invalid
			}
		case "deviceKind":
			if action != "poll" || !playbackOutputChoice(value, "android", "ios", "windows", "linux", "browser", "phone") {
				return req, invalid
			}
			req.kind = value.(string)
		case "volume":
			if action != "poll" && action != "volume" {
				return req, invalid
			}
			volume, ok := playbackNumber(value)
			if !ok || !(0 <= volume && volume <= 1) {
				return req, invalid
			}
			req.volume = &volume
		case "volumeRevision":
			if action != "poll" {
				return req, invalid
			}
			req.revision, err = playbackUUID(value)
			if err != nil {
				return req, invalid
			}
		default:
			return req, invalid
		}
	}
	if action == "poll" && (req.name == "" || req.kind == "" || req.revision != "" && req.volume == nil) || action == "volume" && req.volume == nil {
		return req, invalid
	}
	return req, nil
}

func (registry *playbackOutputRegistry) clean(now time.Time) {
	if registry.devices == nil {
		registry.devices = make(map[playbackOutputKey]playbackPresence)
		registry.selections = make(map[string]playbackSelection)
		registry.volumes = make(map[playbackOutputKey]playbackVolumeRequest)
	}
	for key, device := range registry.devices {
		if !now.Before(device.expires) {
			delete(registry.devices, key)
		}
	}
	for session, selection := range registry.selections {
		if !now.Before(selection.expires) {
			delete(registry.selections, session)
		}
	}
	for key, volume := range registry.volumes {
		if !now.Before(volume.expires) {
			delete(registry.volumes, key)
		}
	}
}

func (registry *playbackOutputRegistry) snapshot(session, active string) map[string]any {
	outputs := []playbackPresence{}
	for key, device := range registry.devices {
		if key.session == session {
			device.Connected = key.device == active
			outputs = append(outputs, device)
		}
	}
	sort.Slice(outputs, func(i, j int) bool {
		a, b := outputs[i], outputs[j]
		if a.Connected != b.Connected {
			return a.Connected
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
	})
	result := map[string]any{"outputs": outputs, "pendingDeviceId": nil, "pendingExpiresAt": nil}
	if pending, ok := registry.selections[session]; ok {
		result["pendingDeviceId"], result["pendingExpiresAt"] = pending.device, playbackStamp(pending.expires)
	}
	return result
}

func (registry *playbackOutputRegistry) claimAllowed(row, body map[string]any, now time.Time) error {
	registry.clean(now)
	session := row["id"].(string)
	pending, waiting := registry.selections[session]
	quiet := row["desired_state"] == "paused" || row["desired_state"] == "stopped"
	connected := playbackViewConnected(row, now)
	if selection, ok := body["selection_id"].(string); ok {
		device := body["client_id"].(string)
		_, online := registry.devices[playbackOutputKey{session, device}]
		if !waiting || pending.device != device || pending.id != selection || !online || connected || !quiet || body["takeover"] == true {
			return &coreHTTPError{409, "출력 선택이 만료됐거나 세션이 변경됐습니다."}
		}
	} else if waiting {
		return &coreHTTPError{409, "선택한 출력 기기가 연결되는 중입니다."}
	} else if body["paused_only"] == true && (connected || !quiet || body["takeover"] == true) {
		return &coreHTTPError{409, "자동 연결을 할 수 없는 재생 상태입니다."}
	}
	return nil
}

func (s *server) playbackOutputRegistryRequest(ctx context.Context, actor principal, session, action string, req playbackOutputRequest) (map[string]any, error) {
	registry := &s.outputRegistry
	registry.mu.Lock()
	defer registry.mu.Unlock()
	now := time.Now()
	registry.clean(now)
	key := playbackOutputKey{session, req.id}
	if action == "select" {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback(ctx)
		row, err := playbackOwned(ctx, tx, actor, actor.Digest == hex.EncodeToString(s.adminDigest[:]), session, true)
		if err != nil {
			return nil, err
		}
		if _, online := registry.devices[key]; !online {
			return nil, &coreHTTPError{409, "선택한 기기가 온라인이 아닙니다."}
		}
		if playbackViewConnected(row, now) && row["output_id"] == req.id {
			return registry.snapshot(session, req.id), nil
		}
		if pending, ok := registry.selections[session]; ok && pending.device == req.id {
			return registry.snapshot(session, ""), nil
		}
		selectionID, err := documentID()
		if err != nil {
			return nil, err
		}
		if row["output_id"] != nil || row["desired_state"] == "playing" {
			payload := map[string]any{"action": "release_output", "expected_version": row["version"]}
			released, err := applyPlaybackCommand(row, payload, nil, now, nil, nil)
			if err != nil {
				return nil, err
			}
			released["version"], released["updated_at"] = playbackInteger(row["version"])+1, playbackStamp(now)
			if err = playbackWriteState(ctx, tx, row, released, false); err != nil {
				return nil, err
			}
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, err
		}
		registry.selections[session] = playbackSelection{req.id, selectionID, time.Now().Add(playbackPresenceTTL)}
		s.playback.events.notifyOutputs(actor.User, session)
		return registry.snapshot(session, ""), nil
	}

	var outputID *string
	var leaseUntil *float64
	var generation int64
	var leased bool
	err := s.pool.QueryRow(ctx, `SELECT output_id, lease_until, output_generation, lease_digest IS NOT NULL FROM playback_sessions WHERE id=$1 AND owner_id=$2`, session, actor.User).Scan(&outputID, &leaseUntil, &generation, &leased)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, &coreHTTPError{404, "재생 세션을 찾을 수 없습니다."}
	}
	if err != nil {
		return nil, err
	}
	active := ""
	if leased && outputID != nil && leaseUntil != nil && *leaseUntil > float64(now.UnixMicro())/1e6 {
		active = *outputID
	}
	switch action {
	case "poll":
		previous, known := registry.devices[key]
		if !known {
			count := 0
			for device := range registry.devices {
				if device.session == session {
					count++
				}
			}
			if count >= 64 {
				return nil, &coreHTTPError{429, "온라인 출력 기기가 너무 많습니다."}
			}
		}
		registry.devices[key] = playbackPresence{ID: req.id, Name: req.name, Kind: req.kind, Volume: req.volume, expires: now.Add(playbackPresenceTTL)}
		result := map[string]any{"selectionId": nil, "requestedVolume": nil, "volumeRevision": nil}
		if pending, ok := registry.selections[session]; ok && pending.device == req.id {
			result["selectionId"] = pending.id
		}
		if volume, ok := registry.volumes[key]; ok {
			if active != req.id || volume.generation != generation || req.revision == volume.revision && req.volume != nil && math.Abs(*req.volume-volume.volume) < 0.0051 {
				delete(registry.volumes, key)
			} else {
				result["requestedVolume"], result["volumeRevision"] = volume.volume, volume.revision
			}
		}
		if !known || previous.Name != req.name || previous.Kind != req.kind || !samePlaybackVolume(previous.Volume, req.volume) {
			s.playback.events.notifyOutputs(actor.User, session)
		}
		return result, nil
	case "volume":
		device, ok := registry.devices[key]
		if !ok || req.id != active || device.Volume == nil {
			return nil, &coreHTTPError{409, "현재 출력 기기의 음량을 조절할 수 없습니다."}
		}
		revision, err := documentID()
		if err != nil {
			return nil, err
		}
		registry.volumes[key] = playbackVolumeRequest{*req.volume, revision, generation, now.Add(playbackPresenceTTL)}
		s.playback.events.notifyOutputs(actor.User, session)
	}
	return registry.snapshot(session, active), nil
}

func samePlaybackVolume(left, right *float64) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func (s *server) servePlaybackOutputRegistry(w http.ResponseWriter, r *http.Request, ctx context.Context, actor principal, session string, path []string) {
	var req playbackOutputRequest
	var action string
	switch {
	case len(path) == 3 && r.Method == http.MethodGet:
		action = "list"
	case len(path) == 4 && r.Method == http.MethodPost && (path[3] == "poll" || path[3] == "select" || path[3] == "volume"):
		action = path[3]
		raw, ok := readCoreJSONBody(r)
		var err error
		if ok {
			req, err = parsePlaybackOutputRequest(raw, action)
		}
		if !ok || err != nil {
			detail(w, 422, "출력 기기 요청 형식이 올바르지 않습니다.")
			return
		}
	default:
		detail(w, 405, "Method Not Allowed")
		return
	}
	result, err := s.playbackOutputRegistryRequest(ctx, actor, session, action, req)
	if err != nil {
		writeCoreFailure(w, r, err, "출력 기기 요청을 처리할 수 없습니다.")
		return
	}
	writePlaybackJSON(w, r, result)
}
