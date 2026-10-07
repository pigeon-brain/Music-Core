//go:build linux || windows

package main

import (
	"context"
	"os"
	"reflect"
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
		info, err := metadataFileInfo(file)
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
		info, err := metadataFileInfo(file)
		file.Close()
		if err != nil || !reflect.DeepEqual(artworkFileIdentity(info), artworkFileIdentity(choice.info)) {
			return propertyFilesChanged()
		}
	}
	after, err := propertyFileIdentities(source)
	if err != nil || !reflect.DeepEqual(after, files.identities) {
		return propertyFilesChanged()
	}
	root, err := metadataFileInfo(source.directory)
	if err != nil {
		return propertyFilesChanged()
	}
	if err = checkOriginalRoot(asset.Root, source.canonical, asset.Identity, root); err != nil {
		return propertyFilesChanged()
	}
	return ctx.Err()
}
