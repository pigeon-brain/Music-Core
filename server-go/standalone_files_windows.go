//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func standaloneOpenDirectory(absolute string) (*os.File, error) {
	absolute = filepath.Clean(absolute)
	if !filepath.IsAbs(absolute) || strings.HasPrefix(absolute, `\\?\`) || strings.HasPrefix(absolute, `\\.\`) {
		return nil, os.ErrInvalid
	}
	volume := filepath.VolumeName(absolute)
	if volume == "" {
		return nil, os.ErrInvalid
	}
	anchor := volume + `\`
	name, err := windows.UTF16PtrFromString(anchor)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.FILE_GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	directory := os.NewFile(uintptr(handle), anchor)
	if err = windowsCheckHandle(directory, true); err != nil {
		directory.Close()
		return nil, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(absolute[len(volume):], `\`), `\`) {
		if part == "" {
			continue
		}
		next, err := windowsOpenRelative(directory, part, true)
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
	if err != nil {
		return fail(err)
	}
	identity, err := windowsRootIdentity(directory)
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
	return openOriginalBeneath(directory, parts)
}
