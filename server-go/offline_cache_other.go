//go:build !linux && !windows

package main

import "os"

func offlineRename(*os.File, string, string) error { return os.ErrInvalid }

func offlinePublishSync(*os.File, *os.File) error { return os.ErrInvalid }
