//go:build !linux

package main

import "os"

func scanReconcileStat(root *scanLocalRoot, relative string) (os.FileInfo, error) {
	return nil, errOriginalUnsupported
}
