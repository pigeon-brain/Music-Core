//go:build windows

package main

import (
	"context"
	"path/filepath"
)

// A Windows library already has a native drive/UNC root. This is information
// for the authorized location response, not a connection or credential lookup.
func propertyWindowsRoot(ctx context.Context, root string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return filepath.Abs(root)
}
