//go:build linux

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

func TestLinuxRootIdentityDistinguishesSameNamedVolumes(t *testing.T) {
	legacy := "the same mount source and root inode"
	first := linuxRootIdentityWithFSID(legacy, [2]int32{123, 456})
	if remounted := linuxRootIdentityWithFSID(legacy, [2]int32{123, 456}); remounted != first {
		t.Fatal("the same filesystem identity did not survive remount")
	}
	if replacement := linuxRootIdentityWithFSID(legacy, [2]int32{123, 457}); replacement == first {
		t.Fatal("the replacement filesystem matched the original")
	}
}

func TestLinuxLibraryDiagnosisOffersVerificationForLegacyRegistration(t *testing.T) {
	root, directory := scanIntegrationRoot(t)
	legacy := originalTestIdentity(t, directory)
	if legacy == root.identity {
		t.Skip("filesystem does not provide a protected registration identity")
	}
	if state, verify := libraryRootStatus(directory, legacy); state != "accessible" || !verify {
		t.Fatal("the original legacy registration should offer verification")
	}
	if state, verify := libraryRootStatus(directory, root.identity); state != "accessible" || verify {
		t.Fatal("the verified registration should not require verification")
	}
}

func originalTestIdentity(t *testing.T, root string) string {
	t.Helper()
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	st := info.Sys().(*syscall.Stat_t)
	snapshot, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	id, err := originalRootIdentity(root, string(snapshot), uint64(st.Dev), st.Ino)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestOpenOriginalLinux(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "album"), 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(root, "album", "song.flac")
	if err := os.WriteFile(name, []byte("original music"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	size, ns := strconv.FormatInt(info.Size(), 10), strconv.FormatInt(info.ModTime().UnixNano(), 10)
	id := originalTestIdentity(t, root)
	f, err := openOriginal(root, id, "album/song.flac", size, ns)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil || string(data) != "original music" {
		t.Fatalf("read: %q %v", data, err)
	}
	if _, err := f.Write([]byte("mutation")); err == nil {
		t.Fatal("file is writable")
	}
	for _, tc := range []struct {
		name, identity, relative, size, ns string
		want                               error
	}{
		{"missing", id, "missing", size, ns, errOriginalUnavailable},
		{"directory", id, "album", size, ns, errOriginalUnavailable},
		{"root mismatch", "changed", "album/song.flac", size, ns, errOriginalUnavailable},
		{"escape", id, "../song.flac", size, ns, errOriginalUnavailable},
		{"size changed", id, "album/song.flac", "1", ns, errOriginalChanged},
		{"ns changed", id, "album/song.flac", size, strconv.FormatInt(info.ModTime().UnixNano()+1, 10), errOriginalChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, err := openOriginal(root, tc.identity, tc.relative, tc.size, tc.ns)
			if file != nil {
				file.Close()
				t.Fatal("unexpected file")
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
		})
	}
}

func TestOpenOriginalRejectsSymlinksAndSpecialFiles(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "song"), []byte("same"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "song"), []byte("same"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "album"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "album", "song"), []byte("same"), 0600); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{"internal": "song", "external": filepath.Join(outside, "song"), "dirinternal": "album", "direxternal": outside, "dangling": "missing"}
	for name, dest := range links {
		if err := os.Symlink(dest, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(filepath.Join(root, "fifo"), 0600); err != nil {
		t.Fatal(err)
	}
	id := originalTestIdentity(t, root)
	for _, name := range []string{"internal", "external", "dirinternal/song", "direxternal/song", "dangling", "fifo"} {
		t.Run(name, func(t *testing.T) {
			f, err := openOriginal(root, id, name, "4", "0")
			if f != nil {
				f.Close()
				t.Fatal("unexpected file")
			}
			if !errors.Is(err, errOriginalUnavailable) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestOriginalRootReplacement(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "library")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	anchor, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer anchor.Close()
	info, err := anchor.Stat(".")
	if err != nil {
		t.Fatal(err)
	}
	id := originalTestIdentity(t, root)
	if err := checkOriginalRoot(root, root, id, info); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, filepath.Join(parent, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := checkOriginalRoot(root, root, id, info); !errors.Is(err, errOriginalUnavailable) {
		t.Fatalf("root replacement accepted: %v", err)
	}
}
