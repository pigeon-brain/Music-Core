package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestLocalScanHashDescriptor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic.flac")
	data := make([]byte, 200000)
	for i := range data {
		data[i] = byte(i % 251)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	size, mtime := scanLocalStat(info)
	entry := scanLocalFile{Relative: "synthetic.flac", Size: size, MtimeNS: mtime, File: f}
	if _, err = f.Seek(47, 0); err != nil {
		t.Fatal(err)
	}
	got, err := hashLocalScanFile(context.Background(), entry)
	want := sha256.Sum256(data)
	if err != nil || got != hex.EncodeToString(want[:]) {
		t.Fatal("descriptor SHA-256 differs")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if value, err := hashLocalScanFile(ctx, entry); value != "" || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled hash returned a digest")
	}
	entry.Size = "1"
	if value, err := hashLocalScanFile(context.Background(), entry); value != "" || err == nil {
		t.Fatal("stale file stat returned digest")
	}
	entry.Size = strconv.FormatInt(info.Size(), 10)
	entry.MtimeNS = "0"
	if value, err := hashLocalScanFile(context.Background(), entry); value != "" || err == nil {
		t.Fatal("stale mtime returned digest")
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if value, err := hashLocalScanFile(context.Background(), entry); value != "" || err == nil {
		t.Fatal("closed descriptor returned digest")
	}
}
