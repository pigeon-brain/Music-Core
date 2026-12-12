package main

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"
)

func playbackOutputInteger(value any, minimum, maximum int64) (json.Number, error) {
	if number, ok := value.(json.Number); ok && !strings.ContainsAny(string(number), ".eE") && len(strings.TrimPrefix(string(number), "-")) > 4300 {
		return "", errors.New("unsupported playback output integer")
	}
	number, err := playlistInteger(value)
	if err != nil || number.Sign() < 0 || number.Cmp(big.NewInt(minimum)) < 0 || maximum != 0 && (!number.IsInt64() || number.Int64() > maximum) {
		return "", errors.New("invalid playback output integer")
	}
	return json.Number(number.String()), nil
}

func playbackOutputText(value any, minimum, maximum int, strip bool) (string, error) {
	text, ok := value.(string)
	if !ok || utf8.RuneCountInString(text) < minimum || utf8.RuneCountInString(text) > maximum {
		return "", errors.New("invalid playback output text")
	}
	if strip {
		text = documentStrip(text)
		if text == "" {
			return "", errors.New("empty playback output label")
		}
	}
	return text, nil
}

func playbackOutputChoice(value any, choices ...string) bool {
	text, ok := value.(string)
	if ok {
		for _, choice := range choices {
			if text == choice {
				return true
			}
		}
	}
	return false
}

// Literal integer bitrate fields accept an equal JSON float or False for 0,
// but unlike an ordinary Pydantic int they do not coerce a numeric string.
func playbackOutputBitrate(value any, allowZero bool) (json.Number, error) {
	var number float64
	switch value := value.(type) {
	case json.Number:
		var err error
		number, err = value.Float64()
		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
			return "", errors.New("invalid playback bitrate")
		}
	case bool:
		if value {
			number = 1
		}
	default:
		return "", errors.New("invalid playback bitrate type")
	}
	for _, candidate := range []int{0, 64, 96, 128, 160, 192, 256, 320} {
		if number == float64(candidate) && (candidate != 0 || allowZero) {
			return json.Number(strconv.Itoa(candidate)), nil
		}
	}
	return "", errors.New("invalid playback bitrate value")
}

func parsePlaybackOutputInput(kind string, raw []byte) (map[string]any, error) {
	var fields map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
		return nil, errors.New("invalid playback output body")
	}
	return playbackOutputFields(kind, fields)
}

func playbackOutputFields(kind string, fields map[string]any) (map[string]any, error) {
	result := map[string]any{}
	var required []string
	switch kind {
	case "claim":
		required = []string{"command_id", "expected_version", "client_id", "label"}
		result["takeover"] = false
		result["paused_only"], result["selection_id"] = nil, nil
	case "lease":
		required = []string{"generation", "lease_token"}
	case "report":
		required = []string{"generation", "lease_token", "sequence", "transport_revision", "state", "position"}
		result["context"], result["entry_id"], result["error"] = nil, nil, nil
	case "prepare":
		required = []string{"generation", "lease_token", "expected_version"}
	case "ticket":
		required = []string{"generation", "lease_token"}
		result["context"], result["start"] = nil, json.Number("0.0")
	case "transition":
		required = []string{"command_id", "expected_version", "generation", "lease_token", "prepared_token", "sequence", "previous_position", "position"}
	case "context":
		required = []string{"profile_id"}
		result = map[string]any{"network": "unknown", "route": "unknown", "device_name": "", "route_verified": false,
			"network_status": nil, "max_sample_rate": nil, "pcm_sample_rate": nil, "pcm_encoding": nil,
			"max_stream_kbps": nil, "platform": nil, "route_status": nil, "os_sample_rate": nil,
			"os_encoding": nil, "os_channels": nil, "os_format_source": nil, "mix_sample_rate": nil,
			"mix_encoding": nil, "bluetooth_codec": nil, "bluetooth_sample_rate": nil,
			"bluetooth_bit_depth": nil, "bluetooth_status": nil}
	case "preferences":
		result = map[string]any{"mode": "auto", "network_mode": "auto", "metered_kbps": json.Number("192"),
			"unmetered_kbps": json.Number("0"), "bluetooth_kbps": json.Number("256"), "custom_kbps": json.Number("320")}
	default:
		return nil, errors.New("unknown playback output input kind")
	}
	mandatory := make(map[string]bool, len(required))
	for _, key := range required {
		mandatory[key] = true
		result[key] = nil
	}
	for key, value := range fields {
		initial, known := result[key]
		if value != nil && ((kind == "prepare" && key == "track_level_only") || (kind == "claim" && key == "reconnect")) {
			known = true
		}
		if !known {
			return nil, errors.New("unknown playback output field")
		}
		if value == nil {
			if initial == nil && !mandatory[key] {
				continue
			}
			return nil, errors.New("null playback output field")
		}
		var err error
		switch key {
		case "command_id", "client_id", "profile_id", "entry_id", "selection_id":
			value, err = playbackUUID(value)
		case "generation", "expected_version", "sequence", "transport_revision":
			value, err = playbackOutputInteger(value, 1, 0)
		case "label":
			value, err = playbackOutputText(value, 1, 100, true)
		case "lease_token":
			value, err = playbackOutputText(value, 32, 128, false)
		case "prepared_token":
			value, err = playbackOutputText(value, 64, 2048, false)
		case "takeover", "route_verified", "paused_only", "track_level_only":
			value, err = tracksBool(value)
		case "reconnect":
			nested, ok := value.(map[string]any)
			if !ok || len(nested) != 2 {
				return nil, errors.New("invalid playback reconnect checkpoint")
			}
			position, positionErr := playbackFloat(nested["position"])
			paused, pausedErr := tracksBool(nested["paused"])
			if positionErr != nil || pausedErr != nil || nested["paused"] == nil {
				return nil, errors.New("invalid playback reconnect checkpoint")
			}
			value = map[string]any{"position": position, "paused": paused}
		case "context":
			if nested, ok := value.(map[string]any); ok {
				value, err = playbackOutputFields("context", nested)
			} else {
				err = errors.New("invalid playback output context")
			}
		case "position", "previous_position", "start":
			var number json.Number
			number, err = playbackFloat(value)
			if err == nil && kind == "transition" && key == "position" {
				parsed, _ := number.Float64()
				if parsed > 15 {
					err = errors.New("invalid playback transition position")
				}
			}
			value = number
		case "state":
			if !playbackOutputChoice(value, "loading", "playing", "paused", "stopped", "ended", "blocked", "error") {
				err = errors.New("invalid playback reported state")
			}
		case "error":
			if !playbackOutputChoice(value, "autoplay", "media_unsupported", "network", "file_unavailable", "decode", "unknown", "track_level_pending", "track_level_failed") {
				err = errors.New("invalid playback reported error")
			}
		case "network":
			if !playbackOutputChoice(value, "metered", "unmetered", "unknown") {
				err = errors.New("invalid playback network")
			}
		case "route":
			if !playbackOutputChoice(value, "bluetooth", "usb", "wired", "speaker", "hdmi", "unknown") {
				err = errors.New("invalid playback route")
			}
		case "platform":
			if !playbackOutputChoice(value, "android", "windows", "linux", "browser") {
				err = errors.New("invalid playback platform")
			}
		case "network_status", "route_status", "bluetooth_status":
			value, err = playbackOutputText(value, 0, 240, false)
		case "device_name":
			value, err = playbackOutputText(value, 0, 160, false)
		case "pcm_encoding":
			value, err = playbackOutputText(value, 0, 32, false)
		case "os_encoding", "mix_encoding", "bluetooth_codec":
			value, err = playbackOutputText(value, 0, 64, false)
		case "os_format_source":
			value, err = playbackOutputText(value, 0, 80, false)
		case "max_sample_rate", "pcm_sample_rate", "os_sample_rate", "mix_sample_rate", "bluetooth_sample_rate":
			value, err = playbackOutputInteger(value, 8000, 768000)
		case "max_stream_kbps":
			value, err = playbackOutputInteger(value, 8, 100000)
		case "os_channels":
			value, err = playbackOutputInteger(value, 1, 64)
		case "bluetooth_bit_depth":
			value, err = playbackOutputInteger(value, 8, 64)
		case "mode":
			if !playbackOutputChoice(value, "auto", "original", "custom") {
				err = errors.New("invalid playback quality mode")
			}
		case "network_mode":
			if !playbackOutputChoice(value, "auto", "metered", "unmetered") {
				err = errors.New("invalid playback quality network mode")
			}
		case "metered_kbps", "unmetered_kbps", "bluetooth_kbps", "custom_kbps":
			value, err = playbackOutputBitrate(value, key != "custom_kbps")
		}
		if err != nil {
			return nil, err
		}
		result[key] = value
	}
	for _, key := range required {
		if _, exists := fields[key]; !exists {
			return nil, errors.New("missing playback output field")
		}
	}
	if kind == "claim" {
		if result["paused_only"] != true {
			delete(result, "paused_only")
		}
		if result["selection_id"] == nil {
			delete(result, "selection_id")
		}
	}
	return result, nil
}

// Claim and transition use the same receipt normalization as queue commands.
// The existing implementation clones edited maps and preserves payload defaults.
func playbackIdentityHash(action string, payload map[string]any) (string, error) {
	return playbackCommandHash(playbackCommand{Action: action, Payload: payload})
}
