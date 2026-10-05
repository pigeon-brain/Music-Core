package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// This runtime must belong to the process that owns reports and output tickets.
// It is not durable session state and does not renew an output lease.
type playbackQualityRuntime struct {
	mu       sync.Mutex
	outputs  map[playbackQualityKey]playbackQualityOutput
	bitrates playbackBitrateCache
}
type playbackQualityKey struct {
	session    string
	generation int64
}
type playbackQualityOutput struct {
	at              time.Time
	context, stream map[string]any
}

func playbackQualityCopy(value any) any {
	switch v := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(v))
		for key, item := range v {
			result[key] = playbackQualityCopy(item)
		}
		return result
	case []any:
		result := make([]any, len(v))
		for i, item := range v {
			result[i] = playbackQualityCopy(item)
		}
		return result
	case []string:
		return append([]string(nil), v...)
	default:
		return value
	}
}
func playbackQualityMap(value map[string]any) map[string]any {
	if value == nil {
		return nil
	}
	return playbackQualityCopy(value).(map[string]any)
}
func (q *playbackQualityRuntime) remember(sessionID string, generation int64, playbackID string, context map[string]any, stream map[string]any, now time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.outputs == nil {
		q.outputs = make(map[playbackQualityKey]playbackQualityOutput)
	}
	for key, item := range q.outputs {
		if now.Sub(item.at) >= 120*time.Second {
			delete(q.outputs, key)
		}
	}
	key := playbackQualityKey{sessionID, generation}
	item := q.outputs[key]
	item.at = now
	if context != nil {
		item.context = playbackQualityMap(context)
	}
	if stream != nil {
		item.stream = playbackQualityMap(stream)
		item.stream["playback_id"] = playbackID
	}
	q.outputs[key] = item
}
func (q *playbackQualityRuntime) runtime(sessionID string, generation int64, playbackID string, now time.Time) map[string]any {
	q.mu.Lock()
	defer q.mu.Unlock()
	item, found := q.outputs[playbackQualityKey{sessionID, generation}]
	if !found || now.Sub(item.at) >= 120*time.Second {
		return map[string]any{}
	}
	result := map[string]any{}
	if item.context != nil {
		result["context"] = playbackQualityMap(item.context)
	}
	// Python view keeps the output context, but hides a previous track's stream.
	if item.stream != nil && item.stream["playback_id"] == playbackID {
		result["stream"] = playbackQualityMap(item.stream)
	}
	return result
}

type playbackQualityPreferences struct {
	Mode          string `json:"mode"`
	NetworkMode   string `json:"network_mode"`
	MeteredKbps   int    `json:"metered_kbps"`
	UnmeteredKbps int    `json:"unmetered_kbps"`
	BluetoothKbps int    `json:"bluetooth_kbps"`
	CustomKbps    int    `json:"custom_kbps"`
}

func playbackQualityDefaults() playbackQualityPreferences {
	// QualityService.default_preferences is {} and core/api.py does not override it.
	return playbackQualityPreferences{"auto", "auto", 192, 0, 256, 320}
}
func playbackQualityPreferencesMap(p playbackQualityPreferences) map[string]any {
	return map[string]any{"mode": p.Mode, "network_mode": p.NetworkMode, "metered_kbps": p.MeteredKbps, "unmetered_kbps": p.UnmeteredKbps, "bluetooth_kbps": p.BluetoothKbps, "custom_kbps": p.CustomKbps}
}
func playbackQualityDecodePreferences(raw []byte) (playbackQualityPreferences, error) {
	p := playbackQualityDefaults()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return p, errors.New("invalid stored stream preferences")
	}
	for key, value := range fields {
		if string(value) == "null" {
			return p, errors.New("null stored stream preference")
		}
		var destination any
		switch key {
		case "mode":
			destination = &p.Mode
		case "network_mode":
			destination = &p.NetworkMode
		case "metered_kbps":
			destination = &p.MeteredKbps
		case "unmetered_kbps":
			destination = &p.UnmeteredKbps
		case "bluetooth_kbps":
			destination = &p.BluetoothKbps
		case "custom_kbps":
			destination = &p.CustomKbps
		default:
			return p, errors.New("unknown stored stream preference")
		}
		if target, ok := destination.(*int); ok {
			// Pydantic integer Literals accept equivalent JSON floats and false=0.
			var decoded any
			if err := json.Unmarshal(value, &decoded); err != nil {
				return p, err
			}
			switch v := decoded.(type) {
			case float64:
				if math.Trunc(v) != v || v < 0 || v > 100000 {
					return p, errors.New("invalid stored stream bitrate")
				}
				*target = int(v)
			case bool:
				if v {
					*target = 1
				} else {
					*target = 0
				}
			default:
				return p, errors.New("invalid stored stream bitrate")
			}
		} else if err := json.Unmarshal(value, destination); err != nil {
			return p, err
		}
	}
	if p.Mode != "auto" && p.Mode != "original" && p.Mode != "custom" {
		return p, errors.New("invalid stored quality mode")
	}
	if p.NetworkMode != "auto" && p.NetworkMode != "metered" && p.NetworkMode != "unmetered" {
		return p, errors.New("invalid stored network mode")
	}
	valid := func(value int, zero bool) bool {
		if zero && value == 0 {
			return true
		}
		for _, candidate := range []int{64, 96, 128, 160, 192, 256, 320} {
			if candidate == value {
				return true
			}
		}
		return false
	}
	if !valid(p.MeteredKbps, true) || !valid(p.UnmeteredKbps, true) || !valid(p.BluetoothKbps, true) || !valid(p.CustomKbps, false) {
		return p, errors.New("invalid stored stream bitrate")
	}
	return p, nil
}
func playbackQualityView(ctx context.Context, tx pgx.Tx, owner string, outputID *string, runtime map[string]any) (map[string]any, error) {
	profile := ""
	if outputID != nil {
		profile = *outputID
	}
	contextValue, _ := runtime["context"].(map[string]any)
	if len(contextValue) > 0 {
		var ok bool
		profile, ok = contextValue["profile_id"].(string)
		if !ok {
			return nil, errors.New("invalid quality runtime profile")
		}
	}
	prefs := playbackQualityDefaults()
	version := int64(0)
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT version,preferences FROM stream_preferences WHERE owner_id=$1 AND profile_id=$2`, owner, profile).Scan(&version, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		version = 0
	} else if err != nil {
		return nil, err
	} else if prefs, err = playbackQualityDecodePreferences(raw); err != nil {
		return nil, err
	}
	var publicContext, publicStream any
	if contextValue != nil {
		publicContext = playbackQualityMap(contextValue)
	}
	if stream, ok := runtime["stream"].(map[string]any); ok {
		publicStream = playbackQualityMap(stream)
	}
	return map[string]any{"version": version, "preferences": playbackQualityPreferencesMap(prefs), "context": publicContext, "stream": publicStream}, nil
}

// Context is already normalized by the Context input model; validation/CRUD
// belongs to the next phase. Bluetooth metadata is not a measured link limit.
type playbackQualityContext struct {
	Network       string   `json:"network"`
	Route         string   `json:"route"`
	RouteVerified bool     `json:"route_verified"`
	MaxSampleRate *float64 `json:"max_sample_rate"`
	OSSampleRate  *float64 `json:"os_sample_rate"`
	MaxStreamKbps *float64 `json:"max_stream_kbps"`
}
type playbackQualityAsset struct {
	Tags map[string]any `json:"tags"`
	Size string         `json:"size"`
}

// QualityService.decision preserves original delivery for old adapters that
// have not negotiated a context, regardless of saved auto/custom preferences.
func playbackQualityDecision(asset playbackQualityAsset, prefs playbackQualityPreferences, context *playbackQualityContext, bitrateOverride float64) (map[string]any, error) {
	if context == nil {
		prefs = playbackQualityDefaults()
		prefs.Mode = "original"
	}
	return playbackQualityDecide(asset, prefs, context, bitrateOverride)
}

func playbackQualityNumber(value any) float64 {
	switch v := value.(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		n, _ := v.Float64()
		return n
	case bool:
		if v {
			return 1
		}
	}
	return 0
}
func playbackQualityPositive(value *float64) float64 {
	if value != nil {
		return *value
	}
	return 0
}
func playbackQualitySource(value any) any {
	if playbackQualityNumber(value) == 0 {
		return nil
	}
	return value
}

// bitrateOverride is the independently measured codec-header bitrate. This pure
// policy does not implement mutagen/header probing or source-file/cache access.
func playbackQualityDecide(asset playbackQualityAsset, prefs playbackQualityPreferences, context *playbackQualityContext, bitrateOverride float64) (map[string]any, error) {
	tags := asset.Tags
	duration, rate := playbackQualityNumber(tags["duration"]), playbackQualityNumber(tags["sample_rate"])
	bitrate := bitrateOverride
	if bitrate == 0 {
		bitrate = playbackQualityNumber(tags["bitrate"])
	}
	if bitrate == 0 && duration > 0 {
		size, err := strconv.ParseFloat(asset.Size, 64)
		if err != nil {
			return nil, fmt.Errorf("quality asset size: %w", err)
		}
		bitrate = size * 8 / duration
	}
	var kbps any
	if bitrate != 0 {
		kbps = math.RoundToEven(bitrate / 1000)
	}
	source := map[string]any{"codec": tags["codec"], "sample_rate": playbackQualitySource(tags["sample_rate"]), "bit_depth": tags["bit_depth"], "kbps": kbps}
	reasons := []string{}
	limits := []float64{}
	if prefs.Mode == "custom" {
		limits = append(limits, float64(prefs.CustomKbps))
		reasons = append(reasons, "사용자 지정 전송 상한")
	} else if prefs.Mode == "auto" {
		network := prefs.NetworkMode
		if network == "auto" {
			network = "unknown"
			if context != nil && context.Network != "" {
				network = context.Network
			}
		}
		cap := prefs.MeteredKbps
		if network == "unmetered" {
			cap = prefs.UnmeteredKbps
		}
		if cap != 0 {
			limits = append(limits, float64(cap))
			reason := "네트워크 확인 불가: 종량제 설정 적용"
			if network == "unmetered" {
				reason = "무제한 네트워크 설정"
			} else if network == "metered" {
				reason = "종량제 네트워크 설정"
			}
			reasons = append(reasons, reason)
		}
		if context != nil && context.RouteVerified && context.Route == "bluetooth" && prefs.BluetoothKbps != 0 {
			limits = append(limits, float64(prefs.BluetoothKbps))
			reasons = append(reasons, "Bluetooth 전송 설정 (링크 속도 측정값 아님)")
		}
		if context != nil && playbackQualityPositive(context.MaxStreamKbps) != 0 {
			limits = append(limits, *context.MaxStreamKbps)
			reasons = append(reasons, "출력 어댑터가 보고한 전송 상한")
		}
	}
	cap := float64(0)
	var publicCap any
	for i, value := range limits {
		if i == 0 || value < cap {
			cap = value
		}
	}
	if len(limits) > 0 {
		publicCap = cap
	}
	rateCap := float64(0)
	if prefs.Mode == "auto" && context != nil && context.RouteVerified {
		for _, value := range []*float64{context.MaxSampleRate, context.OSSampleRate} {
			n := playbackQualityPositive(value)
			if n != 0 && (rateCap == 0 || n < rateCap) {
				rateCap = n
			}
		}
	}
	var profile any
	lossy := false
	if cap != 0 && (bitrate == 0 || bitrate > cap*1000) {
		selected := 0
		for _, value := range []int{64, 96, 128, 160, 192, 256, 320} {
			if float64(value) <= cap {
				selected = value
			}
		}
		if selected == 0 {
			return nil, &coreHTTPError{422, "보고된 전송 상한이 지원되는 최소 MP3 64 kbps보다 낮습니다. 전송 설정을 직접 지정하세요."}
		}
		sample := rate
		if sample == 0 {
			sample = 44100
		}
		ceiling := rateCap
		if ceiling == 0 {
			ceiling = 48000
		}
		sample = math.Min(math.Min(sample, ceiling), 48000)
		actual := 0
		for _, value := range []int{8000, 11025, 12000, 16000, 22050, 24000, 32000, 44100, 48000} {
			if float64(value) <= sample {
				actual = value
			}
		}
		if actual == 0 {
			return nil, errors.New("no supported MP3 sample rate")
		}
		if actual < 32000 && selected > 160 {
			selected = 160
		}
		channels := playbackQualityNumber(tags["channels"])
		if channels == 0 {
			channels = 2
		}
		profile = map[string]any{"codec": "mp3", "kbps": selected, "sample_rate": actual, "channels": math.Min(channels, 2)}
		lossy = true
	} else if rate != 0 && rateCap != 0 && rate > rateCap {
		depth := playbackQualityNumber(tags["bit_depth"])
		if depth == 0 {
			depth = 16
		}
		selected := 16
		if depth > 16 {
			selected = 24
		}
		profile = map[string]any{"codec": "flac", "sample_rate": rateCap, "bit_depth": selected}
		reasons = append(reasons, "확인된 출력 설정·지원 샘플레이트에 맞춤")
	}
	if profile == nil {
		reason := "원본이 적용 한도 이내"
		if prefs.Mode == "original" {
			reason = "원본 전송 선택"
		}
		reasons = []string{reason}
	}
	return map[string]any{"mode": prefs.Mode, "source": source, "profile": profile, "limit_kbps": publicCap, "reasons": reasons, "lossy": lossy}, nil
}
