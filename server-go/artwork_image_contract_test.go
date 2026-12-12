package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"testing"
)

//go:embed artwork_image_fixture.json.gz
var artworkImageFixture []byte

func TestArtworkOriginalActualPillow(t *testing.T) {
	reader, err := gzip.NewReader(bytes.NewReader(artworkImageFixture))
	if err != nil {
		t.Fatal("invalid compressed actual Pillow fixture")
	}
	defer reader.Close()
	const limit = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || len(raw) > limit {
		t.Fatal("actual Pillow fixture exceeds decode limit or is corrupt")
	}
	var fixture struct {
		Headers []struct {
			Name, Data, SHA256 string
			Bytes, Status      int
			AppendBytes        int     `json:"append_bytes"`
			ImageType          *string `json:"image_type"`
			Message            string
			PixelDecodes       int    `json:"pixel_decodes"`
			PythonError        string `json:"python_error"`
		} `json:"headers"`
	}
	if tracksDecode(raw, &fixture) != nil {
		t.Fatal("invalid actual Pillow fixture JSON")
	}
	for _, test := range fixture.Headers {
		t.Run(test.Name, func(t *testing.T) {
			data, err := base64.StdEncoding.DecodeString(test.Data)
			if err != nil || test.AppendBytes < 0 || test.AppendBytes > 32<<20+1 {
				t.Fatal("invalid synthetic artwork recipe")
			}
			data = append(data, make([]byte, test.AppendBytes)...)
			before := sha256.Sum256(data)
			if len(data) != test.Bytes || hex.EncodeToString(before[:]) != test.SHA256 || test.PixelDecodes != 0 {
				t.Fatal("synthetic source bytes or Python header-only oracle differ")
			}
			mime := ""
			if test.ImageType != nil {
				mime = *test.ImageType
			}
			if artworkImageType(data) != mime {
				t.Error("magic MIME differs from actual Python image_type")
			}
			err = validateOriginalArtwork(data)
			// The legacy Pillow oracle predates the opt-in larger baseline profile.
			if test.Name == "jpeg_dimension_5000x4001" {
				if _, supported := artworkJPEGProcessLimit(); supported == nil {
					test.Status = 200
				} else {
					var failure *coreHTTPError
					if !errors.As(err, &failure) || failure.Status != 415 && failure.Status != 503 {
						t.Fatalf("unbounded or missing decoder must reject the larger profile: %v", err)
					}
					return
				}
			}
			if test.PythonError != "" {
				if err == nil {
					t.Error("malformed original accepted despite actual Python exception")
				}
			} else if test.Status == 200 {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				var failure *coreHTTPError
				if !errors.As(err, &failure) || failure.Status != test.Status || failure.Message != test.Message {
					t.Errorf("original failure differs from actual Pillow: %v", err)
				}
			}
			if after := sha256.Sum256(data); after != before {
				t.Error("header validator changed original bytes")
			}
		})
	}
}
