//go:build linux

package main

import (
	"os"
	"path"
	"strings"
	"syscall"
)

// Obtain only inode metadata: O_PATH never invokes audio-named FIFO/device IO.
// Parent links are opened without following symlinks and checked after stat.
func scanReconcileStat(root *scanLocalRoot, relative string) (os.FileInfo, error) {
	if relative == "" || path.IsAbs(relative) || path.Clean(relative) != relative || relative == ".." || strings.HasPrefix(relative, "../") {
		return nil, errOriginalUnavailable
	}
	if err := root.validate(); err != nil {
		return nil, err
	}
	dir, err := localScanOpenAt(root.directory, ".", syscall.O_RDONLY|syscall.O_DIRECTORY)
	if err != nil {
		return nil, err
	}
	opened := []*os.File{dir}
	defer func() {
		for _, file := range opened {
			file.Close()
		}
	}()
	edges := []scanLocalEdge{}
	parts := strings.Split(relative, "/")
	for _, part := range parts[:len(parts)-1] {
		child, e := localScanOpenAt(dir, part, syscall.O_RDONLY|syscall.O_DIRECTORY)
		if e != nil {
			return nil, e
		}
		opened = append(opened, child)
		info, e := child.Stat()
		if e != nil || !info.IsDir() {
			return nil, errOriginalUnavailable
		}
		edges = append(edges, scanLocalEdge{dir, part, info})
		dir = child
	}
	info, err := localScanStatAt(dir, parts[len(parts)-1])
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errOriginalUnavailable
	}
	if err = localScanCheckEdges(edges); err != nil {
		return nil, err
	}
	if err = root.validate(); err != nil {
		return nil, err
	}
	return info, nil
}
