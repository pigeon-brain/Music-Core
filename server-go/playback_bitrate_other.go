//go:build !linux && !windows

package main

import (
	"context"
	"os"
)

func playbackProbeBitrate(ctx context.Context, file *os.File) (float64, error) {
	return 0, errOriginalUnsupported
}
