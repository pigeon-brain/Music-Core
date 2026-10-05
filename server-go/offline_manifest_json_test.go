package main

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"
)

// Controlled values evaluated with the actual Python json.dumps(value,
// sort_keys=True, separators=(',', ':'), ensure_ascii=False). Expected strings
// are independent golden bytes, not output from a Go serializer under test.
const offlineManifestPythonGolden = `[
{"name":"one","raw":"1.0","expected":"1.0","native_float":true},
{"name":"small","raw":"1e-7","expected":"1e-07","native_float":true},
{"name":"negative_zero","raw":"-0.0","expected":"-0.0","native_float":true},
{"name":"zero","raw":"0.0","expected":"0.0","native_float":true},
{"name":"fixed_low","raw":"0.0001","expected":"0.0001","native_float":true},
{"name":"fixed_high","raw":"1000000000000000.0","expected":"1000000000000000.0","native_float":true},
{"name":"exponent_high","raw":"1e+16","expected":"1e+16","native_float":true},
{"name":"decimal","raw":"1.2345678901234567","expected":"1.2345678901234567","native_float":true},
{"name":"min_subnormal","raw":"5e-324","expected":"5e-324","native_float":true},
{"name":"max_finite","raw":"1.7976931348623157e+308","expected":"1.7976931348623157e+308","native_float":true},
{"name":"above_int64","raw":"9223372036854775808","expected":"9223372036854775808"},
{"name":"above_uint64","raw":"18446744073709551616","expected":"18446744073709551616"},
{"name":"big_integer","raw":"10000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000","expected":"10000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000"},
{"name":"negative_big","raw":"-10000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000","expected":"-10000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000"},
{"name":"above_exact_float_integer","raw":"9007199254740993","expected":"9007199254740993"},
{"name":"unicode_keys","raw":"{\"\\ud800\\udc00\":\"astral\",\"\\ue000\":\"bmp\",\"\\u00e9\":\"composed\",\"e\\u0301\":\"combining\",\"\\ud83c\\udfb5\":\"music\",\"<>&\":\"<>&/\\u2028\\u2029\\u007f\",\"controls\":\"\\u0000\\b\\f\\n\\r\\t\\u001f\"}","expected":"{\"<>&\":\"<>&/\u2028\u2029\u007f\",\"controls\":\"\\u0000\\b\\f\\n\\r\\t\\u001f\",\"e\u0301\":\"combining\",\"\u00e9\":\"composed\",\"\ue000\":\"bmp\",\"\ud800\udc00\":\"astral\",\"\ud83c\udfb5\":\"music\"}"},
{"name":"containers","raw":"{\"z\":[true,false,null,1,1.0,-0.0,{\"b\":2,\"a\":1}],\"a\":[],\"null\":null,\"empty\":{}}","expected":"{\"a\":[],\"empty\":{},\"null\":null,\"z\":[true,false,null,1,1.0,-0.0,{\"a\":1,\"b\":2}]}"},
{"name":"manifest_types","raw":"{\"items\":[{\"metadata\":{\"last_played\":\"2026-10-06T01:02:03Z\",\"rating\":1.0,\"empty_last\":null},\"version\":2,\"bytes\":9223372036854775807}],\"source\":{\"entries\":[\"a\",\"a\",\"b\"],\"limit\":100,\"rule\":{\"z\":1e-07,\"a\":1.0}},\"nil_array\":[],\"nil_map\":{}}","expected":"{\"items\":[{\"bytes\":9223372036854775807,\"metadata\":{\"empty_last\":null,\"last_played\":\"2026-10-06T01:02:03Z\",\"rating\":1.0},\"version\":2}],\"nil_array\":[],\"nil_map\":{},\"source\":{\"entries\":[\"a\",\"a\",\"b\"],\"limit\":100,\"rule\":{\"a\":1.0,\"z\":1e-07}}}"},
{"name":"negative_integer_zero","raw":"-0","expected":"0"},
{"name":"long_float_rounding","raw":"1.00000000000000001","expected":"1.0","native_float":true}
]`

type offlineManifestJSONGoldenCase struct {
	Name, Raw, Expected string
	NativeFloat         bool `json:"native_float"`
}

func offlineManifestJSONGoldens(t *testing.T) []offlineManifestJSONGoldenCase {
	t.Helper()
	var cases []offlineManifestJSONGoldenCase
	if json.Unmarshal([]byte(offlineManifestPythonGolden), &cases) != nil || len(cases) != 20 {
		t.Fatal("invalid independent Python golden data")
	}
	return cases
}

func TestOfflineManifestPythonJSON(t *testing.T) {
	for _, c := range offlineManifestJSONGoldens(t) {
		t.Run(c.Name, func(t *testing.T) {
			var decoded any
			if tracksDecode([]byte(c.Raw), &decoded) != nil {
				t.Fatal("invalid golden input")
			}
			raw := json.RawMessage(c.Raw)
			original := bytes.Clone(raw)
			values := []any{decoded, raw}
			if c.NativeFloat {
				value, err := decoded.(json.Number).Float64()
				if err != nil {
					t.Fatal("invalid golden float")
				}
				values = append(values, value)
			}
			for _, value := range values {
				actual, err := offlineManifestJSON(value)
				if err != nil || actual != c.Expected {
					t.Fatal("manifest JSON differs from independent Python bytes")
				}
			}
			if !bytes.Equal(raw, original) {
				t.Fatal("manifest normalization mutated the raw document")
			}
		})
	}
}

func TestOfflineManifestNativeTypes(t *testing.T) {
	last := "2026-10-06T01:02:03Z"
	value := map[string]any{
		"items": []any{map[string]any{"metadata": map[string]any{"last_played": &last, "rating": float64(1), "empty_last": (*string)(nil)},
			"version": int64(2), "bytes": int64(math.MaxInt64)}},
		"source":    map[string]any{"entries": []string{"a", "a", "b"}, "limit": int(100), "rule": json.RawMessage(`{"z":1e-7,"a":1.0}`)},
		"nil_array": []string(nil), "nil_map": map[string]any(nil),
	}
	var expected string
	for _, c := range offlineManifestJSONGoldens(t) {
		if c.Name == "manifest_types" {
			expected = c.Expected
		}
	}
	actual, err := offlineManifestJSON(value)
	if err != nil || actual != expected {
		t.Fatal("manifest native types differ from independent Python bytes")
	}
	if value["items"].([]any)[0].(map[string]any)["metadata"].(map[string]any)["last_played"] != &last {
		t.Fatal("normalization mutated metadata")
	}
}

func TestOfflineManifestRejectsUnsupportedValues(t *testing.T) {
	badUTF8 := string([]byte{0xff})
	values := []any{
		math.NaN(), math.Inf(1), math.Inf(-1), json.Number("1e309"), json.Number("invalid"),
		badUTF8, map[string]any{badUTF8: "value"}, []string{badUTF8},
		json.RawMessage(`"\ud800"`), json.RawMessage(`{"\ud800":1}`), json.RawMessage(`"\udc00"`),
		json.RawMessage([]byte{'"', 0xff, '"'}), json.RawMessage(`{} {}`), json.RawMessage(nil),
		uint64(1), float32(1), struct{ Value string }{"unsupported"}, []map[string]any{{"key": 1}}, map[string]string{"key": "value"}, []byte("not raw JSON"),
	}
	for index, value := range values {
		if raw, err := offlineManifestJSON(value); err == nil || raw != "" {
			t.Fatalf("unsupported manifest value accepted at index %d", index)
		}
	}
}
