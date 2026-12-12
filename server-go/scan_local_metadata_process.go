//go:build linux || windows

package main

import (
	"context"
	"os"
	"os/exec"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/kimwoo666/Music-Core-Next/server-go/internal/metadatalib"
)

// One owner serializes requests and kills/waits its child on cancellation,
// malformed replies, 32 requests, 5 seconds idle, or explicit close.
type scanMetadataChannel interface {
	exchange(*os.File, string) (scanMetadataResponse, error)
	close() error
}

type scanLocalMetadataRuntime struct {
	ctx        context.Context
	cancel     context.CancelFunc
	binary     string
	available  chan struct{}
	mu         sync.Mutex
	command    *exec.Cmd
	control    scanMetadataChannel
	idle       *time.Timer
	generation uint64
	count      int
	once       sync.Once
}

func newScanLocalMetadataRuntime(parent context.Context, binary string) *scanLocalMetadataRuntime {
	ctx, cancel := context.WithCancel(parent)
	r := &scanLocalMetadataRuntime{ctx: ctx, cancel: cancel, binary: binary, available: make(chan struct{}, 1)}
	r.available <- struct{}{}
	return r
}

func (r *scanLocalMetadataRuntime) fork(ctx context.Context) *scanLocalMetadataRuntime {
	return newScanLocalMetadataRuntime(ctx, r.binary)
}

func (r *scanLocalMetadataRuntime) close() {
	r.once.Do(func() { r.cancel(); r.mu.Lock(); defer r.mu.Unlock(); r.stop() })
}

func (r *scanLocalMetadataRuntime) stop() {
	if r.idle != nil {
		r.idle.Stop()
		r.idle = nil
	}
	if r.command != nil {
		if r.command.Cancel != nil {
			_ = r.command.Cancel()
		} else {
			_ = r.command.Process.Kill()
		}
	}
	if r.control != nil {
		_ = r.control.close()
		r.control = nil
	}
	if r.command != nil {
		_ = r.command.Wait()
		r.command = nil
	}
	r.count = 0
}

func (r *scanLocalMetadataRuntime) scheduleIdle() {
	if r.command == nil {
		return
	}
	generation := r.generation
	r.idle = time.AfterFunc(5*time.Second, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.generation == generation {
			r.stop()
		}
	})
}

func (r *scanLocalMetadataRuntime) properties(parent context.Context, file scanLocalFile) (scanLocalProperties, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	stopOwner := context.AfterFunc(r.ctx, cancel)
	defer stopOwner()
	if r.ctx.Err() != nil {
		return scanLocalProperties{}, context.Canceled
	}
	select {
	case <-ctx.Done():
		return scanLocalProperties{}, ctx.Err()
	case <-r.available:
	}
	defer func() { r.available <- struct{}{} }()
	r.mu.Lock()
	defer r.mu.Unlock()
	defer r.scheduleIdle()
	r.generation++
	if r.idle != nil {
		r.idle.Stop()
		r.idle = nil
	}
	if err := ctx.Err(); err != nil {
		return scanLocalProperties{}, err
	}
	if r.ctx.Err() != nil {
		return scanLocalProperties{}, context.Canceled
	}
	if err := checkOriginalFile(file.File, file.Size, file.MtimeNS); err != nil {
		return scanLocalProperties{}, err
	}
	hint := "audio" + strings.ToLower(path.Ext(file.Relative))
	if !localScanAudioName(hint) {
		return scanLocalProperties{}, errScanMetadataWorker
	}
	if r.command == nil {
		if err := r.start(); err != nil {
			return scanLocalProperties{}, err
		}
	}
	control := r.control
	type answer struct {
		value scanLocalProperties
		err   error
	}
	done := make(chan answer, 1)
	go func() {
		response, err := control.exchange(file.File, hint)
		if err != nil {
			done <- answer{err: errScanMetadataWorker}
			return
		}
		var resultError error
		switch response.Status {
		case "ok":
			if response.Properties.Channels <= 0 || response.Properties.SampleRate <= 0 || response.Properties.DurationMS < 0 {
				resultError = errScanMetadataWorker
			}
		case "invalid":
			resultError = metadatalib.ErrInvalid
		case "budget":
			resultError = metadatalib.ErrBudget
		default:
			resultError = errScanMetadataWorker
		}
		done <- answer{response.Properties, resultError}
	}()
	var result answer
	select {
	case <-ctx.Done():
		r.stop()
		<-done
		return scanLocalProperties{}, ctx.Err()
	case result = <-done:
	}
	if ctx.Err() != nil {
		r.stop()
		return scanLocalProperties{}, ctx.Err()
	}
	if r.ctx.Err() != nil {
		r.stop()
		return scanLocalProperties{}, context.Canceled
	}
	if result.err != nil {
		r.stop()
		return scanLocalProperties{}, result.err
	}
	if err := checkOriginalFile(file.File, file.Size, file.MtimeNS); err != nil {
		r.stop()
		return scanLocalProperties{}, err
	}
	r.count++
	if r.count >= 32 {
		r.stop()
	}
	return result.value, nil
}
