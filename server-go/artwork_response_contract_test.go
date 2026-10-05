package main

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// These are production Python route responses with synthetic boundary values.
// This test invokes only writeArtworkResponse: it does not exercise route
// parsing, authentication, DB reads, source selection, loading, or rendering.
// Embedding keeps the standalone Linux test binary independent of its cwd.
//
//go:embed artwork_http_fixture.json.gz
var artworkResponseContractFixture []byte

type artworkResponseContractCase struct {
	Name           string            `json:"name"`
	Mode           string            `json:"mode"`
	Method         string            `json:"method"`
	Path           string            `json:"path"`
	Query          map[string]any    `json:"query"`
	RequestHeaders map[string]string `json:"request_headers"`
	Actor          struct {
		UserID    string   `json:"user_id"`
		Admin     bool     `json:"admin"`
		Libraries []string `json:"library_ids"`
	} `json:"actor"`
	Snapshot   map[string]any    `json:"snapshot"`
	Status     int               `json:"status"`
	Headers    map[string]string `json:"headers"`
	BodyBase64 string            `json:"body_base64"`
}

type artworkResponseContractData struct {
	Schema int `json:"schema"`
	Images map[string]struct {
		MIME   string `json:"mime"`
		Base64 string `json:"base64"`
	} `json:"images"`
	Cases []artworkResponseContractCase `json:"cases"`
}

func artworkResponseContractLoad(t *testing.T) artworkResponseContractData {
	t.Helper()
	z, err := gzip.NewReader(bytes.NewReader(artworkResponseContractFixture))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	decoder := json.NewDecoder(z)
	decoder.UseNumber()
	var fixture artworkResponseContractData
	if err := decoder.Decode(&fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Schema != 1 || len(fixture.Cases) != 91 {
		t.Fatalf("unexpected Python fixture schema/count: %d/%d", fixture.Schema, len(fixture.Cases))
	}
	return fixture
}

func artworkResponseContractInput(t *testing.T, fixture artworkResponseContractData, c artworkResponseContractCase) ([]byte, string) {
	t.Helper()
	if c.Status == http.StatusNoContent {
		// Why the loader returned no image is outside this response-only test.
		return nil, ""
	}
	encoded := c.BodyBase64
	if c.Method == http.MethodHead || c.Status == http.StatusNotModified {
		// Python suppresses these response bodies. Recover the input from a
		// recorded GET success with identical boundary inputs, without choosing
		// a source ourselves or recalculating the expected ETag.
		found := false
		for _, baseline := range fixture.Cases {
			if baseline.Status != http.StatusOK || baseline.Method != http.MethodGet || baseline.Mode != c.Mode || baseline.Path != c.Path ||
				!reflect.DeepEqual(baseline.Query, c.Query) || !reflect.DeepEqual(baseline.Actor, c.Actor) || !reflect.DeepEqual(baseline.Snapshot, c.Snapshot) {
				continue
			}
			if found && encoded != baseline.BodyBase64 {
				t.Fatal("ambiguous recorded GET body for HEAD/304")
			}
			encoded, found = baseline.BodyBase64, true
		}
		if !found {
			t.Fatal("missing recorded GET body for HEAD/304")
		}
	}
	if encoded == "" {
		t.Fatal("successful response fixture has no input bytes")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	// Get MIME from the generator's image inputs, not the expected HTTP header.
	mime := ""
	for _, image := range fixture.Images {
		if image.Base64 == encoded {
			if mime != "" && mime != image.MIME {
				t.Fatal("ambiguous fixture image MIME")
			}
			mime = image.MIME
		}
	}
	if mime == "" {
		t.Fatal("successful body does not match a synthetic image input")
	}
	return data, mime
}

func artworkResponseContractSize(t *testing.T, c artworkResponseContractCase) int {
	t.Helper()
	if c.Mode == "offline" {
		return 0 // The route has already selected the offline original response.
	}
	value, present := c.Query["size"]
	if !present || value == nil {
		return 0
	}
	var text string
	switch value := value.(type) {
	case json.Number:
		text = value.String()
	case string:
		text = value
	default:
		t.Fatalf("unexpected successful fixture size type: %T", value)
	}
	size, err := strconv.Atoi(text)
	if err != nil || size != 0 && size != 384 && size != 960 {
		t.Fatal("invalid size in successful Python fixture")
	}
	return size
}

func TestArtworkResponsePythonSubset(t *testing.T) {
	fixture := artworkResponseContractLoad(t)
	counts := map[int]int{}
	head := 0
	for _, c := range fixture.Cases {
		if c.Status != http.StatusOK && c.Status != http.StatusNoContent && c.Status != http.StatusNotModified {
			continue
		}
		counts[c.Status]++
		if c.Method == http.MethodHead {
			head++
		}
		t.Run(c.Name, func(t *testing.T) {
			data, mime := artworkResponseContractInput(t, fixture, c)
			request := httptest.NewRequest(c.Method, c.Path, nil)
			for key, value := range c.RequestHeaders {
				request.Header.Set(key, value)
			}
			writer := httptest.NewRecorder()
			writeArtworkResponse(writer, request, data, mime, artworkResponseContractSize(t, c), c.Mode == "offline", c.Actor.UserID)
			response := writer.Result()
			defer response.Body.Close()
			if response.StatusCode != c.Status {
				t.Fatalf("Python response status: got %d, want %d", response.StatusCode, c.Status)
			}
			headers := map[string]string{}
			for key, values := range response.Header {
				if len(values) != 1 {
					t.Fatalf("unexpected duplicate response header %s", key)
				}
				headers[strings.ToLower(key)] = values[0]
			}
			if !reflect.DeepEqual(headers, c.Headers) {
				t.Fatalf("Python response headers: got %#v, want %#v", headers, c.Headers)
			}
			expected, err := base64.StdEncoding.DecodeString(c.BodyBase64)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(writer.Body.Bytes(), expected) {
				t.Fatalf("Python response body mismatch: got %d bytes, want %d", writer.Body.Len(), len(expected))
			}
		})
	}
	if !reflect.DeepEqual(counts, map[int]int{200: 36, 204: 15, 304: 10}) || head != 6 {
		t.Fatalf("response subset coverage changed: %#v, HEAD=%d", counts, head)
	}
	t.Log("61/91 actual Python cases cover response writing only (200=36, 204=15, 304=10, including 6 offline HEAD); 30 route/auth/load/error cases are outside this helper")
}
