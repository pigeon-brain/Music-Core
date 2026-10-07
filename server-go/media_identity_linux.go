//go:build linux

package main

import (
	"errors"
	"os"
	"syscall"
)

func metadataFileInfo(file *os.File) (os.FileInfo, error) { return file.Stat() }

func artworkFileIdentity(info os.FileInfo) []any {
	identity := []any{info.Size(), info.ModTime().UnixNano(), uint32(info.Mode())}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		identity = append(identity, stat.Dev, stat.Ino, stat.Ctim.Sec, stat.Ctim.Nsec)
	}
	return identity
}

func metadataCandidateIgnored(err error) bool {
	return errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ENXIO)
}
