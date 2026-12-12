package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type offlineManifestInput struct {
	Assets             []string
	Playlist           string
	Artist, ArtistRole string
	Genre              string
	Favorites          bool
}

func offlineManifestIDs(ids []string) []string {
	result := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			result = append(result, id)
		}
	}
	return result
}

func parseOfflineManifestInput(raw []byte) (offlineManifestInput, error) {
	body := offlineManifestInput{Assets: []string{}}
	var fields map[string]any
	invalid := errors.New("invalid offline manifest selection")
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
		return body, invalid
	}
	for key, value := range fields {
		switch key {
		case "asset_ids":
			ids, ok := value.([]any)
			if !ok || len(ids) > 5000 {
				return body, invalid
			}
			for _, value := range ids {
				id, err := playbackUUID(value)
				if err != nil {
					return body, invalid
				}
				body.Assets = append(body.Assets, id)
			}
		case "playlist_id":
			if value != nil {
				id, err := playbackUUID(value)
				if err != nil {
					return body, invalid
				}
				body.Playlist = id
			}
		case "artist_id":
			id, err := playbackUUID(value)
			if err != nil {
				return body, invalid
			}
			body.Artist = id
		case "artist_role":
			role, ok := value.(string)
			if !ok || !validArtistRole(role) {
				return body, invalid
			}
			body.ArtistRole = role
		case "genre":
			genre, ok := value.(string)
			if !ok || strings.TrimSpace(genre) == "" || utf8.RuneCountInString(genre) > 500 || strings.ContainsRune(genre, 0) {
				return body, invalid
			}
			body.Genre = genre
		case "favorites":
			if value != true || len(fields) != 1 {
				return body, invalid
			}
			body.Favorites = true
		default:
			return body, invalid
		}
	}
	if body.Favorites {
		return body, nil
	}
	if body.Genre != "" {
		if len(fields) != 1 {
			return body, invalid
		}
	} else if body.Artist != "" {
		_, assets := fields["asset_ids"]
		_, playlist := fields["playlist_id"]
		if assets || playlist {
			return body, invalid
		}
	} else if body.ArtistRole != "" || (len(body.Assets) > 0) == (body.Playlist != "") {
		return body, invalid
	}
	return body, nil
}

type offlineManifestRemote struct {
	Revision   string
	Generation int64
	Verified   *offlineOriginal
}
type offlineManifestPreference struct {
	Values  map[string]any
	Version int64
}
type offlineManifestSnapshot struct {
	Assets      map[string]mediaAsset
	Remotes     map[string]offlineManifestRemote
	Preferences map[string]offlineManifestPreference
}

func offlineManifestTrack(track tracksItem) map[string]any {
	// Never leak the server path to offline clients, including unavailable rows.
	return map[string]any{"id": track.ID, "library_id": track.LibraryID, "recording_id": track.RecordingID,
		"release_track_id": track.ReleaseTrackID, "release_id": track.ReleaseID, "available": track.Available,
		"metadata": track.Metadata, "user_tags": track.UserTags, "user_tags_version": track.UserTagsVersion}
}

// Selection, authentication and source validation are separate DB boundaries.
// This builder preserves duplicate order but counts each original only once.
func buildOfflineManifest(actor principal, source map[string]any, tracks []tracksItem, snapshot offlineManifestSnapshot, now float64, checkLocal func(mediaAsset) error) (map[string]any, error) {
	order, items, unavailableItems := []string{}, []any{}, []any{}
	unavailable, pending := []string{}, []string{}
	seenUnavailable, seen := map[string]bool{}, map[string]bool{}
	total := new(big.Int)
	for _, track := range tracks {
		if !track.Available {
			if !seenUnavailable[track.ID] {
				seenUnavailable[track.ID] = true
				unavailable = append(unavailable, track.ID)
				unavailableItems = append(unavailableItems, offlineManifestTrack(track))
			}
			continue
		}
		order = append(order, track.ID)
		if seen[track.ID] {
			continue
		}
		seen[track.ID] = true
		asset, exists := snapshot.Assets[track.ID]
		if !exists {
			return nil, errors.New("missing offline manifest asset snapshot")
		}
		var size *big.Int
		digest := asset.Revision
		if remote, exists := snapshot.Remotes[track.ID]; exists {
			if !offlineValid(remote.Verified, remote.Revision, remote.Generation, now, true) {
				pending = append(pending, track.ID)
				value, err := playbackResourceSize(asset.Size)
				if err != nil {
					return nil, err
				}
				if value.Sign() > 0 {
					total.Add(total, value)
				}
				continue
			}
			digest, size = remote.Verified.Digest, big.NewInt(remote.Verified.Size)
		} else {
			if err := checkLocal(asset); err != nil {
				return nil, err
			}
			var err error
			size, err = playbackResourceSize(asset.Size)
			if err != nil {
				return nil, err
			}
		}
		own := snapshot.Preferences[track.RecordingID]
		if own.Values == nil {
			own.Values = map[string]any{}
		}
		rating, exists := track.Metadata["rating"]
		if !exists {
			rating = int64(0)
		}
		item := offlineManifestTrack(track)
		item["bytes"], item["sha256"] = json.Number(size.String()), digest
		item["preferences"] = map[string]any{"version": own.Version, "overrides": own.Values,
			"favorite": tracksTruth(track.Metadata["favorite"]), "rating": rating}
		item["content_url"] = "/api/offline/assets/" + track.ID + "/content?revision=" + digest
		items = append(items, item)
		total.Add(total, size)
	}
	var definition any
	if source != nil {
		definition = source
	}
	data := map[string]any{"source": definition, "order": order, "items": items, "unavailable": unavailable,
		"unavailable_items": unavailableItems, "pending_remote": pending, "total_bytes": json.Number(total.String()), "user_id": actor.User}
	raw, err := offlineManifestJSON(data)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256([]byte(raw))
	data["revision"] = hex.EncodeToString(hash[:])
	return data, nil
}

func offlineManifestSelection(ctx context.Context, tx pgx.Tx, actor principal, input offlineManifestInput) (map[string]any, []tracksItem, error) {
	if input.Artist != "" || input.Genre != "" || input.Favorites {
		query := tracksQuery{ArtistID: input.Artist, ArtistRole: input.ArtistRole, SortBy: "title", IncludeUnavailable: true}
		label := "아티스트"
		limitMessage := "아티스트 보관은 최대 5,000곡입니다. 참여 역할을 선택해 범위를 줄이세요."
		source := map[string]any{"kind": "ARTIST", "artist_id": input.Artist}
		if input.Favorites {
			query.Rule = &tracksRule{Kind: "condition", Field: "favorite", Op: "eq", Value: true}
			label = "좋아요"
			limitMessage = "좋아요 보관은 최대 5,000곡입니다."
			source = map[string]any{"kind": "FAVORITES", "favorites": true}
		} else if input.Genre != "" {
			query.Rule = &tracksRule{Kind: "condition", Field: "genre", Op: "eq", Value: input.Genre}
			label = "장르"
			limitMessage = "장르 보관은 최대 5,000곡입니다."
			source = map[string]any{"kind": "GENRE", "genre": input.Genre}
		} else if input.ArtistRole != "" {
			source["artist_role"] = input.ArtistRole
		}
		total, ids, err := playbackSourceIDs(ctx, tx, actor, query, true, 5000, time.Now())
		if err != nil {
			return nil, nil, err
		}
		if total > 5000 {
			return nil, nil, &coreHTTPError{422, limitMessage}
		}
		if total == 0 && input.Favorites {
			return source, []tracksItem{}, nil
		}
		if total == 0 {
			return nil, nil, &coreHTTPError{404, "보관할 " + label + " 곡이 없습니다."}
		}
		tracks, err := hydrateTracks(ctx, tx, actor.User, ids)
		if err != nil {
			return nil, nil, err
		}
		if int64(len(tracks)) != total {
			return nil, nil, errors.New("incomplete offline catalog selection")
		}
		for _, track := range tracks {
			if !track.Available {
				return nil, nil, &coreHTTPError{503, label + "의 음악 저장소가 연결되면 보관을 다시 시도합니다."}
			}
		}
		return source, tracks, nil
	}
	if input.Playlist != "" {
		playlist, err := ownedPlaylist(ctx, tx, actor.User, input.Playlist)
		if err != nil {
			return nil, nil, err
		}
		source := map[string]any{"id": playlist.ID, "name": playlist.Name, "kind": playlist.Kind, "version": playlist.Version, "entries": playlist.Entries}
		if playlist.Kind != "STATIC" {
			source["rule"], source["sort_by"], source["limit"], source["entries"] = playlist.Rule, playlist.SortBy, playlist.Limit, []string{}
		}
		result, err := playlistItems(ctx, tx, actor, playlist)
		if err != nil {
			return nil, nil, err
		}
		rows, ok := result.(map[string]any)["items"].([]tracksItem)
		if !ok {
			return nil, nil, errors.New("invalid offline playlist result")
		}
		return source, rows, nil
	}
	if err := playlistReferences(ctx, tx, actor, input.Assets); err != nil {
		return nil, nil, err
	}
	rows, err := hydrateTracks(ctx, tx, actor.User, offlineManifestIDs(input.Assets))
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[string]tracksItem, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	ordered := make([]tracksItem, 0, len(input.Assets))
	for _, id := range input.Assets {
		row, exists := byID[id]
		if !exists {
			return nil, nil, &coreHTTPError{404, "곡을 찾을 수 없습니다."}
		}
		ordered = append(ordered, row)
	}
	return nil, ordered, nil
}

func (s *server) offlineManifestSnapshot(ctx context.Context, tx pgx.Tx, actor principal, tracks []tracksItem) (offlineManifestSnapshot, error) {
	snapshot := offlineManifestSnapshot{Assets: map[string]mediaAsset{}, Remotes: map[string]offlineManifestRemote{}, Preferences: map[string]offlineManifestPreference{}}
	ids, recordings := []string{}, []string{}
	for _, track := range tracks {
		ids, recordings = append(ids, track.ID), append(recordings, track.RecordingID)
	}
	// One bounded asset/source query, including unavailable originals. Sources
	// validate once each without opening a stream or applying availability guards.
	rows, err := tx.Query(ctx, `SELECT a.id,a.library_id,a.relative_path,a.size,a.mtime_ns,a.content_hash,a.status,l.root,l.root_identity,l.status,
 remote.source_id,remote.revision,source.kind,source.url,source.credential,source.enabled,source.generation,
 original.source_revision,original.source_generation,original.sha256,original.size,original.verified_at
 FROM file_assets a JOIN libraries l ON l.id=a.library_id
 LEFT JOIN remote_assets remote ON remote.asset_id=a.id LEFT JOIN remote_sources source ON source.library_id=remote.source_id
 LEFT JOIN remote_originals original ON original.asset_id=a.id WHERE a.id=ANY($1::varchar[])`, offlineManifestIDs(ids))
	if err != nil {
		return snapshot, err
	}
	validated := map[string]bool{}
	for rows.Next() {
		var asset mediaAsset
		var sourceID, revision, kind, base, credential, verifiedRevision, digest *string
		var enabled *bool
		var generation, verifiedGeneration, size *int64
		var verifiedAt *float64
		if err = rows.Scan(&asset.ID, &asset.Library, &asset.Relative, &asset.Size, &asset.Mtime, &asset.Revision, &asset.Status, &asset.Root, &asset.Identity, &asset.LibraryStatus,
			&sourceID, &revision, &kind, &base, &credential, &enabled, &generation, &verifiedRevision, &verifiedGeneration, &digest, &size, &verifiedAt); err != nil {
			break
		}
		snapshot.Assets[asset.ID] = asset
		if sourceID == nil {
			continue
		}
		if revision == nil || kind == nil || base == nil || credential == nil || enabled == nil || generation == nil {
			err = mediaError(409, "음악 저장소 목록을 갱신하세요.")
			break
		}
		if !validated[*sourceID] {
			if !*enabled {
				err = mediaError(409, "이 음악 저장소의 연결이 꺼져 있습니다.")
			} else if *kind != "navidrome" {
				err = mediaError(503, "이 원격 음악 저장소 종류는 아직 지원하지 않습니다.")
			} else if _, err = remoteSourcePassword(s.mediaSecret, *sourceID, *credential); err == nil {
				if _, err = remoteSourceURL(*base); err != nil {
					err = mediaError(409, "등록된 음악 저장소 주소를 확인하세요.")
				}
			}
			if err != nil {
				break
			}
			validated[*sourceID] = true
		}
		remote := offlineManifestRemote{Revision: *revision, Generation: *generation}
		if verifiedRevision != nil && verifiedGeneration != nil && digest != nil && size != nil && verifiedAt != nil {
			remote.Verified = &offlineOriginal{Asset: asset.ID, Revision: *verifiedRevision, Generation: *verifiedGeneration, Digest: *digest, Size: *size, Verified: *verifiedAt}
		}
		snapshot.Remotes[asset.ID] = remote
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return snapshot, err
	}
	rows, err = tx.Query(ctx, `SELECT recording_id,"values",version FROM core_user_state WHERE user_id=$1 AND recording_id=ANY($2::varchar[])`, actor.User, offlineManifestIDs(recordings))
	if err != nil {
		return snapshot, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var own offlineManifestPreference
		var raw []byte
		if err := rows.Scan(&id, &raw, &own.Version); err != nil {
			return snapshot, err
		}
		if err := tracksDecode(raw, &own.Values); err != nil || own.Values == nil {
			return snapshot, errors.New("invalid offline preference snapshot")
		}
		snapshot.Preferences[id] = own
	}
	return snapshot, rows.Err()
}

func (s *server) readOfflineManifest(parent context.Context, authorization string, input offlineManifestInput) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return nil, err
	}
	source, tracks, err := offlineManifestSelection(ctx, tx, actor, input)
	if err != nil {
		return nil, err
	}
	snapshot, err := s.offlineManifestSnapshot(ctx, tx, actor, tracks)
	if err != nil {
		return nil, err
	}
	checkLocal := func(asset mediaAsset) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		file, err := openOriginal(asset.Root, asset.Identity, asset.Relative, asset.Size, asset.Mtime)
		if err == nil {
			return file.Close()
		}
		if errors.Is(err, errOriginalChanged) || errors.Is(err, errOriginalUnavailable) {
			if input.Artist != "" {
				return &coreHTTPError{503, "아티스트의 원본 연결 또는 스캔이 끝나면 보관을 다시 시도합니다."}
			}
			if input.Genre != "" {
				return &coreHTTPError{503, "장르의 원본 연결 또는 스캔이 끝나면 보관을 다시 시도합니다."}
			}
			if input.Favorites {
				return &coreHTTPError{503, "좋아요 원본의 연결 또는 스캔이 끝나면 보관을 다시 시도합니다."}
			}
		}
		if errors.Is(err, errOriginalChanged) {
			return &coreHTTPError{409, "원본이 변경됐습니다. 스캔 후 다운로드를 갱신하세요."}
		}
		if errors.Is(err, errOriginalUnavailable) {
			return &coreHTTPError{409, "음악 파일 연결을 확인하세요."}
		}
		return err
	}
	result, err := buildOfflineManifest(actor, source, tracks, snapshot, float64(time.Now().UnixNano())/1e9, checkLocal)
	if err == nil {
		err = tx.Commit(ctx)
	}
	return result, err
}

func (s *server) serveOfflineManifest(w http.ResponseWriter, r *http.Request) bool {
	if s.offline == nil || r.URL.Path != "/api/offline/manifest" {
		return false
	}
	if r.Method != "POST" {
		return s.rejectCoreMethod(w, r, "POST")
	}
	raw, valid := readCoreJSONBody(r)
	if !valid {
		return s.rejectCoreValidation(w, r, raw, false)
	}
	body, err := parseOfflineManifestInput(raw)
	if err != nil {
		return s.rejectCoreValidation(w, r, raw, false)
	}
	result, err := s.readOfflineManifest(r.Context(), r.Header.Get("Authorization"), body)
	if err != nil {
		offlineFailure(w, r, err)
		return true
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
	return true
}
