//go:build linux || windows

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

// Metadata readers share the same authorized, read-only descriptors. A normal
// view reads the current file; an offline view also checks its recorded version.
type metadataSource struct {
	audio, parent, directory *os.File
	canonical                string
	name                     string
}

func (source *metadataSource) close() {
	if source.audio != nil {
		source.audio.Close()
	}
	if source.parent != nil && source.parent != source.directory {
		source.parent.Close()
	}
	if source.directory != nil {
		source.directory.Close()
	}
}

func openMetadataSource(ctx context.Context, asset mediaAsset, offline bool) (*metadataSource, error) {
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
	source := &metadataSource{name: parts[len(parts)-1], canonical: canonical}
	success := false
	defer func() {
		if !success {
			source.close()
		}
	}()
	source.directory, err = localScanRootDirectory(canonical)
	if err != nil {
		return nil, unavailable
	}
	info, err := source.directory.Stat()
	if err != nil || !info.IsDir() || checkOriginalRoot(asset.Root, canonical, asset.Identity, info) != nil {
		return nil, unavailable
	}
	rootInfo := info
	source.parent = source.directory
	if len(parts) > 1 {
		source.parent, err = openMetadataDirectory(source.directory, parts[:len(parts)-1])
		if err != nil {
			return nil, unavailable
		}
		info, err := source.parent.Stat()
		if err != nil || !info.IsDir() {
			return nil, unavailable
		}
	}
	source.audio, err = openOriginalBeneath(source.parent, parts[len(parts)-1:])
	if err != nil {
		return nil, unavailable
	}
	fileInfo, err := source.audio.Stat()
	if err != nil || !fileInfo.Mode().IsRegular() {
		return nil, unavailable
	}
	if offline {
		if err := checkOriginalFile(source.audio, asset.Size, asset.Mtime); err != nil {
			if errors.Is(err, errOriginalChanged) {
				return nil, &coreHTTPError{409, "원본이 변경됐습니다. 스캔 후 다운로드를 갱신하세요."}
			}
			return nil, unavailable
		}
	}
	if checkOriginalRoot(asset.Root, canonical, asset.Identity, rootInfo) != nil {
		return nil, unavailable
	}
	success = true
	return source, nil
}

// Every component is explicitly a directory; reopening "." gets a fresh
// directory cursor on each OS without resolving the original pathname again.
func openMetadataDirectory(directory *os.File, parts []string) (*os.File, error) {
	parent := directory
	for _, part := range parts {
		next, err := localScanDirectoryAt(parent, part)
		if parent != directory {
			parent.Close()
		}
		if err != nil {
			return nil, err
		}
		parent = next
	}
	if parent == directory {
		return localScanDirectoryAt(directory, ".")
	}
	return parent, nil
}
