//go:build !linux && !windows

package main

import "context"

type artworkLocal struct{ key string }

func openArtworkLocal(context.Context, mediaAsset, bool, int) (*artworkLocal, error) {
	return nil, errOriginalUnsupported
}
func (*artworkLocal) close() {}
func (*artworkLocal) load(context.Context) (artworkBytes, error) {
	return artworkBytes{}, errOriginalUnsupported
}
