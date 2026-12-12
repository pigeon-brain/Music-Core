//go:build linux || windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Shared ordering, cancellation and parent/name revalidation. Platform adapters
// classify entries without following links and open only read-only handles.
// This detects replacements; it is not a snapshot of concurrent in-place writes.
type scanLocalRoot struct {
	root, canonical, identity string
	directory                 *os.File
	info                      os.FileInfo
	scope                     string
	scopeDirs                 []*os.File
	scopeEdges                []scanLocalEdge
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

func openLocalScanRoot(root, identity string) (*scanLocalRoot, error) {
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, localScanPathError(".", err)
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil {
		return nil, localScanPathError(".", err)
	}
	directory, err := localScanRootDirectory(canonical)
	if err != nil {
		return nil, localScanPathError(".", err)
	}
	info, err := directory.Stat()
	if err != nil {
		directory.Close()
		return nil, localScanPathError(".", err)
	}
	if !info.IsDir() {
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
	if err := checkOriginalRootWithDirectory(r.root, r.canonical, r.identity, r.info, r.directory); err != nil {
		return err
	}
	return localScanCheckEdges(r.scopeEdges)
}

// Match the stored path spelling, including on case-insensitive filesystems.
func localScanExactDirectoryName(parent *os.File, name string) error {
	dir, err := localScanDirectoryAt(parent, ".")
	if err != nil {
		return localScanPathError(".", err)
	}
	defer dir.Close()
	for {
		names, err := dir.Readdirnames(128)
		if slices.Contains(names, name) {
			return nil
		}
		if err != nil {
			return errOriginalUnavailable
		}
	}
}

func (r *scanLocalRoot) selectScope(ctx context.Context, relative string) error {
	if err := relativeFolder(relative); err != nil {
		return err
	}
	parent := r.directory
	for part := range strings.SplitSeq(relative, "/") {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := localScanExactDirectoryName(parent, part); err != nil {
			return err
		}
		child, err := localScanDirectoryAt(parent, part)
		if err != nil {
			return localScanPathError(relative, err)
		}
		r.scopeDirs = append(r.scopeDirs, child)
		info, err := localScanFileInfo(child)
		if err != nil || !info.IsDir() || localScanLink(info) {
			return errOriginalUnavailable
		}
		r.scopeEdges = append(r.scopeEdges, scanLocalEdge{parent, part, info})
		parent = child
	}
	r.scope = relative
	return r.validate()
}

func (r *scanLocalRoot) validatePublication() error {
	if err := r.validate(); err != nil {
		return err
	}
	for _, edge := range r.scopeEdges {
		if err := localScanExactDirectoryName(edge.parent, edge.name); err != nil {
			return err
		}
	}
	return localScanCheckEdges(r.scopeEdges)
}

func (r *scanLocalRoot) close() {
	if r != nil && r.directory != nil {
		for _, dir := range r.scopeDirs {
			dir.Close()
		}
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
	parent := r.directory
	if len(r.scopeDirs) != 0 {
		parent = r.scopeDirs[len(r.scopeDirs)-1]
	}
	directory, err := localScanDirectoryAt(parent, ".")
	if err != nil {
		return localScanPathError(".", err)
	}
	defer directory.Close()
	if err := r.walkDirectory(ctx, directory, r.scope, r.scopeEdges, visit); err != nil {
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
	var entries []os.DirEntry
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		batch, err := directory.ReadDir(256)
		entries = append(entries, batch...)
		if len(batch) != 0 {
			scanLocalIOProgress(ctx)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return localScanPathError(relative, err)
		}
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
		scanLocalIOProgress(ctx)
		if localScanLink(info) {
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
		child, err := localScanDirectoryAt(directory, entry.name)
		if err != nil {
			return localScanPathError(name, err)
		}
		err = func() error {
			defer child.Close()
			info, err := localScanFileInfo(child)
			if err != nil || !info.IsDir() || !localScanSameFile(info, entry.info) {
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
	info, err := localScanFileInfo(file)
	if err != nil || !info.Mode().IsRegular() || !localScanSameFile(info, expected) {
		return localScanPathError(relative, errOriginalUnavailable)
	}
	size, mtime := scanLocalStat(info)
	return visit(scanLocalFile{Relative: relative, Size: size, MtimeNS: mtime, File: file})
}

func localScanCheckEntry(parent *os.File, name string, expected os.FileInfo) error {
	info, err := localScanStatAt(parent, name)
	if err != nil {
		return err
	}
	if localScanLink(info) || !localScanSameFile(info, expected) {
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
