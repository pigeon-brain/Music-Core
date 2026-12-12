package main

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"time"
)

const playbackMaxQueue = 20000

// State keeps all stored columns and queue occurrence/origin fields. Commands
// must not mutate the snapshot used by the version guard or replay response.
func playbackClone(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = playbackClone(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = playbackClone(item)
		}
		return out
	case []map[string]any:
		out := make([]map[string]any, len(v))
		for i, item := range v {
			out[i] = playbackClone(item).(map[string]any)
		}
		return out
	case []string:
		return append([]string{}, v...)
	default:
		return value
	}
}

func playbackInteger(value any) int64 {
	switch n := value.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case json.Number:
		v, _ := n.Int64()
		return v
	case float64:
		return int64(n)
	default:
		return 0
	}
}

func playbackNumber(value any) (float64, bool) {
	switch n := value.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, !math.IsInf(n, 0) && !math.IsNaN(n)
	case json.Number:
		v, err := n.Float64()
		return v, err == nil && !math.IsInf(v, 0) && !math.IsNaN(v)
	default:
		return 0, false
	}
}

func playbackQueue(value any) ([]map[string]any, error) {
	if entries, ok := value.([]map[string]any); ok {
		for _, entry := range entries {
			if _, ok := entry["id"].(string); !ok {
				return nil, errPlaybackSessionUnsupported
			}
			if _, ok := entry["asset_id"].(string); !ok {
				return nil, errPlaybackSessionUnsupported
			}
		}
		return entries, nil
	}
	entries, ok := value.([]any)
	if !ok {
		return nil, errPlaybackSessionUnsupported
	}
	result := make([]map[string]any, len(entries))
	for i, item := range entries {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, errPlaybackSessionUnsupported
		}
		if _, ok := entry["id"].(string); !ok {
			return nil, errPlaybackSessionUnsupported
		}
		if _, ok := entry["asset_id"].(string); !ok {
			return nil, errPlaybackSessionUnsupported
		}
		result[i] = entry
	}
	return result, nil
}

func playbackOrdered(value any) ([]string, error) {
	if ids, ok := value.([]string); ok {
		return ids, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, errPlaybackSessionUnsupported
	}
	ids := make([]string, len(items))
	for i, item := range items {
		id, ok := item.(string)
		if !ok {
			return nil, errPlaybackSessionUnsupported
		}
		ids[i] = id
	}
	return ids, nil
}

func playbackStamp(now time.Time) string {
	if now.Nanosecond()/1000 == 0 {
		return now.UTC().Format("2006-01-02T15:04:05+00:00")
	}
	return now.UTC().Format("2006-01-02T15:04:05.000000+00:00")
}

func playbackPosition(row map[string]any) any {
	if row["reported_entry_id"] == row["current_entry_id"] && playbackInteger(row["reported_revision"]) == playbackInteger(row["transport_revision"]) {
		return row["reported_position"]
	}
	return row["desired_position"]
}

func playbackCancelContinuation(state map[string]any) {
	if config, ok := state["auto_dj"].(map[string]any); ok && tracksTruth(config["continuation"]) {
		config["message"] = "다음 곡 대기를 취소했습니다."
		delete(config, "continuation")
	}
}

func playbackBump(state map[string]any, seek bool) {
	state["transport_revision"] = playbackInteger(state["transport_revision"]) + 1
	if seek {
		state["seek_revision"] = playbackInteger(state["seek_revision"]) + 1
	}
}

func playbackSelect(state map[string]any, id any, desired string, now time.Time, newID func() string) {
	state["current_entry_id"] = id
	state["desired_position"] = 0
	state["desired_state"] = desired
	if id == nil || id == "" {
		state["desired_state"] = "stopped"
	}
	state["playback_id"] = newID()
	state["playback_started_at"] = playbackStamp(now)
	state["listened_seconds"] = 0
	playbackBump(state, true)
}

func playbackIndex(queue []map[string]any, id any) int {
	for i, entry := range queue {
		if entry["id"] == id {
			return i
		}
	}
	return -1
}

func playbackEntryIDs(queue []map[string]any) []string {
	ids := make([]string, len(queue))
	for i, entry := range queue {
		ids[i], _ = entry["id"].(string)
	}
	return ids
}

func playbackAdvance(state map[string]any, previous, ended bool, now time.Time, newID func() string, shuffle func([]map[string]any)) error {
	queue, err := playbackQueue(state["queue"])
	if err != nil {
		return err
	}
	index := playbackIndex(queue, state["current_entry_id"])
	if ended && state["repeat_mode"] == "one" && index >= 0 {
		playbackSelect(state, state["current_entry_id"], "playing", now, newID)
		return nil
	}
	target := index + 1
	if previous {
		target = max(0, index-1)
	}
	if state["repeat_mode"] == "all" && len(queue) > 0 {
		if previous && index == 0 {
			target = len(queue) - 1
		} else if target >= len(queue) {
			if state["shuffled"] == true && len(queue) > 1 {
				shuffle(queue)
				if queue[0]["id"] == state["current_entry_id"] {
					queue[0], queue[1] = queue[1], queue[0]
				}
				state["queue"] = queue
			}
			target = 0
		}
	}
	if target >= len(queue) {
		state["desired_state"], state["desired_position"] = "stopped", 0
		playbackBump(state, true)
		config, _ := state["auto_dj"].(map[string]any)
		if ended && index >= 0 && config["enabled"] == true && state["repeat_mode"] == "off" && state["shuffled"] == false {
			config["message"] = "다음 곡을 기다립니다. 최대 60초."
			config["continuation"] = map[string]any{"entry_id": state["current_entry_id"], "playback_id": state["playback_id"],
				"transport_revision": state["transport_revision"], "output_generation": state["output_generation"], "expires_at": float64(now.UnixMicro())/1e6 + 60}
		}
	} else {
		desired := "paused"
		if state["desired_state"] == "playing" {
			desired = "playing"
		}
		playbackSelect(state, queue[target]["id"], desired, now, newID)
	}
	return nil
}

// Source resolution, authorization and availability/duration checks run inside
// the caller's transaction before this action engine. added already has distinct
// occurrence IDs and source provenance, including random availability filtering.
func applyPlaybackCommand(row map[string]any, payload map[string]any, added []map[string]any, now time.Time, newID func() string, shuffle func([]map[string]any)) (map[string]any, error) {
	if !playbackIntegerEqual(payload["expected_version"], row["version"]) {
		return nil, &coreHTTPError{409, "다른 Controller가 세션을 변경했습니다. 최신 큐를 확인하세요."}
	}
	state := playbackClone(row).(map[string]any)
	queue, err := playbackQueue(state["queue"])
	if err != nil {
		return nil, err
	}
	ordered, err := playbackOrdered(state["ordered_ids"])
	if err != nil {
		return nil, err
	}
	state["queue"], state["ordered_ids"] = queue, ordered
	playbackCancelContinuation(state)
	index := playbackIndex(queue, row["current_entry_id"])
	action, _ := payload["action"].(string)
	if action == "replace" || action == "clear" {
		if config, ok := state["auto_dj"].(map[string]any); ok && len(config) > 0 {
			config["enabled"], config["message"] = false, "큐를 바꿔 AutoDJ를 껐습니다."
		}
	}
	switch action {
	case "replace", "append", "insert_next":
		if len(added) == 0 {
			return nil, &coreHTTPError{409, "재생할 수 있는 곡이 없습니다."}
		}
		count := len(added)
		if action != "replace" {
			count += len(queue)
		}
		if count > playbackMaxQueue {
			return nil, &coreHTTPError{400, "재생 큐는 최대 20,000곡까지 지원합니다. 범위를 줄여 주세요."}
		}
		added = playbackClone(added).([]map[string]any)
		if action == "replace" {
			start := int(playbackInteger(payload["start_index"]))
			if id := payload["start_asset_id"]; id != nil {
				start = -1
				for i, entry := range added {
					if entry["asset_id"] == id {
						start = i
						break
					}
				}
				if start < 0 {
					return nil, &coreHTTPError{409, "선택한 곡이 현재 검색·필터에 없습니다. 목록을 새로 불러오세요."}
				}
			}
			if start >= len(added) {
				return nil, &coreHTTPError{400, "시작할 큐 항목이 없습니다."}
			}
			desired := "playing"
			if payload["play_when_ready"] == false {
				desired = "paused"
			}
			state["queue"] = added
			if payload["random_start"] == true {
				state["shuffled"], state["ordered_ids"] = true, playbackEntryIDs(added)
				shuffle(added)
				playbackSelect(state, added[0]["id"], desired, now, newID)
			} else {
				playbackSelect(state, added[start]["id"], desired, now, newID)
				if state["shuffled"] == true {
					state["ordered_ids"] = playbackEntryIDs(added)
					rest := []map[string]any{}
					for _, entry := range added {
						if entry["id"] != state["current_entry_id"] {
							rest = append(rest, entry)
						}
					}
					shuffle(rest)
					state["queue"] = append([]map[string]any{added[start]}, rest...)
				}
			}
		} else {
			at := len(queue)
			if action == "insert_next" {
				at = index + 1
			}
			next := make([]map[string]any, 0, count)
			next = append(next, queue[:at]...)
			next = append(next, added...)
			next = append(next, queue[at:]...)
			state["queue"] = next
			if state["shuffled"] == true {
				originalAt := len(ordered)
				if action == "insert_next" {
					for i, id := range ordered {
						if id == row["current_entry_id"] {
							originalAt = i + 1
							break
						}
					}
				}
				ids := make([]string, 0, len(ordered)+len(added))
				ids = append(ids, ordered[:originalAt]...)
				ids = append(ids, playbackEntryIDs(added)...)
				ids = append(ids, ordered[originalAt:]...)
				state["ordered_ids"] = ids
			}
			if row["current_entry_id"] == nil {
				playbackSelect(state, added[0]["id"], "paused", now, newID)
			}
		}
	case "move", "remove", "select":
		selectedAt := playbackIndex(queue, payload["entry_id"])
		if selectedAt < 0 {
			return nil, &coreHTTPError{404, "큐 항목을 찾을 수 없습니다."}
		}
		selected := queue[selectedAt]
		if action == "select" {
			desired := "playing"
			if payload["play_when_ready"] == false {
				desired = "paused"
			}
			playbackSelect(state, selected["id"], desired, now, newID)
		} else if action == "move" {
			before := payload["before_entry_id"]
			if before != nil && playbackIndex(queue, before) < 0 {
				return nil, &coreHTTPError{404, "이동할 위치가 없습니다."}
			}
			if before != payload["entry_id"] {
				remaining := []map[string]any{}
				for _, entry := range queue {
					if entry["id"] != selected["id"] {
						remaining = append(remaining, entry)
					}
				}
				at := playbackIndex(remaining, before)
				if at < 0 {
					at = len(remaining)
				}
				next := make([]map[string]any, 0, len(queue))
				next = append(next, remaining[:at]...)
				next = append(next, selected)
				next = append(next, remaining[at:]...)
				state["queue"], state["shuffled"], state["ordered_ids"] = next, false, []string{}
			}
		} else {
			remaining := []map[string]any{}
			for _, entry := range queue {
				if entry["id"] != selected["id"] {
					remaining = append(remaining, entry)
				}
			}
			ids := []string{}
			for _, id := range ordered {
				if id != selected["id"] {
					ids = append(ids, id)
				}
			}
			state["queue"], state["ordered_ids"] = remaining, ids
			if selected["id"] == row["current_entry_id"] {
				var nextID any
				if index >= 0 && index < len(remaining) {
					nextID = remaining[index]["id"]
				}
				desired, _ := row["desired_state"].(string)
				playbackSelect(state, nextID, desired, now, newID)
			}
		}
	case "clear":
		state["queue"], state["ordered_ids"] = []map[string]any{}, []string{}
		playbackSelect(state, nil, "stopped", now, newID)
	case "repeat":
		state["repeat_mode"] = payload["repeat_mode"]
	case "shuffle":
		if payload["shuffled"] != row["shuffled"] {
			if payload["shuffled"] == true {
				state["ordered_ids"] = playbackEntryIDs(queue)
				rest := []map[string]any{}
				for _, entry := range queue {
					if entry["id"] != row["current_entry_id"] {
						rest = append(rest, entry)
					}
				}
				shuffle(rest)
				if index >= 0 {
					rest = append([]map[string]any{queue[index]}, rest...)
				}
				state["queue"] = rest
			} else {
				order := map[string]int{}
				for i, id := range ordered {
					order[id] = i
				}
				position := func(entry map[string]any) int {
					if at, ok := order[entry["id"].(string)]; ok {
						return at
					}
					return len(order)
				}
				sort.SliceStable(queue, func(i, j int) bool { return position(queue[i]) < position(queue[j]) })
				state["queue"], state["ordered_ids"] = queue, []string{}
			}
			state["shuffled"] = payload["shuffled"]
		}
	case "release_output":
		state["desired_position"] = playbackPosition(row)
		state["desired_state"] = "stopped"
		if row["current_entry_id"] != nil {
			state["desired_state"] = "paused"
		}
		state["output_id"], state["output_label"], state["lease_digest"], state["lease_until"] = nil, nil, nil, nil
		state["output_generation"], state["report_sequence"] = playbackInteger(row["output_generation"])+1, 0
		playbackBump(state, true)
	case "next", "previous":
		if err = playbackAdvance(state, action == "previous", false, now, newID, shuffle); err != nil {
			return nil, err
		}
	case "play":
		if len(queue) == 0 {
			return nil, &coreHTTPError{409, "먼저 재생할 곡을 큐에 추가하세요."}
		}
		selected := queue[0]
		if index >= 0 {
			selected = queue[index]
		}
		if index < 0 || row["desired_state"] == "stopped" {
			playbackSelect(state, selected["id"], "playing", now, newID)
		} else {
			state["desired_state"], state["desired_position"] = "playing", playbackPosition(row)
			// A failed output must reopen the stream at the last reported position.
			// The queue entry and listening occurrence remain the same.
			retry := row["reported_state"] == "error" && row["reported_entry_id"] == row["current_entry_id"] &&
				playbackIntegerEqual(row["reported_revision"], row["transport_revision"])
			playbackBump(state, retry)
		}
	case "pause", "stop":
		state["desired_state"], state["desired_position"] = "stopped", 0
		if action == "pause" {
			state["desired_position"] = playbackPosition(row)
			if row["current_entry_id"] != nil {
				state["desired_state"] = "paused"
			}
		}
		playbackBump(state, action == "stop")
	case "seek":
		if index < 0 {
			return nil, &coreHTTPError{409, "현재 재생할 곡이 없습니다."}
		}
		state["desired_position"] = payload["position"]
		playbackBump(state, true)
	default:
		return nil, errors.New("unsupported playback action: " + strconv.Quote(action))
	}
	return state, nil
}
