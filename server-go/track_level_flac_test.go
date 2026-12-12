package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestTrackLevelFLACCoverage(t *testing.T) {
	h := make([]byte, 42)
	copy(h, "fLaC")
	h[7] = 34
	binary.BigEndian.PutUint64(h[18:26], uint64(44100)<<44|uint64(2)<<41|uint64(15)<<36|11505807)
	path := filepath.Join(t.TempDir(), "synthetic.flac")
	if err := os.WriteFile(path, h, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	c, ok := trackLevelFLACCoverage(f)
	if !ok {
		t.Fatal("valid STREAMINFO rejected")
	}
	for _, test := range []struct {
		missing uint64
		good    bool
	}{{0, true}, {142, true}, {1545, true}, {2206, false}, {6000, false}} {
		c.decoded = (c.expected - test.missing) * 2
		if c.complete() != test.good {
			t.Fatalf("loss %d accepted=%v", test.missing, c.complete())
		}
	}
	c.expected = 44100
	c.decoded = (44100 - 30) * 2
	if c.complete() {
		t.Fatal("short-track percentage loss accepted")
	}
	c.expected = 0
	if c.complete() {
		t.Fatal("unknown sample count accepted")
	}
}
