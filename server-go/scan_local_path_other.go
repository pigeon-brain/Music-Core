//go:build !linux && !windows

package main

import "context"

// Preserve the Python owner on platforms without the verified Linux traversal.
type scanLocalRoot struct{}

func openLocalScanRoot(root, identity string) (*scanLocalRoot, error) {
	return nil, errOriginalUnsupported
}

func (r *scanLocalRoot) walk(ctx context.Context, visit func(scanLocalFile) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errOriginalUnsupported
}

func (r *scanLocalRoot) validate() error { return errOriginalUnsupported }

func (r *scanLocalRoot) selectScope(context.Context, string) error { return errOriginalUnsupported }

func (r *scanLocalRoot) validatePublication() error { return errOriginalUnsupported }

func (r *scanLocalRoot) close() {}
