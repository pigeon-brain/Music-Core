package main

import (
	"errors"
	"math"
	"testing"
)

func TestTrackLevelMultiplier(t *testing.T) {
	summary := func(value string) string {
		return "[Parsed_ebur128_0 @ 0xf00] Summary:\n\n  Integrated loudness:\n    I: " + value + " LUFS\n"
	}

	for _, tc := range []struct {
		name, log string
		want      float64
	}{
		{"attenuate", "junk I: -10.0 LUFS\n" + summary("-6.0"), math.Pow(10, -12.0/20)},
		{"no boost", summary("-25.4"), 1},
		{"silence", summary("-70.0"), 0},
		{"nonfinite", summary("-inf"), 0},
		{"partial", "frame I: -9.0 LUFS", 0},
		{"multiple", summary("-6.0") + summary("-7.0"), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := trackLevelMultiplier([]byte(tc.log))
			if tc.want == 0 {
				if got != 0 || !errors.Is(err, trackLevelUnmeasurable) {
					t.Fatalf("accepted invalid result: %v, %v", got, err)
				}
			} else if err != nil || math.Abs(got-tc.want) > .00001 {
				t.Fatalf("got %f %v, want %f", got, err, tc.want)
			}
		})
	}
}

func TestTrackLevelWarmLeavesRoomForPlayback(t *testing.T) {
	inProgress := mediaAsset{ID: "preparing"}
	cached := mediaAsset{ID: "cached"}
	other := mediaAsset{ID: "other"}
	runtime := trackLevelRuntime{
		flights: map[mediaAsset]*trackLevelFlight{inProgress: {done: make(chan struct{})}},
		cached:  map[mediaAsset]trackLevelMeasurement{cached: {multiplier: .4}},
	}
	if runtime.warm(other, "unused") {
		t.Fatal("background preparation used a slot reserved for playback")
	}
	if !runtime.warm(inProgress, "unused") || !runtime.warm(cached, "unused") {
		t.Fatal("existing measurements should not need another slot")
	}
	if len(runtime.flights) != 1 {
		t.Fatal("duplicate preparation started a separate worker")
	}
}
