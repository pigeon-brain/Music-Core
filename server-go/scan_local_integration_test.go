//go:build linux || windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func scanIntegrationRoot(t *testing.T) (*scanLocalRoot, string) {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file, identity, validate, err := standaloneRegistrationRoot(directory, directory)
	if err != nil {
		t.Fatal(err)
	}
	if err = validate(); err != nil {
		file.Close()
		t.Fatal(err)
	}
	file.Close()
	root, err := openLocalScanRoot(directory, identity)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(root.close)
	return root, directory
}

// The same actual CLI worker is exercised on Linux and Windows. No production
// music, PostgreSQL database, token or host configuration is touched.
func TestLocalScanMetadataIntegration(t *testing.T) {
	binary := os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if binary == "" {
		t.Skip("requires the actual built Go CLI worker")
	}
	root, directory := scanIntegrationRoot(t)
	names := []string{"a.WAV", "z.wav", "한글 日本 🎵/song.wav"}
	if err := os.Mkdir(filepath.Join(directory, "한글 日本 🎵"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		transcodeWriteWAV(t, filepath.Join(directory, filepath.FromSlash(name)))
	}
	if err := os.WriteFile(filepath.Join(directory, "ignored.txt"), []byte("not music"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	worker := newScanLocalMetadataRuntime(ctx, binary)
	defer worker.close()
	var hashes []string
	for round := 0; round < 2; round++ {
		var seen []string
		err := root.walk(ctx, func(file scanLocalFile) error {
			seen = append(seen, file.Relative)
			if _, err := file.File.Write([]byte("changed")); err == nil {
				return errors.New("scanner supplied a writable handle")
			}
			if _, err := file.File.Seek(17, io.SeekStart); err != nil {
				return err
			}
			tags, raw, err := worker.extract(ctx, file, "synthetic")
			if err != nil {
				return err
			}
			if position, err := file.File.Seek(0, io.SeekCurrent); err != nil || position != 17 {
				return errors.New("metadata worker changed scanner file position")
			}
			if tags["sample_rate"] != 44100 || tags["channels"] != 2 || tags["bit_depth"] != 16 || tags["duration"] != float64(2) || len(raw) != 0 {
				t.Fatalf("incorrect WAV metadata: %v %v", tags, raw)
			}
			digest, err := hashLocalScanFile(ctx, file)
			if err != nil {
				return err
			}
			content, err := os.ReadFile(filepath.Join(directory, filepath.FromSlash(file.Relative)))
			if err != nil {
				return err
			}
			want := sha256.Sum256(content)
			if digest != hex.EncodeToString(want[:]) {
				return errors.New("descriptor hash differs from original")
			}
			if round == 0 {
				hashes = append(hashes, digest)
			} else if digest != hashes[len(seen)-1] {
				return errors.New("metadata extraction changed original bytes")
			}
			info, err := scanReconcileStat(root, file.Relative)
			if err != nil {
				return err
			}
			size, mtime := scanLocalStat(info)
			if size != file.Size || mtime != file.MtimeNS {
				return errors.New("reconciliation lost the scanned file version")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(seen, names) {
			t.Fatalf("walk order/count changed: %v", seen)
		}
	}
	if worker.command == nil || worker.count != 6 {
		t.Fatal("actual worker was not reused across scans")
	}
	// Crossing the worker budget must reap the old child and start a fresh one.
	err := root.walk(ctx, func(file scanLocalFile) error {
		if file.Relative != names[0] {
			return nil
		}
		first := worker.command
		for i := 0; i < 27; i++ {
			if _, err := worker.properties(ctx, file); err != nil {
				return err
			}
		}
		if first.ProcessState == nil || worker.command == nil || worker.command == first || worker.count != 1 {
			return errors.New("32-request worker retirement did not reap/restart")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	last := worker.command
	worker.close()
	if worker.command != nil || worker.control != nil || last.ProcessState == nil {
		t.Fatal("worker survived owner close")
	}
	if _, err := worker.properties(context.Background(), scanLocalFile{}); !errors.Is(err, context.Canceled) {
		t.Fatal("closed owner accepted a request", err)
	}
	old := filepath.Join(directory, "z.wav")
	if err := os.Rename(old, filepath.Join(directory, "moved.wav")); err != nil {
		t.Fatal(err)
	}
	if _, err := scanReconcileStat(root, "z.wav"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing path was accepted", err)
	}
	if _, err := scanReconcileStat(root, "moved.wav"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../outside.wav", "./a.WAV", "/a.WAV", "", ".."} {
		if _, err := scanReconcileStat(root, name); err == nil {
			t.Fatal("reconciliation accepted an invalid path")
		}
	}
}
