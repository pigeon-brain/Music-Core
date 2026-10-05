package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

//go:embed playback_prepared_fixture.json
var playbackPreparedFixture []byte

type playbackPreparedGolden struct {
	Plans []struct {
		Name, Secret         string
		Row, Fence, Expected map[string]any
	}
	Matches []struct {
		Name        string
		Row, Claims map[string]any
		Now         float64
		Expected    bool
		PythonError string `json:"python_error"`
	}
	Tokens []struct {
		Name, Secret, Token string
		Claims              map[string]any
		IssueClaims         map[string]any `json:"issue_claims"`
		ErrorStatus         int            `json:"error_status"`
		ErrorDetail         string         `json:"error_detail"`
	}
}

func playbackPreparedFixtures(t *testing.T) playbackPreparedGolden {
	t.Helper()
	var fixture playbackPreparedGolden
	if err := tracksDecode(playbackPreparedFixture, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}
func playbackPreparedEquivalent(left, right any) bool {
	switch a := left.(type) {
	case json.Number:
		b, ok := right.(json.Number)
		return ok && playbackPreparedEqual(a, b)
	case map[string]any:
		b, ok := right.(map[string]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for key, item := range a {
			other, exists := b[key]
			if !exists || !playbackPreparedEquivalent(item, other) {
				return false
			}
		}
		return true
	case []any:
		b, ok := right.([]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for i, item := range a {
			if !playbackPreparedEquivalent(item, b[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(left, right)
	}
}
func playbackPreparedAssertJSON(t *testing.T, actual, expected any) {
	t.Helper()
	decode := func(value any) any {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var result any
		if err = tracksDecode(raw, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if !playbackPreparedEquivalent(decode(actual), decode(expected)) {
		t.Fatal("prepared JSON contract differs")
	}
}
func TestPlaybackPreparedPythonPlan(t *testing.T) {
	for _, caseValue := range playbackPreparedFixtures(t).Plans {
		t.Run(caseValue.Name, func(t *testing.T) {
			before, _ := json.Marshal(caseValue.Row)
			actual, err := playbackPreparedPlan(caseValue.Row, []byte(caseValue.Secret))
			if err != nil {
				t.Fatal(err)
			}
			playbackPreparedAssertJSON(t, actual, caseValue.Expected)
			playbackPreparedAssertJSON(t, playbackPreparedFence(caseValue.Row), caseValue.Fence)
			again, err := playbackPreparedPlan(caseValue.Row, []byte(caseValue.Secret))
			if err != nil {
				t.Fatal(err)
			}
			playbackPreparedAssertJSON(t, actual, again)
			after, _ := json.Marshal(caseValue.Row)
			if !bytes.Equal(before, after) {
				t.Fatal("plan mutated authoritative queue")
			}
			if actual != nil {
				actual["entry"].(map[string]any)["unknown"] = "modified caller output"
				after, _ = json.Marshal(caseValue.Row)
				if !bytes.Equal(before, after) {
					t.Fatal("prepared result aliases authoritative queue")
				}
			}
		})
	}
}
func TestPlaybackPreparedPythonMatches(t *testing.T) {
	for _, caseValue := range playbackPreparedFixtures(t).Matches {
		t.Run(caseValue.Name, func(t *testing.T) {
			actual := playbackPreparedMatches(caseValue.Row, caseValue.Claims, time.Unix(0, int64(caseValue.Now*1e9)))
			// Python raises TypeError for malformed expiry values. The typed Go bool
			// boundary safely rejects them instead of panicking or authorizing them.
			if caseValue.PythonError != "" {
				if actual {
					t.Fatal("malformed claim authorized")
				}
				return
			}
			if actual != caseValue.Expected {
				t.Fatalf("matches=%v, expected %v", actual, caseValue.Expected)
			}
		})
	}
}
func TestPlaybackPreparedPythonVerify(t *testing.T) {
	for _, caseValue := range playbackPreparedFixtures(t).Tokens {
		t.Run(caseValue.Name, func(t *testing.T) {
			actual, err := playbackPreparedVerify([]byte(caseValue.Secret), caseValue.Token)
			if caseValue.ErrorStatus != 0 {
				var failure *coreHTTPError
				if !errors.As(err, &failure) || failure.Status != caseValue.ErrorStatus || failure.Message != caseValue.ErrorDetail {
					t.Fatalf("wrong prepared rejection: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			playbackPreparedAssertJSON(t, actual, caseValue.Claims)
			if caseValue.IssueClaims != nil {
				token, err := playbackPreparedIssue([]byte(caseValue.Secret), caseValue.IssueClaims)
				if err != nil {
					t.Fatal(err)
				}
				verified, err := playbackPreparedVerify([]byte(caseValue.Secret), token)
				if err != nil {
					t.Fatal(err)
				}
				playbackPreparedAssertJSON(t, verified, caseValue.Claims)
			}
		})
	}
}
func TestPlaybackPreparedGoTokensVerifiedByActualPython(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	python := ""
	for _, candidate := range []string{filepath.Join(root, ".venv", "Scripts", "python.exe"), filepath.Join(root, ".venv", "bin", "python")} {
		if _, err = os.Stat(candidate); err == nil {
			python = candidate
			break
		}
	}
	if python == "" {
		t.Skip("repository Python environment required for live cross verification")
	}
	requests := []map[string]any{}
	expected := []map[string]any{}
	for _, caseValue := range playbackPreparedFixtures(t).Tokens {
		if caseValue.IssueClaims == nil {
			continue
		}
		token, err := playbackPreparedIssue([]byte(caseValue.Secret), caseValue.IssueClaims)
		if err != nil {
			t.Fatal(err)
		}
		requests = append(requests, map[string]any{"secret": caseValue.Secret, "token": token})
		expected = append(expected, map[string]any{"claims": caseValue.Claims})
	}
	raw, err := json.Marshal(requests)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, "-B", filepath.Join("integration", "playback_prepared_fixture.py"), "--verify-go")
	cmd.Env = append(os.Environ(), "PYTHONPATH="+root, "PYTHONDONTWRITEBYTECODE=1", "PYTHONIOENCODING=utf-8")
	cmd.Stdin = bytes.NewReader(raw)
	output, err := cmd.Output()
	if err != nil {
		t.Fatal("actual Python verifier failed", err)
	}
	var actual any
	if err = tracksDecode(output, &actual); err != nil {
		t.Fatal(err)
	}
	items, ok := actual.([]any)
	if !ok || len(items) != len(expected) {
		t.Fatal("actual Python verification response count differs")
	}
	for i, item := range items {
		t.Run(fmt.Sprint(i), func(t *testing.T) { playbackPreparedAssertJSON(t, item, expected[i]) })
	}
}
