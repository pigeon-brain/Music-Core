//go:build !linux && !windows

package main

import "context"

func (s *server) runRootRecovery(context.Context, scanJobData, func(map[string]any) error) (map[string]any, error) {
	return nil, errOriginalUnsupported
}
