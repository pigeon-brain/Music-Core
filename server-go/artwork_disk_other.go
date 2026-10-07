//go:build !linux && !windows

package main

import "os"

func artworkRename(*os.File, string, string) error { return os.ErrInvalid }
