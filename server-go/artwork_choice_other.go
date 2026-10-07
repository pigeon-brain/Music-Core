//go:build !linux && !windows

package main

import "context"

type artworkChoice struct {
	art artworkBytes
	key string
}

func openArtworkChoice(context.Context, mediaAsset, string) (*artworkChoice, error) {
	return nil, errOriginalUnsupported
}

func (choice *artworkChoice) close() { choice.art = artworkBytes{} }

func (*artworkChoice) revalidate(context.Context, mediaAsset) error { return errOriginalUnsupported }
