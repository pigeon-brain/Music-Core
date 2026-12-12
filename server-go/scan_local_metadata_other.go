//go:build !linux && !windows

package main

import "context"

type scanLocalMetadataRuntime struct{}

func newScanLocalMetadataRuntime(context.Context, string) *scanLocalMetadataRuntime {
	return &scanLocalMetadataRuntime{}
}
func (r *scanLocalMetadataRuntime) close() {}
func (r *scanLocalMetadataRuntime) properties(ctx context.Context, file scanLocalFile) (scanLocalProperties, error) {
	if err := ctx.Err(); err != nil {
		return scanLocalProperties{}, err
	}
	return scanLocalProperties{}, errOriginalUnsupported
}
func runScanMetadataWorker() int { return 2 }

func (r *scanLocalMetadataRuntime) fork(ctx context.Context) *scanLocalMetadataRuntime {
	return r
}
