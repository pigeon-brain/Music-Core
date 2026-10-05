//go:build !linux

package main

import "context"

func lyricsLocal(ctx context.Context, asset mediaAsset, offline bool) (map[string]any, error) {
	return nil, errOriginalUnsupported
}
