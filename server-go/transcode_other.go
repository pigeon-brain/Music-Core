//go:build !linux && !windows

package main

import (
	"os"
	"os/exec"
	"time"
)

// There is deliberately no pathname fallback for an already checked handle.
// Other platforms keep the existing Python transport until an FD adapter exists.
func transcodeDirectory(string) (*os.File, error)           { return nil, os.ErrInvalid }
func transcodeOpen(*os.File, string, int) (*os.File, error) { return nil, os.ErrInvalid }
func transcodeUnlink(*os.File, string) error                { return os.ErrInvalid }
func transcodeEntries(*os.File) ([]os.DirEntry, error)      { return nil, os.ErrInvalid }
func transcodeFree(*os.File) (uint64, error)                { return 0, os.ErrInvalid }
func transcodeSource(*os.File) (*os.File, error)            { return nil, os.ErrInvalid }
func transcodeProcess(*exec.Cmd, *os.File)                  {}

const transcodeSupported = false
const transcodeInputSource = "/proc/self/fd/3"

func transcodeTouch(*os.File, time.Time) error { return os.ErrInvalid }
