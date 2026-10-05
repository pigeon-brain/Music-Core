package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

const playbackPreparedTTL = 90

func playbackPreparedFence(row map[string]any) map[string]any {
	return map[string]any{"session": row["id"], "generation": row["output_generation"], "v": row["version"], "t": row["transport_revision"], "from": row["playback_id"]}
}

// Compare Python JSON integers exactly, including integer/float cross-comparison.
// Conversion through float64 would authorize adjacent large integer versions.
func playbackPreparedNumeric(value any) (*big.Rat, bool) {
	switch n := value.(type) {
	case json.Number:
		if !strings.ContainsAny(string(n), ".eE") {
			v, ok := new(big.Int).SetString(string(n), 10)
			if !ok {
				return nil, false
			}
			return new(big.Rat).SetInt(v), true
		}
		v, err := n.Float64()
		if err != nil || math.IsInf(v, 0) || math.IsNaN(v) {
			return nil, false
		}
		return new(big.Rat).SetFloat64(v), true
	case int:
		return new(big.Rat).SetInt64(int64(n)), true
	case int64:
		return new(big.Rat).SetInt64(n), true
	case float64:
		if !math.IsInf(n, 0) && !math.IsNaN(n) {
			return new(big.Rat).SetFloat64(n), true
		}
	case bool:
		if n {
			return new(big.Rat).SetInt64(1), true
		}
		return new(big.Rat), true
	}
	return nil, false
}
func playbackPreparedEqual(left, right any) bool {
	a, aok := playbackPreparedNumeric(left)
	b, bok := playbackPreparedNumeric(right)
	if aok && bok {
		return a.Cmp(b) == 0
	}
	return reflect.DeepEqual(left, right)
}
func playbackPreparedMatches(row, claims map[string]any, now time.Time) bool {
	if row == nil || row["desired_state"] != "playing" || !tracksTruth(row["lease_digest"]) || !tracksTruth(row["lease_until"]) {
		return false
	}
	instant := new(big.Rat).SetFloat64(float64(now.UnixNano()) / 1e9)
	lease, valid := playbackPreparedNumeric(row["lease_until"])
	if !valid || lease.Cmp(instant) <= 0 {
		return false
	}
	expires, valid := playbackPreparedNumeric(claims["exp"])
	if !valid || expires.Cmp(instant) <= 0 {
		return false
	}
	for key, value := range playbackPreparedFence(row) {
		if !playbackPreparedEqual(claims[key], value) {
			return false
		}
	}
	return true
}
func playbackPreparedSeedValue(value any) any {
	switch v := value.(type) {
	case int:
		return int64(v)
	case float64:
		raw := strconv.FormatFloat(v, 'g', -1, 64)
		if !strings.ContainsAny(raw, ".eE") {
			raw += ".0"
		}
		return json.Number(raw)
	case map[string]any:
		out := map[string]any{}
		for key, item := range v {
			out[key] = playbackPreparedSeedValue(item)
		}
		return out
	default:
		return value
	}
}
func playbackPreparedUUID(digest []byte) string {
	value := append([]byte(nil), digest[:16]...)
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", value[:4], value[4:6], value[6:8], value[8:10], value[10:])
}
func playbackPreparedPlan(row map[string]any, secret []byte) (map[string]any, error) {
	if row["desired_state"] != "playing" {
		return nil, nil
	}
	queue, err := playbackQueue(row["queue"])
	if err != nil {
		return nil, err
	}
	index := playbackIndex(queue, row["current_entry_id"])
	if index < 0 {
		return nil, nil
	}
	seed, err := pythonCompactJSON(playbackPreparedSeedValue(playbackPreparedFence(row)))
	if err != nil {
		return nil, err
	}
	digest := func(label string) []byte {
		mac := hmac.New(sha256.New, secret)
		mac.Write([]byte("music-next/v1:" + seed + ":" + label))
		return mac.Sum(nil)
	}
	queue = playbackClone(queue).([]map[string]any)
	target := index + 1
	if row["repeat_mode"] == "one" {
		target = index
	}
	if target >= len(queue) {
		if row["repeat_mode"] != "all" {
			return nil, nil
		}
		if tracksTruth(row["shuffled"]) && len(queue) > 1 {
			// Python sorted(key=...) computes each keyed digest once.
			hashes := make(map[string][]byte, len(queue))
			for _, entry := range queue {
				id := entry["id"].(string)
				hashes[id] = digest(id)
			}
			sort.SliceStable(queue, func(i, j int) bool {
				return bytes.Compare(hashes[queue[i]["id"].(string)], hashes[queue[j]["id"].(string)]) < 0
			})
			if queue[0]["id"] == row["current_entry_id"] {
				queue[0], queue[1] = queue[1], queue[0]
			}
		}
		target = 0
	}
	return map[string]any{"entry": playbackClone(queue[target]), "queue": queue, "playback": playbackPreparedUUID(digest("playback")), "command": playbackPreparedUUID(digest("command"))}, nil
}
func playbackPreparedIssue(secret []byte, claims map[string]any) (string, error) {
	// Go maps sort keys; Python preserves insertion order. Signed JSON contents
	// interoperate even when their payload bytes differ. Tokens need not match.
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("music-transition/v1:" + payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil)), nil
}
func playbackPreparedPayloadDecode(payload string) ([]byte, error) {
	// binascii's default non-strict decoder ignores ASCII noise and surplus
	// padding, but needs padding for a final 2/3-character quantum. Its padding
	// is computed from the original payload length, before ignored characters.
	padded := payload + strings.Repeat("=", (4-len(payload)%4)%4)
	data := make([]byte, 0, len(padded))
	position, padding := 0, 0
	completed := false
	for _, value := range []byte(padded) {
		if value == '=' {
			if position >= 2 {
				padding++
				if position+padding >= 4 {
					completed = true
					break
				}
			}
			continue
		}
		if value == '+' {
			value = '-'
		}
		if value == '/' {
			value = '_'
		}
		if value >= 'A' && value <= 'Z' || value >= 'a' && value <= 'z' || value >= '0' && value <= '9' || value == '-' || value == '_' {
			data = append(data, value)
			position = (position + 1) % 4
			padding = 0
		}
	}
	if position != 0 && !completed {
		return nil, fmt.Errorf("invalid prepared base64 padding")
	}
	return base64.RawURLEncoding.DecodeString(string(data))
}
func playbackPreparedVerify(secret []byte, token string) (map[string]any, error) {
	invalid := &coreHTTPError{409, "다음 곡 승인이 유효하지 않습니다. 최신 상태를 확인하세요."}
	if len(token) > 2048 {
		return nil, invalid
	}
	payload, signature, ok := strings.Cut(token, ".")
	if !ok || strings.Contains(signature, ".") {
		return nil, invalid
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("music-transition/v1:" + payload))
	if !hmac.Equal([]byte(signature), []byte(hex.EncodeToString(mac.Sum(nil)))) {
		return nil, invalid
	}
	for _, value := range payload {
		if value > 127 {
			return nil, invalid
		}
	}
	raw, err := playbackPreparedPayloadDecode(payload)
	if err != nil {
		return nil, invalid
	}
	if !documentJSONUnicode(raw) {
		return nil, invalid
	}
	var result map[string]any
	if err = tracksDecode(raw, &result); err != nil || result == nil {
		return nil, invalid
	}
	return result, nil
}
