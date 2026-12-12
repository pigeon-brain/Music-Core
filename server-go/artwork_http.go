package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func artworkOfflineVersion(state artworkState, revision string) error {
	return lyricsOfflineVersion(offlineState{asset: state.asset, generation: state.generation, verified: state.verified}, revision)
}

func (s *server) artworkDocument(ctx context.Context, authorization, id, revision string, offline bool, size int) (artworkBytes, string, error) {
	return s.readArtworkDocument(ctx, authorization, id, revision, offline, size, "")
}

func (s *server) readArtworkDocument(ctx context.Context, authorization, id, revision string, offline bool, size int, release string) (artworkBytes, string, error) {
	state, err := s.readArtworkState(ctx, authorization, id, offline)
	if err != nil {
		return artworkBytes{}, "", err
	}
	if release != "" && state.release != release {
		return artworkBytes{}, "", &coreHTTPError{409, "앨범 연결이 변경됐습니다. 다시 갱신하세요."}
	}
	if offline {
		if err := artworkOfflineVersion(state, revision); err != nil {
			return artworkBytes{}, "", err
		}
		if state.asset.Remote {
			size = 960
		} else {
			size = 0
		}
	}
	if state.hidden {
		return artworkBytes{}, state.actor.User, nil
	}
	var local *artworkLocal
	var load func(context.Context) (artworkBytes, error)
	var identity any
	ttl := time.Duration(0)
	switch {
	case state.custom:
		identity = []any{"go-webp-v1", "custom", state.actor.User, state.release, state.customDigest, state.customSize, size}
		load = func(ctx context.Context) (artworkBytes, error) {
			data, err := s.artworkCustom(ctx, state)
			return artworkBytes{data, artworkImageType(data)}, err
		}
	case state.asset.Remote:
		connection, _ := json.Marshal([]string{state.media.base, state.media.username, state.media.password})
		connectionDigest := sha256.Sum256(connection)
		identity = []any{"go-webp-v1", "remote", state.asset.Library, state.generation, connectionDigest, state.cover, size}
		ttl = 300 * time.Second
		load = func(ctx context.Context) (artworkBytes, error) {
			art, err := state.media.artwork(ctx, state.cover, size)
			if err != nil || size != 0 || !artworkLargeJPEGSource(art.data) {
				return art, err
			}
			if err := validateOriginalArtwork(art.data); err != nil {
				return artworkBytes{}, err
			}
			if err := validateLargeArtworkPixels(ctx, art.data, s.artwork.render); err != nil {
				return artworkBytes{}, err
			}
			return art, nil
		}
	default:
		local, err = openArtworkLocal(ctx, state.asset, offline, size)
		if err != nil {
			return artworkBytes{}, "", err
		}
		defer local.close()
		identity = local.key
		load = func(ctx context.Context) (artworkBytes, error) { return local.loadWithRenderer(ctx, s.artwork.render) }
	}
	key, err := json.Marshal(identity)
	if err != nil {
		return artworkBytes{}, "", err
	}
	art, err := s.artwork.get(ctx, string(key), size, ttl, load)
	if err != nil {
		return artworkBytes{}, "", err
	}
	if state.asset.Remote && !state.custom && state.cover != "" && len(art.data) == 0 {
		return artworkBytes{}, "", remoteArtworkFailure()
	}
	if !offline && size == 0 && len(art.data) > 0 {
		if err := validateOriginalArtwork(art.data); err != nil {
			return artworkBytes{}, "", err
		}
	}
	// Auth/source checks also run on RAM/disk/conditional hits; no connection is
	// held while reading music or invoking an image decoder/network provider.
	current, err := s.readArtworkState(ctx, authorization, id, offline)
	if err != nil {
		return artworkBytes{}, "", err
	}
	if !artworkSameSource(state, current) {
		return artworkBytes{}, "", &coreHTTPError{409, "저장소 목록이나 연결이 변경됐습니다. 다시 갱신하세요."}
	}
	if offline {
		if err := artworkOfflineVersion(current, revision); err != nil {
			return artworkBytes{}, "", err
		}
	}
	if local != nil {
		fresh, err := openArtworkLocal(ctx, current.asset, offline, size)
		if err != nil {
			return artworkBytes{}, "", err
		}
		unchanged := fresh.key == local.key
		fresh.close()
		if !unchanged {
			return artworkBytes{}, "", &coreHTTPError{409, "커버 원본이 변경됐습니다. 다시 갱신하세요."}
		}
	}
	if len(art.data) == 0 && release == "" && !offline && !state.asset.Remote {
		candidate, err := s.artworkAlbumFallback(ctx, state)
		if err != nil {
			return artworkBytes{}, "", err
		}
		if candidate != "" {
			cover, _, err := s.readArtworkDocument(ctx, authorization, candidate, "", false, size, state.release)
			if err != nil {
				return artworkBytes{}, "", err
			}
			fresh, err := s.readArtworkState(ctx, authorization, id, false)
			if err != nil {
				return artworkBytes{}, "", err
			}
			if !artworkSameSource(state, fresh) {
				return artworkBytes{}, "", &coreHTTPError{409, "앨범 커버가 변경됐습니다. 다시 갱신하세요."}
			}
			return cover, current.actor.User, nil
		}
	}
	return art, current.actor.User, nil
}

func (s *server) serveArtwork(w http.ResponseWriter, r *http.Request) bool {
	if s.artwork == nil {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	id, offline := "", false
	size := 0
	if len(parts) == 4 && parts[0] == "api" && parts[1] == "assets" && parts[3] == "artwork" && r.Method == http.MethodGet {
		id = parts[2]
		if raw := r.URL.Query().Get("size"); raw != "" {
			var err error
			size, err = strconv.Atoi(raw)
			if err != nil || size != 0 && size != 384 && size != 960 {
				return s.rejectCoreValidation(w, r, nil, false)
			}
		}
	} else if len(parts) == 5 && parts[0] == "api" && parts[1] == "offline" && parts[2] == "assets" && parts[4] == "artwork" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		var err error
		id, err = playbackUUID(parts[3])
		if err != nil || !offlineHash.MatchString(r.URL.Query().Get("revision")) {
			return s.rejectCoreValidation(w, r, nil, false)
		}
		offline = true
	}
	if id == "" {
		return false
	}
	art, user, err := s.artworkDocument(r.Context(), r.Header.Get("Authorization"), id, r.URL.Query().Get("revision"), offline, size)
	if errors.Is(err, errMediaLegacy) || errors.Is(err, errOriginalUnsupported) {
		return false
	}
	if err != nil {
		var media *mediaFailure
		if errors.As(err, &media) {
			detail(w, media.status, media.message)
		} else {
			writeCoreFailure(w, r, err, "앨범 커버를 불러오지 못했습니다.")
		}
		return true
	}
	writeArtworkResponse(w, r, art.data, art.mime, size, offline, user)
	return true
}
