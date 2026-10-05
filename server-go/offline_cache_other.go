//go:build !linux

package main

import "os"

func offlineRename(*os.File, string, string) error { return os.ErrInvalid }
