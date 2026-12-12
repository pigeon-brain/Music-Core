package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math/big"
	"reflect"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var playbackArtistFields = [...]string{"artist", "album_artist", "composer", "artist_ids", "album_artist_ids", "composer_ids"}

// The common Controller uses these fields in its queue, playback tools and
// saved-audio fallback. Current-entry and legacy responses retain all metadata.
var playbackQueueDisplayFields = [...]string{
	"title", "artist", "artist_ids", "artist_credits", "album", "album_artist", "album_artist_ids",
	"composer", "composer_ids", "genre", "year", "track_number", "disc_number", "duration",
	"codec", "bitrate", "sample_rate", "bit_depth", "channels",
	"replaygain_track_gain", "replaygain_track_peak", "replaygain_album_gain", "replaygain_album_peak",
	"r128_track_gain", "r128_album_gain",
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

func viewPlaybackSession(ctx context.Context, tx pgx.Tx, actor principal, administrator bool, row map[string]any, knownVersion, knownQueueVersion *int64, quality map[string]any, now time.Time, displayQueue bool) (map[string]any, error) {
	queue, err := playbackQueue(row["queue"])
	if err != nil {
		return nil, err
	}
	currentAt := playbackIndex(queue, row["current_entry_id"])
	var creditsFor string
	if currentAt >= 0 {
		creditsFor = queue[currentAt]["asset_id"].(string)
	}
	unchanged := playbackViewUnchanged(row, knownVersion, knownQueueVersion)
	entries := queue
	if unchanged {
		entries = nil
		if currentAt >= 0 {
			entries = queue[currentAt : currentAt+1]
		}
	}
	assets, err := playbackQueryAssets(ctx, tx, actor, administrator, entries, playbackAssetOptions{artistIndex: true, creditsFor: creditsFor, displayQueue: displayQueue})
	if err != nil {
		return nil, err
	}
	return playbackViewData(row, queue, currentAt, assets, quality, now, unchanged, displayQueue)
}

type playbackViewTrack struct {
	Available bool           `json:"available"`
	ID        string         `json:"id"`
	LibraryID string         `json:"library_id"`
	Metadata  map[string]any `json:"metadata"`
}

// The queue has already been validated and authorized, even on a version match.
// HTTP serialization and playback events read this request-local snapshot.
func playbackViewData(row map[string]any, queue []map[string]any, currentAt int, assets map[string]playbackAsset, quality map[string]any, now time.Time, unchanged, displayQueue bool) (map[string]any, error) {
	entryData := func(entry map[string]any, current bool) (map[string]any, error) {
		asset, ok := assets[entry["asset_id"].(string)]
		if !ok {
			return nil, &coreHTTPError{403, "이 세션의 음악에 접근할 권한이 없습니다."}
		}
		result := maps.Clone(entry)
		metadata := asset.Metadata
		if displayQueue && !current && !asset.displayOnly {
			metadata = make(map[string]any)
			for _, field := range playbackQueueDisplayFields {
				if value, exists := asset.Metadata[field]; exists {
					metadata[field] = value
				}
			}
		} else if current && asset.Credits != nil {
			metadata = maps.Clone(asset.Metadata)
			metadata["artist_credits"] = asset.Credits
		}
		result["track"] = playbackViewTrack{Available: asset.Available, ID: asset.ID, LibraryID: asset.LibraryID, Metadata: metadata}
		return result, nil
	}
	var current, publicQueue any
	var active map[string]any
	var err error
	if currentAt >= 0 {
		active, err = entryData(queue[currentAt], true)
		if err != nil {
			return nil, err
		}
		current = active
	}
	if !unchanged {
		items := make([]map[string]any, len(queue))
		for i, entry := range queue {
			if i == currentAt {
				items[i] = active
				continue
			}
			items[i], err = entryData(entry, false)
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
	result := map[string]any{"prepared_transitions": true, "output_reconnect": true, "track_level_reporting": true, "track_level_preparation": transcodeSupported, "auto_dj": publicDJ, "queue": publicQueue, "queue_count": len(queue), "current": current,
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
