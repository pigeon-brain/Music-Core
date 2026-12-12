//go:build linux || windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"strings"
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
	audioInfo, err := metadataFileInfo(source.audio)
	if err != nil {
		return nil, err
	}
	identity := []any{"go-webp-v5-folder-resolution", asset.ID, asset.Root, asset.Identity, asset.Relative, asset.Revision, size,
		artworkFileIdentity(audioInfo)}
	if err := local.readFolder(ctx, source.parent, &identity); err != nil {
		return nil, err
	}
	// Disc folders often contain only audio. Look one level up for this
	// album's cover, never in the library root or in a sibling edition.
	relative := strings.ReplaceAll(asset.Relative, "\\", "/")
	discFolder := path.Dir(relative)
	albumFolder := path.Dir(discFolder)
	if albumFolder != "." && scanLocalDiscFolder.MatchString(path.Base(discFolder)) {
		dir, err := openMetadataDirectory(source.directory, strings.Split(albumFolder, "/"))
		if err == nil {
			err = local.readFolder(ctx, dir, &identity)
			dir.Close()
			if err != nil {
				return nil, err
			}
		}
	}
	raw, err := json.Marshal(identity)
	if err != nil {
		return nil, err
	}
	local.key = string(raw)
	success = true
	return local, nil
}

// Keep the recognized sibling names in the same order, with disc art first.
func (local *artworkLocal) readFolder(ctx context.Context, parent *os.File, identity *[]any) error {
	info, err := metadataFileInfo(parent)
	if err != nil {
		return err
	}
	*identity = append(*identity, artworkFileIdentity(info))
	directory, err := openMetadataDirectory(parent, []string{"."})
	if err != nil {
		return err
	}
	defer directory.Close()
	wanted := map[string]bool{}
	for _, name := range artworkFolderNames {
		wanted[name] = true
	}
	names := map[string]string{}
	for {
		if err := ctx.Err(); err != nil {
			return err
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
			return errMediaLegacy
		}
	}
	for _, name := range artworkFolderNames {
		actual := names[name]
		if actual == "" {
			continue
		}
		file, err := openOriginalBeneath(parent, []string{actual})
		if err != nil {
			continue
		}
		info, err := metadataFileInfo(file)
		if err != nil || !info.Mode().IsRegular() {
			file.Close()
			continue
		}
		*identity = append(*identity, []any{actual, artworkFileIdentity(info)})
		local.folders = append(local.folders, file)
	}
	return nil
}

func (local *artworkLocal) close() {
	for _, file := range local.folders {
		file.Close()
	}
	local.source.close()
}

func (local *artworkLocal) load(ctx context.Context) (artworkBytes, error) {
	return local.loadWithRenderer(ctx, artworkResize)
}

func (local *artworkLocal) loadWithRenderer(ctx context.Context, render func(context.Context, []byte, int) ([]byte, string, error)) (artworkBytes, error) {
	data, mime, embeddedErr := artworkEmbedded(ctx, local.source.audio)
	if embeddedErr != nil && !errors.Is(embeddedErr, errEmbeddedArtworkTooLarge) {
		return artworkBytes{}, embeddedErr
	}
	embedded := artworkBytes{data, mime}
	var embeddedResolution uint64
	if len(data) > 0 && len(local.folders) > 0 {
		embeddedResolution, _ = artworkOriginalResolution(data)
	}
	for _, file := range local.folders {
		if err := ctx.Err(); err != nil {
			return artworkBytes{}, err
		}
		info, err := metadataFileInfo(file)
		if err != nil || info.Size() > 32<<20 {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(file, (32<<20)+1))
		if err != nil {
			continue
		}
		mime := artworkImageType(data)
		if len(data) > 32<<20 || mime == "" {
			continue
		}
		resolution, err := artworkOriginalResolution(data)
		if err != nil || resolution <= embeddedResolution {
			continue
		}
		if artworkLargeJPEGSource(data) {
			err := validateLargeArtworkPixels(ctx, data, render)
			if ctx.Err() != nil {
				return artworkBytes{}, ctx.Err()
			}
			if err != nil {
				continue
			}
		}
		return artworkBytes{data, mime}, nil
	}
	if artworkSupportedLargeJPEG(embedded.data) {
		if err := validateLargeArtworkPixels(ctx, embedded.data, render); err != nil {
			return artworkBytes{}, err
		}
	}
	return embedded, embeddedErr
}
