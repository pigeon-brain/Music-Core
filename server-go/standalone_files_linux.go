//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Open every canonical directory component with O_NOFOLLOW, retaining the final
// descriptor. Neither a replaced ancestor nor a link can redirect file reads.
func standaloneOpenDirectory(absolute string) (*os.File, error) {
	absolute = filepath.Clean(absolute)
	if !filepath.IsAbs(absolute) {
		return nil, os.ErrInvalid
	}
	fd, err := syscall.Open("/", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	directory := os.NewFile(uintptr(fd), "/")
	for _, part := range strings.Split(strings.TrimPrefix(absolute, "/"), "/") {
		if part == "" {
			continue
		}
		next, err := localScanOpenAt(directory, part, syscall.O_RDONLY|syscall.O_DIRECTORY)
		directory.Close()
		if err != nil {
			return nil, err
		}
		directory = next
	}
	return directory, nil
}

func standaloneRegistrationRoot(requested, canonical string) (*os.File, string, func() error, error) {
	directory, err := standaloneOpenDirectory(canonical)
	if err != nil {
		return nil, "", nil, err
	}
	fail := func(err error) (*os.File, string, func() error, error) { directory.Close(); return nil, "", nil, err }
	info, err := directory.Stat()
	if err != nil || !info.IsDir() {
		return fail(errOriginalUnavailable)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fail(errOriginalUnavailable)
	}
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(err)
	}
	identity, err := originalRootIdentity(canonical, string(mounts), uint64(stat.Dev), stat.Ino)
	if err != nil {
		return fail(err)
	}
	validate := func() error { return checkOriginalRoot(requested, canonical, identity, info) }
	if err = validate(); err != nil {
		return fail(err)
	}
	return directory, identity, validate, nil
}

func standaloneOpenStatic(directory *os.File, relative string) (*os.File, error) {
	parts, err := originalPathParts(relative)
	if err != nil {
		return nil, err
	}
	file, err := openOriginalBeneath(directory, parts)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, os.ErrInvalid
	}
	return file, nil
}
