//go:build linux

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// One end-to-end corpus exercises the actual built CLI's FD worker, raw text,
// technical corrections and normalization together. No user library is read.
func TestLocalMetadataEndToEnd(t *testing.T) {
	directory, binary := os.Getenv("MUSIC_GO_LOCAL_METADATA_CORPUS"), os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if directory == "" || binary == "" {
		t.Skip("requires owned synthetic corpus and built Go CLI")
	}
	if !strings.HasPrefix(filepath.Base(directory), "local-metadata-corpus") {
		t.Fatal("owned synthetic corpus required")
	}
	var fixture struct {
		Cases []struct {
			Filename, Status, SHA256 string
			CorrectedRaw             map[string][]string `json:"corrected_raw"`
			ExpectedTags             map[string]any      `json:"corrected_tags"`
		}
	}
	manifest, err := os.ReadFile("local_metadata_fixture.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(manifest, &fixture); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	runtime := newScanLocalMetadataRuntime(ctx, binary)
	defer runtime.close()
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, c := range fixture.Cases {
		if c.Filename == "" {
			continue
		}
		t.Run(c.Filename, func(t *testing.T) {
			file, err := root.Open(filepath.FromSlash(c.Filename))
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			info, err := file.Stat()
			if err != nil || !info.Mode().IsRegular() {
				t.Fatal("synthetic regular file required")
			}
			hash := sha256.New()
			if _, err = io.Copy(hash, file); err != nil {
				t.Fatal(err)
			}
			if hex.EncodeToString(hash.Sum(nil)) != c.SHA256 {
				t.Fatal("corpus SHA mismatch")
			}
			if _, err = file.Seek(17, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			defer func() {
				position, err := file.Seek(0, io.SeekCurrent)
				if err != nil || position != 17 {
					t.Error("worker changed shared FD offset")
				}
				if _, err = file.Seek(0, io.SeekStart); err != nil {
					t.Error(err)
					return
				}
				hash.Reset()
				if _, err = io.Copy(hash, file); err != nil {
					t.Error(err)
					return
				}
				if hex.EncodeToString(hash.Sum(nil)) != c.SHA256 {
					t.Error("original modified")
				}
			}()
			size, mtime := scanLocalStat(info)
			tags, raw, err := runtime.extract(ctx, scanLocalFile{File: file, Size: size, MtimeNS: mtime, Relative: c.Filename}, filepath.Base(directory))
			if c.Status == "error" {
				if err == nil {
					t.Fatal("invalid file accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			actual, err := json.Marshal(tags)
			if err != nil {
				t.Fatal(err)
			}
			var decoded map[string]any
			if err = json.Unmarshal(actual, &decoded); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(decoded, c.ExpectedTags) {
				for key, want := range c.ExpectedTags {
					if !reflect.DeepEqual(decoded[key], want) {
						t.Errorf("normalized %s got=%v want=%v", key, decoded[key], want)
					}
				}
			}
			actual, err = json.Marshal(raw)
			if err != nil {
				t.Fatal(err)
			}
			wanted, _ := json.Marshal(c.CorrectedRaw)
			if string(actual) != string(wanted) {
				t.Error("original raw values differ")
			}
		})
	}
	// The worker runs across files, and closing its owner releases and waits for
	// the actual subprocess. This is the same lifecycle used by standalone.
	runtime.close()
	if runtime.command != nil || runtime.control != nil {
		t.Fatal("worker survived close")
	}
	if _, err := runtime.properties(context.Background(), scanLocalFile{}); err != context.Canceled {
		t.Fatalf("closed owner: %v", err)
	}
}
