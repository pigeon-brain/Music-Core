//go:build !linux && !windows

package main

import "os"

func scanReconcileStat(root *scanLocalRoot, relative string) (os.FileInfo, error) {
	return nil, errOriginalUnsupported
}
