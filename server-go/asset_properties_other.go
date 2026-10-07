//go:build !linux && !windows

package main

import "context"

func openPropertyFiles(context.Context, mediaAsset) (propertyFiles, error) {
	return nil, errOriginalUnsupported
}
func propertyWindowsRoot(context.Context, string) (string, error) { return "", nil }
