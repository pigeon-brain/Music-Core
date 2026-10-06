package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"testing"
)

//go:embed artist_evidence_fixture.json
var artistEvidenceFixture []byte

func TestArtistEvidenceActualPython(t *testing.T) {
	var cases []struct {
		Name, Operation string
		Args            []any
		Kwargs          map[string]any
		Expected        json.RawMessage
	}
	if e := tracksDecode(artistEvidenceFixture, &cases); e != nil {
		t.Fatal(e)
	}
	for n, c := range cases {
		t.Run(fmt.Sprintf("%03d/%s/%s", n, c.Name, c.Operation), func(t *testing.T) {
			arg := func(i int) any {
				if i < len(c.Args) {
					return c.Args[i]
				}
				return nil
			}
			named := func(i int, name string) any {
				if i < len(c.Args) {
					return c.Args[i]
				}
				return c.Kwargs[name]
			}
			var got any
			switch c.Operation {
			case "comparison_key":
				got = artistComparisonKey(arg(0))
			case "duration_matches":
				got = artistDurationMatches(arg(0), arg(1))
			case "source_ids":
				got = artistSourceIDs(artistMap(arg(0)), artistMap(named(1, "raw_tags")))
			case "artist_credit":
				role := "primary"
				if r := named(1, "role"); r != nil {
					role = artistString(r)
				}
				credits, people, e := artistExternalCredit(arg(0), role)
				var err any
				if e != "" {
					err = e
				}
				got = []any{credits, people, err}
			case "title_identity":
				got = artistTitleIdentity(arg(0), arg(1), arg(2))
			case "recording_proposal":
				got = artistRecordingProposal(artistMap(arg(0)), artistMap(arg(1)), artistMap(named(2, "raw_tags")))
			case "select_recording_proposal":
				got = artistSelectRecording(artistMap(arg(0)), artistArray(arg(1)), artistMap(named(2, "raw_tags")))
			case "release_proposals":
				got = artistReleaseProposals(artistArray(arg(0)), artistMap(arg(1)), tracksTruth(named(2, "explicit")), tracksTruth(named(3, "unordered")))
			case "select_release_proposals":
				got = artistSelectRelease(artistArray(arg(0)), artistArray(arg(1)), tracksTruth(named(2, "unordered")))
			case "release_consensus_proposals":
				got = artistReleaseConsensus(artistArray(arg(0)), artistArray(arg(1)), tracksTruth(named(2, "unordered")))
			case "selected_release_proposals":
				got = artistSelectedRelease(artistArray(arg(0)), artistMap(arg(1)))
			default:
				t.Fatal(c.Operation)
			}
			stateImportTestEqual(t, got, c.Expected)
		})
	}
}
