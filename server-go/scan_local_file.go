package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"math/big"
	"os"
	"strconv"
)

// Traversal owns File. Metadata extraction and hashing must finish in the
// callback; retaining the descriptor past that callback is invalid.
type scanLocalFile struct {
	Relative string
	Size     string
	MtimeNS  string
	File     *os.File
}

func scanLocalStat(info os.FileInfo) (string, string) {
	ns := big.NewInt(info.ModTime().Unix())
	ns.Mul(ns, big.NewInt(1_000_000_000))
	ns.Add(ns, big.NewInt(int64(info.ModTime().Nanosecond())))
	return strconv.FormatInt(info.Size(), 10), ns.String()
}

type scanLocalProgressKey struct{}

func scanLocalIOProgress(ctx context.Context) {
	if progress, ok := ctx.Value(scanLocalProgressKey{}).(func()); ok {
		progress()
	}
}

type scanLocalReaderAt struct {
	ctx    context.Context
	source io.ReaderAt
}

func (r scanLocalReaderAt) ReadAt(p []byte, off int64) (int, error) {
	n, err := r.source.ReadAt(p, off)
	if n > 0 {
		scanLocalIOProgress(r.ctx)
	}
	return n, err
}

func hashLocalScanFile(ctx context.Context, file scanLocalFile) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := checkOriginalFile(file.File, file.Size, file.MtimeNS); err != nil {
		return "", err
	}
	if _, err := file.File.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	hash := sha256.New()
	buffer := make([]byte, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := file.File.Read(buffer)
		if n > 0 {
			_, _ = hash.Write(buffer[:n])
			scanLocalIOProgress(ctx)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := checkOriginalFile(file.File, file.Size, file.MtimeNS); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
