// Go migration pilot. PostgreSQL is retained; other routes use the Python backend
// during migration. This is not a replacement for the complete Core yet.
package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type principal struct {
	User      string
	Libraries []string
	Digest    string
}
type server struct {
	outputRegistry playbackOutputRegistry
	pool           *pgxpool.Pool
	adminDigest    [32]byte
	mediaSecret    []byte
	remote         *remoteSourcesRuntime
	offline        *offlineCache
	artwork        *artworkRuntime
	warmer         *artworkWarmer
	upstream       *url.URL
	proxy          *httputil.ReverseProxy
	artists        artistCache
	artistMetadata *artistMetadataRuntime
	playback       *playbackRuntime
	discovery      *discoveryRuntime
	scans          *scanJobsRuntime
	scanRootOpens  scanRootOpens
	trackLevels    trackLevelRuntime
	metadata       *scanLocalMetadataRuntime
	lifecycle      *standaloneLifecycle
	trusted        *trustedAccess
}

var errUnauthorized = errors.New("unauthorized")

func (s *server) authenticate(ctx context.Context, tx pgx.Tx, header string) (principal, error) {
	actor := principal{Libraries: []string{}}
	if !strings.HasPrefix(header, "Bearer ") {
		return actor, errUnauthorized
	}
	digest := sha256.Sum256([]byte(header[7:]))
	actor.Digest = hex.EncodeToString(digest[:])
	if subtle.ConstantTimeCompare(digest[:], s.adminDigest[:]) == 1 {
		actor.User = "owner"
		rows, err := tx.Query(ctx, `SELECT id FROM libraries ORDER BY id`)
		if err != nil {
			return actor, err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				return actor, err
			}
			actor.Libraries = append(actor.Libraries, id)
		}
		return actor, rows.Err()
	}
	var ids []byte
	err := tx.QueryRow(ctx, `SELECT user_id,library_ids FROM api_tokens WHERE digest=$1 AND revoked=false`, hex.EncodeToString(digest[:])).Scan(&actor.User, &ids)
	if errors.Is(err, pgx.ErrNoRows) {
		return actor, errUnauthorized
	}
	if err != nil {
		return actor, err
	}
	if err = json.Unmarshal(ids, &actor.Libraries); err != nil {
		return actor, err
	}
	return actor, nil
}

// Never turn a remote request into a trusted loopback owner request. Trusted
// local/Tailscale access stays on the original Python listener during this pilot.
func stripIdentityHeaders(h http.Header) {
	for key := range h {
		lower := strings.ToLower(key)
		if lower == "forwarded" || strings.HasPrefix(lower, "x-forwarded-") || strings.HasPrefix(lower, "tailscale-") {
			h.Del(key)
		}
	}
	h.Set("X-Forwarded-Host", "")
}

func newServer(pool *pgxpool.Pool, token string, upstream *url.URL) *server {
	s := &server{pool: pool, adminDigest: sha256.Sum256([]byte(token)), mediaSecret: []byte(token), upstream: upstream, artistMetadata: newArtistMetadataRuntime()}
	if upstream == nil {
		return s
	}
	s.proxy = &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(upstream)
		// Preserve the client's Host for legacy CORS/URL behavior but always mark
		// this as untrusted forwarding. Credentials remain the original Bearer.
		p.Out.Host = p.In.Host
		stripIdentityHeaders(p.Out.Header)
	}, ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
		detail(w, 502, "기존 Core에 연결할 수 없습니다.")
	}}
	return s
}

func detail(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"detail": message})
}

func (s *server) ensureProjection(ctx context.Context, authorization string) error {
	for attempt := 0; attempt < 3; attempt++ {
		err := s.publishProjection(ctx, authorization)
		var conflict *pgconn.PgError
		if !errors.As(err, &conflict) || (conflict.Code != "40001" && conflict.Code != "40P01") {
			return err
		}
		// A publisher waiting on the advisory lock can have an obsolete snapshot.
		// Retry in a fresh transaction, including the current token permission.
		if attempt == 2 {
			return err
		}
	}
	return nil
}

func (s *server) publishProjection(ctx context.Context, authorization string) error {
	_, err := s.publishAlbumProjection(ctx, authorization)
	return err
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Folder grants require the desktop owner's explicit bearer, before any
	// trusted-browser identity injection.
	if s.serveDesktop(w, r) {
		return
	}
	var accepted bool
	r, accepted = s.withTrustedAccess(w, r)
	if !accepted {
		return
	}
	s.artworkForeground(r.URL.Path)
	if s.serveSubsonic(w, r) {
		return
	}
	if s.serveLibraryDiagnostics(w, r) || s.serveRootRecovery(w, r) || s.serveStandaloneAdmin(w, r) || s.serveStandaloneController(w, r) {
		return
	}
	if s.serveStandaloneHealth(w, r) {
		return
	}
	if s.servePlayerUpdates(w, r) {
		return
	}
	if s.serveScanJobs(w, r) {
		return
	}
	if s.serveSourcePlaylists(w, r) {
		return
	}
	if s.serveSourceRegistry(w, r) {
		return
	}
	if s.serveLegacyNavidrome(w, r) {
		return
	}
	if s.serveArtworkActions(w, r) {
		return
	}
	if s.serveArtwork(w, r) {
		return
	}
	if s.serveLyrics(w, r) {
		return
	}
	if s.serveOffline(w, r) {
		return
	}
	if s.serveDiscovery(w, r) {
		return
	}
	if s.servePlayback(w, r) {
		return
	}
	if r.URL.Path == "/go/health" && r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"ok","mode":"catalog-pilot","database":"postgresql","full_core_migrated":false}`)
		return
	}
	if s.serveTrackLevel(w, r) || s.serveMedia(w, r) {
		return
	}
	if s.serveTokens(w, r) {
		return
	}
	if s.servePreferences(w, r) {
		return
	}
	if s.serveProvenance(w, r) {
		return
	}
	if s.serveAssetProperties(w, r) {
		return
	}
	if s.serveUserData(w, r) {
		return
	}
	if s.serveFilterPresets(w, r) {
		return
	}
	if s.serveMixRecipes(w, r) {
		return
	}
	if s.serveOfflinePlaylists(w, r) {
		return
	}
	if s.servePlaylistFiles(w, r) {
		return
	}
	if s.serveStateImports(w, r) {
		return
	}
	if s.servePlaylists(w, r) {
		return
	}
	if s.serveArtistNameRules(w, r) {
		return
	}
	if s.serveArtistReview(w, r) {
		return
	}
	if s.serveArtistEdits(w, r) {
		return
	}
	if s.serveArtistInfo(w, r) {
		return
	}
	if s.serveArtistResolve(w, r) {
		return
	}
	if s.serveArtists(w, r) {
		return
	}
	if s.serveFolders(w, r) {
		return
	}
	if s.servePlaybackSessions(w, r) {
		return
	}
	if s.serveCollections(w, r) {
		return
	}
	if s.serveTracks(w, r) {
		return
	}
	if s.serveAlbumEditionReview(w, r) {
		return
	}
	if s.serveAlbumFacets(w, r) {
		return
	}
	if r.URL.Path != "/api/browse/albums" || r.Method != http.MethodGet {
		s.serveFallback(w, r)
		return
	}
	values, parseErr := url.ParseQuery(r.URL.RawQuery)
	q, err := parseQuery(values)
	if parseErr != nil {
		err = parseErr
	}
	if err != nil {
		if values.Has("artist_role") {
			s.rejectParsedCoreValidation(w, r, nil, false, 1<<20)
		} else if !s.rejectCoreValidation(w, r, nil, false) {
			s.serveFallback(w, r)
		}
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	for attempt := 0; attempt < 2; attempt++ {
		result, ready, authErr, readErr := s.read(ctx, r.Header.Get("Authorization"), q)
		if authErr {
			detail(w, 401, "토큰이 유효하지 않거나 폐기됐습니다.")
			return
		}
		if readErr != nil {
			detail(w, 503, "앨범 조회를 처리할 수 없습니다.")
			return
		}
		if ready {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Music-Core-Catalog", "go-postgresql")
			_, _ = w.Write(result)
			return
		}
		if attempt == 0 {
			if err = s.ensureProjection(ctx, r.Header.Get("Authorization")); err != nil {
				if errors.Is(err, errUnauthorized) {
					detail(w, 401, "토큰이 유효하지 않거나 폐기됐습니다.")
					return
				}
				break
			}
		}
	}
	if q.ArtistRole != "" {
		detail(w, 503, "아티스트 역할별 앨범을 조회할 수 없습니다.")
		return
	}
	// Catalog changed again, or an obsolete-scope eviction raced publication.
	// Return the original authorized endpoint rather than stale summaries.
	s.serveFallback(w, r)
}

func (s *server) read(ctx context.Context, authorization string, q albumQuery) (json.RawMessage, bool, bool, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, false, false, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if errors.Is(err, errUnauthorized) {
		return nil, false, true, nil
	}
	if err != nil {
		return nil, false, false, err
	}
	ready, err := projectionReady(ctx, tx, scopeID(actor.Libraries), actor.Libraries)
	if err != nil || !ready {
		return nil, false, false, err
	}
	result, err := browse(ctx, tx, actor, q)
	if err == nil {
		err = tx.Commit(ctx)
	}
	return result, true, false, err
}

func serveUntilShutdown(ctx context.Context, httpServer *http.Server, listener net.Listener) error {
	owner, _ := httpServer.Handler.(*server)
	closeOwners := func() {
		if owner != nil {
			owner.closeRuntime()
		}
	}
	defer closeOwners()
	if owner != nil && owner.lifecycle != nil {
		ctx = owner.lifecycle.ctx
	}
	served := make(chan error, 1)
	go func() { served <- httpServer.Serve(listener) }()
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
		// SSE and producers must exit before Shutdown waits for handlers.
		closeOwners()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// Shutdown closes the listener before it finishes draining active requests.
		// Keep the caller alive until the drain completes or its deadline expires.
		return httpServer.Shutdown(shutdown)
	}
}

func runMain() error {
	listen := flag.String("listen", "127.0.0.1:8781", "HTTP address")
	backend := flag.String("backend", "http://127.0.0.1:8780", "existing Core loopback URL (pilot only)")
	standalone := flag.Bool("standalone", false, "start the Go migration owner without Python fallback (Linux/Windows)")
	desktop := flag.Bool("desktop", false, "standalone desktop child: ephemeral IPv4 loopback, JSON readiness, stop on stdin EOF")
	initializeDatabase := flag.Bool("initialize-database", false, "initialize an empty PostgreSQL schema, or check the supported revision; then exit")
	upgradeDatabase := flag.Bool("upgrade-database", false, "upgrade a recognized Alembic PostgreSQL schema atomically without Python; then exit")
	databasePlan := flag.Bool("database-plan", false, "inspect the known PostgreSQL revision and print pending migrations without applying them")
	desktopImport := flag.String("import-desktop-snapshot", "", "import a verified legacy SQLite transfer into an initialized empty PostgreSQL database; then exit")
	desktopImportSHA := flag.String("desktop-snapshot-sha256", "", "required SHA256 of the complete desktop transfer file")
	flag.Parse()
	maintenance := *initializeDatabase || *upgradeDatabase || *databasePlan || *desktopImport != ""
	if (*desktopImport != "" && (*initializeDatabase || *upgradeDatabase || *databasePlan)) || (*desktopImport == "" && *desktopImportSHA != "") {
		return errors.New("choose one database maintenance operation; snapshot hash requires desktop import")
	}
	if *desktop && (!*standalone || maintenance) {
		return errors.New("desktop requires standalone without database maintenance")
	}
	if (*initializeDatabase && (*upgradeDatabase || *databasePlan)) || (*upgradeDatabase && *databasePlan) {
		return errors.New("choose one database maintenance operation")
	}
	token := os.Getenv("MUSIC_CORE_TOKEN")
	if (!maintenance || *desktopImport != "") && len(token) < 24 {
		return errors.New("MUSIC_CORE_TOKEN must be configured (24+ characters)")
	}
	dsn := strings.Replace(os.Getenv("MUSIC_DATABASE_URL"), "postgresql+psycopg://", "postgresql://", 1)
	if !strings.HasPrefix(dsn, "postgresql://") && !strings.HasPrefix(dsn, "postgres://") {
		return errors.New("Go Core requires PostgreSQL MUSIC_DATABASE_URL")
	}
	var upstream *url.URL
	var err error
	var settings standaloneSettings
	if maintenance {
		// Initialization is a separate explicit operation; no HTTP/worker setup.
	} else if *standalone {
		if settings, err = loadStandaloneSettings(); err != nil {
			return err
		}
		settings.desktop = *desktop
		if *desktop {
			// Desktop never inherits server browser/Tailscale auto-auth.
			settings.trusted = nil
			*listen = "127.0.0.1:0"
		}
	} else {
		upstream, err = url.Parse(*backend)
		if err != nil || upstream.Scheme != "http" || (upstream.Hostname() != "127.0.0.1" && upstream.Hostname() != "localhost" && upstream.Hostname() != "::1") || upstream.User != nil || upstream.RawQuery != "" || upstream.Fragment != "" || (upstream.Path != "" && upstream.Path != "/") {
			return errors.New("backend must be a loopback HTTP origin")
		}
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return errors.New("Invalid PostgreSQL configuration")
	}
	cfg.MaxConns, cfg.MinConns = 4, 0
	cfg.MaxConnIdleTime = 30 * time.Second
	cfg.ConnConfig.RuntimeParams["application_name"] = "music-core-go-catalog"
	if *standalone {
		cfg.ConnConfig.RuntimeParams["application_name"] = "music-core-go-standalone"
	}
	// Preserve value-specific catalog plans with parameters bound.
	cfg.ConnConfig.RuntimeParams["plan_cache_mode"] = "force_custom_plan"
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *desktop {
		go func() { _, _ = io.Copy(io.Discard, os.Stdin); stop() }()
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return errors.New("PostgreSQL connection failed")
	}
	defer pool.Close()
	startup, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = pool.Ping(startup)
	cancel()
	if err != nil {
		return errors.New("PostgreSQL is unavailable")
	}
	if *initializeDatabase {
		if err = initializeStandaloneDatabase(ctx, pool); err != nil {
			return err
		}
		log.Printf("PostgreSQL schema ready at revision %s; no HTTP server started", standaloneSchemaHead)
		return nil
	}
	if *desktopImport != "" {
		receipt, err := importDesktopSnapshot(ctx, pool, *desktopImport, *desktopImportSHA, token, os.Getenv("MUSIC_DATABASE_URL"))
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(receipt)
	}
	if *upgradeDatabase || *databasePlan {
		plan, e := upgradeStandaloneDatabase(ctx, pool, *upgradeDatabase)
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(plan)
	}
	app := newServer(pool, token, upstream)
	if *standalone {
		if app, err = newStandaloneServer(ctx, pool, token, settings); err != nil {
			return err
		}
	}
	defer app.closeRuntime()
	httpServer := &http.Server{Addr: *listen, Handler: app, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	listener, err := net.Listen("tcp", httpServer.Addr)
	if err != nil {
		return errors.New("HTTP listener failed")
	}
	defer listener.Close()
	if *desktop {
		if err = json.NewEncoder(os.Stdout).Encode(map[string]int{"port": listener.Addr().(*net.TCPAddr).Port}); err != nil {
			return errors.New("desktop readiness delivery failed")
		}
	}
	if *standalone {
		log.Print("Go standalone migration owner started; Python fallback disabled; full Core migration incomplete")
	} else {
		log.Print("Go catalog pilot started; complete Core still uses Python")
	}
	if err = serveUntilShutdown(ctx, httpServer, listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return errors.New("HTTP server failed")
	}
	if *standalone && ctx.Err() == nil && app.lifecycle.ctx.Err() != nil {
		return errors.New("Go standalone database ownership was lost")
	}
	return nil
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--metadata-worker" {
		os.Exit(runScanMetadataWorker())
	}
	if err := runMain(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
