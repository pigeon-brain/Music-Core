package main

import (
	"context"

	"github.com/kimwoo666/Music-Core/server-go/internal/metadatalib"
)

type scanLocalProperties = metadatalib.Properties

func (r *scanLocalMetadataRuntime) extract(ctx context.Context, file scanLocalFile, rootName string) (map[string]any, map[string]any, error) {
	raw, err := scanReadLocalRaw(ctx, file)
	if err != nil {
		return nil, nil, err
	}
	p, err := r.properties(ctx, file)
	if err != nil {
		return nil, nil, err
	}
	technical, err := scanLocalTechnical(ctx, file, p)
	if err != nil {
		return nil, nil, err
	}
	tags, err := scanLocalNormalize(file.Relative, rootName, raw, technical)
	if err != nil {
		return nil, nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err = checkOriginalFile(file.File, file.Size, file.MtimeNS); err != nil {
		return nil, nil, err
	}
	values := make(map[string]any, len(raw.values))
	for key, value := range raw.values {
		values[key] = value
	}
	return tags, values, nil
}
