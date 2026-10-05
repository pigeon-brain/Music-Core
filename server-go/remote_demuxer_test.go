package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"testing"
)

//go:embed remote_demuxer_fixture.json
var remoteDemuxerFixture []byte

func TestRemoteDemuxerPythonFixtures(t *testing.T) {
	var data struct {
		Cases []struct {
			Name, Codec, Demuxer, Detail string
			Status                       int
		}
	}
	if err := json.Unmarshal(remoteDemuxerFixture, &data); err != nil || len(data.Cases) != 37 {
		t.Fatal("invalid demuxer fixture")
	}
	for _, c := range data.Cases {
		t.Run(c.Name, func(t *testing.T) {
			value, err := (&remoteMedia{codec: c.Codec}).demuxer()
			if c.Status == 200 {
				if err != nil || value != c.Demuxer {
					t.Fatal("Python demuxer mismatch")
				}
				return
			}
			var failure *coreHTTPError
			if value != "" || !errors.As(err, &failure) || failure.Status != c.Status || failure.Message != c.Detail {
				t.Fatal("Python demuxer failure mismatch")
			}
		})
	}
}
