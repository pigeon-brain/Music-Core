//go:build linux || windows

package main

import (
	"os"
	"path"
	"strings"
)

// Obtain only object metadata (Linux O_PATH / Windows read-attributes handles)
// without invoking audio-named FIFO/device IO. Parent links are not followed.
func scanReconcileStat(root *scanLocalRoot, relative string) (os.FileInfo, error) {
	if relative == "" || path.IsAbs(relative) || path.Clean(relative) != relative || relative == ".." || strings.HasPrefix(relative, "../") {
		return nil, errOriginalUnavailable
	}
	if err := root.validate(); err != nil {
		return nil, err
	}
	dir, err := localScanDirectoryAt(root.directory, ".")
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
		child, e := localScanDirectoryAt(dir, part)
		if e != nil {
			return nil, e
		}
		opened = append(opened, child)
		info, e := localScanFileInfo(child)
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
	if localScanLink(info) || !info.Mode().IsRegular() {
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
