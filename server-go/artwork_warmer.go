package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Scheduling mirrors the committed Python owner: deduplicate libraries, prefer
// current browsing, and use the same checked descriptors/cache as foreground.
// Remote sources and per-user custom covers are never precache inputs.
type artworkWarmer struct {
	s                 *server
	ctx               context.Context
	cancel            context.CancelFunc
	wg                sync.WaitGroup
	mu                sync.Mutex
	enabled           bool
	workers           int
	pending           []string
	active            bool
	completed, failed int64
	foregroundUntil   time.Time
	wake              chan struct{}
	// Seams exercise cancellation/lease boundaries, not another renderer.
	covers func(context.Context, string) ([]string, error)
	warm   func(context.Context, string) error
}

func newArtworkWarmer(parent context.Context, s *server, enabled bool, workers int) *artworkWarmer {
	ctx, cancel := context.WithCancel(parent)
	if workers < 1 {
		workers = 1
	}
	if workers > 2 {
		workers = 2
	}
	r := &artworkWarmer{s: s, ctx: ctx, cancel: cancel, enabled: enabled, workers: workers, wake: make(chan struct{}, 1)}
	r.covers = r.coverIDs
	r.warm = r.warmAsset
	return r
}

func (r *artworkWarmer) submit(library string) {
	if !r.enabled || r.ctx.Err() != nil {
		return
	}
	r.mu.Lock()
	found := false
	for _, id := range r.pending {
		if id == library {
			found = true
			break
		}
	}
	if !found && len(r.pending) < 256 {
		r.pending = append(r.pending, library)
	}
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}
func (r *artworkWarmer) foreground() {
	r.mu.Lock()
	r.foregroundUntil = time.Now().Add(2 * time.Second)
	r.mu.Unlock()
}
func (r *artworkWarmer) status() map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return map[string]any{"enabled": r.enabled, "configured": r.enabled, "implemented": true, "active": r.active, "pending_libraries": len(r.pending), "completed": r.completed, "failed": r.failed, "workers": r.workers}
}
func (r *artworkWarmer) start() {
	if !r.enabled {
		return
	}
	r.wg.Add(1)
	go func() { defer r.wg.Done(); r.work() }()
	r.submit("")
}
func (r *artworkWarmer) close() { r.cancel(); r.wg.Wait() }
func (r *artworkWarmer) idle() bool {
	for r.ctx.Err() == nil {
		r.mu.Lock()
		remaining := time.Until(r.foregroundUntil)
		r.mu.Unlock()
		if remaining <= 0 {
			return true
		}
		timer := time.NewTimer(remaining)
		select {
		case <-r.ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
	return false
}
func (r *artworkWarmer) record(err error) {
	if r.ctx.Err() != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		r.completed++
	} else {
		r.failed++
	}
}
func (r *artworkWarmer) work() {
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-r.wake:
		}
		for r.ctx.Err() == nil {
			r.mu.Lock()
			if len(r.pending) == 0 {
				r.active = false
				r.mu.Unlock()
				break
			}
			library := r.pending[0]
			r.pending = r.pending[1:]
			r.active = true
			r.mu.Unlock()
			ids, err := r.covers(r.ctx, library)
			if err != nil {
				r.record(err)
				continue
			}
			for offset := 0; offset < len(ids) && r.idle(); offset += r.workers {
				var batch sync.WaitGroup
				for i := offset; i < len(ids) && i < offset+r.workers; i++ {
					batch.Add(1)
					go func(id string) { defer batch.Done(); r.record(r.warm(r.ctx, id)) }(ids[i])
				}
				batch.Wait()
			}
		}
	}
}
func (r *artworkWarmer) coverIDs(parent context.Context, library string) ([]string, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	rows, err := r.s.pool.Query(ctx, `SELECT COALESCE(MIN(CASE WHEN a.tags->>'has_embedded_art'='true' THEN a.id END),MIN(a.id))
	 FROM file_assets a JOIN libraries l ON l.id=a.library_id JOIN release_tracks t ON t.id=a.release_track_id
	 LEFT JOIN remote_sources remote ON remote.library_id=l.id
	 WHERE remote.library_id IS NULL AND l.status NOT IN ('unavailable','not_scanned')
	 AND ($1='' OR l.id=$1) AND a.status='available' AND NOT a.catalog_duplicate
	 GROUP BY t.release_id ORDER BY MAX(a.added_at) DESC,t.release_id`, library)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
func (r *artworkWarmer) warmAsset(parent context.Context, id string) error {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	tx, err := r.s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	asset, err := readMediaAsset(ctx, tx, id)
	if err == nil {
		err = tx.Commit(ctx)
	} else {
		_ = tx.Rollback(ctx)
	}
	if err != nil {
		return err
	}
	if asset.Remote {
		return errors.New("remote artwork is outside precache")
	}
	local, err := openArtworkLocal(ctx, asset, false, 384)
	if err != nil {
		return err
	}
	defer local.close()
	// Foreground serializes the local identity string with the common remote/
	// custom identity encoder; use those exact bytes to share existing entries.
	key, err := json.Marshal(local.key)
	if err != nil {
		return err
	}
	_, err = r.s.artwork.get(ctx, string(key), 384, 0, func(ctx context.Context) (artworkBytes, error) {
		return local.loadWithRenderer(ctx, r.s.artwork.render)
	})
	return err
}
func (s *server) artworkForeground(path string) {
	if s.warmer != nil && (strings.HasPrefix(path, "/api/browse/") || strings.HasPrefix(path, "/api/catalog/") || strings.HasPrefix(path, "/rest/") || strings.HasPrefix(path, "/api/assets/") && strings.HasSuffix(path, "/artwork")) {
		s.warmer.foreground()
	}
}
