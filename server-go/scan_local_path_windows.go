//go:build windows

package main

import (
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func localScanVerifiedRootIdentity(root *scanLocalRoot) (string, error) {
	return root.identity, nil
}

type windowsScanFileInfo struct {
	os.FileInfo
	identity string
}

func localScanFileInfo(file *os.File) (os.FileInfo, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	identity, err := windowsRootIdentity(file)
	if err != nil {
		return nil, err
	}
	return windowsScanFileInfo{info, identity}, nil
}

func localScanSameFile(a, b os.FileInfo) bool {
	left, ok := a.(windowsScanFileInfo)
	right, other := b.(windowsScanFileInfo)
	return ok && other && left.identity == right.identity
}

func localScanLink(info os.FileInfo) bool {
	attributes, ok := info.Sys().(*syscall.Win32FileAttributeData)
	// Reject unknown metadata rather than traversing an unclassified entry.
	return !ok || attributes.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func localScanRootDirectory(canonical string) (*os.File, error) {
	return standaloneOpenDirectory(canonical)
}

func localScanDirectoryAt(parent *os.File, name string) (*os.File, error) {
	return windowsOpenRelative(parent, name, true)
}

// Open only the final object's attributes. A reparse point is inspected as an
// object and skipped; it is never resolved. The single name is relative to an
// already pinned directory, and device aliases/ADS/separators are rejected.
func localScanStatAt(parent *os.File, name string) (os.FileInfo, error) {
	if !windowsPathComponent(name) {
		return nil, errOriginalUnavailable
	}
	objectName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(parent.Fd()), ObjectName: objectName, Attributes: windows.OBJ_CASE_INSENSITIVE,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var handle windows.Handle
	err = windows.NtCreateFile(&handle, windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE,
		&attrs, &windows.IO_STATUS_BLOCK{}, nil, windows.FILE_ATTRIBUTE_NORMAL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN, windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	if err != nil {
		if status, ok := err.(windows.NTStatus); ok {
			return nil, status.Errno()
		}
		return nil, err
	}
	file := os.NewFile(uintptr(handle), name)
	defer file.Close()
	kind, err := windows.GetFileType(handle)
	if err != nil || kind != windows.FILE_TYPE_DISK {
		return nil, errOriginalUnavailable
	}
	return localScanFileInfo(file)
}

func localScanOpenRegularAt(parent *os.File, name string, expected os.FileInfo) (*os.File, error) {
	file, err := windowsOpenRelative(parent, name, false)
	if err != nil {
		return nil, err
	}
	info, err := localScanFileInfo(file)
	if err != nil || !info.Mode().IsRegular() || !localScanSameFile(info, expected) {
		file.Close()
		return nil, errOriginalUnavailable
	}
	return file, nil
}
