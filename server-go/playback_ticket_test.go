package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"strconv"
	"testing"
)

//go:embed playback_ticket_fixture.json
var playbackTicketFixture []byte

type playbackTicketGolden struct {
	Cases []struct {
		Name, Endpoint                                   string
		Row, Assets, Body, Preferences, Response, Claims map[string]any
		RuntimeBefore                                    map[string]any `json:"runtime_before"`
		RuntimeAfter                                     map[string]any `json:"runtime_after"`
		QualityAfter                                     map[string]any `json:"quality_after"`
		Events                                           []map[string]any
		Now                                              float64
		Status                                           int
		PythonError                                      string `json:"python_error"`
	}
	Starts []struct {
		Name     string
		Start    float64
		Duration any
		Expected float64
		Status   int
		Error    string
	}
	Candidates []struct {
		Name     string
		Row      map[string]any
		Expected []map[string]any
	}
	Currents []struct {
		Name          string
		Row, Expected map[string]any
		Error         string
	}
	Resources []struct {
		Name            string
		Asset, Expected map[string]any
		PythonError     string `json:"python_error"`
	}
}

func playbackTicketFixtures(t *testing.T) playbackTicketGolden {
	t.Helper()
	var fixture playbackTicketGolden
	if err := tracksDecode(playbackTicketFixture, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}
func playbackTicketAssert(t *testing.T, actual, expected any) {
	t.Helper()
	got, err := json.Marshal(actual)
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(expected)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	if err = tracksDecode(got, &a); err != nil {
		t.Fatal(err)
	}
	if err = tracksDecode(want, &b); err != nil {
		t.Fatal(err)
	}
	if !playbackAutoDJEquivalent(a, b) {
		t.Fatalf("actual=%s\nexpected=%s", got, want)
	}
}
func TestPlaybackTicketStartPython(t *testing.T) {
	for _, c := range playbackTicketFixtures(t).Starts {
		t.Run(c.Name, func(t *testing.T) {
			actual, err := playbackTicketStart(c.Start, c.Duration)
			if c.Status != 0 {
				var httpErr *coreHTTPError
				if !errors.As(err, &httpErr) || httpErr.Status != c.Status || httpErr.Message != c.Error {
					t.Fatalf("error %v expected %d/%s", err, c.Status, c.Error)
				}
			} else if err != nil || actual != c.Expected {
				t.Fatalf("start %.17g duration %v actual %.17g/%v expected %.17g", c.Start, c.Duration, actual, err, c.Expected)
			}
		})
	}
}
func TestPlaybackTicketCandidatesPython(t *testing.T) {
	for _, c := range playbackTicketFixtures(t).Candidates {
		t.Run(c.Name, func(t *testing.T) {
			before := playbackClone(c.Row)
			actual, err := playbackTicketCandidates(c.Row)
			if err != nil {
				t.Fatal(err)
			}
			playbackTicketAssert(t, actual, c.Expected)
			if !reflect.DeepEqual(before, c.Row) {
				t.Fatal("mutated row")
			}
		})
	}
}
func TestPlaybackTicketCurrentEntryPython(t *testing.T) {
	for _, c := range playbackTicketFixtures(t).Currents {
		t.Run(c.Name, func(t *testing.T) {
			before := playbackClone(c.Row)
			actual, err := playbackCurrentEntry(c.Row)
			if c.Expected == nil {
				var httpErr *coreHTTPError
				if !errors.As(err, &httpErr) || httpErr.Status != 409 || httpErr.Message != c.Error {
					t.Fatalf("current %v expected 409/%s", err, c.Error)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				playbackTicketAssert(t, actual, c.Expected)
			}
			if !reflect.DeepEqual(before, c.Row) {
				t.Fatal("mutated row")
			}
		})
	}
}
func TestPlaybackTicketResourcePython(t *testing.T) {
	for i, c := range playbackTicketFixtures(t).Resources {
		t.Run(c.Name+"/"+strconv.Itoa(i), func(t *testing.T) {
			id := c.Asset["id"].(string)
			hash, _ := c.Asset["content_hash"].(string)
			asset := playbackStreamAsset{Asset: playbackAsset{ID: id}, Media: mediaAsset{Size: c.Asset["size"].(string)}, Hash: hash, HashIsNull: c.Asset["content_hash"] == nil}
			actual, err := playbackOfflineResource(asset)
			if c.PythonError != "" {
				if err == nil {
					t.Fatalf("accepted size %v rejected by actual Python %s", c.Asset["size"], c.PythonError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			playbackTicketAssert(t, actual, c.Expected)
		})
	}
}
func TestPlaybackTicketActualPythonClaims(t *testing.T) {
	s := &server{mediaSecret: []byte("synthetic-ticket-secret")}
	for _, c := range playbackTicketFixtures(t).Cases {
		t.Run(c.Name, func(t *testing.T) {
			if c.Status != 200 || c.Endpoint != "ticket" {
				return
			}
			parsed, err := url.Parse(c.Response["url"].(string))
			if err != nil {
				t.Fatal(err)
			}
			claims, err := s.decodeMediaTicket(parsed.Query().Get("ticket"), c.Claims["asset"].(string), c.Now)
			if err != nil {
				t.Fatal(err)
			}
			playbackTicketAssert(t, claims, c.Claims)
			if c.Response["playback_id"] != c.Row["playback_id"] || c.Response["entry_id"] != c.Row["current_entry_id"] {
				t.Fatal("actual endpoint lost current binding")
			}
		})
	}
}
func TestPlaybackTicketActualEndpointRuntimeBoundary(t *testing.T) {
	for _, c := range playbackTicketFixtures(t).Cases {
		switch c.Name {
		case "quality preserves existing stream":
			if c.Status != 200 {
				t.Fatal("actual quality failed")
			}
			playbackTicketAssert(t, c.RuntimeAfter["stream"], c.RuntimeBefore["stream"])
			if len(c.Events) != 0 {
				t.Fatal("quality resolved media")
			}
		case "quality hides stale playback stream":
			if c.QualityAfter["stream"] != nil || c.RuntimeAfter["stream"] == nil {
				t.Fatal("actual quality raw/public runtime semantics changed")
			}
		case "quality does not resolve unavailable current":
			if c.Status != 200 || len(c.Events) != 0 {
				t.Fatal("quality required physical current")
			}
		case "ticket rejects unavailable current":
			if c.Status != 409 || len(c.Events) != 1 || c.Events[0]["kind"] != "resolve_playable" {
				t.Fatal("ticket negotiation preceded current resolution")
			}
		case "next unavailable does not block current":
			if c.Status != 200 {
				t.Fatal("missing next interrupted current")
			}
		case "legacy original":
			if c.RuntimeAfter["stream"] != nil || c.RuntimeAfter["context"] != nil {
				t.Fatal("legacy ticket created quality runtime")
			}
		case "explicit conversion", "remembered conversion", "explicit original remembers stream":
			if c.Status != 200 || c.RuntimeAfter["stream"] == nil || c.RuntimeAfter["context"] == nil {
				t.Fatal("negotiated ticket did not remember stream")
			}
		}
	}
}
