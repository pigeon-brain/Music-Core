package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Standalone is an explicit migration owner. It never constructs a legacy
// backend; the pilot constructor continues to serve the existing proxy mode.
type standaloneSettings struct {
	controllerDirectory                            string
	playerUpdatesDirectory                         string
	transcode                                      transcodeConfig
	offlineBytes, artworkBytes                     int64
	artworkDirectory, artworkNative                string
	artworkJobs                                    int
	artworkPrecache                                bool
	scanInterval                                   time.Duration
	scanStartup                                    bool
	allowedRoots                                   []string
	desktop                                        bool
	navidromeURL, navidromeUser, navidromePassword string
	navidromeMusicRoot                             string
	audiomuseURL, audiomuseToken, audiomuseServer  string
	audiomuseRevisionToken                         string
	sourcePlaylistInterval                         time.Duration
	trusted                                        *trustedAccess
}

func loadStandaloneSettings() (standaloneSettings, error) {
	var c standaloneSettings
	env := func(name, fallback string) string {
		if value, present := os.LookupEnv(name); present {
			return value
		}
		return fallback
	}
	number := func(name string, fallback, minimum, maximum int64) (int64, error) {
		value, err := strconv.ParseInt(env(name, strconv.FormatInt(fallback, 10)), 10, 64)
		if err != nil || value < minimum || value > maximum {
			return 0, fmt.Errorf("%s is outside its supported range", name)
		}
		return value, nil
	}
	boolean := func(name string, fallback bool) (bool, error) {
		switch strings.ToLower(env(name, strconv.FormatBool(fallback))) {
		case "true", "1":
			return true, nil
		case "false", "0":
			return false, nil
		default:
			return false, fmt.Errorf("%s must be true/false or 1/0", name)
		}
	}
	c.controllerDirectory = env("MUSIC_CONTROLLER_DIR", standaloneControllerDefault())
	c.playerUpdatesDirectory = env("MUSIC_PLAYER_UPDATES_DIR", "")
	c.transcode.Directory = env("MUSIC_TRANSCODE_CACHE_DIR", ".local/transcodes")
	c.transcode.Binary = env("MUSIC_FFMPEG", "ffmpeg")
	c.artworkDirectory = env("MUSIC_ARTWORK_CACHE_DIR", ".local/artwork")
	// Optional native helper. FFmpeg remains the established configured default.
	c.artworkNative = env("MUSIC_GO_ARTWORK_NATIVE", "")
	var err error
	if c.transcode.CacheBytes, err = number("MUSIC_TRANSCODE_CACHE_BYTES", 512<<20, 16<<20, 64<<30); err != nil {
		return c, err
	}
	jobs, err := number("MUSIC_TRANSCODE_MAX_JOBS", 2, 1, 8)
	if err != nil {
		return c, err
	}
	c.transcode.MaxJobs = int(jobs)
	if c.offlineBytes, err = number("MUSIC_REMOTE_OFFLINE_CACHE_BYTES", 512<<20, 64<<20, 64<<30); err != nil {
		return c, err
	}
	if c.artworkBytes, err = number("MUSIC_ARTWORK_CACHE_BYTES", 256<<20, 16<<20, 64<<30); err != nil {
		return c, err
	}
	jobs, err = number("MUSIC_ARTWORK_MAX_JOBS", 4, 1, 8)
	if err != nil {
		return c, err
	}
	c.artworkJobs = int(jobs)
	if c.artworkPrecache, err = boolean("MUSIC_ARTWORK_PRECACHE", true); err != nil {
		return c, err
	}
	interval, err := number("MUSIC_SCAN_INTERVAL_SECONDS", 0, 0, 604800)
	if err != nil {
		return c, err
	}
	if interval != 0 && interval < 300 {
		return c, errors.New("MUSIC_SCAN_INTERVAL_SECONDS must be 0 or 300..604800")
	}
	c.scanInterval = time.Duration(interval) * time.Second
	if c.scanStartup, err = boolean("MUSIC_SCAN_ON_STARTUP", false); err != nil {
		return c, err
	}
	interval, err = number("MUSIC_SOURCE_PLAYLIST_SYNC_INTERVAL_SECONDS", 3600, 300, 86400)
	if err != nil {
		return c, err
	}
	c.sourcePlaylistInterval = time.Duration(interval) * time.Second
	if err = json.Unmarshal([]byte(env("MUSIC_ALLOWED_ROOTS", "[]")), &c.allowedRoots); err != nil || c.allowedRoots == nil {
		return c, errors.New("MUSIC_ALLOWED_ROOTS must be a JSON array of paths")
	}
	for i, root := range c.allowedRoots {
		if root == "" {
			return c, errors.New("MUSIC_ALLOWED_ROOTS contains an empty path")
		}
		if c.allowedRoots[i], err = filepath.Abs(root); err != nil {
			return c, errors.New("MUSIC_ALLOWED_ROOTS contains an invalid path")
		}
	}
	c.navidromeURL, c.navidromeUser, c.navidromePassword = env("NAVIDROME_URL", ""), env("NAVIDROME_USER", ""), env("NAVIDROME_PASSWORD", "")
	c.audiomuseURL, c.audiomuseToken, c.audiomuseServer = env("MUSIC_AUDIOMUSE_URL", ""), env("MUSIC_AUDIOMUSE_TOKEN", ""), env("MUSIC_AUDIOMUSE_SERVER", "")
	c.audiomuseRevisionToken = env("MUSIC_AUDIOMUSE_REVISION_TOKEN", "")
	c.navidromeMusicRoot = env("NAVIDROME_MUSIC_ROOT", "")
	if c.trusted, err = loadTrustedAccess(env("MUSIC_TRUSTED_ACCESS_FILE", "")); err != nil {
		return c, err
	}
	return c, nil
}

// Check the actual schema required by the connected owners. This does not
// create tables or claim that every Core API has been implemented.
func standaloneDatabaseReady(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return errors.New("PostgreSQL is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := pool.Ping(ctx); err != nil {
		return err
	}
	if err := requireDatabaseUTF8(ctx, pool); err != nil {
		return err
	}
	_, err := pool.Exec(ctx, `SELECT l.id,l.root,l.root_identity,l.catalog_revision,
        t.digest,t.user_id,t.library_ids,t.revoked,
        p.id,p.output_id,p.output_generation,p.queue,p.auto_dj,
        j.id,j.status,j.progress,
        r.library_id,r.kind,r.credential,r.generation,
        a.id,a.tags,a.raw_tags,a.content_hash,
        pl.id,pl.kind,pl.entries,pl.rule,pl.version,
        pr.user_id,pr.operation_id,pr.request_hash,pr.result,pr.created_at,
        sl.playlist_id,sl.owner_id,sl.source_id,sl.external_id,sl.username,
        sl.configured,sl.credential,sl.auto_enabled,sl.status,sl.checked_at,
		sl.error,sl.synced_version,sl.skip_unmatched,sl.source_revision,
		sq.user_id,sq.entries,sq.current,sq."position",sq.client,sq.updated_at,
		ij.id,ij.user_id,ij.created_at,ij.status,ij.snapshot,ij.result,
		ir.user_id,ir.library_id,ir.service,ir.imported_at,ir.summary,
		ps.instance,ps.user_id,ps.asset_id,ps."values",ps.fetched_at,
		ai.asset_id,ai.source_hash,ai."values",ai.file_credits,ai.override,ai.version,
		ar.id,ar.name,ar.name_key,ar.musicbrainz_id,
		ta.asset_id,ta.artist_id,ta.role,ta.position,ta.credited_name,ta.name_key,ta.source,
		ap.artist_id,ap."values",ap.updated_at,lr.literal_names,lr.version
        FROM libraries l,api_tokens t,playback_sessions p,scan_jobs j,remote_sources r,file_assets a,
		playlists pl,playlist_receipts pr,source_playlist_links sl,subsonic_queues sq,
		state_imports ij,state_import_receipts ir,provider_user_state ps,
		artist_indexes ai,artists ar,track_artists ta,artist_profiles ap,library_artist_rules lr LIMIT 0`)
	return err
}

// A dedicated connection guards both playback recovery and cache ownership.
// The operating Python Core must be stopped before deploying this owner.
func acquireStandaloneOwner(ctx context.Context, pool *pgxpool.Pool) (*pgx.Conn, error) {
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
	if err != nil {
		return nil, err
	}
	var held bool
	if err = conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(714260102)`).Scan(&held); err != nil || !held {
		_ = conn.Close(ctx)
		if err == nil {
			err = errors.New("another Go standalone owner is already running")
		}
		return nil, err
	}
	return conn, nil
}

type standaloneLifecycle struct {
	config     standaloneSettings
	controller *standaloneController
	updates    *standaloneController
	once       sync.Once
	ctx        context.Context
	cancel     context.CancelFunc
	work       sync.WaitGroup
	guard      *pgx.Conn
	provider   interface {
		discoveryProvider
		close()
	}
	rootMu       sync.RWMutex
	desktopRoots []string
}

func newStandaloneServer(parent context.Context, pool *pgxpool.Pool, token string, config standaloneSettings) (_ *server, err error) {
	if !transcodeSupported {
		return nil, errors.New("Go standalone requires supported platform file adapters")
	}
	startup, stop := context.WithTimeout(parent, 20*time.Second)
	defer stop()
	if err = standaloneDatabaseReady(startup, pool); err != nil {
		return nil, errors.New("PostgreSQL or required Core schema is unavailable; inspect with -database-plan")
	}
	ctx, cancel := context.WithCancel(parent)
	s := newServer(pool, token, nil)
	s.trusted = config.trusted
	s.lifecycle = &standaloneLifecycle{ctx: ctx, cancel: cancel, config: config, controller: newStandaloneController(config.controllerDirectory)}
	if config.playerUpdatesDirectory != "" {
		s.lifecycle.updates = newStandaloneController(config.playerUpdatesDirectory)
	}
	defer func() {
		if err != nil {
			s.closeRuntime()
		}
	}()
	if s.lifecycle.guard, err = acquireStandaloneOwner(startup, pool); err != nil {
		return nil, err
	}
	if config.desktop {
		if err = s.restoreDesktopRoots(startup); err != nil {
			return nil, errors.New("desktop library roots are unavailable")
		}
	}
	s.remote = newRemoteSourcesRuntime()
	if s.offline, err = newOfflineCache(filepath.Join(config.transcode.Directory, "remote-originals"), config.offlineBytes); err != nil {
		return nil, errors.New("remote offline cache startup failed")
	}
	renderArtwork := func(ctx context.Context, data []byte, size int) ([]byte, string, error) {
		return artworkResizeWithBinary(ctx, config.transcode.Binary, data, size)
	}
	if config.artworkNative != "" {
		s.artwork = newNativeArtworkRuntime(config.artworkDirectory, config.artworkBytes, config.artworkNative)
		nativeRender := s.artwork.render
		s.artwork.render = func(ctx context.Context, data []byte, size int) ([]byte, string, error) {
			if artworkSupportedLargeJPEG(data) {
				return renderArtwork(ctx, data, size)
			}
			return nativeRender(ctx, data, size)
		}
	} else {
		s.artwork = newArtworkRuntime(config.artworkDirectory, config.artworkBytes, renderArtwork)
	}
	s.artwork.jobs = make(chan struct{}, config.artworkJobs)
	s.discovery = &discoveryRuntime{}
	if config.audiomuseURL != "" {
		provider, err := newAudioMuseProvider(config.audiomuseURL, config.audiomuseToken, config.audiomuseServer)
		if err != nil {
			return nil, err
		}
		provider.revisionToken = config.audiomuseRevisionToken
		s.lifecycle.provider, s.discovery.provider = provider, provider
		s.discovery.coreIDs = true
	} else if config.navidromeURL != "" {
		if s.lifecycle.provider, err = newDiscoverySonicProvider(config.navidromeURL, config.navidromeUser, config.navidromePassword); err != nil {
			return nil, err
		}
		s.discovery.provider = s.lifecycle.provider
	}
	binary, binaryErr := os.Executable()
	if binaryErr != nil {
		return nil, errors.New("metadata worker executable is unavailable")
	}
	s.metadata = newScanLocalMetadataRuntime(ctx, binary)
	encoder, err := newTranscoder(config.transcode)
	if err != nil {
		return nil, err
	}
	runtime := &playbackRuntime{transcode: encoder}
	if err = s.startPlaybackOwner(ctx, runtime); err != nil {
		_ = encoder.close()
		return nil, errors.New("playback owner recovery failed")
	}
	if s.scans, err = newScanJobsRuntime(ctx, s, config.scanInterval, config.scanStartup); err != nil {
		return nil, errors.New("scan owner startup failed")
	}
	s.warmer = newArtworkWarmer(ctx, s, config.artworkPrecache, config.artworkJobs)
	s.warmer.start()
	s.scans.start()
	s.lifecycle.work.Add(1)
	go func() {
		defer s.lifecycle.work.Done()
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = s.runDueSourcePlaylist(ctx, config.sourcePlaylistInterval)
			}
		}
	}()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	s.lifecycle.work.Add(1)
	go func() {
		defer s.lifecycle.work.Done()
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				check, stop := context.WithTimeout(ctx, 3*time.Second)
				err := s.lifecycle.guard.Ping(check)
				stop()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	return s, nil
}

func (s *server) closeRuntime() {
	if s.artistMetadata != nil {
		s.artistMetadata.client.CloseIdleConnections()
	}
	closeOwners := func() {
		if s.lifecycle != nil {
			s.lifecycle.cancel()
			s.lifecycle.work.Wait()
		}
		if s.scans != nil {
			s.scans.close()
		}
		if s.warmer != nil {
			s.warmer.close()
		}
		if s.lifecycle != nil {
			s.lifecycle.controller.close()
			s.lifecycle.updates.close()
		}
		if s.metadata != nil {
			s.metadata.close()
		}
		if s.artwork != nil {
			s.artwork.close()
		}
		if s.playback != nil {
			_ = s.playback.close()
		} else {
			if s.offline != nil {
				_ = s.offline.close()
			}
			if s.remote != nil {
				s.remote.close()
			}
		}
		if s.lifecycle != nil {
			if s.lifecycle.provider != nil {
				s.lifecycle.provider.close()
			}
			if s.lifecycle.guard != nil {
				ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
				defer stop()
				_ = s.lifecycle.guard.Close(ctx)
			}
		}
	}
	if s.lifecycle != nil {
		s.lifecycle.once.Do(closeOwners)
	} else {
		closeOwners()
	}
}

func (s *server) serveFallback(w http.ResponseWriter, r *http.Request) {
	if s.upstream != nil && s.proxy != nil {
		s.proxy.ServeHTTP(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/rest/") {
		detail(w, http.StatusNotImplemented, "이 API는 아직 Go 독립 서버에 이식되지 않았습니다.")
	} else {
		detail(w, http.StatusNotFound, "Not Found")
	}
}

func (s *server) serveStandaloneHealth(w http.ResponseWriter, r *http.Request) bool {
	if s.upstream != nil || (r.URL.Path != "/go/health" && r.URL.Path != "/health") {
		return false
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		detail(w, 405, "Method Not Allowed")
		return true
	}
	status, state := http.StatusOK, "ok"
	if err := standaloneDatabaseReady(r.Context(), s.pool); err != nil || (s.lifecycle != nil && s.lifecycle.ctx.Err() != nil) {
		status, state = http.StatusServiceUnavailable, "unavailable"
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": state, "mode": "standalone-migration", "database": "postgresql",
		"full_core_migrated": false, "python_fallback": false, "authentication": "bearer",
		"background_owners":         []string{"scan_jobs", "playback", "source_playlist_sync", "artwork_precache"},
		"remaining_owners":          []string{},
		"database_upgrade":          map[string]any{"implemented": true, "automatic": false, "head": standaloneSchemaHead},
		"trusted_access_configured": s.trusted != nil,
	})
	return true
}
