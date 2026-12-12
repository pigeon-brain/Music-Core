//go:build linux

package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"syscall"

	"github.com/kimwoo666/Music-Core-Next/server-go/internal/metadatalib"
)

type linuxScanMetadataChannel struct{ control *net.UnixConn }

func (c linuxScanMetadataChannel) close() error { return c.control.Close() }

func (c linuxScanMetadataChannel) exchange(file *os.File, hint string) (scanMetadataResponse, error) {
	if n, _, err := c.control.WriteMsgUnix([]byte(hint), syscall.UnixRights(int(file.Fd())), nil); err != nil || n != len(hint) {
		return scanMetadataResponse{}, errScanMetadataWorker
	}
	var data [512]byte
	n, oob, flags, _, err := c.control.ReadMsgUnix(data[:], nil)
	if err != nil || n == 0 || oob != 0 || flags&(syscall.MSG_TRUNC|syscall.MSG_CTRUNC) != 0 {
		return scanMetadataResponse{}, errScanMetadataWorker
	}
	var response scanMetadataResponse
	if json.Unmarshal(data[:n], &response) != nil {
		return scanMetadataResponse{}, errScanMetadataWorker
	}
	return response, nil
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
	r.command, r.control = command, linuxScanMetadataChannel{control}
	return nil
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
	return scanMetadataProbeFile(engine, file, hint)
}
