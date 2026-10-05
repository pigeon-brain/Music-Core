package main

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var playbackArtistFields = map[string]bool{"artist": true, "album_artist": true, "composer": true, "artist_ids": true, "album_artist_ids": true, "composer_ids": true}

// Like artists.values_for, read only the assets being hydrated in batches of 500.
func playbackArtistValues(ctx context.Context, tx pgx.Tx, assets map[string]playbackAsset) (map[string]map[string]any, error) {
	ids := make([]string, 0, len(assets))
	for id := range assets {
		ids = append(ids, id)
	}
	result := map[string]map[string]any{}
	for start := 0; start < len(ids); start += 500 {
		end := start + 500
		if end > len(ids) {
			end = len(ids)
		}
		rows, err := tx.Query(ctx, `SELECT asset_id,"values" FROM artist_indexes WHERE asset_id=ANY($1::varchar[])`, ids[start:end])
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var raw []byte
			if err = rows.Scan(&id, &raw); err != nil {
				break
			}
			var values map[string]any
			if !documentJSONUnicode(raw) {
				err = errPlaybackSessionUnsupported
				break
			}
			if err = tracksDecode(raw, &values); err != nil {
				break
			}
			if values == nil {
				err = errPlaybackSessionUnsupported
				break
			}
			selected := map[string]any{}
			for key, value := range values {
				if playbackArtistFields[key] {
					selected[key] = value
				}
			}
			result[id] = selected
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func playbackViewConnected(row map[string]any, now time.Time) bool {
	expires, valid := playbackNumber(row["lease_until"])
	return tracksTruth(row["output_id"]) && tracksTruth(row["lease_digest"]) && valid && expires != 0 && expires > float64(now.UnixNano())/1e9
}
func playbackViewNumberEqual(left, right any) bool {
	if v, ok := left.(bool); ok {
		if v {
			left = int64(1)
		} else {
			left = int64(0)
		}
	}
	if v, ok := right.(bool); ok {
		if v {
			right = int64(1)
		} else {
			right = int64(0)
		}
	}
	a, aok := playbackNumber(left)
	b, bok := playbackNumber(right)
	if aok && bok {
		return a == b
	}
	return reflect.DeepEqual(left, right)
}
func playbackAwaitingAutoDJ(row map[string]any, queue []map[string]any, now time.Time) bool {
	config, _ := row["auto_dj"].(map[string]any)
	pending, _ := config["continuation"].(map[string]any)
	expires, _ := playbackNumber(pending["expires_at"])
	return tracksTruth(config["enabled"]) && row["desired_state"] == "stopped" && row["repeat_mode"] == "off" && !tracksTruth(row["shuffled"]) &&
		playbackViewConnected(row, now) && expires > float64(now.UnixNano())/1e9 &&
		reflect.DeepEqual(pending["entry_id"], row["current_entry_id"]) && reflect.DeepEqual(pending["playback_id"], row["playback_id"]) &&
		playbackViewNumberEqual(pending["transport_revision"], row["transport_revision"]) && playbackViewNumberEqual(pending["output_generation"], row["output_generation"]) &&
		len(queue) > 0 && reflect.DeepEqual(queue[len(queue)-1]["id"], row["current_entry_id"])
}
func playbackAutoDJCount(value any) (*big.Int, bool) {
	switch n := value.(type) {
	case int:
		if n >= 0 {
			return big.NewInt(int64(n)), true
		}
	case int64:
		if n >= 0 {
			return big.NewInt(n), true
		}
	case json.Number:
		if strings.ContainsAny(string(n), ".eE") {
			return nil, false
		}
		v, ok := new(big.Int).SetString(string(n), 10)
		if ok && v.Sign() >= 0 {
			return v, true
		}
	}
	return nil, false
}
func playbackPublicAutoDJ(config map[string]any, waiting bool) (any, error) {
	if len(config) == 0 {
		return nil, nil
	}
	result := map[string]any{}
	for _, key := range []string{"enabled", "recipe_id", "recipe_name", "recipe_version", "target", "low_water", "message", "added", "last_fill", "last_seed"} {
		result[key] = playbackClone(config[key])
	}
	result["waiting_until"] = nil
	if waiting {
		pending, _ := config["continuation"].(map[string]any)
		result["waiting_until"] = pending["expires_at"]
	}
	mode, exists := config["sonic_seed_mode"]
	if !exists {
		mode = "fixed"
	}
	result["sonic_seed_mode"] = mode
	if tracksTruth(config["enabled"]) && tracksTruth(config["continuation"]) && !waiting {
		result["message"] = "다음 곡 대기가 끝났습니다. 재생을 눌러 다시 시작하세요."
	}
	if tracksTruth(config["distribution"]) {
		balance, ok := config["distribution"].(map[string]any)
		if !ok {
			return nil, errPlaybackSessionUnsupported
		}
		recipe, ok := config["recipe"].(map[string]any)
		if !ok {
			return nil, errPlaybackSessionUnsupported
		}
		sources, ok := recipe["sources"].([]any)
		if !ok {
			return nil, errPlaybackSessionUnsupported
		}
		counts, ok := balance["counts"].([]any)
		if !playbackViewNumberEqual(balance["version"], int64(1)) || !ok || len(counts) != len(sources) {
			return nil, errors.New("AutoDJ 소스별 추가 기록을 확인하세요.")
		}
		publicSources := make([]map[string]any, len(sources))
		sum := new(big.Int)
		for i, item := range sources {
			source, valid := item.(map[string]any)
			if !valid {
				return nil, errPlaybackSessionUnsupported
			}
			count, valid := playbackAutoDJCount(counts[i])
			if !valid {
				return nil, errors.New("AutoDJ 소스별 추가 기록을 확인하세요.")
			}
			sum.Add(sum, count)
			weight, exists := source["weight"]
			if !exists {
				weight = int64(100)
			}
			publicSources[i] = map[string]any{"name": source["name"], "weight": playbackClone(weight), "added": json.Number(count.String())}
		}
		result["distribution"] = map[string]any{"since": balance["since"], "added": json.Number(sum.String()), "sources": publicSources}
	}
	return result, nil
}
func playbackViewUnchanged(row map[string]any, knownVersion, knownQueueVersion *int64) bool {
	if knownQueueVersion != nil {
		return *knownQueueVersion == playbackInteger(row["queue_version"])
	}
	return knownVersion != nil && *knownVersion == playbackInteger(row["version"])
}
func viewPlaybackSession(ctx context.Context, tx pgx.Tx, actor principal, administrator bool, row map[string]any, knownVersion, knownQueueVersion *int64, quality map[string]any, now time.Time) (map[string]any, error) {
	queue, err := playbackQueue(row["queue"])
	if err != nil {
		return nil, err
	}
	entries := queue
	if playbackViewUnchanged(row, knownVersion, knownQueueVersion) {
		entries = []map[string]any{}
		if at := playbackIndex(queue, row["current_entry_id"]); at >= 0 {
			entries = append(entries, queue[at])
		}
	}
	assets, err := playbackLoadAssets(ctx, tx, actor, administrator, entries, false)
	if err != nil {
		return nil, err
	}
	artists, err := playbackArtistValues(ctx, tx, assets)
	if err != nil {
		return nil, err
	}
	return playbackViewData(row, assets, artists, knownVersion, knownQueueVersion, quality, now)
}

// Pure response assembly preserves every queue occurrence field and raw tag.
// Caller has already authorized the whole queue; condensed views load current only.
func playbackViewData(row map[string]any, assets map[string]playbackAsset, artists map[string]map[string]any, knownVersion, knownQueueVersion *int64, quality map[string]any, now time.Time) (map[string]any, error) {
	queue, err := playbackQueue(row["queue"])
	if err != nil {
		return nil, err
	}
	entryData := func(entry map[string]any) (map[string]any, error) {
		asset, ok := assets[entry["asset_id"].(string)]
		if !ok {
			return nil, &coreHTTPError{403, "이 세션의 음악에 접근할 권한이 없습니다."}
		}
		result := playbackClone(entry).(map[string]any)
		metadata := playbackClone(asset.Metadata).(map[string]any)
		for key, value := range artists[asset.ID] {
			if playbackArtistFields[key] {
				metadata[key] = playbackClone(value)
			}
		}
		result["track"] = map[string]any{"id": asset.ID, "library_id": asset.LibraryID, "metadata": metadata, "available": asset.Available}
		return result, nil
	}
	var current, publicQueue any
	if at := playbackIndex(queue, row["current_entry_id"]); at >= 0 {
		current, err = entryData(queue[at])
		if err != nil {
			return nil, err
		}
	}
	if !playbackViewUnchanged(row, knownVersion, knownQueueVersion) {
		items := make([]map[string]any, len(queue))
		for i, entry := range queue {
			items[i], err = entryData(entry)
			if err != nil {
				return nil, err
			}
		}
		publicQueue = items
	}
	connected := playbackViewConnected(row, now)
	acknowledged := playbackViewNumberEqual(row["reported_revision"], row["transport_revision"]) && reflect.DeepEqual(row["reported_entry_id"], row["current_entry_id"])
	observed := any("offline")
	if connected {
		observed = "pending"
		if acknowledged {
			observed = row["reported_state"]
		}
	}
	config, _ := row["auto_dj"].(map[string]any)
	publicDJ, err := playbackPublicAutoDJ(config, playbackAwaitingAutoDJ(row, queue, now))
	if err != nil {
		return nil, err
	}
	result := map[string]any{"prepared_transitions": true, "auto_dj": publicDJ, "queue": publicQueue, "queue_count": len(queue), "current": current,
		"observed_state": observed, "position": playbackPosition(row), "reported_sequence": row["report_sequence"], "reported_error": nil,
		"server_time": float64(now.UnixNano()) / 1e9,
		"output":      map[string]any{"id": row["output_id"], "label": row["output_label"], "generation": row["output_generation"], "connected": connected, "expires_at": row["lease_until"], "quality": playbackClone(quality)}}
	for _, key := range []string{"id", "name", "version", "repeat_mode", "shuffled", "queue_version", "current_entry_id", "playback_id", "transport_revision", "seek_revision", "desired_state", "desired_position", "reported_at", "updated_at"} {
		result[key] = playbackClone(row[key])
	}
	if acknowledged {
		result["reported_error"] = row["reported_error"]
	}
	return result, nil
}
