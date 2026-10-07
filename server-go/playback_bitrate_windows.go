//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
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
	checked, err := transcodeSource(file)
	if err != nil {
		return 0, errPlaybackBitrateProbe
	}
	defer checked.Close()
	command := exec.CommandContext(ctx, executable, "-v", "quiet", "-protocol_whitelist", "fd", "-format_whitelist", "mp3,mov,ogg",
		"-probesize", "1048576", "-analyzeduration", "2000000", "-max_alloc", "33554432",
		"-select_streams", "a:0", "-show_entries", "stream=codec_name:format=format_name", "-of", "json", "-fd", "0", "-i", "fd:")
	transcodeProcess(command, checked)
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
