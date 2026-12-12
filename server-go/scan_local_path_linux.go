//go:build linux

package main

import (
	"fmt"
	"os"
	"strings"
	"syscall"
)

// O_PATH never invokes a special file for IO.
const localScanOPath = 0x200000

func localScanRootDirectory(canonical string) (*os.File, error) {
	anchor, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, err
	}
	defer anchor.Close()
	return anchor.Open(".")
}
func localScanDirectoryAt(parent *os.File, name string) (*os.File, error) {
	return localScanOpenAt(parent, name, syscall.O_RDONLY|syscall.O_DIRECTORY)
}
func localScanFileInfo(file *os.File) (os.FileInfo, error) { return file.Stat() }
func localScanSameFile(a, b os.FileInfo) bool              { return os.SameFile(a, b) }
func localScanLink(info os.FileInfo) bool                  { return info.Mode()&os.ModeSymlink != 0 }

func localScanVerifiedRootIdentity(root *scanLocalRoot) (string, error) {
	if strings.HasPrefix(root.identity, linuxProtectedRootPrefix) {
		return root.identity, nil
	}
	legacy, filesystem, err := linuxRootMountIdentity(root.canonical, root.info)
	if err != nil {
		return "", err
	}
	return protectLinuxRootIdentity(root.directory, legacy, filesystem)
}

func localScanOpenRegularAt(directory *os.File, name string, expected os.FileInfo) (*os.File, error) {
	// Pin the entry without invoking a FIFO/device driver, then reopen the
	// verified regular inode through procfs. O_NONBLOCK on a pathname open
	// alone would still invoke an arbitrary device driver after a swap.
	// /proc/self/fd is required; unavailable procfs aborts the scan. There is
	// deliberately no pathname-open fallback that could invoke a device.
	pinned, err := localScanOpenAt(directory, name, localScanOPath)
	if err != nil {
		return nil, err
	}
	defer pinned.Close()
	info, err := pinned.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, expected) {
		return nil, errOriginalUnavailable
	}
	file, err := os.OpenFile(fmt.Sprintf("/proc/self/fd/%d", pinned.Fd()), os.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(opened, info) {
		file.Close()
		return nil, errOriginalUnavailable
	}
	return file, nil
}

func localScanOpenAt(directory *os.File, name string, flags int) (*os.File, error) {
	for {
		fd, err := syscall.Openat(int(directory.Fd()), name, flags|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return nil, err
		}
		return os.NewFile(uintptr(fd), name), nil
	}
}

func localScanStatAt(directory *os.File, name string) (os.FileInfo, error) {
	file, err := localScanOpenAt(directory, name, localScanOPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.Stat()
}
