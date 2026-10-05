//go:build linux

package main

import (
	"os"
	"syscall"
)

func artworkRename(directory *os.File, from, to string) error {
	return syscall.Renameat(int(directory.Fd()), from, int(directory.Fd()), to)
}
