package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type artworkActionState struct {
	actor   principal
	asset   mediaAsset
	release string
	hidden  bool
	version int64
}

func artworkActionConflict(cover, concurrent bool) error {
	message := "커버 설정이 바뀌었습니다. 메뉴를 다시 여세요."
	if cover {
		message = "커버 설정이 변경됐습니다. 속성을 다시 여세요."
	}
	if concurrent {
		message = "다른 화면에서 커버 설정이 바뀌었습니다."
		if cover {
			message = "다른 화면에서 커버 설정이 변경됐습니다."
		}
	}
	return &coreHTTPError{409, message}
}

// Writes need album identity and grants, never provider credentials or bytea.
// A fresh final transaction locks grants and target rows until CAS commits.
func (s *server) artworkActionState(ctx context.Context, tx pgx.Tx, auth, id string, locked bool) (artworkActionState, error) {
	state := artworkActionState{}
	var err error
	state.actor, err = s.authenticate(ctx, tx, auth)
	if err != nil {
		return state, err
	}
	if locked && state.actor.Digest != hex.EncodeToString(s.adminDigest[:]) {
		var raw []byte
		err = tx.QueryRow(ctx, `SELECT user_id,library_ids FROM api_tokens WHERE digest=$1 AND revoked=false FOR SHARE`, state.actor.Digest).Scan(&state.actor.User, &raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return state, errUnauthorized
		}
		if err != nil {
			return state, err
		}
		if err = json.Unmarshal(raw, &state.actor.Libraries); err != nil {
			return state, err
		}
	}
	if locked {
		// Take the library lock before touching the track. A physical row
		// update fences any scanner snapshot older than this manual change.
		var library string
		err = tx.QueryRow(ctx, `UPDATE libraries l SET catalog_revision=l.catalog_revision FROM file_assets a
 WHERE a.id=$1 AND a.library_id=l.id AND l.id=ANY($2::varchar[]) RETURNING l.id`, id, state.actor.Libraries).Scan(&library)
		if errors.Is(err, pgx.ErrNoRows) {
			return state, &coreHTTPError{404, "곡을 찾을 수 없습니다."}
		}
		if err != nil {
			return state, err
		}
	}
	query := `SELECT track.release_id FROM file_assets a JOIN libraries l ON l.id=a.library_id JOIN release_tracks track ON track.id=a.release_track_id WHERE a.id=$1`
	if locked {
		query += ` FOR SHARE OF a,l,track`
	}
	err = tx.QueryRow(ctx, query, id).Scan(&state.release)
	if errors.Is(err, pgx.ErrNoRows) {
		return state, &coreHTTPError{404, "곡을 찾을 수 없습니다."}
	}
	if err != nil {
		return state, err
	}
	state.asset, err = readMediaAsset(ctx, tx, id)
	if err != nil {
		return state, err
	}
	if !hasLibrary(state.actor.Libraries, state.asset.Library) {
		return state, &coreHTTPError{404, "곡을 찾을 수 없습니다."}
	}
	err = tx.QueryRow(ctx, `SELECT hidden,version FROM artwork_states WHERE user_id=$1 AND release_id=$2`, state.actor.User, state.release).Scan(&state.hidden, &state.version)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return state, err
}

func (s *server) readArtworkActionState(parent context.Context, auth, id string) (artworkActionState, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return artworkActionState{}, err
	}
	defer tx.Rollback(ctx)
	state, err := s.artworkActionState(ctx, tx, auth, id, false)
	if err == nil {
		err = tx.Commit(ctx)
	}
	return state, err
}

func artworkActionData(state artworkActionState) map[string]any {
	return map[string]any{"hidden": state.hidden, "version": state.version}
}

func decodeArtworkUpload(encoded string) ([]byte, error) {
	invalid := &coreHTTPError{422, "사진 데이터를 읽을 수 없습니다."}
	if strings.ContainsAny(encoded, "\r\n") {
		return nil, invalid
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, invalid
	}
	if len(data) > artworkOriginalMaxBytes {
		return nil, &coreHTTPError{413, "사진은 32MiB까지 지원합니다."}
	}
	return data, nil
}

func (s *server) writeArtworkAction(ctx context.Context, auth, id string, input artworkActionInput, cover bool) (map[string]any, error) {
	before, err := s.readArtworkActionState(ctx, auth, id)
	if err != nil {
		return nil, err
	}
	if before.version != input.expected {
		return nil, artworkActionConflict(cover, false)
	}
	var original []byte
	var choice *artworkChoice
	if cover {
		modes := 0
		if input.reset {
			modes++
		}
		if input.filename != nil {
			modes++
		}
		if input.content != nil {
			modes++
		}
		if modes != 1 {
			return nil, &coreHTTPError{422, "이미지 파일 선택 또는 기본 커버 복원 중 하나를 선택하세요."}
		}
		if !input.reset {
			if input.filename != nil {
				if before.asset.Remote {
					return nil, &coreHTTPError{409, "외부 서버의 이미지 폴더는 열 수 없습니다. 사진 파일을 선택하세요."}
				}
				choice, err = openArtworkChoice(ctx, before.asset, *input.filename)
				if err != nil {
					return nil, err
				}
				defer choice.close()
				original = choice.art.data
			} else {
				original, err = decodeArtworkUpload(*input.content)
				if err != nil {
					return nil, err
				}
			}
			if err = validateOriginalArtwork(original); err != nil {
				return nil, err
			}
			if s.artwork == nil || s.artwork.render == nil {
				return nil, errMediaLegacy
			}
			// Decode within the renderer budget before storing the untouched input.
			thumb, _, err := s.artwork.render(ctx, original, 960)
			if err != nil {
				return nil, err
			}
			if len(thumb) == 0 {
				return nil, &coreHTTPError{422, "원본 사진을 읽을 수 없습니다."}
			}
		}
	}
	// No initial DB lease is held while reading/decompressing a large image.
	if choice != nil {
		if err := choice.revalidate(ctx, before.asset); err != nil {
			return nil, err
		}
	}
	finalCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(finalCtx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(finalCtx)
	current, err := s.artworkActionState(finalCtx, tx, auth, id, true)
	if err != nil {
		return nil, err
	}
	if current.actor.User != before.actor.User || current.release != before.release || current.asset.Library != before.asset.Library || choice != nil && current.asset != before.asset {
		return nil, &coreHTTPError{409, "저장소 목록이나 연결이 변경됐습니다. 다시 갱신하세요."}
	}
	if current.version != input.expected {
		return nil, artworkActionConflict(cover, true)
	}
	hidden := input.hidden && !cover
	var version int64
	err = tx.QueryRow(finalCtx, `INSERT INTO artwork_states(user_id,release_id,hidden,version) VALUES($1,$2,$3,$4+1)
 ON CONFLICT(user_id,release_id) DO UPDATE SET hidden=EXCLUDED.hidden,version=EXCLUDED.version WHERE artwork_states.version=$4 RETURNING version`, current.actor.User, current.release, hidden, input.expected).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, artworkActionConflict(cover, true)
	}
	if err != nil {
		return nil, artworkActionWriteError(err, cover)
	}
	if cover {
		if input.reset {
			_, err = tx.Exec(finalCtx, `DELETE FROM artwork_overrides WHERE user_id=$1 AND release_id=$2`, current.actor.User, current.release)
		} else {
			digest := sha256.Sum256(original)
			_, err = tx.Exec(finalCtx, `INSERT INTO artwork_overrides(user_id,release_id,data,digest) VALUES($1,$2,$3,$4) ON CONFLICT(user_id,release_id) DO UPDATE SET data=EXCLUDED.data,digest=EXCLUDED.digest`, current.actor.User, current.release, original, hex.EncodeToString(digest[:]))
		}
		if err != nil {
			return nil, artworkActionWriteError(err, cover)
		}
	}
	if err = tx.Commit(finalCtx); err != nil {
		return nil, artworkActionWriteError(err, cover)
	}
	// Match the existing post-commit refresh and reauthorize the response.
	current, err = s.readArtworkActionState(ctx, auth, id)
	if err != nil {
		return nil, err
	}
	result := artworkActionData(current)
	if cover {
		result["custom_artwork"] = !input.reset
	}
	return result, nil
}

func artworkActionWriteError(err error, cover bool) error {
	var postgres *pgconn.PgError
	if errors.As(err, &postgres) && strings.HasPrefix(postgres.Code, "23") {
		return artworkActionConflict(cover, true)
	}
	return err
}

func writeArtworkActionJSON(w http.ResponseWriter, r *http.Request, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	writePlaybackJSON(w, r, value)
}

// Share the two artwork slots before accepting upload buffers. Shutdown cancels
// pending reads/decoders; no original bytes enter RAM/SSD artwork caches.
func (owner *artworkRuntime) beginAction(ctx context.Context) (context.Context, func(), error) {
	owner.mu.Lock()
	select {
	case <-owner.closed:
		owner.mu.Unlock()
		return nil, nil, errors.New("artwork runtime closed")
	default:
	}
	owner.workers.Add(1)
	owner.mu.Unlock()
	owned, cancel := context.WithTimeout(ctx, 45*time.Second)
	stop := context.AfterFunc(owner.context, cancel)
	select {
	case owner.jobs <- struct{}{}:
		return owned, func() { stop(); cancel(); <-owner.jobs; owner.workers.Done() }, nil
	case <-owned.Done():
		stop()
		cancel()
		owner.workers.Done()
		return nil, nil, owned.Err()
	}
}

func (s *server) serveArtworkActions(w http.ResponseWriter, r *http.Request) bool {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) != 4 || parts[0] != "api" || parts[1] != "assets" || parts[2] == "" {
		return false
	}
	operation, id := parts[3], parts[2]
	if operation == "album-identity" && r.Method == http.MethodGet || operation == "artwork-state" && r.Method == http.MethodGet {
		state, err := s.readArtworkActionState(r.Context(), r.Header.Get("Authorization"), id)
		if err != nil {
			writeCoreFailure(w, r, err, "커버 설정을 불러오지 못했습니다.")
			return true
		}
		result := artworkActionData(state)
		if operation == "album-identity" {
			result = map[string]any{"release_id": state.release}
		}
		writeArtworkActionJSON(w, r, result)
		return true
	}
	cover := operation == "artwork-override" && r.Method == http.MethodPut
	if !cover && !(operation == "artwork-state" && r.Method == http.MethodPatch) {
		return false
	}
	ctx := r.Context()
	limit := int64(1 << 20)
	if cover {
		if s.artwork == nil {
			return false
		}
		// Reject unauthorized uploads before acquiring a decoder slot or a
		// potentially 45MiB request buffer. Writes still reauthorize later.
		if _, err := s.readArtworkActionState(ctx, r.Header.Get("Authorization"), id); err != nil {
			writeCoreFailure(w, r, err, "커버 설정을 불러오지 못했습니다.")
			return true
		}
		var err error
		var release func()
		ctx, release, err = s.artwork.beginAction(ctx)
		if err != nil {
			writeCoreFailure(w, r, err, "커버를 변경하지 못했습니다.")
			return true
		}
		defer release()
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(time.Now().Add(45 * time.Second))
		finished := make(chan struct{})
		stop := context.AfterFunc(ctx, func() { defer close(finished); _ = controller.SetReadDeadline(time.Now()) })
		defer func() {
			if !stop() {
				<-finished
			}
			_ = controller.SetReadDeadline(time.Time{})
		}()
		limit = 45 << 20
	}
	raw, ok := readCoreJSONBodyLimit(r, limit)
	if ctx.Err() != nil {
		writeCoreFailure(w, r, ctx.Err(), "커버를 변경하지 못했습니다.")
		return true
	}
	if !ok {
		return s.rejectCoreValidationLimit(w, r, raw, false, int(limit))
	}
	input, err := parseArtworkActionInput(raw, cover)
	if err != nil {
		return s.rejectCoreValidationLimit(w, r, raw, false, int(limit))
	}
	result, err := s.writeArtworkAction(ctx, r.Header.Get("Authorization"), id, input, cover)
	if errors.Is(err, errOriginalChanged) {
		err = &coreHTTPError{409, "커버 원본이 변경됐습니다. 다시 갱신하세요."}
	}
	if errors.Is(err, errMediaLegacy) || errors.Is(err, errOriginalUnsupported) {
		return false
	}
	if err != nil {
		var media *mediaFailure
		if errors.As(err, &media) {
			detail(w, media.status, media.message)
		} else {
			writeCoreFailure(w, r, err, "커버를 변경하지 못했습니다.")
		}
		return true
	}
	writeArtworkActionJSON(w, r, result)
	return true
}
