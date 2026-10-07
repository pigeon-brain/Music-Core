//go:build !linux && !windows

package main

import "os"

func standaloneOpenDirectory(string) (*os.File, error) { return nil, errOriginalUnsupported }
func standaloneRegistrationRoot(string, string) (*os.File, string, func() error, error) {
	return nil, "", nil, errOriginalUnsupported
}
func standaloneOpenStatic(*os.File, string) (*os.File, error) { return nil, errOriginalUnsupported }
