//go:build windows

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"unsafe"

	"github.com/kimwoo666/Music-Core-Next/server-go/internal/metadatalib"
	"golang.org/x/sys/windows"
)

var scanMetadataReOpenFile = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReOpenFile")

type windowsScanMetadataChannel struct {
	input   io.WriteCloser
	output  io.ReadCloser
	process windows.Handle
}

type windowsScanMetadataRequest struct {
	Handle uint64 `json:"handle"`
	Hint   string `json:"hint"`
}

func (c *windowsScanMetadataChannel) close() error {
	_ = c.input.Close()
	_ = c.output.Close()
	return windows.CloseHandle(c.process)
}

func (r *scanLocalMetadataRuntime) start() error {
	command := exec.CommandContext(r.ctx, r.binary, "--metadata-worker")
	command.Stderr = io.Discard
	input, err := command.StdinPipe()
	if err != nil {
		return errScanMetadataWorker
	}
	output, err := command.StdoutPipe()
	if err != nil {
		input.Close()
		return errScanMetadataWorker
	}
	if err = command.Start(); err != nil {
		input.Close()
		output.Close()
		return errScanMetadataWorker
	}
	// Open only the child that this runtime just created, never another process.
	process, err := windows.OpenProcess(windows.PROCESS_DUP_HANDLE, false, uint32(command.Process.Pid))
	if err != nil {
		_ = command.Process.Kill()
		input.Close()
		output.Close()
		_ = command.Wait()
		return errScanMetadataWorker
	}
	r.command = command
	r.control = &windowsScanMetadataChannel{input, output, process}
	return nil
}

// NtQueryInformationFile(FileAccessInformation=8) reports granted rights.
// Reject writable/delete/ownership handles before any content reaches WASM.
func windowsMetadataReadOnly(file *os.File) bool {
	if file == nil || windowsCheckHandle(file, false) != nil {
		return false
	}
	var access uint32
	err := windows.NtQueryInformationFile(windows.Handle(file.Fd()), &windows.IO_STATUS_BLOCK{},
		(*byte)(unsafe.Pointer(&access)), uint32(unsafe.Sizeof(access)), 8)
	write := uint32(windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA |
		windows.FILE_WRITE_ATTRIBUTES | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER)
	return err == nil && access&windows.FILE_READ_DATA != 0 && access&write == 0
}

// DuplicateHandle shares the kernel file offset. ReOpenFile creates a separate
// read-only description of the same pinned object first, without a path lookup.
// Go's synchronous Windows ReaderAt may seek internally; it cannot then move
// the scanner's offset, even when the child reads concurrently.
func windowsMetadataIndependentFile(file *os.File) (*os.File, error) {
	if !windowsMetadataReadOnly(file) {
		return nil, errScanMetadataWorker
	}
	handle, _, err := scanMetadataReOpenFile.Call(file.Fd(), uintptr(windows.GENERIC_READ),
		uintptr(windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE),
		uintptr(windows.FILE_FLAG_OPEN_REPARSE_POINT))
	if windows.Handle(handle) == windows.InvalidHandle {
		return nil, err
	}
	other := os.NewFile(handle, "metadata-audio")
	left, e1 := windowsRootIdentity(file)
	right, e2 := windowsRootIdentity(other)
	if e1 != nil || e2 != nil || left != right || !windowsMetadataReadOnly(other) {
		other.Close()
		return nil, errScanMetadataWorker
	}
	return other, nil
}

func (c *windowsScanMetadataChannel) exchange(file *os.File, hint string) (scanMetadataResponse, error) {
	independent, err := windowsMetadataIndependentFile(file)
	if err != nil {
		return scanMetadataResponse{}, err
	}
	defer independent.Close()
	var remote windows.Handle
	err = windows.DuplicateHandle(windows.CurrentProcess(), windows.Handle(independent.Fd()),
		c.process, &remote, windows.FILE_GENERIC_READ, false, 0)
	if err != nil {
		return scanMetadataResponse{}, err
	}
	// The child owns remote, closes it after probing, and is killed/waited on
	// every framing/timeout failure. Process teardown closes an unsent handle.
	request := windowsScanMetadataRequest{uint64(remote), hint}
	if err = windowsMetadataWriteFrame(c.input, request, 128); err != nil {
		return scanMetadataResponse{}, err
	}
	var response scanMetadataResponse
	err = windowsMetadataReadFrame(c.output, &response, 512)
	return response, err
}

func windowsMetadataWriteFrame(out io.Writer, value any, limit int) error {
	body, err := json.Marshal(value)
	if err != nil || len(body) == 0 || len(body) > limit {
		return errScanMetadataWorker
	}
	frame := make([]byte, 2+len(body))
	binary.LittleEndian.PutUint16(frame, uint16(len(body)))
	copy(frame[2:], body)
	n, err := out.Write(frame)
	if err != nil || n != len(frame) {
		return errScanMetadataWorker
	}
	return nil
}

func windowsMetadataReadFrame(in io.Reader, value any, limit int) error {
	var prefix [2]byte
	if _, err := io.ReadFull(in, prefix[:]); err != nil {
		return err
	}
	length := int(binary.LittleEndian.Uint16(prefix[:]))
	if length == 0 || length > limit {
		return errScanMetadataWorker
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(in, body); err != nil {
		return err
	}
	if json.Unmarshal(body, value) != nil {
		return errScanMetadataWorker
	}
	return nil
}

func runScanMetadataWorker() int {
	engine, err := metadatalib.New(context.Background())
	if err != nil {
		return 2
	}
	defer engine.Close()
	for count := 0; count < 32; count++ {
		var request windowsScanMetadataRequest
		if err := windowsMetadataReadFrame(os.Stdin, &request, 128); err != nil {
			if err == io.EOF {
				return 0
			}
			return 2
		}
		if request.Handle == 0 || uint64(uintptr(request.Handle)) != request.Handle {
			return 2
		}
		file := os.NewFile(uintptr(request.Handle), "metadata-audio")
		if file == nil {
			return 2
		}
		response := func() scanMetadataResponse {
			defer file.Close()
			if !localScanAudioName(request.Hint) || !windowsMetadataReadOnly(file) {
				return scanMetadataResponse{Status: "invalid"}
			}
			return scanMetadataProbeFile(engine, file, request.Hint)
		}()
		if windowsMetadataWriteFrame(os.Stdout, response, 512) != nil {
			return 2
		}
	}
	return 0
}
