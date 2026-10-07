//go:build windows

package main

import (
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const transcodeSupported = true
const transcodeInputSource = "fd:"

func windowsCacheError(err error) error {
	if status, ok := err.(windows.NTStatus); ok {
		return status.Errno()
	}
	return err
}

// All names are single components relative to an already pinned directory.
// Creation never follows a junction, symlink, ADS or DOS device alias.
func windowsCacheOpen(parent *os.File, name string, directory bool, access, disposition uint32, security *windows.SECURITY_DESCRIPTOR) (*os.File, error) {
	if parent == nil || !windowsPathComponent(name) {
		return nil, os.ErrInvalid
	}
	objectName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(parent.Fd()), ObjectName: objectName,
		Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE, SecurityDescriptor: security}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	options := uint32(windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_OPEN_REPARSE_POINT | windows.FILE_NON_DIRECTORY_FILE)
	if directory {
		options = windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_OPEN_REPARSE_POINT | windows.FILE_DIRECTORY_FILE
	}
	var handle windows.Handle
	err = windows.NtCreateFile(&handle, access|windows.SYNCHRONIZE, &attrs, &windows.IO_STATUS_BLOCK{}, nil,
		windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		disposition, options, 0, 0)
	if err != nil {
		return nil, windowsCacheError(err)
	}
	file := os.NewFile(uintptr(handle), filepath.Join(parent.Name(), name))
	if err = windowsCheckHandle(file, directory); err == nil && !directory {
		var info windows.ByHandleFileInformation
		err = windows.GetFileInformationByHandle(handle, &info)
		if err == nil && info.NumberOfLinks != 1 {
			err = os.ErrInvalid
		}
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func windowsCacheSecurity() (*windows.SECURITY_DESCRIPTOR, *windows.SID, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, nil, err
	}
	// Protect only this process's cache, not its ancestors or source media.
	security, err := windows.SecurityDescriptorFromString("O:" + user.User.Sid.String() + "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	return security, user.User.Sid, err
}

func windowsCacheProtect(file *os.File, security *windows.SECURITY_DESCRIPTOR, owner *windows.SID) error {
	current, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	actual, _, err := current.Owner()
	if err != nil || actual == nil || !actual.Equals(owner) {
		return os.ErrPermission
	}
	dacl, _, err := security.DACL()
	if err != nil || dacl == nil {
		return os.ErrPermission
	}
	return windows.SetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

func transcodeDirectory(path string) (*os.File, error) {
	abs, err := filepath.Abs(path)
	if err != nil || strings.HasPrefix(abs, `\\?\`) || strings.HasPrefix(abs, `\\.\`) {
		return nil, os.ErrInvalid
	}
	volume := filepath.VolumeName(abs)
	parts := strings.Split(strings.TrimPrefix(abs[len(volume):], `\`), `\`)
	if volume == "" || len(parts) == 0 || parts[0] == "" {
		return nil, os.ErrInvalid
	}
	security, owner, err := windowsCacheSecurity()
	if err != nil {
		return nil, err
	}
	directory, err := standaloneOpenDirectory(volume + `\`)
	if err != nil {
		return nil, err
	}
	for i, part := range parts {
		access := uint32(windows.FILE_GENERIC_READ)
		if i == len(parts)-1 {
			access |= windows.WRITE_DAC
		}
		next, openErr := windowsCacheOpen(directory, part, true, access, windows.FILE_OPEN, nil)
		if errors.Is(openErr, os.ErrNotExist) {
			next, openErr = windowsCacheOpen(directory, part, true, access, windows.FILE_OPEN_IF, security)
		}
		directory.Close()
		if openErr != nil {
			return nil, openErr
		}
		directory = next
	}
	if err = windowsCacheProtect(directory, security, owner); err != nil {
		directory.Close()
		return nil, err
	}
	return directory, nil
}

func transcodeOpen(directory *os.File, name string, flags int) (*os.File, error) {
	if flags & ^(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_EXCL|os.O_TRUNC) != 0 || flags&3 == 3 {
		return nil, os.ErrInvalid
	}
	access := uint32(windows.FILE_READ_ATTRIBUTES | windows.READ_CONTROL | windows.WRITE_DAC | windows.FILE_WRITE_ATTRIBUTES)
	if flags&os.O_WRONLY == 0 {
		access |= windows.FILE_GENERIC_READ
	}
	if flags&(os.O_WRONLY|os.O_RDWR) != 0 {
		access |= windows.FILE_GENERIC_WRITE
	}
	if flags&os.O_TRUNC != 0 && flags&(os.O_WRONLY|os.O_RDWR) == 0 {
		return nil, os.ErrInvalid
	}
	disposition := uint32(windows.FILE_OPEN)
	if flags&os.O_CREATE != 0 {
		disposition = windows.FILE_OPEN_IF
		if flags&os.O_EXCL != 0 {
			disposition = windows.FILE_CREATE
		}
	}
	security, owner, err := windowsCacheSecurity()
	if err != nil {
		return nil, err
	}
	file, err := windowsCacheOpen(directory, name, false, access, disposition, security)
	if err != nil {
		return nil, err
	}
	if err = windowsCacheProtect(file, security, owner); err == nil && flags&os.O_TRUNC != 0 {
		err = file.Truncate(0)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func transcodeUnlink(directory *os.File, name string) error {
	file, err := windowsCacheOpen(directory, name, false, windows.DELETE|windows.FILE_READ_ATTRIBUTES, windows.FILE_OPEN, nil)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	flags := uint32(1 | 2) // DELETE | POSIX_SEMANTICS: existing readers keep their handle.
	err = windows.NtSetInformationFile(windows.Handle(file.Fd()), &windows.IO_STATUS_BLOCK{},
		(*byte)(unsafe.Pointer(&flags)), 4, windows.FileDispositionInformationEx)
	if errors.Is(err, windows.STATUS_INVALID_INFO_CLASS) || errors.Is(err, windows.STATUS_NOT_SUPPORTED) || errors.Is(err, windows.STATUS_INVALID_PARAMETER) {
		remove := byte(1)
		err = windows.NtSetInformationFile(windows.Handle(file.Fd()), &windows.IO_STATUS_BLOCK{}, &remove, 1, windows.FileDispositionInformation)
	}
	return windowsCacheError(err)
}

func transcodeEntries(directory *os.File) ([]os.DirEntry, error) {
	file, err := windowsOpenRelative(directory, ".", true)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.ReadDir(-1)
}

var windowsCacheVolumeInformation = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryVolumeInformationFile")

func transcodeFree(directory *os.File) (uint64, error) {
	var info struct {
		Total, Available, Actual int64
		Sectors, Bytes           uint32
	}
	status, _, _ := windowsCacheVolumeInformation.Call(directory.Fd(), uintptr(unsafe.Pointer(&windows.IO_STATUS_BLOCK{})),
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), 7) // FileFsFullSizeInformation
	if windows.NTStatus(status) != 0 {
		return 0, windows.NTStatus(status).Errno()
	}
	unit := uint64(info.Sectors) * uint64(info.Bytes)
	if info.Available < 0 || unit == 0 || uint64(info.Available) > math.MaxUint64/unit {
		return 0, os.ErrInvalid
	}
	return uint64(info.Available) * unit, nil
}

// ReOpenFile restricts even an internal RW spool to a separate read-only file
// description. Neither the caller's file offset nor its pathname is reused.
func transcodeSource(source *os.File) (*os.File, error) {
	if source == nil || windowsCheckHandle(source, false) != nil {
		return nil, os.ErrInvalid
	}
	handle, _, err := scanMetadataReOpenFile.Call(source.Fd(), uintptr(windows.GENERIC_READ),
		uintptr(windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE), uintptr(windows.FILE_FLAG_OPEN_REPARSE_POINT))
	if windows.Handle(handle) == windows.InvalidHandle {
		return nil, err
	}
	file := os.NewFile(handle, "checked-original")
	left, e1 := windowsRootIdentity(source)
	right, e2 := windowsRootIdentity(file)
	if e1 != nil || e2 != nil || left != right || !windowsMetadataReadOnly(file) {
		file.Close()
		return nil, os.ErrInvalid
	}
	return file, nil
}

func transcodeProcess(command *exec.Cmd, source *os.File) {
	if source != nil {
		// Go inherits this handle as the child's CRT fd 0; FFmpeg's fd: protocol
		// duplicates it in binary mode and keeps regular-file seeking available.
		command.Stdin = source
	}
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func transcodeTouch(file *os.File, now time.Time) error {
	value := windows.NsecToFiletime(now.UnixNano())
	return windows.SetFileTime(windows.Handle(file.Fd()), nil, &value, &value)
}

func windowsCacheRename(directory *os.File, from, to string) error {
	if !windowsPathComponent(to) {
		return os.ErrInvalid
	}
	file, err := windowsCacheOpen(directory, from, false, windows.DELETE|windows.FILE_READ_ATTRIBUTES, windows.FILE_OPEN, nil)
	if err != nil {
		return err
	}
	defer file.Close()
	name, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	var layout struct {
		Replace uint32
		Root    windows.Handle
		Length  uint32
		Name    [1]uint16
	}
	buffer := make([]byte, int(unsafe.Offsetof(layout.Name))+(len(name)-1)*2)
	info := (*struct {
		Replace uint32
		Root    windows.Handle
		Length  uint32
		Name    [1]uint16
	})(unsafe.Pointer(&buffer[0]))
	info.Replace, info.Root, info.Length = 3, windows.Handle(directory.Fd()), uint32((len(name)-1)*2)
	copy(unsafe.Slice(&info.Name[0], len(name)-1), name[:len(name)-1])
	// REPLACE_IF_EXISTS | POSIX_SEMANTICS preserves already leased destination
	// handles. Only unsupported APIs/filesystems use the legacy held-handle API.
	err = windows.NtSetInformationFile(windows.Handle(file.Fd()), &windows.IO_STATUS_BLOCK{}, &buffer[0], uint32(len(buffer)), 65)
	if errors.Is(err, windows.STATUS_INVALID_INFO_CLASS) || errors.Is(err, windows.STATUS_NOT_SUPPORTED) || errors.Is(err, windows.STATUS_INVALID_PARAMETER) {
		info.Replace = 1
		err = windows.NtSetInformationFile(windows.Handle(file.Fd()), &windows.IO_STATUS_BLOCK{}, &buffer[0], uint32(len(buffer)), windows.FileRenameInformation)
	}
	return windowsCacheError(err)
}

func offlineRename(directory *os.File, from, to string) error {
	return windowsCacheRename(directory, from, to)
}
func artworkRename(directory *os.File, from, to string) error {
	return windowsCacheRename(directory, from, to)
}

// Windows FlushFileBuffers requires a writable file. Sync the still-held stage
// after its atomic rename; NTFS does not provide Linux directory fsync here.
// A missing entry after power loss is recovered as an unavailable cache entry.
func offlinePublishSync(_ *os.File, file *os.File) error { return file.Sync() }
