package main

import (
	"context"
	"errors"
	"math"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

func stageLocalScan(ctx context.Context, metadata *scanLocalMetadataRuntime, root *scanLocalRoot, stage *scanLocalStage, before scanLocalLibrary, operation scanOperation, existing map[string]scanLocalExisting, available int, report map[string]any, announce func(int, int64, int, int, int), beforeRead func()) (scanLocalReadResult, error) {
	folder, verifyContents := operation.FolderPath, operation.VerifyContents
	var walkErr error
	verified := 0
	if verifyContents {
		report["verify_contents"] = true
	}
	if folder != "" {
		report["folder_path"] = folder
	}
	seen := map[string]bool{}
	failed := map[string]bool{}
	newHashes := map[string]int{}
	readBytes := int64(0)
	filesRead := 0
	pulse := func() { announce(filesRead, readBytes, report["unchanged"].(int), len(seen), len(failed)) }
	ctx = context.WithValue(ctx, scanLocalProgressKey{}, pulse)
	if folder != "" {
		walkErr = root.selectScope(ctx, folder)
	}
	if errors.Is(walkErr, errOriginalUnsupported) {
		return scanLocalReadResult{}, errMediaLegacy
	}
	if walkErr == nil {
		walkErr = root.walk(ctx, func(file scanLocalFile) error {
			seen[file.Relative] = true
			pulse()
			if beforeRead != nil {
				beforeRead()
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			old, found := existing[file.Relative]
			sameStat := found && old.Size == file.Size && old.Mtime == file.MtimeNS
			if sameStat && !verifyContents {
				report["unchanged"] = report["unchanged"].(int) + 1
				return nil
			}
			var tags, raw map[string]any
			var digest string
			var err error
			if sameStat && old.Hash != "" {
				digest, err = hashLocalScanFile(ctx, file)
			}
			unchanged := sameStat && digest != "" && digest == old.Hash
			if err == nil && !unchanged {
				checkedDigest := digest
				tags, raw, err = metadata.extract(ctx, file, path.Base(strings.TrimSuffix(filepath.ToSlash(before.Root), "/")))
				if err == nil {
					digest, err = hashLocalScanFile(ctx, file)
					if err == nil && checkedDigest != "" && digest != checkedDigest {
						err = errOriginalChanged
					}
				}
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				failed[file.Relative] = true
				report["errors"] = append(report["errors"].([]any), map[string]any{"path": file.Relative, "message": scanFailureKind(err)})
				return nil
			}
			if verifyContents && found && old.Status == "available" && old.Hash == digest && digest != "" {
				verified++
			}
			count, err := strconv.ParseInt(file.Size, 10, 64)
			if err != nil || count < 0 || count > math.MaxInt64-readBytes {
				return scanValueError("스캔 읽기 크기를 계산할 수 없습니다.")
			}
			readBytes += count
			filesRead++
			if unchanged {
				report["unchanged"] = report["unchanged"].(int) + 1
				return nil
			}
			group, err := scanLocalGroup(file.Relative, tags)
			if err != nil {
				return err
			}
			search, err := scanLocalSearch(tags, file.Relative)
			if err != nil {
				return err
			}
			if err = stage.add(scanLocalStaged{Relative: file.Relative, Size: file.Size, Mtime: file.MtimeNS, Digest: digest, Group: group, Search: search, Tags: tags, Raw: raw}); err != nil {
				return err
			}
			if !found {
				newHashes[digest]++
			}
			return nil
		})
	}
	if ctx.Err() != nil {
		return scanLocalReadResult{}, ctx.Err()
	}
	if verifyContents {
		report["files_read"] = filesRead
	}
	if walkErr == nil && len(existing) > 0 && len(seen) == 0 {
		walkErr = errOriginalUnavailable
	}
	if walkErr != nil {
		return scanLocalReadResult{report: report}, walkErr
	}
	if verifyContents && folder == "" && available > 0 && available == verified && len(failed) == 0 {
		// An existing registration did not record the filesystem ID. Adopt a
		// stronger identity only after confirming its available originals.
		identity, err := localScanVerifiedRootIdentity(root)
		if err != nil {
			return scanLocalReadResult{}, err
		}
		root.identity = identity
	}
	if err := stage.writer.Flush(); err != nil {
		return scanLocalReadResult{}, err
	}
	return scanLocalReadResult{seen: seen, failed: failed, newHashes: newHashes, report: report, identity: root.identity, progress: scanLocalReadProgress{filesRead, readBytes, report["unchanged"].(int), len(seen), len(failed)}}, nil
}

const (
	scanLocalReadIdle          = 30 * time.Second
	scanLocalValidationTimeout = 5 * time.Second
)

type scanLocalReadProgress struct {
	read                    int
	bytes                   int64
	unchanged, seen, failed int
}

func (p scanLocalReadProgress) view(stage string, operation scanOperation) map[string]any {
	result := map[string]any{"stage": stage, "files_seen": p.seen, "files_read": p.read, "bytes_read": p.bytes, "unchanged": p.unchanged, "error_count": p.failed}
	if operation.VerifyContents {
		result["verify_contents"] = true
	}
	if operation.FolderPath != "" {
		result["folder_path"] = operation.FolderPath
	}
	return result
}

type scanLocalReadResult struct {
	stage        *scanLocalStage
	seen, failed map[string]bool
	newHashes    map[string]int
	report       map[string]any
	progress     scanLocalReadProgress
	identity     string
}

type scanLocalFSRequest struct {
	ctx   context.Context
	check func(*scanLocalRoot) error
	reply chan error
}

type scanLocalFS struct {
	ctx      context.Context
	cancel   context.CancelFunc
	requests chan scanLocalFSRequest
	done     chan struct{}
	// Additional handles opened by reconciliation remain actor-owned.
	extraRoots []*scanLocalRoot
}

func (fs *scanLocalFS) finish(ctx context.Context) {
	stillActive := fs.ctx.Err() == nil
	fs.cancel()
	if !stillActive {
		return
	}
	timer := time.NewTimer(scanLocalValidationTimeout)
	defer timer.Stop()
	select {
	case <-fs.done:
	case <-ctx.Done():
	case <-timer.C:
	}
}

func (fs *scanLocalFS) call(ctx context.Context, check func(*scanLocalRoot) error) error {
	ctx, cancel := context.WithTimeout(ctx, scanLocalValidationTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	req := scanLocalFSRequest{ctx: ctx, check: check, reply: make(chan error, 1)}
	select {
	case fs.requests <- req:
	case <-ctx.Done():
		fs.cancel()
		return ctx.Err()
	case <-fs.ctx.Done():
		return fs.ctx.Err()
	}
	select {
	case err := <-req.reply:
		if ctx.Err() != nil {
			fs.cancel()
			return ctx.Err()
		}
		return err
	case <-ctx.Done():
		fs.cancel()
		return ctx.Err()
	case <-fs.ctx.Done():
		return fs.ctx.Err()
	}
}

func (s *server) stageLocalScan(ctx context.Context, before scanLocalLibrary, operation scanOperation, existing map[string]scanLocalExisting, available int, startedAt string, progress func(map[string]any) error) (*scanLocalFS, scanLocalReadResult, error) {
	if progress != nil {
		if err := progress((scanLocalReadProgress{}).view("reading", operation)); err != nil {
			return nil, scanLocalReadResult{}, err
		}
	}
	idle := scanLocalReadIdle
	if s.scanRootOpens.readIdle > 0 {
		idle = s.scanRootOpens.readIdle
	}
	var beforeRead func()
	if s.scanRootOpens.beforeRead != nil {
		beforeRead = func() { s.scanRootOpens.beforeRead(before.Root) }
	}
	return startScanLocalFS(ctx, &s.scanRootOpens, before.Root, idle, 5*time.Second,
		func() (*scanLocalRoot, error) { return openLocalScanRoot(before.Root, before.Identity) },
		func(ctx context.Context, root *scanLocalRoot, announce func(scanLocalReadProgress)) (scanLocalReadResult, error) {
			stage, err := newScanLocalStage()
			if err != nil {
				return scanLocalReadResult{}, err
			}
			metadata := s.metadata.fork(ctx)
			// The actor holds the metadata child and all FS descriptors until
			// its own cleanup, even if the worker stops waiting.
			defer metadata.close()
			report := map[string]any{"started_at": startedAt, "added": 0, "updated": 0, "moved": 0, "missing": 0, "unchanged": 0, "errors": []any{}}
			value, err := stageLocalScan(ctx, metadata, root, stage, before, operation, existing, available, report,
				func(read int, bytes int64, unchanged, seen, failed int) {
					announce(scanLocalReadProgress{read, bytes, unchanged, seen, failed})
				}, beforeRead)
			if err != nil {
				stage.close()
			} else {
				value.stage = stage
			}
			return value, err
		}, func(value scanLocalReadResult) {
			if value.stage != nil {
				value.stage.close()
			}
		}, func(state scanLocalReadProgress) error {
			if progress != nil {
				return progress(state.view("reading", operation))
			}
			return nil
		})
}

// startScanLocalFS runs only filesystem work. The worker receives value data
// and persists progress itself. A rejected result is cleaned up by its owner.
func startScanLocalFS[T, P any](ctx context.Context, opens *scanRootOpens, rootKey string, idle, progressInterval time.Duration,
	probe func() (*scanLocalRoot, error), prepare func(context.Context, *scanLocalRoot, func(P)) (T, error),
	discard func(T), progress func(P) error) (*scanLocalFS, T, error) {
	var zero T
	if err := opens.reserve(ctx, rootKey); err != nil {
		return nil, zero, err
	}
	fs := &scanLocalFS{requests: make(chan scanLocalFSRequest), done: make(chan struct{})}
	fs.ctx, fs.cancel = context.WithCancel(ctx)
	opened := make(chan time.Time)
	updates := make(chan struct{}, 1)
	type activity struct {
		at      time.Time
		value   P
		stalled bool
	}
	var activityMu sync.Mutex
	var latest activity
	latestActivity := func() activity {
		activityMu.Lock()
		defer activityMu.Unlock()
		return latest
	}
	type output struct {
		value      T
		err        error
		finishedAt time.Time
	}
	completed := make(chan output)
	accepted := make(chan bool, 1)
	go func() {
		defer close(fs.done)
		defer opens.release(rootKey)
		defer func() {
			for _, root := range fs.extraRoots {
				root.close()
			}
		}()
		root, err := opens.probe(rootKey, probe)
		if root != nil {
			defer root.close()
		}
		var value T
		transferred := false
		defer func() {
			if !transferred {
				discard(value)
			}
		}()
		if err == nil && fs.ctx.Err() == nil {
			lastIO := time.Now()
			select {
			case opened <- lastIO:
			case <-fs.ctx.Done():
				return
			}
			value, err = prepare(fs.ctx, root, func(update P) {
				now := time.Now()
				activityMu.Lock()
				latest = activity{at: now, value: update, stalled: latest.stalled || !now.Before(lastIO.Add(idle))}
				activityMu.Unlock()
				lastIO = now
				select {
				case updates <- struct{}{}:
				default:
				}
			})
		}
		select {
		case completed <- output{value: value, err: err, finishedAt: time.Now()}:
			transferred = <-accepted
		case <-fs.ctx.Done():
			return
		}
		if !transferred {
			return
		}

		for {
			select {
			case <-fs.ctx.Done():
				return
			case request := <-fs.requests:
				err := fs.ctx.Err()
				if err == nil {
					err = request.ctx.Err()
				}
				if err == nil {
					check := func() error { return request.check(root) }
					if opens.validation != nil {
						err = opens.validation(rootKey, check)
					} else {
						err = check()
					}
				}
				request.reply <- err
			}
		}
	}()

	deadline := time.Now().Add(scanRootOpenTimeout)
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	lastProgress := time.Now()
	refreshDeadline := func(current activity) {
		if !current.at.IsZero() && !current.stalled {
			deadline = current.at.Add(idle)
		}
	}
	for {
		select {
		case openedAt := <-opened:
			if !openedAt.Before(deadline) {
				fs.cancel()
				return nil, zero, context.DeadlineExceeded
			}
			deadline = openedAt.Add(idle)
			timer.Reset(time.Until(deadline))
		case <-updates:
			current := latestActivity()
			refreshDeadline(current)
			if current.stalled || !time.Now().Before(deadline) {
				fs.cancel()
				return nil, zero, context.DeadlineExceeded
			}
			timer.Reset(time.Until(deadline))
			if progress != nil && time.Since(lastProgress) >= progressInterval {
				if err := progress(current.value); err != nil {
					fs.cancel()
					return nil, zero, err
				}
				lastProgress = time.Now()
			}
		case out := <-completed:
			current := latestActivity()
			refreshDeadline(current)
			err := ctx.Err()
			if err == nil && (current.stalled || !out.finishedAt.Before(deadline)) {
				err = context.DeadlineExceeded
			}
			accepted <- err == nil && out.err == nil
			if err != nil {
				fs.cancel()
				return nil, zero, err
			}
			if out.err != nil {
				fs.cancel()
				return nil, out.value, out.err
			}
			return fs, out.value, nil
		case <-timer.C:
			current := latestActivity()
			refreshDeadline(current)
			if !current.stalled && time.Now().Before(deadline) {
				timer.Reset(time.Until(deadline))
				continue
			}
			fs.cancel()
			return nil, zero, context.DeadlineExceeded
		case <-ctx.Done():
			fs.cancel()
			return nil, zero, ctx.Err()
		}
	}
}
