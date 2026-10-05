package main

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"sync"
	"time"
)

type artworkBytes struct {
	data []byte
	mime string
}
type artworkCacheEntry struct {
	key     string
	value   artworkBytes
	expires time.Time
}
type artworkFlight struct {
	done          chan struct{}
	value         artworkBytes
	err           error
	ownerCanceled bool
}
type artworkRuntime struct {
	mu          sync.Mutex
	items       map[string]*list.Element
	lru         list.List
	bytes       int
	pending     map[string]*artworkFlight
	jobs        chan struct{}
	closed      chan struct{}
	closeOnce   sync.Once
	context     context.Context
	cancel      context.CancelFunc
	workers     sync.WaitGroup
	diskMu      sync.Mutex
	directory   *os.File
	diskLimit   int64
	diskBytes   int64
	diskCount   int
	diskChecked time.Time
	render      func(context.Context, []byte, int) ([]byte, string, error)
	renderClose func()
}

func newArtworkRuntime(directory string, limit int64, render func(context.Context, []byte, int) ([]byte, string, error)) *artworkRuntime {
	r := &artworkRuntime{items: map[string]*list.Element{}, pending: map[string]*artworkFlight{}, jobs: make(chan struct{}, 2), closed: make(chan struct{}), diskLimit: limit, render: render}
	r.context, r.cancel = context.WithCancel(context.Background())
	if directory != "" && limit > 0 {
		// Cache absence/full disks must not disable music. The native helper walks
		// cache ancestors without following links and retains a directory FD.
		r.directory, _ = transcodeDirectory(directory)
	}
	return r
}

func (r *artworkRuntime) close() {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		close(r.closed)
		r.cancel()
		r.items = map[string]*list.Element{}
		r.lru.Init()
		r.bytes = 0
		r.mu.Unlock()
		r.workers.Wait()
		if r.renderClose != nil {
			r.renderClose()
		}
		r.diskMu.Lock()
		if r.directory != nil {
			r.directory.Close()
			r.directory = nil
		}
		r.diskMu.Unlock()
	})
}

func (r *artworkRuntime) remember(key string, value artworkBytes, ttl time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-r.closed:
		return
	default:
	}
	if old := r.items[key]; old != nil {
		r.bytes -= len(old.Value.(artworkCacheEntry).value.data)
		r.lru.Remove(old)
		delete(r.items, key)
	}
	if len(value.data) > 8<<20 {
		return
	}
	expires := time.Time{}
	if len(value.data) == 0 {
		expires = time.Now().Add(60 * time.Second)
	} else if ttl > 0 {
		expires = time.Now().Add(ttl)
	}
	r.items[key] = r.lru.PushBack(artworkCacheEntry{key: key, value: value, expires: expires})
	r.bytes += len(value.data)
	for r.bytes > 8<<20 || len(r.items) > 256 {
		old := r.lru.Front()
		entry := old.Value.(artworkCacheEntry)
		r.bytes -= len(entry.value.data)
		delete(r.items, entry.key)
		r.lru.Remove(old)
	}
}

var errArtworkRetry = errors.New("artwork owner request canceled")

func (r *artworkRuntime) get(ctx context.Context, key string, size int, ttl time.Duration, load func(context.Context) (artworkBytes, error)) (artworkBytes, error) {
	for {
		value, err := r.getOnce(ctx, key, size, ttl, load)
		if !errors.Is(err, errArtworkRetry) {
			return value, err
		}
		if err := ctx.Err(); err != nil {
			return artworkBytes{}, err
		}
	}
}

func (r *artworkRuntime) getOnce(ctx context.Context, key string, size int, ttl time.Duration, load func(context.Context) (artworkBytes, error)) (artworkBytes, error) {
	r.mu.Lock()
	select {
	case <-r.closed:
		r.mu.Unlock()
		return artworkBytes{}, errors.New("artwork runtime closed")
	default:
	}
	if size > 0 {
		if element := r.items[key]; element != nil {
			entry := element.Value.(artworkCacheEntry)
			if entry.expires.IsZero() || time.Now().Before(entry.expires) {
				r.lru.MoveToBack(element)
				r.mu.Unlock()
				return entry.value, nil
			}
			r.bytes -= len(entry.value.data)
			delete(r.items, key)
			r.lru.Remove(element)
		}
	}
	if flight := r.pending[key]; flight != nil {
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return artworkBytes{}, ctx.Err()
		case <-r.closed:
			return artworkBytes{}, errors.New("artwork runtime closed")
		case <-flight.done:
			if flight.ownerCanceled && ctx.Err() == nil {
				return artworkBytes{}, errArtworkRetry
			}
			return flight.value, flight.err
		}
	}
	flight := &artworkFlight{done: make(chan struct{})}
	r.pending[key] = flight
	r.workers.Add(1)
	r.mu.Unlock()
	defer r.workers.Done()
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.context, cancel)
	defer func() { stop(); cancel() }()
	ctx = owned
	value, err := func() (artworkBytes, error) {
		if size > 0 && ttl == 0 {
			if value, ok := r.diskRead(key); ok {
				return value, nil
			}
		}
		select {
		case r.jobs <- struct{}{}:
		case <-ctx.Done():
			return artworkBytes{}, ctx.Err()
		case <-r.closed:
			return artworkBytes{}, errors.New("artwork runtime closed")
		}
		defer func() { <-r.jobs }()
		value, err := load(ctx)
		if err != nil {
			return artworkBytes{}, err
		}
		if size > 0 && len(value.data) > 0 {
			if r.render == nil {
				return artworkBytes{}, errMediaLegacy
			}
			data, mime, err := r.render(ctx, value.data, size)
			if err != nil {
				return artworkBytes{}, err
			}
			if ttl > 0 && len(data) == 0 {
				// A remote image whose pixels failed decoding is a provider error,
				// not a negative cache entry that masks a repaired source for 60s.
				return artworkBytes{}, remoteArtworkFailure()
			}
			value = artworkBytes{data: data, mime: mime}
		}
		return value, nil
	}()
	if err == nil && size > 0 {
		if ttl == 0 && len(value.data) > 0 {
			r.diskWrite(key, value)
		}
		r.remember(key, value, ttl)
	}
	r.mu.Lock()
	flight.value, flight.err = value, err
	flight.ownerCanceled = ctx.Err() != nil
	delete(r.pending, key)
	close(flight.done)
	r.mu.Unlock()
	return value, err
}

func artworkCacheName(key string) string {
	digest := sha256.Sum256([]byte(key))
	return hex.EncodeToString(digest[:]) + ".webp"
}
