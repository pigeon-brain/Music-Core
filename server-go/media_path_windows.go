//go:build windows

package main

import (
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows uses the same handle-relative strategy as Go's os.Root, but rejects
// every reparse point instead of resolving in-root links. The pinned x/sys
// wrapper provides NtCreateFile; no private Go runtime syscall is copied.
func windowsPathComponent(name string) bool {
	if !utf8.ValidString(name) || !filepath.IsLocal(name) || name == "." || strings.ContainsAny(name, `\/:<>"|?*`) || strings.TrimRight(name, " .") != name {
		return false
	}
	// Windows 11 permits literal CON.txt through NT APIs; filepath.IsLocal
	// therefore depends on the host version. Preserve one cross-version
	// Music Core contract for reserved device names, including extensions.
	base, _, _ := strings.Cut(name, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	if strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT") {
		suffix := base[3:]
		if len(suffix) == 1 && suffix[0] >= '1' && suffix[0] <= '9' || suffix == "¹" || suffix == "²" || suffix == "³" {
			return false
		}
	}
	return !strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) })
}

func windowsCheckHandle(file *os.File, directory bool) error {
	handle := windows.Handle(file.Fd())
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory {
		return errOriginalUnavailable
	}
	kind, err := windows.GetFileType(handle)
	if err != nil || kind != windows.FILE_TYPE_DISK {
		return errOriginalUnavailable
	}
	return nil
}

func windowsOpenRelative(parent *os.File, name string, directory bool) (*os.File, error) {
	if !windowsPathComponent(name) && !(name == "." && directory) {
		return nil, errOriginalUnavailable
	}
	// Like Go's OBJECT_ATTRIBUTES.init, an empty relative NT name reopens the
	// pinned directory itself. NtCreateFile does not accept literal ".".
	if name == "." {
		name = ""
	}
	objectName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(parent.Fd()), ObjectName: objectName,
		Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	options := uint32(windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_OPEN_REPARSE_POINT | windows.FILE_NON_DIRECTORY_FILE)
	if directory {
		options = windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_OPEN_REPARSE_POINT | windows.FILE_DIRECTORY_FILE
	}
	var handle windows.Handle
	err = windows.NtCreateFile(&handle, windows.FILE_GENERIC_READ, &attrs, &windows.IO_STATUS_BLOCK{}, nil,
		windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN, options, 0, 0)
	if err != nil {
		if status, ok := err.(windows.NTStatus); ok {
			return nil, status.Errno()
		}
		return nil, err
	}
	file := os.NewFile(uintptr(handle), filepath.Join(parent.Name(), name))
	if err = windowsCheckHandle(file, directory); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// CPython 3.14.4 uses FileIdInfo's 64-bit volume serial and 128-bit little-endian
// file ID, falling back to ByHandleFileInformation. Preserve that root identity
// contract; truncating to the legacy 32-bit serial or 64-bit file ID is unsafe.
func windowsRootIdentity(file *os.File) (string, error) {
	var legacy windows.ByHandleFileInformation
	handle := windows.Handle(file.Fd())
	if err := windows.GetFileInformationByHandle(handle, &legacy); err != nil {
		return "", err
	}
	var id struct {
		Volume uint64
		File   [16]byte
	}
	volume := uint64(legacy.VolumeSerialNumber)
	ino := new(big.Int).SetUint64(uint64(legacy.FileIndexHigh)<<32 | uint64(legacy.FileIndexLow))
	if windows.GetFileInformationByHandleEx(handle, windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))) == nil {
		volume = id.Volume
		for i, j := 0, len(id.File)-1; i < j; i, j = i+1, j-1 {
			id.File[i], id.File[j] = id.File[j], id.File[i]
		}
		if value := new(big.Int).SetBytes(id.File[:]); value.Sign() != 0 {
			ino = value
		}
	}
	if ino.Sign() == 0 {
		return "", errOriginalUnavailable
	}
	return fmt.Sprintf("%d:%s", volume, ino.String()), nil
}

func checkOriginalRoot(root, canonical, identity string, opened os.FileInfo) error {
	// os.SameFile requires Go's own concrete fileStat; metadata keys wrap it
	// to carry the full Windows identity and ChangeTime without truncation.
	if info, ok := opened.(windowsMetadataFileInfo); ok {
		opened = info.FileInfo
	} else if info, ok := opened.(windowsScanFileInfo); ok {
		opened = info.FileInfo
	}
	current, err := filepath.EvalSymlinks(root)
	if err != nil {
		return errOriginalUnavailable
	}
	current, err = filepath.Abs(current)
	if err != nil || !strings.EqualFold(current, canonical) {
		return errOriginalUnavailable
	}
	file, err := standaloneOpenDirectory(current)
	if err != nil {
		return errOriginalUnavailable
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !os.SameFile(opened, info) {
		return errOriginalUnavailable
	}
	actual, err := windowsRootIdentity(file)
	if err != nil || actual != identity {
		return errOriginalUnavailable
	}
	return nil
}

func checkOriginalRootWithDirectory(root, canonical, identity string, opened os.FileInfo, _ *os.File) error {
	return checkOriginalRoot(root, canonical, identity, opened)
}

func openOriginalBeneath(directory *os.File, parts []string) (*os.File, error) {
	parent := directory
	defer func() {
		if parent != directory {
			parent.Close()
		}
	}()
	for i, part := range parts {
		next, err := windowsOpenRelative(parent, part, i < len(parts)-1)
		if err != nil {
			return nil, err
		}
		if i == len(parts)-1 {
			return next, nil
		}
		if parent != directory {
			parent.Close()
		}
		parent = next
	}
	return nil, errOriginalUnavailable
}

func openOriginal(root, identity, relative, size, mtimeNS string) (*os.File, error) {
	parts, err := originalPathParts(relative)
	if err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, errOriginalUnavailable
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil {
		return nil, errOriginalUnavailable
	}
	directory, err := standaloneOpenDirectory(canonical)
	if err != nil {
		return nil, errOriginalUnavailable
	}
	defer directory.Close()
	info, err := directory.Stat()
	if err != nil {
		return nil, errOriginalUnavailable
	}
	if err = checkOriginalRoot(root, canonical, identity, info); err != nil {
		return nil, err
	}
	file, err := openOriginalBeneath(directory, parts)
	if err != nil {
		return nil, errOriginalUnavailable
	}
	if err = checkOriginalFile(file, size, mtimeNS); err == nil {
		err = checkOriginalRoot(root, canonical, identity, info)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}
