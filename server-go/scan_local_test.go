package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

// Exercise the disk staging/grouping boundary as one flow. PostgreSQL atomic
// publication, worker dispatch and real traversal are verified separately by
// the disposable standalone integration probe, rather than mocked SQL here.
func TestLocalScanDiskStageGroupingAndBudget(t *testing.T) {
	stage, err := newScanLocalStage()
	if err != nil {
		t.Fatal(err)
	}
	directory := stage.directory
	defer func() {
		stage.close()
		if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("spool was retained: %v", err)
		}
	}()
	tags := map[string]any{"album": "Ａlbum", "title": "Original"}
	nearest, err := scanLocalGroup("outer/Album/Disc 1/track.flac", tags)
	if err != nil {
		t.Fatal(err)
	}
	flat, _ := scanLocalGroup("outer/Album/track.flac", tags)
	other, _ := scanLocalGroup("other/Album/track.flac", tags)
	differentRaw, _ := scanLocalGroup("outer/Album/track.flac", map[string]any{"album": "Album"})
	if nearest != flat || nearest == other || nearest == differentRaw {
		t.Fatal("named album ancestry/raw album scoping changed")
	}
	item := scanLocalStaged{Relative: "outer/Album/Disc 1/track.flac", Size: "1234", Mtime: "1234567890123456789", Digest: strings.Repeat("a", 64), Group: nearest, Tags: tags, Raw: map[string]any{"ARTIST": []string{"One", "Two"}}}
	if err = stage.add(item); err != nil {
		t.Fatal(err)
	}
	// Changes to caller-owned maps after staging must not rewrite the spool.
	tags["title"] = "Changed"
	if err = stage.writer.Flush(); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(io.NewSectionReader(stage.file, 0, stage.bytes))
	decoder.UseNumber()
	var decoded scanLocalStaged
	if err = decoder.Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Tags["title"] != "Original" || decoded.Mtime != item.Mtime || decoded.Group != nearest || decoded.Raw["ARTIST"].([]any)[1] != "Two" || stage.count != 1 {
		t.Fatal("staging changed original metadata/identity")
	}
	if err = decoder.Decode(&decoded); !errors.Is(err, io.EOF) {
		t.Fatal("unexpected second staged row")
	}
	bytesBefore, countBefore := stage.bytes, stage.count
	stage.bytes = 512 << 20
	if err = stage.add(item); err == nil || stage.count != countBefore {
		t.Fatal("spool budget allowed partial staged success")
	}
	stage.bytes = bytesBefore
}
