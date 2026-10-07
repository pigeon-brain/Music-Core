package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Verification metadata survives disposable byte-cache eviction. Provider
// revisions describe metadata; only hashing a complete original yields Digest.
type offlineOriginal struct {
	Asset, Revision, Digest string
	Generation, Size        int64
	Verified                float64
}

var offlineHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

func offlineValid(row *offlineOriginal, revision string, generation int64, now float64, fresh bool) bool {
	return row != nil && row.Revision == revision && row.Generation == generation && row.Size > 0 && offlineHash.MatchString(row.Digest) && !(fresh && row.Verified < now-30*24*3600)
}

type offlineState struct {
	asset      mediaAsset
	media      *remoteMedia
	generation int64
	verified   *offlineOriginal
}

// locked reads run in a short, fresh transaction after provider I/O. Lock token
// grants and source/catalog rows until publication commits so revocation and
// source edits cannot pass between the final check and the verified DB row.
func (s *server) offlineState(ctx context.Context, tx pgx.Tx, authorization, id string, locked bool) (offlineState, error) {
	state := offlineState{}
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return state, err
	}
	if locked && actor.Digest != hex.EncodeToString(s.adminDigest[:]) {
		var raw []byte
		err = tx.QueryRow(ctx, `SELECT user_id,library_ids FROM api_tokens WHERE digest=$1 AND revoked=false FOR SHARE`, actor.Digest).Scan(&actor.User, &raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return state, errUnauthorized
		}
		if err != nil || json.Unmarshal(raw, &actor.Libraries) != nil {
			if err == nil {
				err = errors.New("invalid stored library grants")
			}
			return state, err
		}
	}
	if locked {
		var found string
		err = tx.QueryRow(ctx, `SELECT a.id FROM file_assets a JOIN libraries l ON l.id=a.library_id
 JOIN remote_assets remote ON remote.asset_id=a.id JOIN remote_sources source ON source.library_id=remote.source_id
 WHERE a.id=$1 FOR SHARE OF a,l,remote,source`, id).Scan(&found)
		if errors.Is(err, pgx.ErrNoRows) {
			return state, &coreHTTPError{409, "저장소 목록이나 연결이 변경됐습니다. 다시 갱신하세요."}
		}
		if err != nil {
			return state, err
		}
	}
	state.asset, err = readMediaAsset(ctx, tx, id)
	if err != nil {
		return state, err
	}
	if !hasLibrary(actor.Libraries, state.asset.Library) {
		return state, &coreHTTPError{404, "곡을 찾을 수 없습니다."}
	}
	if !state.asset.Remote {
		return state, nil
	}
	if state.asset.Status != "available" || state.asset.LibraryStatus == "unavailable" || state.asset.LibraryStatus == "not_scanned" {
		return state, &coreHTTPError{409, "원격 저장소 목록을 갱신하세요."}
	}
	state.media, err = s.readRemoteMedia(ctx, tx, state.asset)
	if err != nil {
		return state, err
	}
	err = tx.QueryRow(ctx, `SELECT source.generation FROM remote_assets remote JOIN remote_sources source ON source.library_id=remote.source_id WHERE remote.asset_id=$1`, id).Scan(&state.generation)
	if err != nil {
		return state, err
	}
	row := &offlineOriginal{Asset: id}
	err = tx.QueryRow(ctx, `SELECT source_revision,source_generation,sha256,size,verified_at FROM remote_originals WHERE asset_id=$1`, id).Scan(&row.Revision, &row.Generation, &row.Digest, &row.Size, &row.Verified)
	if errors.Is(err, pgx.ErrNoRows) {
		return state, nil
	}
	if err == nil {
		state.verified = row
	}
	return state, err
}

func (s *server) readOfflineState(parent context.Context, authorization, id string) (offlineState, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return offlineState{}, err
	}
	defer tx.Rollback(ctx)
	state, err := s.offlineState(ctx, tx, authorization, id, false)
	if err == nil {
		err = tx.Commit(ctx)
	}
	return state, err
}

const offlineChangedMessage = "원본이 바뀌어 다운로드 목록을 다시 확인합니다."

func offlineChanged() error { return &coreHTTPError{503, offlineChangedMessage} }

func (s *server) prepareRemoteOffline(ctx context.Context, authorization, id, expected string) (*offlineOriginal, *os.File, func(), error) {
	state, err := s.readOfflineState(ctx, authorization, id)
	if err != nil {
		return nil, nil, nil, err
	}
	if !state.asset.Remote {
		return nil, nil, nil, &coreHTTPError{400, "원격 저장소의 곡만 준비할 수 있습니다."}
	}
	unlock, err := s.offline.lock(ctx, id)
	if err != nil {
		return nil, nil, nil, err
	}
	defer unlock()
	state, err = s.readOfflineState(ctx, authorization, id)
	if err != nil {
		return nil, nil, nil, err
	}
	if !state.asset.Remote {
		return nil, nil, nil, &coreHTTPError{400, "원격 저장소의 곡만 준비할 수 있습니다."}
	}
	if offlineValid(state.verified, state.asset.Revision, state.generation, float64(time.Now().UnixNano())/1e9, true) {
		file, release, openErr := s.offline.open(state.verified.Digest, state.verified.Size)
		if openErr == nil {
			if expected != "" && expected != state.verified.Digest {
				release()
				return nil, nil, nil, offlineChanged()
			}
			return state.verified, file, release, nil
		}
		if ctx.Err() != nil {
			return nil, nil, nil, ctx.Err()
		}
	}
	stage, err := s.offline.download(ctx, state.media)
	if err != nil {
		return nil, nil, nil, err
	}
	defer s.offline.discard(stage)
	// No DB connection was held during the provider download.
	dbCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(dbCtx, pgx.TxOptions{})
	if err != nil {
		return nil, nil, nil, err
	}
	defer tx.Rollback(dbCtx)
	current, err := s.offlineState(dbCtx, tx, authorization, id, true)
	if err != nil {
		return nil, nil, nil, err
	}
	if current.asset.Library != state.asset.Library || current.asset.Revision != state.asset.Revision || current.generation != state.generation || current.media.externalID != state.media.externalID {
		return nil, nil, nil, &coreHTTPError{409, "저장소 목록이나 연결이 변경됐습니다. 다시 갱신하세요."}
	}
	if err = s.offline.publish(stage); err != nil {
		return nil, nil, nil, err
	}
	file, release, err := s.offline.open(stage.digest, stage.size)
	if err != nil {
		return nil, nil, nil, err
	}
	keepLease := false
	defer func() {
		if !keepLease {
			release()
		}
	}()
	row := &offlineOriginal{Asset: id, Revision: state.asset.Revision, Generation: state.generation, Digest: stage.digest, Size: stage.size, Verified: float64(time.Now().UnixNano()) / 1e9}
	_, err = tx.Exec(dbCtx, `INSERT INTO remote_originals(asset_id,source_revision,source_generation,sha256,size,verified_at)
 VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(asset_id) DO UPDATE SET source_revision=EXCLUDED.source_revision,source_generation=EXCLUDED.source_generation,sha256=EXCLUDED.sha256,size=EXCLUDED.size,verified_at=EXCLUDED.verified_at`, id, row.Revision, row.Generation, row.Digest, row.Size, row.Verified)
	if err == nil {
		err = tx.Commit(dbCtx)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	if err = s.offline.trim(row.Digest); err != nil {
		return nil, nil, nil, err
	}
	if expected != "" && expected != row.Digest {
		return nil, nil, nil, offlineChanged()
	}
	keepLease = true
	return row, file, release, nil
}

func offlineFailure(w http.ResponseWriter, r *http.Request, err error) {
	var contract *coreHTTPError
	if errors.As(err, &contract) && contract.Status == 503 && (contract.Message == offlineChangedMessage || contract.Message == "원격 원본이 바뀌어 다운로드 목록을 다시 확인합니다.") {
		w.Header().Set("Retry-After", "2")
	}
	var media *mediaFailure
	if errors.As(err, &media) {
		detail(w, media.status, media.message)
		return
	}
	writeCoreFailure(w, r, err, "원격 원본을 준비하지 못했습니다. 저장소 연결을 확인하세요.")
}

func (s *server) serveOffline(w http.ResponseWriter, r *http.Request) bool {
	if s.serveOfflineManifest(w, r) {
		return true
	}
	if s.offline == nil {
		return false // Pilot keeps the existing owner until explicit activation.
	}
	path := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/offline/assets/"), "/")
	if !strings.HasPrefix(r.URL.Path, "/api/offline/assets/") || len(path) != 2 || (path[1] != "prepare" && path[1] != "content") {
		return false
	}
	if path[1] == "prepare" && r.Method != "POST" {
		return s.rejectCoreMethod(w, r, "POST")
	}
	if path[1] == "content" && r.Method != "GET" && r.Method != "HEAD" {
		return s.rejectCoreMethod(w, r, "GET, HEAD")
	}
	id, err := playbackUUID(path[0])
	if err != nil {
		return s.rejectCoreValidation(w, r, nil, false)
	}
	authorization := r.Header.Get("Authorization")
	if path[1] == "prepare" {
		row, _, release, err := s.prepareRemoteOffline(r.Context(), authorization, id, "")
		if err != nil {
			offlineFailure(w, r, err)
			return true
		}
		defer release()
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": row.Asset, "sha256": row.Digest, "bytes": row.Size})
		return true
	}
	revision := r.URL.Query().Get("revision")
	if !offlineHash.MatchString(revision) {
		return s.rejectCoreValidation(w, r, nil, false)
	}
	state, err := s.readOfflineState(r.Context(), authorization, id)
	if err != nil {
		offlineFailure(w, r, err)
		return true
	}
	var file *os.File
	var release func()
	if state.asset.Remote {
		if !offlineValid(state.verified, state.asset.Revision, state.generation, 0, false) || revision != state.verified.Digest {
			offlineFailure(w, r, &coreHTTPError{503, "원격 원본이 바뀌어 다운로드 목록을 다시 확인합니다."})
			return true
		}
		_, file, release, err = s.prepareRemoteOffline(r.Context(), authorization, id, revision)
	} else {
		if state.asset.Status != "available" || state.asset.LibraryStatus == "unavailable" || state.asset.LibraryStatus == "not_scanned" {
			offlineFailure(w, r, &coreHTTPError{409, "음악 파일 연결을 확인하세요."})
			return true
		}
		file, err = openOriginal(state.asset.Root, state.asset.Identity, state.asset.Relative, state.asset.Size, state.asset.Mtime)
		if errors.Is(err, errOriginalUnsupported) {
			return false
		}
		if err == nil && revision != state.asset.Revision {
			file.Close()
			err = &coreHTTPError{409, "다운로드할 원본 버전이 변경됐습니다. 목록을 갱신하세요."}
		}
		if err == nil {
			release = func() { _ = file.Close() }
		} else if errors.Is(err, errOriginalChanged) {
			err = &coreHTTPError{409, "원본이 변경됐습니다. 스캔 후 다운로드를 갱신하세요."}
		} else if errors.Is(err, errOriginalUnavailable) {
			err = &coreHTTPError{409, "음악 파일 연결을 확인하세요."}
		}
	}
	if err != nil {
		offlineFailure(w, r, err)
		return true
	}
	defer release()
	// Interrupt a blocked cache transfer when its owner stops; close waits for
	// this lease before closing the directory descriptor. Never append JSON to
	// a partially transmitted audio response.
	controller := http.NewResponseController(w)
	interrupted := make(chan struct{})
	stop := context.AfterFunc(s.offline.ctx, func() {
		defer close(interrupted)
		_ = controller.SetWriteDeadline(time.Now())
	})
	defer func() {
		if !stop() {
			<-interrupted // Do not use ResponseWriter after the handler returns.
		}
	}()
	w.Header().Set("X-Content-SHA256", revision)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	serveOriginalETag(w, r, file, `"`+revision+`"`)
	return true
}
