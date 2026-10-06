//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kimwoo666/Music-Core/server-go/internal/metadatalib"
)

var errScanMetadataWorker = errors.New("local audio metadata worker failed")

type scanLocalMetadataRuntime struct {
	ctx        context.Context
	cancel     context.CancelFunc
	binary     string
	available  chan struct{}
	mu         sync.Mutex
	command    *exec.Cmd
	control    *net.UnixConn
	idle       *time.Timer
	generation uint64
	count      int
	once       sync.Once
}

type scanMetadataResponse struct {
	Status     string              `json:"status"`
	Properties scanLocalProperties `json:"properties"`
}

func newScanLocalMetadataRuntime(parent context.Context, binary string) *scanLocalMetadataRuntime {
	ctx, cancel := context.WithCancel(parent)
	r := &scanLocalMetadataRuntime{ctx: ctx, cancel: cancel, binary: binary, available: make(chan struct{}, 1)}
	r.available <- struct{}{}
	return r
}

func (r *scanLocalMetadataRuntime) close() {
	r.once.Do(func() { r.cancel(); r.mu.Lock(); defer r.mu.Unlock(); r.stop() })
}

func (r *scanLocalMetadataRuntime) stop() {
	if r.idle != nil {
		r.idle.Stop()
		r.idle = nil
	}
	if r.control != nil {
		r.control.Close()
		r.control = nil
	}
	if r.command != nil {
		if r.command.Cancel != nil {
			_ = r.command.Cancel()
		} else {
			_ = r.command.Process.Kill()
		}
		_ = r.command.Wait()
		r.command = nil
	}
	r.count = 0
}

func (r *scanLocalMetadataRuntime) start() error {
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return errScanMetadataWorker
	}
	parent, child := os.NewFile(uintptr(pair[0]), "metadata-parent"), os.NewFile(uintptr(pair[1]), "metadata-child")
	defer parent.Close()
	defer child.Close()
	connection, err := net.FileConn(parent)
	if err != nil {
		return errScanMetadataWorker
	}
	control, ok := connection.(*net.UnixConn)
	if !ok {
		connection.Close()
		return errScanMetadataWorker
	}
	command := exec.CommandContext(r.ctx, r.binary, "--metadata-worker")
	transcodeProcess(command, nil)
	command.ExtraFiles = []*os.File{child}
	command.Stderr = io.Discard
	if err = command.Start(); err != nil {
		control.Close()
		return errScanMetadataWorker
	}
	r.command, r.control = command, control
	return nil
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
		if n, _, err := control.WriteMsgUnix([]byte(hint), syscall.UnixRights(int(file.File.Fd())), nil); err != nil || n != len(hint) {
			done <- answer{err: errScanMetadataWorker}
			return
		}
		var data [512]byte
		n, oob, flags, _, err := control.ReadMsgUnix(data[:], nil)
		if err != nil || n == 0 || oob != 0 || flags&(syscall.MSG_TRUNC|syscall.MSG_CTRUNC) != 0 {
			done <- answer{err: errScanMetadataWorker}
			return
		}
		var response scanMetadataResponse
		if json.Unmarshal(data[:n], &response) != nil {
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

func runScanMetadataWorker() int {
	file := os.NewFile(3, "metadata-control")
	if file == nil {
		return 2
	}
	connection, err := net.FileConn(file)
	file.Close()
	if err != nil {
		return 2
	}
	control, ok := connection.(*net.UnixConn)
	if !ok {
		connection.Close()
		return 2
	}
	defer control.Close()
	engine, err := metadatalib.New(context.Background())
	if err != nil {
		return 2
	}
	defer engine.Close()
	for count := 0; count < 32; count++ {
		var data [64]byte
		ancillary := make([]byte, syscall.CmsgSpace(4))
		n, oob, flags, _, err := control.ReadMsgUnix(data[:], ancillary)
		if err != nil {
			return 0
		}
		messages, parseErr := syscall.ParseSocketControlMessage(ancillary[:oob])
		fds := []int{}
		for _, message := range messages {
			rights, e := syscall.ParseUnixRights(&message)
			if e != nil {
				parseErr = e
			} else {
				fds = append(fds, rights...)
			}
		}
		// Close every delivered FD even when a malformed frame is rejected.
		if parseErr != nil || flags&(syscall.MSG_TRUNC|syscall.MSG_CTRUNC) != 0 || n == 0 || len(fds) != 1 || !localScanAudioName(string(data[:n])) {
			for _, fd := range fds {
				syscall.Close(fd)
			}
			return 2
		}
		response := scanMetadataProbeFD(engine, fds[0], string(data[:n]))
		body, err := json.Marshal(response)
		if err != nil || len(body) > 512 {
			return 2
		}
		if n, _, err := control.WriteMsgUnix(body, nil, nil); err != nil || n != len(body) {
			return 0
		}
	}
	return 0
}

func scanMetadataProbeFD(engine *metadatalib.Engine, fd int, hint string) scanMetadataResponse {
	file := os.NewFile(uintptr(fd), "metadata-audio")
	defer file.Close()
	response := scanMetadataResponse{Status: "invalid"}
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFL, 0)
	if errno != 0 || flags&syscall.O_ACCMODE != syscall.O_RDONLY {
		return response
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return response
	}
	size, mtime := scanLocalStat(info)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	properties, err := engine.Probe(ctx, file, info.Size(), hint)
	if err == nil {
		err = checkOriginalFile(file, size, mtime)
	}
	if err == nil {
		return scanMetadataResponse{Status: "ok", Properties: properties}
	}
	if errors.Is(err, metadatalib.ErrBudget) {
		response.Status = "budget"
	}
	return response
}
