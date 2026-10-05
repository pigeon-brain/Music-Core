//go:build linux

package main

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// os.Root in Go 1.27.1 root.go/root_unix.go/root_openat.go was reviewed.
// It follows in-root symlinks and permits device files. The scan instead
// classifies entries with O_PATH and opens each component with O_NOFOLLOW.
// Directory descriptors survive renames, so each active parent/name edge is
// checked as well. This detects swaps; it is not a filesystem snapshot and,
// like original access, does not prohibit bind mounts or in-place writes.
type scanLocalRoot struct {
	root, canonical, identity string
	directory                 *os.File
	info                      os.FileInfo
}

type scanLocalEntry struct {
	name string
	info os.FileInfo
}

type scanLocalEdge struct {
	parent *os.File
	name   string
	info   os.FileInfo
}

// Linux O_PATH obtains only a descriptor for metadata, including for symlinks,
// FIFOs and devices. It never opens a special file for I/O.
const localScanOPath = 0x200000

func openLocalScanRoot(root, identity string) (*scanLocalRoot, error) {
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, localScanPathError(".", err)
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil {
		return nil, localScanPathError(".", err)
	}
	anchor, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, localScanPathError(".", err)
	}
	defer anchor.Close()
	directory, err := anchor.Open(".")
	if err != nil {
		return nil, localScanPathError(".", err)
	}
	info, err := directory.Stat()
	if err != nil || !info.IsDir() {
		directory.Close()
		return nil, localScanPathError(".", errOriginalUnavailable)
	}
	r := &scanLocalRoot{root: root, canonical: canonical, identity: identity, directory: directory, info: info}
	if err := r.validate(); err != nil {
		r.close()
		return nil, err
	}
	return r, nil
}

func (r *scanLocalRoot) validate() error {
	if r == nil || r.directory == nil {
		return errOriginalUnavailable
	}
	if _, err := r.directory.Stat(); err != nil {
		return localScanPathError(".", err)
	}
	return checkOriginalRoot(r.root, r.canonical, r.identity, r.info)
}

func (r *scanLocalRoot) close() {
	if r != nil && r.directory != nil {
		r.directory.Close()
		r.directory = nil
	}
}

// walk owns all descriptors. A visitor may read/seek File only during its
// callback; it must not retain, close, or pass it to another goroutine.
// Visitor errors are returned unchanged. Directory/read/open errors and
// audio-named special files are fatal and wrap errOriginalUnavailable: the
// caller must withhold publication/missing decisions, rather than silently
// omitting an entry. Unlike Python's potentially blocking extract on a FIFO,
// a special file never reaches metadata extraction.
func (r *scanLocalRoot) walk(ctx context.Context, visit func(scanLocalFile) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.validate(); err != nil {
		return err
	}
	// Open a fresh description so repeated walks have independent readdir offsets.
	directory, err := localScanOpenAt(r.directory, ".", syscall.O_RDONLY|syscall.O_DIRECTORY)
	if err != nil {
		return localScanPathError(".", err)
	}
	defer directory.Close()
	if err := r.walkDirectory(ctx, directory, "", nil, visit); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.validate()
}

func (r *scanLocalRoot) walkDirectory(ctx context.Context, directory *os.File, relative string, edges []scanLocalEdge, visit func(scanLocalFile) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := localScanCheckEdges(edges); err != nil {
		return err
	}
	entries, err := directory.ReadDir(-1)
	if err != nil {
		return localScanPathError(relative, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var files, dirs []scanLocalEntry
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		info, err := localScanStatAt(directory, name)
		if err != nil {
			return localScanPathError(path.Join(relative, name), err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if info.IsDir() {
			dirs = append(dirs, scanLocalEntry{name, info})
		} else if localScanAudioName(name) {
			if !info.Mode().IsRegular() {
				return localScanPathError(path.Join(relative, name), fmt.Errorf("audio entry is not a regular file"))
			}
			files = append(files, scanLocalEntry{name, info})
		}
	}
	// Python os.walk emits sorted files in a directory before descending into
	// its sorted directories, even when a directory name sorts before a file.
	for _, entry := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.validate(); err != nil {
			return err
		}
		if err := localScanCheckEdges(edges); err != nil {
			return err
		}
		name := path.Join(relative, entry.name)
		file, err := localScanOpenRegularAt(directory, entry.name, entry.info)
		if err != nil {
			return localScanPathError(name, err)
		}
		if err := localScanVisit(file, entry.info, name, visit); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.validate(); err != nil {
			return err
		}
		if err := localScanCheckEdges(edges); err != nil {
			return err
		}
		if err := localScanCheckEntry(directory, entry.name, entry.info); err != nil {
			return localScanPathError(name, err)
		}
	}
	for _, entry := range dirs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := localScanCheckEdges(edges); err != nil {
			return err
		}
		name := path.Join(relative, entry.name)
		child, err := localScanOpenAt(directory, entry.name, syscall.O_RDONLY|syscall.O_DIRECTORY)
		if err != nil {
			return localScanPathError(name, err)
		}
		err = func() error {
			defer child.Close()
			info, err := child.Stat()
			if err != nil || !info.IsDir() || !os.SameFile(info, entry.info) {
				return localScanPathError(name, errOriginalUnavailable)
			}
			return r.walkDirectory(ctx, child, name, append(edges, scanLocalEdge{directory, entry.name, info}), visit)
		}()
		if err != nil {
			return err
		}
		if err := localScanCheckEntry(directory, entry.name, entry.info); err != nil {
			return localScanPathError(name, err)
		}
	}
	return localScanCheckEdges(edges)
}

func localScanVisit(file *os.File, expected os.FileInfo, relative string, visit func(scanLocalFile) error) error {
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, expected) {
		return localScanPathError(relative, errOriginalUnavailable)
	}
	size, mtime := scanLocalStat(info)
	return visit(scanLocalFile{Relative: relative, Size: size, MtimeNS: mtime, File: file})
}

func localScanOpenRegularAt(directory *os.File, name string, expected os.FileInfo) (*os.File, error) {
	// Pin the entry without invoking a FIFO/device driver, then reopen the
	// verified regular inode through procfs. O_NONBLOCK on a pathname open
	// alone would still invoke an arbitrary device driver after a swap.
	// /proc/self/fd is required; unavailable procfs aborts the scan. There is
	// deliberately no pathname-open fallback that could invoke a device.
	pinned, err := localScanOpenAt(directory, name, localScanOPath)
	if err != nil {
		return nil, err
	}
	defer pinned.Close()
	info, err := pinned.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, expected) {
		return nil, errOriginalUnavailable
	}
	file, err := os.OpenFile(fmt.Sprintf("/proc/self/fd/%d", pinned.Fd()), os.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(opened, info) {
		file.Close()
		return nil, errOriginalUnavailable
	}
	return file, nil
}

func localScanOpenAt(directory *os.File, name string, flags int) (*os.File, error) {
	for {
		fd, err := syscall.Openat(int(directory.Fd()), name, flags|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return nil, err
		}
		return os.NewFile(uintptr(fd), name), nil
	}
}

func localScanStatAt(directory *os.File, name string) (os.FileInfo, error) {
	file, err := localScanOpenAt(directory, name, localScanOPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.Stat()
}

func localScanCheckEntry(parent *os.File, name string, expected os.FileInfo) error {
	info, err := localScanStatAt(parent, name)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !os.SameFile(info, expected) {
		return errOriginalUnavailable
	}
	return nil
}

func localScanCheckEdges(edges []scanLocalEdge) error {
	for _, edge := range edges {
		if err := localScanCheckEntry(edge.parent, edge.name, edge.info); err != nil {
			return localScanPathError(edge.name, err)
		}
	}
	return nil
}

func localScanPathError(relative string, err error) error {
	if relative == "" {
		relative = "."
	}
	return &os.PathError{Op: "local scan", Path: relative, Err: fmt.Errorf("%w: %w", errOriginalUnavailable, err)}
}

func localScanAudioName(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".flac", ".mp3", ".m4a", ".mp4", ".ogg", ".opus", ".wav", ".aif", ".aiff", ".ape", ".wv":
		return true
	}
	return false
}
