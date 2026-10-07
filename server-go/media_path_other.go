//go:build !linux && !windows

package main

import "os"

func openOriginal(root, identity, relative, size, mtimeNS string) (*os.File, error) {
	return nil, errOriginalUnsupported
}
