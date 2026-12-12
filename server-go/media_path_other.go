//go:build !linux && !windows

package main

import "os"

func checkOriginalRootWithDirectory(string, string, string, os.FileInfo, *os.File) error {
	return errOriginalUnsupported
}

func openOriginal(root, identity, relative, size, mtimeNS string) (*os.File, error) {
	return nil, errOriginalUnsupported
}
