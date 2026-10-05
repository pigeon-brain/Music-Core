//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"reflect"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/text/cases"
)

type artworkChoice struct {
	source   *metadataSource
	file     *os.File
	filename string
	art      artworkBytes
	key      string
}

func (choice *artworkChoice) close() {
	if choice.file != nil {
		choice.file.Close()
		choice.file = nil
	}
	if choice.source != nil {
		choice.source.close()
		choice.source = nil
	}
	choice.art = artworkBytes{}
}

type artworkChoiceCandidate struct {
	name, folded string
	info         os.FileInfo
}

func artworkChoiceMissing() error {
	return &coreHTTPError{404, "같은 앨범 폴더에서 사진을 찾을 수 없습니다."}
}

func artworkChoiceExtension(name string) bool {
	// pathlib does not treat a single leading dot as a suffix.
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 {
		return false
	}
	switch cases.Fold().String(name[dot:]) {
	case ".jpg", ".jpeg", ".png", ".webp":
		return true
	}
	return false
}

// This keeps the first 128 eligible names in Python's stable casefold order,
// without retaining the entire directory or following any candidate symlink.
func artworkChoiceCandidates(ctx context.Context, parent *os.File) ([]artworkChoiceCandidate, error) {
	directory, err := openOriginalBeneath(parent, []string{"."})
	if err != nil {
		return nil, errMediaLegacy
	}
	defer directory.Close()
	candidates := make([]artworkChoiceCandidate, 0, 128)
	fold := cases.Fold()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		batch, readErr := directory.ReadDir(256)
		for _, entry := range batch {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			name := entry.Name()
			if !artworkChoiceExtension(name) || entry.Type()&os.ModeType != 0 {
				continue
			}
			// Even a reported regular entry can be replaced before open. The
			// shared openat walker rejects symlinks and never blocks on a FIFO.
			file, err := openOriginalBeneath(parent, []string{name})
			if err != nil {
				if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ENXIO) {
					continue
				}
				return nil, errMediaLegacy
			}
			info, statErr := file.Stat()
			file.Close()
			if statErr != nil {
				return nil, errMediaLegacy
			}
			if !info.Mode().IsRegular() || info.Size() > artworkOriginalMaxBytes {
				continue
			}
			candidate := artworkChoiceCandidate{name, fold.String(name), info}
			// Insert after equal keys, matching sorted(..., key=casefold)'s
			// stable ordering of the directory iterator.
			at := sort.Search(len(candidates), func(i int) bool { return candidates[i].folded > candidate.folded })
			if at == 128 {
				continue
			}
			if len(candidates) < 128 {
				candidates = append(candidates, artworkChoiceCandidate{})
			}
			copy(candidates[at+1:], candidates[at:len(candidates)-1])
			candidates[at] = candidate
		}
		if readErr == io.EOF {
			return candidates, nil
		}
		if readErr != nil {
			return nil, errMediaLegacy
		}
	}
}

type artworkChoiceReader struct {
	ctx  context.Context
	file *os.File
}

func (reader artworkChoiceReader) Read(data []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	return reader.file.Read(data)
}

func artworkChoiceKey(asset mediaAsset, filename string, root, audio, parent, candidate os.FileInfo) (string, error) {
	raw, err := json.Marshal([]any{"artwork-choice-v1", asset.ID, asset.Library, asset.Root, asset.Identity, asset.Relative, asset.Revision,
		artworkFileIdentity(root), artworkFileIdentity(audio), artworkFileIdentity(parent), filename, artworkFileIdentity(candidate)})
	return string(raw), err
}

// Revalidation performs no image read or directory scan. The parent directory
// identity changes when membership changes, including at the 128-name boundary.
func (choice *artworkChoice) revalidate(ctx context.Context, asset mediaAsset) error {
	changed := &coreHTTPError{409, "커버 원본이 변경됐습니다. 다시 갱신하세요."}
	if err := ctx.Err(); err != nil {
		return err
	}
	if choice.source == nil || choice.filename == "" {
		return changed
	}
	source, err := openMetadataSource(ctx, asset, false)
	if err != nil {
		return err
	}
	defer source.close()
	file, err := openOriginalBeneath(source.parent, []string{choice.filename})
	if err != nil {
		return changed
	}
	defer file.Close()
	files := []*os.File{source.directory, source.audio, source.parent, file}
	info := make([]os.FileInfo, len(files))
	for i, descriptor := range files {
		info[i], err = descriptor.Stat()
		if err != nil {
			return changed
		}
	}
	if !info[3].Mode().IsRegular() || info[3].Size() > artworkOriginalMaxBytes {
		return changed
	}
	key, err := artworkChoiceKey(asset, choice.filename, info[0], info[1], info[2], info[3])
	if err != nil {
		return err
	}
	if key != choice.key {
		return changed
	}
	for i, descriptor := range files {
		after, err := descriptor.Stat()
		if err != nil || !reflect.DeepEqual(artworkFileIdentity(info[i]), artworkFileIdentity(after)) {
			return changed
		}
	}
	if err := checkOriginalRoot(asset.Root, source.anchor.Name(), asset.Identity, info[0]); err != nil {
		return err
	}
	return ctx.Err()
}

func openArtworkChoice(ctx context.Context, asset mediaAsset, filename string) (*artworkChoice, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !fs.ValidPath(filename) || strings.ContainsAny(filename, "/\x00") || filename == "." || !artworkChoiceExtension(filename) {
		return nil, artworkChoiceMissing()
	}
	source, err := openMetadataSource(ctx, asset, false)
	if err != nil {
		return nil, err
	}
	choice := &artworkChoice{source: source, filename: filename}
	success := false
	defer func() {
		if !success {
			choice.close()
		}
	}()
	// Descriptor identity includes ctime and inode, detecting replacements
	// even when byte size and mtime have been preserved.
	rootInfo, err := source.directory.Stat()
	if err != nil {
		return nil, errMediaLegacy
	}
	audioInfo, err := source.audio.Stat()
	if err != nil {
		return nil, errMediaLegacy
	}
	parentInfo, err := source.parent.Stat()
	if err != nil {
		return nil, errMediaLegacy
	}
	candidates, err := artworkChoiceCandidates(ctx, source.parent)
	if err != nil {
		return nil, err
	}
	var selected os.FileInfo
	for _, candidate := range candidates {
		if candidate.name == filename {
			selected = candidate.info
			break
		}
	}
	if selected == nil {
		return nil, artworkChoiceMissing()
	}
	choice.file, err = openOriginalBeneath(source.parent, []string{filename})
	if err != nil {
		return nil, artworkChoiceMissing()
	}
	before, err := choice.file.Stat()
	if err != nil || !before.Mode().IsRegular() || before.Size() > artworkOriginalMaxBytes {
		return nil, artworkChoiceMissing()
	}
	if !reflect.DeepEqual(artworkFileIdentity(selected), artworkFileIdentity(before)) {
		return nil, errOriginalChanged
	}
	data, err := io.ReadAll(io.LimitReader(artworkChoiceReader{ctx, choice.file}, artworkOriginalMaxBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, artworkChoiceMissing()
	}
	if len(data) > artworkOriginalMaxBytes {
		return nil, errOriginalChanged
	}
	// Root/mount checks use the actual root descriptor, including for music
	// in a nested album directory. Reopening later produces a new comparable
	// key for the caller's authorization and DB-write revalidation.
	for _, pair := range []struct {
		file *os.File
		info os.FileInfo
	}{{choice.file, before}, {source.audio, audioInfo}, {source.parent, parentInfo}, {source.directory, rootInfo}} {
		after, err := pair.file.Stat()
		if err != nil || !reflect.DeepEqual(artworkFileIdentity(pair.info), artworkFileIdentity(after)) {
			return nil, errOriginalChanged
		}
	}
	if int64(len(data)) != before.Size() {
		return nil, errOriginalChanged
	}
	if err := checkOriginalRoot(asset.Root, source.anchor.Name(), asset.Identity, rootInfo); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key, err := artworkChoiceKey(asset, filename, rootInfo, audioInfo, parentInfo, before)
	if err != nil {
		return nil, err
	}
	choice.art = artworkBytes{data, artworkImageType(data)}
	choice.key = key
	success = true
	return choice, nil
}
