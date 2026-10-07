//go:build windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsScanRejectsJunctionAndReplacement(t *testing.T) {
	root, directory := scanIntegrationRoot(t)
	outside := windowsTestDirectory(t)
	transcodeWriteWAV(t, filepath.Join(outside, "outside.wav"))
	link := filepath.Join(directory, "junction")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, "cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
		t.Fatalf("junction setup: %s %v", output, err)
	}
	t.Cleanup(func() { _ = os.Remove(link) })
	if err := root.walk(ctx, func(scanLocalFile) error { t.Fatal("junction content reached scanner"); return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := scanReconcileStat(root, "junction/outside.wav"); err == nil {
		t.Fatal("reconciliation traversed junction")
	}
	album := filepath.Join(directory, "album")
	if err := os.Mkdir(album, 0700); err != nil {
		t.Fatal(err)
	}
	transcodeWriteWAV(t, filepath.Join(album, "song.wav"))
	err := root.walk(ctx, func(scanLocalFile) error {
		if err := os.Rename(album, filepath.Join(directory, "old")); err != nil {
			return err
		}
		return os.Mkdir(album, 0700)
	})
	if !errors.Is(err, errOriginalUnavailable) {
		t.Fatal("parent replacement was not rejected", err)
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if err := root.walk(canceled, func(scanLocalFile) error { t.Fatal("visited canceled scan"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// An owned test subprocess deliberately leaves both IPC pipes open without
// replying. This proves cancellation kills/waits a real blocked child.
func TestWindowsScanBlockedWorkerHelper(t *testing.T) {
	if os.Getenv("MUSIC_GO_TEST_BLOCKED_METADATA") == "1" {
		time.Sleep(30 * time.Second)
	}
}

func TestWindowsScanWorkerCancellationAndWriteRejection(t *testing.T) {
	root, directory := scanIntegrationRoot(t)
	name := filepath.Join(directory, "song.wav")
	transcodeWriteWAV(t, name)
	writable, err := os.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if file, err := windowsMetadataIndependentFile(writable); err == nil {
		file.Close()
		t.Fatal("metadata transfer accepted writable source")
	}
	writable.Close()
	worker := newScanLocalMetadataRuntime(context.Background(), "unused")
	defer worker.close()
	command := exec.Command(os.Args[0], "-test.run=^TestWindowsScanBlockedWorkerHelper$")
	command.Env = append(os.Environ(), "MUSIC_GO_TEST_BLOCKED_METADATA=1")
	input, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := command.StdoutPipe()
	if err != nil {
		input.Close()
		t.Fatal(err)
	}
	if err = command.Start(); err != nil {
		input.Close()
		output.Close()
		t.Fatal(err)
	}
	process, err := windows.OpenProcess(windows.PROCESS_DUP_HANDLE, false, uint32(command.Process.Pid))
	if err != nil {
		_ = command.Process.Kill()
		input.Close()
		output.Close()
		_ = command.Wait()
		t.Fatal(err)
	}
	worker.command = command
	worker.control = &windowsScanMetadataChannel{input, output, process}
	started := time.Now()
	err = root.walk(context.Background(), func(file scanLocalFile) error {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_, err := worker.properties(ctx, file)
		return err
	})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 5*time.Second {
		t.Fatal("blocked worker did not cancel promptly", err)
	}
	if command.ProcessState == nil || worker.command != nil || worker.control != nil {
		t.Fatal("canceled worker was not reaped")
	}
}
