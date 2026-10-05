package main

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
)

const remoteSpoolReserve uint64 = 128 << 20

var (
	errRemoteSpoolInput   = errors.New("invalid remote temporary input")
	errRemoteSpoolBudget  = errors.New("remote input storage budget")
	errRemoteSpoolStorage = errors.New("remote temporary input storage failed")
)

func (source *remoteMedia) demuxer() (string, error) {
	switch source.codec {
	case "FLAC":
		return "flac", nil
	case "MP3":
		return "mp3", nil
	case "WAV":
		return "wav", nil
	case "OGG", "OPUS":
		return "ogg", nil
	case "M4A", "MP4":
		return "mov", nil
	case "AIF", "AIFF":
		return "aiff", nil
	case "APE":
		return "ape", nil
	case "WV":
		return "wv", nil
	case "AAC":
		return "aac", nil
	default:
		return "", &coreHTTPError{422, "이 원격 음원 형식의 변환은 지원하지 않습니다. 원본 전송을 선택하세요."}
	}
}

// The producer owns the successful descriptor and its eventual unlink. Failed
// downloads only remove the name created by this exclusive open; collisions
// never enter the cleanup path. All operations use the held directory FD.
func (source *remoteMedia) materialize(ctx context.Context, directory *os.File, name string, limit int64, free func(*os.File) (uint64, error)) (*os.File, error) {
	if source == nil || directory == nil || limit <= 0 || !transcodeFilename.MatchString(name) || !strings.HasSuffix(name, ".source") {
		return nil, errRemoteSpoolInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if source.size > limit {
		return nil, errRemoteSpoolBudget
	}
	if free == nil {
		free = transcodeFree
	}
	file, err := transcodeOpen(directory, name, os.O_CREATE|os.O_EXCL|os.O_RDWR)
	if err != nil {
		return nil, errRemoteSpoolStorage
	}
	success := false
	defer func() {
		if !success {
			file.Close()
			transcodeUnlink(directory, name)
		}
	}()
	writer := &remoteSpoolWriter{ctx: ctx, file: file, directory: directory, limit: limit, free: free}
	if err := source.feed(ctx, writer); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if writer.err != nil {
			return nil, writer.err
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := file.Sync(); err != nil {
		return nil, errRemoteSpoolStorage
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, errRemoteSpoolStorage
	}
	success = true
	return file, nil
}

type remoteSpoolWriter struct {
	ctx             context.Context
	file, directory *os.File
	limit, written  int64
	free            func(*os.File) (uint64, error)
	err             error
}

func (w *remoteSpoolWriter) Write(data []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	if w.err = w.ctx.Err(); w.err != nil {
		return 0, w.err
	}
	// Subtraction avoids overflow even for the largest permitted int64 limit.
	if int64(len(data)) > w.limit-w.written {
		w.err = errRemoteSpoolBudget
		return 0, w.err
	}
	available, err := w.free(w.directory)
	if err != nil {
		w.err = errRemoteSpoolStorage
		return 0, w.err
	}
	if available < remoteSpoolReserve {
		w.err = errRemoteSpoolBudget
		return 0, w.err
	}
	n, err := w.file.Write(data)
	w.written += int64(n)
	if err != nil || n != len(data) {
		w.err = errRemoteSpoolStorage
	}
	return n, w.err
}

// feed closes its writer on every exit. Keep the checked descriptor alive for
// Sync, Seek and the FFmpeg producer, which assumes ownership after success.
func (w *remoteSpoolWriter) Close() error { return nil }
