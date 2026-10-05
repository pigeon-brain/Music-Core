//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

type playbackBitrateOutput struct{ bytes.Buffer }

func (output *playbackBitrateOutput) Write(data []byte) (int, error) {
	if output.Len()+len(data) > 16<<10 {
		return 0, errPlaybackBitrateProbe
	}
	return output.Buffer.Write(data)
}

func playbackProbeBitrate(ctx context.Context, file *os.File) (float64, error) {
	return playbackProbeBitrateCommand(ctx, file, "ffprobe")
}
func playbackProbeBitrateCommand(ctx context.Context, file *os.File, executable string) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, playbackBitrateTimeout)
	defer cancel()
	// ExtraFiles exposes only the already verified descriptor. The filename,
	// root, request URL and credentials are never passed to the process.
	command := exec.CommandContext(ctx, executable, "-v", "quiet", "-protocol_whitelist", "file", "-format_whitelist", "mp3,mov,ogg",
		"-probesize", "1048576", "-analyzeduration", "2000000", "-max_alloc", "33554432",
		"-select_streams", "a:0", "-show_entries", "stream=codec_name:format=format_name", "-of", "json", "-i", "/proc/self/fd/3")
	command.ExtraFiles = []*os.File{file}
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		if command.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	command.Stderr = io.Discard
	command.WaitDelay = time.Second
	var output playbackBitrateOutput
	command.Stdout = &output
	if command.Run() != nil {
		return 0, errPlaybackBitrateProbe
	}
	var result struct {
		Streams []struct {
			Codec string `json:"codec_name"`
		} `json:"streams"`
		Format struct {
			Name string `json:"format_name"`
		} `json:"format"`
	}
	if json.Unmarshal(output.Bytes(), &result) != nil || len(result.Streams) == 0 || result.Streams[0].Codec == "" {
		return 0, errPlaybackBitrateProbe
	}
	return playbackBitrateHeader(ctx, file, result.Format.Name)
}
