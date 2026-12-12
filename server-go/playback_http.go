package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// This boundary is enabled only for the isolated owner integration harness.
// The CLI pilot does not acquire it; operating owner activation is still pending.
type playbackRuntime struct {
	quality   playbackQualityRuntime
	events    playbackEvents
	transcode *transcoder
	autodj    *playbackAutoDJScheduler
	remote    *remoteSourcesRuntime
	offline   *offlineCache
}

// Startup only, before accepting requests. No proxy-pilot constructor calls
// this: the isolated harness must explicitly acquire the sole output owner.
func (s *server) startPlaybackOwner(ctx context.Context, runtime *playbackRuntime) error {
	if runtime == nil || s.playback != nil {
		return errors.New("invalid playback owner startup")
	}
	if _, err := s.recoverPlaybackOutputs(ctx); err != nil {
		return err
	}
	s.playback = runtime
	runtime.remote = s.remote
	runtime.offline = s.offline
	if s.discovery != nil {
		runtime.autodj = newPlaybackAutoDJScheduler(ctx, s.listPlaybackAutoDJCandidates, s.refillPlaybackAutoDJ)
		runtime.autodj.start()
	}
	return nil
}

func (runtime *playbackRuntime) close() error {
	if runtime.autodj != nil {
		runtime.autodj.close()
	}
	// Stop FFmpeg and its feeder before waiting for active remote requests.
	// A remote feeder can be blocked writing into the encoder's stdin pipe.
	var err error
	if runtime.transcode != nil {
		err = runtime.transcode.close()
	}
	if runtime.offline != nil {
		if closeErr := runtime.offline.close(); err == nil {
			err = closeErr
		}
	}
	if runtime.remote != nil {
		runtime.remote.close()
	}
	runtime.events.close()
	runtime.quality.bitrates.close()
	return err
}

func (s *server) playbackActor(ctx context.Context, authorization string) (principal, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return principal{}, err
	}
	defer tx.Rollback(ctx)
	return s.authenticate(ctx, tx, authorization)
}

func (s *server) playbackPublicView(ctx context.Context, authorization, sessionID string, knownVersion, knownQueueVersion *int64, explicit map[string]any, displayQueue bool) (map[string]any, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return nil, err
	}
	admin := actor.Digest == hex.EncodeToString(s.adminDigest[:])
	row, err := playbackReadOwned(ctx, tx, actor, sessionID, false)
	if err != nil {
		return nil, err
	}
	// A fresh snapshot loads and authorizes every asset in viewPlaybackSession.
	// A version match checks the whole queue before loading only the current asset.
	// Device reports also check the whole queue before updating quality state.
	if explicit != nil || playbackViewUnchanged(row, knownVersion, knownQueueVersion) {
		queue, _ := playbackQueue(row["queue"])
		if err = playbackAuthorize(ctx, tx, actor, admin, queue); err != nil {
			return nil, err
		}
	}
	now := time.Now()
	playbackID, _ := row["playback_id"].(string)
	if explicit != nil {
		s.playback.quality.remember(sessionID, playbackInteger(row["output_generation"]), playbackID, explicit, nil, now)
	}
	output, _ := row["output_id"].(string)
	quality, err := playbackQualityView(ctx, tx, actor.User, &output, s.playback.quality.runtime(sessionID, playbackInteger(row["output_generation"]), playbackID, now))
	if err != nil {
		return nil, err
	}
	view, err := viewPlaybackSession(ctx, tx, actor, admin, row, knownVersion, knownQueueVersion, quality, now, displayQueue)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	s.playback.events.publish(actor.User, view)
	return view, nil
}

func parsePlaybackPreferenceSave(raw []byte) (int64, map[string]any, error) {
	var values map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &values) != nil || len(values) != 2 {
		return 0, nil, errors.New("invalid playback preference body")
	}
	number, err := playbackOutputInteger(values["expected_version"], 0, 0)
	if err != nil {
		return 0, nil, err
	}
	integer, err := playlistInteger(number)
	if err != nil {
		return 0, nil, err
	}
	version := int64(-1)
	if integer.IsInt64() {
		version = integer.Int64()
	}
	preferences, ok := values["preferences"].(map[string]any)
	if !ok {
		return 0, nil, errors.New("invalid playback preferences")
	}
	encoded, err := json.Marshal(preferences)
	if err != nil {
		return 0, nil, err
	}
	prefs, err := playbackQualityDecodePreferences(encoded)
	return version, playbackQualityPreferencesMap(prefs), err
}

func (s *server) servePlayback(w http.ResponseWriter, r *http.Request) bool {
	if s.playback == nil || !strings.HasPrefix(r.URL.Path, "/api/playback/") && !strings.HasPrefix(r.URL.Path, "/api/stream-settings/") {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Music-Core-Playback", "go-postgresql")
	authorization := r.Header.Get("Authorization")
	displayQueue := r.URL.Query().Get("queue_metadata") == "display"
	if r.URL.Path == "/api/playback/events" && r.Method == http.MethodGet {
		servePlaybackEvents(&s.playback.events, w, r, func(ctx context.Context) (principal, error) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			return s.playbackActor(ctx, authorization)
		}, 15*time.Second)
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	actor, err := s.playbackActor(ctx, authorization)
	if err != nil {
		writeCoreFailure(w, r, err, "재생 인증을 확인할 수 없습니다.")
		return true
	}
	fail := func(err error) { writeCoreFailure(w, r, err, "재생 요청을 처리할 수 없습니다.") }
	reply := func(status int, value any) { writePlaybackJSONStatus(w, r, status, value) }
	body := func(kind string) ([]byte, bool) {
		raw, ok := readCoreJSONBody(r)
		if !ok {
			reply(422, playbackHTTPBodyValidation(kind, raw, errors.New("invalid JSON body")))
		}
		return raw, ok
	}
	if strings.HasPrefix(r.URL.Path, "/api/stream-settings/") {
		text := strings.TrimPrefix(r.URL.Path, "/api/stream-settings/")
		profile, err := parsePlaybackProfileUUID(text)
		if err != nil {
			reply(422, playbackHTTPPathValidation("profile_id", text))
			return true
		}
		switch r.Method {
		case http.MethodGet:
			tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
			if err != nil {
				fail(err)
				break
			}
			defer tx.Rollback(ctx)
			actor, err := s.authenticate(ctx, tx, authorization)
			if err != nil {
				fail(err)
				break
			}
			result, err := readPlaybackPreferences(ctx, tx, actor.User, profile)
			if err != nil {
				fail(err)
			} else {
				reply(200, result)
			}
		case http.MethodPut:
			raw, ok := body("preferences_save")
			if !ok {
				break
			}
			version, preferences, err := parsePlaybackPreferenceSave(raw)
			if err != nil {
				reply(422, playbackHTTPBodyValidation("preferences_save", raw, err))
				break
			}
			if version == -1 {
				fail(playbackPreferencesConflict())
				break
			}
			result, err := s.savePlaybackPreferences(ctx, authorization, profile, version, preferences)
			if err != nil {
				fail(err)
			} else {
				reply(200, result)
			}
		default:
			detail(w, 405, "Method Not Allowed")
		}
		return true
	}
	if r.URL.Path == "/api/playback/current" && r.Method == http.MethodPut {
		row, err := s.ensurePlaybackCurrent(ctx, authorization)
		if err != nil {
			fail(err)
			return true
		}
		view, err := s.playbackPublicView(ctx, authorization, row["id"].(string), nil, nil, nil, displayQueue)
		if err != nil {
			fail(err)
		} else {
			reply(200, view)
		}
		return true
	}
	if r.URL.Path == "/api/playback/sessions" {
		if r.Method == http.MethodGet {
			if !s.servePlaybackSessions(w, r) {
				fail(errPlaybackSessionUnsupported)
			}
			return true
		}
		if r.Method != http.MethodPost {
			detail(w, 405, "Method Not Allowed")
			return true
		}
		raw, ok := body("new")
		if !ok {
			return true
		}
		id, name, err := parsePlaybackNewSession(raw)
		if err != nil {
			reply(422, playbackHTTPBodyValidation("new", raw, err))
			return true
		}
		row, err := s.createPlaybackSession(ctx, authorization, id, name)
		if err != nil {
			fail(err)
			return true
		}
		view, err := s.playbackPublicView(ctx, authorization, row["id"].(string), nil, nil, nil, displayQueue)
		if err != nil {
			fail(err)
		} else {
			reply(201, view)
		}
		return true
	}
	path := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/playback/"), "/")
	if len(path) < 2 || path[0] != "sessions" {
		detail(w, 404, "Not Found")
		return true
	}
	id := path[1] // Python session_id is a string, not a UUID path parameter.
	if len(path) >= 3 && path[2] == "outputs" {
		s.servePlaybackOutputRegistry(w, r, ctx, actor, id, path)
		return true
	}
	var knownVersion, knownQueueVersion *int64
	for _, key := range []string{"known_version", "known_queue_version"} {
		// Query parameters only belong to the endpoints that declare them.
		if key == "known_version" && !(len(path) == 2 || len(path) == 4 && path[3] == "report") {
			continue
		}
		if key == "known_queue_version" && !(len(path) == 2 || len(path) == 3 && path[2] == "commands" || len(path) == 4 && (path[3] == "claim" || path[3] == "report" || path[3] == "transition")) {
			continue
		}
		value, err := parsePlaybackKnownQuery(r.URL.Query(), key)
		if err != nil {
			reply(422, playbackHTTPQueryValidation(r.URL.Query(), key))
			return true
		}
		if key == "known_version" {
			knownVersion = value
		} else {
			knownQueueVersion = value
		}
	}
	if len(path) == 2 && r.Method == http.MethodGet {
		view, err := s.playbackPublicView(ctx, authorization, id, knownVersion, knownQueueVersion, nil, displayQueue)
		if err != nil {
			fail(err)
		} else {
			reply(200, view)
		}
		return true
	}
	if len(path) == 4 && path[2] == "autodj" && path[3] == "history" {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			detail(w, http.StatusMethodNotAllowed, "Method Not Allowed")
			return true
		}
		parsed, err := playbackUUID(id)
		if err != nil {
			reply(422, playbackHTTPPathValidation("session_id", id))
			return true
		}
		history, err := s.playbackAutoDJHistory(ctx, authorization, parsed)
		if err != nil {
			fail(err)
		} else {
			reply(200, history)
		}
		return true
	}
	if len(path) == 3 && path[2] == "autodj" {
		if r.Method != http.MethodPut {
			detail(w, 405, "Method Not Allowed")
			return true
		}
		parsedID, parseErr := playbackUUID(id)
		if parseErr != nil {
			reply(422, playbackHTTPPathValidation("session_id", id))
			return true
		}
		id = parsedID
		raw, ok := body("autodj")
		if !ok {
			return true
		}
		values, parseErr := parsePlaybackAutoDJInput(raw)
		if parseErr != nil {
			reply(422, playbackHTTPBodyValidation("autodj", raw, parseErr))
			return true
		}
		mutation, err := s.executePlaybackAutoDJConfigure(ctx, authorization, id, values)
		if err != nil {
			fail(err)
			return true
		}
		view, err := s.playbackPublicView(ctx, authorization, id, nil, nil, nil, displayQueue)
		if err != nil {
			fail(err)
			return true
		}
		reply(200, map[string]any{"session": view, "receipt": mutation.Receipt, "duplicate": mutation.Duplicate})
		return true
	}
	if r.Method != http.MethodPost {
		detail(w, 405, "Method Not Allowed")
		return true
	}
	var mutation playbackMutation
	var extra map[string]any
	var explicit map[string]any
	if len(path) == 3 && path[2] == "commands" {
		raw, ok := body("command")
		if !ok {
			return true
		}
		command, parseErr := parsePlaybackCommand(raw)
		if parseErr != nil {
			reply(422, playbackHTTPBodyValidation("command", raw, parseErr))
			return true
		}
		mutation, err = s.executePlaybackCommand(ctx, authorization, id, command, resolvePlaybackQueueSource)
	} else if len(path) == 4 && path[2] == "output" {
		kind := path[3]
		if kind == "prepare-next" {
			kind = "prepare"
		}
		if kind == "quality" {
			kind = "ticket"
		}
		switch kind {
		case "claim", "report", "prepare", "transition", "ticket":
		default:
			detail(w, 404, "Not Found")
			return true
		}
		raw, ok := body(kind)
		if !ok {
			return true
		}
		values, parseErr := parsePlaybackOutputInput(kind, raw)
		if parseErr != nil {
			reply(422, playbackHTTPBodyValidation(kind, raw, parseErr))
			return true
		}
		if kind == "prepare" || kind == "ticket" {
			var result map[string]any
			if kind == "prepare" {
				result, err = s.preparePlaybackNext(ctx, authorization, id, values, &s.playback.quality)
			} else {
				result, err = s.playbackCurrentTicket(ctx, authorization, id, values, &s.playback.quality, path[3] == "ticket")
			}
			if err != nil {
				fail(err)
			} else {
				reply(200, result)
			}
			return true
		}
		var output playbackOutputMutation
		if kind == "claim" {
			output, err = s.executePlaybackClaim(ctx, authorization, id, values)
		}
		if kind == "report" {
			output, err = s.executePlaybackReport(ctx, authorization, id, values)
		}
		if kind == "transition" {
			output, err = s.executePlaybackTransition(ctx, authorization, id, values, &s.playback.quality)
		}
		mutation = output.Playback
		extra = map[string]any{"lease_seconds": output.LeaseSeconds}
		if kind == "claim" {
			extra["lease_token"] = output.LeaseToken
		}
		if kind == "report" {
			extra["accepted"] = output.Accepted
			if output.Accepted {
				explicit, _ = values["context"].(map[string]any)
			}
		}
	} else {
		detail(w, 404, "Not Found")
		return true
	}
	if err != nil {
		fail(err)
		return true
	}
	view, err := s.playbackPublicView(ctx, authorization, id, knownVersion, knownQueueVersion, explicit, displayQueue)
	if err != nil {
		fail(err)
		return true
	}
	if extra == nil {
		extra = map[string]any{}
	}
	extra["session"] = view
	if mutation.Receipt != nil {
		extra["receipt"], extra["duplicate"] = mutation.Receipt, mutation.Duplicate
	}
	reply(200, extra)
	return true
}
