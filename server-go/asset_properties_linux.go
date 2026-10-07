//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"unicode/utf8"
)

type localPropertyFiles struct {
	source     *metadataSource
	identities [][]any
	choices    []artworkChoiceCandidate
}

func propertyFilesChanged() error {
	return &coreHTTPError{409, "원본 파일이나 앨범 폴더가 변경됐습니다. 다시 스캔하거나 조회하세요."}
}

func (files *localPropertyFiles) close() {
	if files.source != nil {
		files.source.close()
		files.source = nil
	}
}

func (files *localPropertyFiles) candidates() []propertyArtworkCandidate {
	result := make([]propertyArtworkCandidate, 0, len(files.choices))
	for _, choice := range files.choices {
		result = append(result, propertyArtworkCandidate{choice.name, choice.info.Size()})
	}
	return result
}

func propertyFileIdentities(source *metadataSource) ([][]any, error) {
	result := make([][]any, 0, 3)
	for _, file := range []*os.File{source.directory, source.parent, source.audio} {
		info, err := file.Stat()
		if err != nil {
			return nil, propertyFilesChanged()
		}
		result = append(result, artworkFileIdentity(info))
	}
	return result, nil
}

func openPropertyFiles(ctx context.Context, asset mediaAsset) (propertyFiles, error) {
	source, err := openMetadataSource(ctx, asset, true)
	if err != nil {
		return nil, err
	}
	files := &localPropertyFiles{source: source}
	success := false
	defer func() {
		if !success {
			files.close()
		}
	}()
	files.identities, err = propertyFileIdentities(source)
	if err != nil {
		return nil, err
	}
	files.choices, err = artworkChoiceCandidates(ctx, source.parent)
	if err != nil {
		return nil, err
	}
	after, err := propertyFileIdentities(source)
	if err != nil || !reflect.DeepEqual(after, files.identities) {
		return nil, propertyFilesChanged()
	}
	if err = files.revalidate(ctx, asset); err != nil {
		return nil, err
	}
	success = true
	return files, nil
}

func (files *localPropertyFiles) revalidate(ctx context.Context, asset mediaAsset) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	source, err := openMetadataSource(ctx, asset, true)
	if err != nil {
		return err
	}
	defer source.close()
	before, err := propertyFileIdentities(source)
	if err != nil || !reflect.DeepEqual(before, files.identities) {
		return propertyFilesChanged()
	}
	for _, choice := range files.choices {
		if err := ctx.Err(); err != nil {
			return err
		}
		file, err := openOriginalBeneath(source.parent, []string{choice.name})
		if err != nil {
			return propertyFilesChanged()
		}
		info, err := file.Stat()
		file.Close()
		if err != nil || !reflect.DeepEqual(artworkFileIdentity(info), artworkFileIdentity(choice.info)) {
			return propertyFilesChanged()
		}
	}
	after, err := propertyFileIdentities(source)
	if err != nil || !reflect.DeepEqual(after, files.identities) {
		return propertyFilesChanged()
	}
	root, err := source.directory.Stat()
	if err != nil {
		return propertyFilesChanged()
	}
	if err = checkOriginalRoot(asset.Root, source.anchor.Name(), asset.Identity, root); err != nil {
		return propertyFilesChanged()
	}
	return ctx.Err()
}

// Informational CIFS mapping only: no connection, credentials or guessed root.
// The longest containing mount wins, matching core.artwork_actions.windows_root.
func propertyWindowsRootSnapshot(root, snapshot string) (string, error) {
	if !utf8.ValidString(snapshot) || len(snapshot) > 1<<20 {
		return "", errors.New("invalid mount snapshot")
	}
	parts := originalPosixParts(root)
	depth := -1
	best := ""
	for _, line := range strings.Split(snapshot, "\n") {
		if line == "" {
			continue
		}
		left, right, ok := strings.Cut(line, " - ")
		fields, source := strings.Fields(left), strings.Fields(right)
		if !ok || len(fields) < 5 || len(source) < 2 {
			return "", errors.New("invalid mount snapshot")
		}
		if source[0] != "cifs" || !strings.HasPrefix(source[1], "//") {
			continue
		}
		prefix := originalPosixParts(originalMountUnescape(fields[4]))
		if len(prefix) > len(parts) {
			continue
		}
		matches := true
		for i := range prefix {
			if prefix[i] != parts[i] {
				matches = false
				break
			}
		}
		if !matches {
			continue
		}
		relative := "."
		if len(parts) > len(prefix) {
			relative = strings.Join(parts[len(prefix):], "/")
		}
		value := strings.TrimRight(originalMountUnescape(source[1]), "/") + "/" + relative
		if len(prefix) > depth || len(prefix) == depth && value > best {
			depth, best = len(prefix), value
		}
	}
	return strings.ReplaceAll(strings.TrimRight(best, "/."), "/", "\\"), nil
}

func propertyWindowsRoot(ctx context.Context, root string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	file, err := os.Open("/proc/self/mountinfo")
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer file.Close()
	snapshot, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return propertyWindowsRootSnapshot(root, string(snapshot))
}
