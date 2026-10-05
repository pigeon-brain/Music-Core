//go:build !linux

package main

import (
	"context"
	"testing"
)

func testPlaybackStreamStorage(t *testing.T, s *server, ctx context.Context, authorization, sessionID, assetID, tokenID string, read func() map[string]any, identity func() string) {
	t.Helper()
	t.Log("prepared original stream integration requires Linux's verified file access")
}
