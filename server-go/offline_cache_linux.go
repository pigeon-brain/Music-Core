//go:build linux

package main

import (
	"os"
	"syscall"
)

func offlineRename(directory *os.File, from, to string) error {
	return syscall.Renameat(int(directory.Fd()), from, int(directory.Fd()), to)
}

func offlinePublishSync(directory, _ *os.File) error { return directory.Sync() }
