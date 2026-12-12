//go:build linux

package main

import (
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
	legacy, filesystem, err := linuxRootMountIdentity(canonical, info)
	if err != nil {
		return fail(err)
	}
	identity, err := protectLinuxRootIdentity(directory, legacy, filesystem)
	if err != nil {
		return fail(err)
	}
	validate := func() error { return checkOriginalRootWithDirectory(requested, canonical, identity, info, directory) }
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
