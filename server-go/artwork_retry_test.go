package main

import (
	"context"
	"encoding/base64"
	"testing"
)

func TestArtworkRendererRetryBoundaries(t *testing.T) {
	var source, thumbnail, large []byte
	for _, example := range artworkRenderCases(t) {
		if example.Name == "progressive_jpeg" {
			source, _ = base64.StdEncoding.DecodeString(example.Data)
			thumbnail, _ = base64.StdEncoding.DecodeString(example.OutputWebP)
		}
		if example.Name == "jpeg_160MP_384" {
			large, _ = base64.StdEncoding.DecodeString(example.Data)
		}
	}
	if len(source) == 0 || len(large) == 0 || len(thumbnail) == 0 {
		t.Fatal("synthetic retry fixtures missing")
	}
	for _, test := range []struct {
		name    string
		data    []byte
		failure error
		calls   int
		output  bool
	}{
		{"decoder_retry_below_20MP", source, errArtworkDecode, 2, true},
		{"infrastructure_error_is_not_retried", source, errArtworkRender, 1, false},
		{"large_JPEG_cannot_retry_full_decode", large, errArtworkDecode, 1, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			output, _, err := artworkResizeUsing(context.Background(), test.data, 384, func(_ context.Context, _ context.CancelFunc, _ []byte, _ string, lowres, _, _, _ int, _ *artworkRenderCanvas) ([]byte, error) {
				calls++
				if calls == 1 {
					if lowres == 0 {
						t.Fatal("synthetic JPEG did not enter draft decoder")
					}
					return nil, test.failure
				}
				if lowres != 0 {
					t.Fatal("decoder retry did not disable lowres")
				}
				return thumbnail, nil
			})
			if calls != test.calls || (len(output) > 0) != test.output {
				t.Fatal("decoder retry changed bounds or output")
			}
			if test.failure == errArtworkRender && err != errArtworkRender {
				t.Fatal("infrastructure failure was hidden as missing artwork")
			}
			if test.failure == errArtworkDecode && err != nil {
				t.Fatal("bounded unreadable decoder result was not None", err)
			}
		})
	}
}
