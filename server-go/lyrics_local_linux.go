//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
)

func lyricsLocal(ctx context.Context, asset mediaAsset, offline bool) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if asset.Status != "available" || asset.LibraryStatus == "unavailable" || asset.LibraryStatus == "not_scanned" {
		return nil, mediaError(409, "음악 파일 연결을 확인하세요.")
	}
	unavailable := mediaError(409, "원본 폴더 또는 파일에 접근할 수 없습니다. 다시 스캔하세요.")
	parts, err := originalPathParts(asset.Relative)
	if err != nil {
		return nil, unavailable
	}
	canonical, err := filepath.EvalSymlinks(asset.Root)
	if err != nil {
		return nil, unavailable
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil {
		return nil, unavailable
	}
	anchor, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, unavailable
	}
	defer anchor.Close()
	directory, err := anchor.Open(".")
	if err != nil {
		return nil, unavailable
	}
	defer directory.Close()
	info, err := directory.Stat()
	if err != nil || !info.IsDir() || checkOriginalRoot(asset.Root, canonical, asset.Identity, info) != nil {
		return nil, unavailable
	}
	parent := directory
	if len(parts) > 1 {
		parent, err = openOriginalBeneath(directory, parts[:len(parts)-1])
		if err != nil {
			return nil, unavailable
		}
		defer parent.Close()
		parentInfo, err := parent.Stat()
		if err != nil || !parentInfo.IsDir() {
			return nil, unavailable
		}
	}
	file, err := openOriginalBeneath(parent, parts[len(parts)-1:])
	if err != nil {
		return nil, unavailable
	}
	defer file.Close()
	fileInfo, err := file.Stat()
	if err != nil || !fileInfo.Mode().IsRegular() {
		return nil, unavailable
	}
	if offline {
		if err := checkOriginalFile(file, asset.Size, asset.Mtime); err != nil {
			if errors.Is(err, errOriginalChanged) {
				return nil, &coreHTTPError{409, "원본이 변경됐습니다. 스캔 후 다운로드를 갱신하세요."}
			}
			return nil, unavailable
		}
	}
	if checkOriginalRoot(asset.Root, canonical, asset.Identity, info) != nil {
		return nil, unavailable
	}
	for _, extension := range []string{".lrc", ".txt"} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := lyricsSidecarName(parts[len(parts)-1], extension)
		sidecar, err := openOriginalBeneath(parent, []string{name})
		if err != nil {
			continue // Missing, symlink and non-readable candidates are not followed.
		}
		info, err := sidecar.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() > lyricsTextLimit {
			sidecar.Close()
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(sidecar, lyricsTextLimit+1))
		closeErr := sidecar.Close()
		if readErr != nil || closeErr != nil {
			return nil, unavailable
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if text, valid := lyricsSidecar(data); valid {
			document, err := parseLyrics(text, "sidecar")
			if err != nil {
				return nil, err
			}
			if document["text"] != "" {
				return document, nil
			}
		}
		break // An empty/invalid selected LRC falls back to embedded, not TXT.
	}
	return lyricsEmbedded(ctx, file)
}
