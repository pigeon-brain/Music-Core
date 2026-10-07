//go:build windows

package main

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

type windowsMetadataFileInfo struct {
	windowsScanFileInfo
	changeTime int64
}

// Same 64/128-bit identity used by the scanner, plus Windows ChangeTime for
// metadata/name changes that preserve the data-stream's size and LastWriteTime.
func metadataFileInfo(file *os.File) (os.FileInfo, error) {
	info, err := localScanFileInfo(file)
	if err != nil {
		return nil, err
	}
	var basic struct {
		creation, access, write, change int64
		attributes                      uint32
		padding                         uint32
	}
	err = windows.GetFileInformationByHandleEx(windows.Handle(file.Fd()), windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic)))
	if err != nil {
		return nil, err
	}
	return windowsMetadataFileInfo{info.(windowsScanFileInfo), basic.change}, nil
}

func artworkFileIdentity(info os.FileInfo) []any {
	stat, ok := info.(windowsMetadataFileInfo)
	if !ok {
		return nil
	}
	return []any{info.Size(), info.ModTime().UnixNano(), uint32(info.Mode()), stat.identity, stat.changeTime}
}

func metadataCandidateIgnored(err error) bool {
	return errors.Is(err, errOriginalUnavailable) || errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) ||
		errors.Is(err, windows.ERROR_PATH_NOT_FOUND) || errors.Is(err, windows.ERROR_DIRECTORY) ||
		errors.Is(err, windows.ERROR_REPARSE_POINT_ENCOUNTERED) || errors.Is(err, windows.ERROR_STOPPED_ON_SYMLINK) ||
		errors.Is(err, windows.ERROR_CANT_ACCESS_FILE)
}
