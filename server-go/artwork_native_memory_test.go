package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type artworkProbeMemory struct{ RSSKiB, USSKiB int64 }

func artworkProbeProcessMemory(pid int) (artworkProbeMemory, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/smaps_rollup", pid))
	if err != nil {
		return artworkProbeMemory{}, err
	}
	var result artworkProbeMemory
	for line := range strings.SplitSeq(string(data), "\n") {
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		value, _ := strconv.ParseInt(parts[1], 10, 64)
		switch parts[0] {
		case "Rss:":
			result.RSSKiB = value
		case "Private_Clean:", "Private_Dirty:", "Private_Hugetlb:":
			result.USSKiB += value
		}
	}
	return result, nil
}

// An opt-in synthetic decoder measurement, not an operating server or player
// memory gate. RSS sums shared pages; USS sums only each process's private pages.
func TestArtworkNativeMemoryMeasurement(t *testing.T) {
	path := os.Getenv("MUSIC_GO_ARTWORK_NATIVE_MEMORY")
	binary := os.Getenv("MUSIC_GO_ARTWORK_NATIVE_WORKER")
	if path == "" || binary == "" {
		t.Skip("requires explicit isolated memory measurement destination")
	}
	var data []byte
	for _, example := range artworkRenderCases(t) {
		if example.Name == "jpeg_160MP_960" {
			data, _ = base64.StdEncoding.DecodeString(example.Data)
			break
		}
	}
	if len(data) == 0 {
		t.Fatal("synthetic 160MP JPEG missing")
	}
	r := newArtworkNativeRenderer(binary)
	defer r.close()
	for range 2 {
		if _, _, err := r.resize(context.Background(), data, 960); err != nil {
			t.Fatal(err)
		}
	}
	pids := []int{}
	for _, w := range r.workers {
		w.mu.Lock()
		if w.command != nil {
			pids = append(pids, w.command.Process.Pid)
		}
		w.mu.Unlock()
	}
	if len(pids) != 2 {
		t.Fatal("memory probe did not start exactly two workers")
	}
	workerPeak, parentPeak := artworkProbeMemory{}, artworkProbeMemory{}
	samples := 0
	sample := func() {
		var total artworkProbeMemory
		for _, pid := range pids {
			value, err := artworkProbeProcessMemory(pid)
			if err != nil {
				t.Error("worker memory unavailable")
				return
			}
			total.RSSKiB += value.RSSKiB
			total.USSKiB += value.USSKiB
		}
		parent, err := artworkProbeProcessMemory(os.Getpid())
		if err != nil {
			t.Error("probe process memory unavailable")
			return
		}
		workerPeak.RSSKiB = max(workerPeak.RSSKiB, total.RSSKiB)
		workerPeak.USSKiB = max(workerPeak.USSKiB, total.USSKiB)
		parentPeak.RSSKiB = max(parentPeak.RSSKiB, parent.RSSKiB)
		parentPeak.USSKiB = max(parentPeak.USSKiB, parent.USSKiB)
		samples++
	}
	sample()
	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		for range 24 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _, err := r.resize(context.Background(), data, 960)
				if err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		close(done)
	}()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for running := true; running; {
		select {
		case <-ticker.C:
			sample()
		case <-done:
			running = false
		}
	}
	sample()
	r.close()
	for _, pid := range pids {
		if _, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); !os.IsNotExist(err) {
			t.Fatal("closed native worker not reaped")
		}
	}
	raw, err := json.Marshal(map[string]any{"scope": "two native workers; synthetic 160MP JPEG to 960; 24 calls; sampled maxima, not exact peaks", "sample_interval_ms": 20, "samples": samples, "workers": workerPeak, "test_process": parentPeak, "closed_workers_reaped": true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}
