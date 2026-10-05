package main

import (
	"encoding/json"
	"errors"
	"math"
)

// Python's manifest revision hashes the complete response before revision is
// inserted: json.dumps(sort_keys=True, separators=(',', ':'), ensure_ascii=False).
// Do not marshal through encoding/json first: it loses the float marker in 1.0
// and -0.0 before the Python-compatible number formatter gets to see it.
func offlineManifestJSON(value any) (string, error) {
	normalized, err := offlineManifestValue(value)
	if err != nil {
		return "", err
	}
	return playbackCompactJSON(normalized)
}

func offlineManifestValue(value any) (any, error) {
	switch v := value.(type) {
	case nil, bool, string, int64:
		return value, nil
	case int:
		return int64(v), nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, errors.New("unsupported manifest JSON float")
		}
		return playbackFloatNumber(v), nil
	case json.Number:
		return playbackJSONValue(v)
	case *string:
		if v == nil {
			return nil, nil
		}
		return *v, nil
	case json.RawMessage:
		var decoded any
		if !documentJSONUnicode(v) || tracksDecode(v, &decoded) != nil {
			return nil, errors.New("invalid manifest JSON document")
		}
		return offlineManifestValue(decoded)
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			var err error
			out[key], err = offlineManifestValue(item)
			if err != nil {
				return nil, err
			}
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			var err error
			out[i], err = offlineManifestValue(item)
			if err != nil {
				return nil, err
			}
		}
		return out, nil
	case []string:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = item
		}
		return out, nil
	default:
		return nil, errors.New("unsupported manifest JSON value")
	}
}
