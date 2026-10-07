//go:build windows

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func windowsTestDirectory(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestWindowsNativeFiles(t *testing.T) {
	root := windowsTestDirectory(t)
	album := filepath.Join(root, "한글 日本 🎵")
	if err := os.Mkdir(album, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(album, "song.flac")
	if err := os.WriteFile(name, []byte("synthetic music"), 0600); err != nil {
		t.Fatal(err)
	}
	directory, identity, validate, err := standaloneRegistrationRoot(root, root)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	if err := validate(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	size, ns := scanLocalStat(info)
	relative := "한글 日本 🎵/song.flac"
	checkRead := func(t *testing.T, file *os.File, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil || string(data) != "synthetic music" {
			t.Fatal("incorrect original bytes", err)
		}
		if _, err := file.Write([]byte("changed")); err == nil {
			t.Fatal("original handle is writable")
		}
	}
	t.Run("readonly Unicode original", func(t *testing.T) {
		file, err := openOriginal(root, identity, relative, size, ns)
		checkRead(t, file, err)
	})
	t.Run("static files use pinned directory", func(t *testing.T) {
		file, err := standaloneOpenStatic(directory, relative)
		checkRead(t, file, err)
	})
	for _, tc := range []struct {
		name, path, id, size, ns string
		want                     error
	}{
		{"missing", "missing.flac", identity, size, ns, errOriginalUnavailable},
		{"escape", "../song.flac", identity, size, ns, errOriginalUnavailable},
		{"wrong root identity", relative, "changed", size, ns, errOriginalUnavailable},
		{"size changed", relative, identity, "1", ns, errOriginalChanged},
		{"mtime changed", relative, identity, size, "0", errOriginalChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, err := openOriginal(root, tc.id, tc.path, tc.size, tc.ns)
			if file != nil {
				file.Close()
				t.Fatal("unexpected file")
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
		})
	}
	t.Run("Python root identity", func(t *testing.T) {
		python := os.Getenv("MUSIC_GO_WINDOWS_PYTHON_TEST")
		if python == "" {
			t.Skip("set MUSIC_GO_WINDOWS_PYTHON_TEST for the actual Python oracle")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		output, err := exec.CommandContext(ctx, python, "-c", "import os,sys;s=os.stat(sys.argv[1]);print(f'{s.st_dev}:{s.st_ino}')", root).Output()
		if err != nil || strings.TrimSpace(string(output)) != identity {
			t.Fatalf("Python and Go root identity differ: Python=%s Go=%s err=%v", output, identity, err)
		}
	})
	for _, path := range []string{"song.flac:stream", "CON", "NUL.txt", "COM1.flac", `a\song.flac`, "song.flac.", "song.flac ", "../song.flac", "/song.flac", string([]byte{0xff})} {
		t.Run("reject ambiguous path "+path, func(t *testing.T) {
			file, err := standaloneOpenStatic(directory, path)
			if file != nil {
				file.Close()
				t.Fatal("unexpected file")
			}
			if err == nil {
				t.Fatal("unsafe Windows path was accepted")
			}
		})
	}
}

func TestWindowsNativeFilesRejectJunction(t *testing.T) {
	root, outside := windowsTestDirectory(t), windowsTestDirectory(t)
	if err := os.Mkdir(filepath.Join(outside, "child"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "song.flac"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "junction")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Junction creation needs no symlink privilege or Developer Mode. These
	// paths are generated solely by TempDir, never supplied by an API client.
	if output, err := exec.CommandContext(ctx, "cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
		t.Fatalf("could not create junction: %s %v", output, err)
	}
	t.Cleanup(func() { _ = os.Remove(link) })
	directory, _, _, err := standaloneRegistrationRoot(root, root)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	file, err := standaloneOpenStatic(directory, "junction/song.flac")
	if file != nil {
		file.Close()
		t.Fatal("junction traversal opened outside content")
	}
	if err == nil {
		t.Fatal("junction traversal was accepted")
	}
	if file, err := standaloneOpenDirectory(filepath.Join(link, "child")); err == nil {
		file.Close()
		t.Fatal("absolute directory traversal followed a junction")
	}
}

func TestWindowsNativeFilesRootReplacement(t *testing.T) {
	parent := windowsTestDirectory(t)
	root := filepath.Join(parent, "library")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("original directory"), 0600); err != nil {
		t.Fatal(err)
	}
	directory, identity, validate, err := standaloneRegistrationRoot(root, root)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	if err := os.Rename(root, filepath.Join(parent, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("replacement content"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := validate(); err == nil {
		t.Fatal("registration accepted a replaced root")
	}
	info, err := os.Stat(filepath.Join(root, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	size, ns := scanLocalStat(info)
	if file, err := openOriginal(root, identity, "index.html", size, ns); err == nil {
		file.Close()
		t.Fatal("original access accepted a replaced root")
	}
	file, err := standaloneOpenStatic(directory, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil || string(data) != "original directory" {
		t.Fatal("pinned directory was redirected", err)
	}
}
