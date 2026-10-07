//go:build linux || windows

package main

import (
	"context"
	"io"
)

func lyricsLocal(ctx context.Context, asset mediaAsset, offline bool) (map[string]any, error) {
	unavailable := mediaError(409, "원본 폴더 또는 파일에 접근할 수 없습니다. 다시 스캔하세요.")
	source, err := openMetadataSource(ctx, asset, offline)
	if err != nil {
		return nil, err
	}
	defer source.close()
	for _, extension := range []string{".lrc", ".txt"} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := lyricsSidecarName(source.name, extension)
		sidecar, err := openOriginalBeneath(source.parent, []string{name})
		if err != nil {
			continue // Missing, symlink and non-readable candidates are not followed.
		}
		info, err := metadataFileInfo(sidecar)
		if err != nil || !info.Mode().IsRegular() || info.Size() > lyricsTextLimit {
			sidecar.Close()
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(sidecar, lyricsTextLimit+1))
		closeErr := sidecar.Close()
		if readErr != nil || closeErr != nil {
			return nil, unavailable
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if text, valid := lyricsSidecar(data); valid {
			document, err := parseLyrics(text, "sidecar")
			if err != nil {
				return nil, err
			}
			if document["text"] != "" {
				return document, nil
			}
		}
		break // An empty/invalid selected LRC falls back to embedded, not TXT.
	}
	return lyricsEmbedded(ctx, source.audio)
}
