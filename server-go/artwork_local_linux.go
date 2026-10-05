//go:build linux

package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"syscall"
)

var artworkFolderNames = []string{
	"front.jpg", "front.jpeg", "front.png", "front.webp",
	"cover.jpg", "cover.jpeg", "cover.png", "cover.webp",
	"folder.jpg", "folder.jpeg", "folder.png", "folder.webp",
}

type artworkLocal struct {
	source  *metadataSource
	folders []*os.File
	key     string
}

func artworkFileIdentity(info os.FileInfo) []any {
	identity := []any{info.Size(), info.ModTime().UnixNano(), uint32(info.Mode())}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		identity = append(identity, stat.Dev, stat.Ino, stat.Ctim.Sec, stat.Ctim.Nsec)
	}
	return identity
}

func openArtworkLocal(ctx context.Context, asset mediaAsset, offline bool, size int) (*artworkLocal, error) {
	source, err := openMetadataSource(ctx, asset, offline)
	if err != nil {
		return nil, err
	}
	local := &artworkLocal{source: source}
	success := false
	defer func() {
		if !success {
			local.close()
		}
	}()
	audioInfo, err := source.audio.Stat()
	if err != nil {
		return nil, err
	}
	directoryInfo, err := source.parent.Stat()
	if err != nil {
		return nil, err
	}
	// Only twelve recognized sibling names are retained, including on large
	// directories. Duplicate case variants retain the same last-entry choice as
	// Python's directory iterator; no parent directory or symlink is followed.
	wanted := map[string]bool{}
	for _, name := range artworkFolderNames {
		wanted[name] = true
	}
	names := map[string]string{}
	directory, err := openOriginalBeneath(source.parent, []string{"."})
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		batch, readErr := directory.ReadDir(256)
		for _, entry := range batch {
			name := strings.ToLower(entry.Name())
			if wanted[name] {
				names[name] = entry.Name()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, errMediaLegacy
		}
	}
	identity := []any{"go-webp-v1", asset.ID, asset.Root, asset.Identity, asset.Relative, asset.Revision, size,
		artworkFileIdentity(audioInfo), artworkFileIdentity(directoryInfo)}
	for _, name := range artworkFolderNames {
		actual := names[name]
		if actual == "" {
			continue
		}
		file, err := openOriginalBeneath(source.parent, []string{actual})
		if err != nil {
			continue
		}
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			file.Close()
			continue
		}
		identity = append(identity, []any{actual, artworkFileIdentity(info)})
		local.folders = append(local.folders, file)
	}
	raw, err := json.Marshal(identity)
	if err != nil {
		return nil, err
	}
	local.key = string(raw)
	success = true
	return local, nil
}

func (local *artworkLocal) close() {
	for _, file := range local.folders {
		file.Close()
	}
	local.source.close()
}

func (local *artworkLocal) load(ctx context.Context) (artworkBytes, error) {
	data, mime, err := artworkEmbedded(ctx, local.source.audio)
	if err != nil {
		return artworkBytes{}, err
	}
	if len(data) > 0 {
		return artworkBytes{data, mime}, nil
	}
	for _, file := range local.folders {
		if err := ctx.Err(); err != nil {
			return artworkBytes{}, err
		}
		info, err := file.Stat()
		if err != nil || info.Size() > 32<<20 {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(file, (32<<20)+1))
		if err != nil {
			continue
		}
		mime := artworkImageType(data)
		if len(data) <= 32<<20 && mime != "" {
			return artworkBytes{data, mime}, nil
		}
	}
	return artworkBytes{}, nil
}
