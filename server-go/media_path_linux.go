//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// openOriginal returns an owned, read-only file; the caller must close it.
// Go 1.27.1 src/os/root.go and root_unix.go were reviewed: os.Root follows
// in-root links, so a component-at-a-time O_NOFOLLOW walk adds the scanner's
// stricter rejection of ALL relative-path symlinks without a lstat/open race.
// As with os.Root, bind mounts and concurrent in-place writes are not a snapshot.
func openOriginal(root, identity, relative, size, mtimeNS string) (*os.File, error) {
	parts, err := originalPathParts(relative)
	if err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, errOriginalUnavailable
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil {
		return nil, errOriginalUnavailable
	}
	anchor, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, errOriginalUnavailable
	}
	defer anchor.Close()
	directory, err := anchor.Open(".")
	if err != nil {
		return nil, errOriginalUnavailable
	}
	defer directory.Close()
	info, err := directory.Stat()
	if err != nil || !info.IsDir() {
		return nil, errOriginalUnavailable
	}
	if err := checkOriginalRoot(root, canonical, identity, info); err != nil {
		return nil, err
	}
	file, err := openOriginalBeneath(directory, parts)
	if err != nil {
		return nil, errOriginalUnavailable
	}
	if err := checkOriginalFile(file, size, mtimeNS); err != nil {
		file.Close()
		return nil, err
	}
	// A renamed/replaced root or changed mount must not be accepted merely
	// because its old directory descriptor remains usable.
	if err := checkOriginalRoot(root, canonical, identity, info); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func checkOriginalRoot(root, canonical, identity string, opened os.FileInfo) error {
	current, err := filepath.EvalSymlinks(root)
	if err != nil {
		return errOriginalUnavailable
	}
	current, err = filepath.Abs(current)
	if err != nil || current != canonical {
		return errOriginalUnavailable
	}
	info, err := os.Stat(canonical)
	if err != nil || !os.SameFile(opened, info) {
		return errOriginalUnavailable
	}
	stat, ok := opened.Sys().(*syscall.Stat_t)
	if !ok {
		return errOriginalUnavailable
	}
	snapshot, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errOriginalUnavailable
	}
	actual, err := originalRootIdentity(canonical, string(snapshot), uint64(stat.Dev), stat.Ino)
	if err != nil || actual != identity {
		return errOriginalUnavailable
	}
	return nil
}

func openOriginalBeneath(directory *os.File, parts []string) (*os.File, error) {
	parent := directory
	defer func() {
		if parent != directory {
			parent.Close()
		}
	}()
	for i, part := range parts {
		flags := syscall.O_RDONLY | syscall.O_CLOEXEC | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
		if i < len(parts)-1 {
			flags |= syscall.O_DIRECTORY
		}
		var fd int
		var err error
		for {
			fd, err = syscall.Openat(int(parent.Fd()), part, flags, 0)
			if err != syscall.EINTR {
				break
			}
		}
		if err != nil {
			return nil, err
		}
		next := os.NewFile(uintptr(fd), part)
		if i == len(parts)-1 {
			return next, nil
		}
		if parent != directory {
			parent.Close()
		}
		parent = next
	}
	return nil, errOriginalUnavailable
}
