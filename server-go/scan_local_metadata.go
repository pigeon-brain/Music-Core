package main

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/kimwoo666/Music-Core-Next/server-go/internal/metadatalib"
)

type scanLocalProperties = metadatalib.Properties

var errScanMetadataWorker = errors.New("local audio metadata worker failed")

type scanMetadataResponse struct {
	Status     string              `json:"status"`
	Properties scanLocalProperties `json:"properties"`
}

// Platform workers validate a read-only handle before calling this reader.
// The caller owns and closes file; WASM receives a ReaderAt, never a path.
func scanMetadataProbeFile(engine *metadatalib.Engine, file *os.File, hint string) scanMetadataResponse {
	response := scanMetadataResponse{Status: "invalid"}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return response
	}
	size, mtime := scanLocalStat(info)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	properties, err := engine.Probe(ctx, file, info.Size(), hint)
	if err == nil {
		err = checkOriginalFile(file, size, mtime)
	}
	if err == nil {
		return scanMetadataResponse{Status: "ok", Properties: properties}
	}
	if errors.Is(err, metadatalib.ErrBudget) {
		response.Status = "budget"
	}
	return response
}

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
