package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const albumEditionPageSize = 20

type albumEditionInput struct {
	Revision    string `json:"preview_revision"`
	Keep        string `json:"keep_musicbrainz_release_id"`
	Acknowledge bool   `json:"acknowledge_shared_state"`
}

type albumEditionGroup struct {
	Edition    string `json:"musicbrainz_release_id"`
	TrackCount int    `json:"track_count"`
	AssetCount int    `json:"asset_count"`
	Release    string `json:"release_id,omitempty"`
}

type albumEditionItem struct {
	Asset        string  `json:"asset_id"`
	Track        string  `json:"track_id"`
	Title        string  `json:"title"`
	Disc         any     `json:"disc_number"`
	Number       any     `json:"track_number"`
	Availability string  `json:"availability"`
	Edition      *string `json:"musicbrainz_release_id"`
	Reason       string  `json:"reason"`
}

type albumEditionImpact struct {
	Preferences int `json:"album_preference_rows"`
	States      int `json:"artwork_state_rows"`
	Overrides   int `json:"artwork_override_rows"`
}

type albumEditionPreview struct {
	Release      string              `json:"release_id"`
	Status       string              `json:"status"`
	BlockReasons []string            `json:"block_reasons"`
	Revision     *string             `json:"preview_revision"`
	Total        int                 `json:"total"`
	TrackCount   int                 `json:"track_count"`
	PageSize     int                 `json:"page_size"`
	Groups       []albumEditionGroup `json:"groups"`
	Items        []albumEditionItem  `json:"items"`
	Impact       albumEditionImpact  `json:"impact"`
}

type albumEditionPlan struct {
	albumEditionPreview
	library, albumTitle string
	tracks              map[string][]string
	scopes              map[string]map[string]bool
}

func albumEditionInvalid() error {
	return &coreHTTPError{422, "발매판 정보와 미리보기 확인 상태를 확인해 주세요."}
}

func albumEditionConflict() error {
	return &coreHTTPError{409, "앨범의 곡이나 설정이 바뀌었습니다. 변경 내용을 다시 확인해 주세요."}
}

func parseAlbumEditionInput(raw []byte) (albumEditionInput, error) {
	var input albumEditionInput
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if !documentJSONUnicode(raw) || !json.Valid(raw) || decoder.Decode(&input) != nil ||
		!desktopValidSHA(input.Revision) || input.Keep == "" ||
		scanLocalMusicBrainzReleaseID([]string{input.Keep}) != input.Keep || !input.Acknowledge {
		return input, albumEditionInvalid()
	}
	return input, nil
}

func (s *server) serveAlbumEditionReview(w http.ResponseWriter, r *http.Request) bool {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 4 || parts[0] != "api" || parts[1] != "assets" ||
		(parts[3] != "album-edition-preview" && parts[3] != "album-edition-apply") {
		return false
	}
	apply := parts[3] == "album-edition-apply"
	method := http.MethodGet
	if apply {
		method = http.MethodPost
	}
	if r.Method != method {
		return s.rejectCoreMethod(w, r, method)
	}
	asset, err := tracksUUID(parts[2])
	var offset int
	var revision string
	var input *albumEditionInput
	if err == nil && apply {
		raw, ok := readCoreJSONBodyLimit(r, 4<<10)
		if ok {
			body, parseErr := parseAlbumEditionInput(raw)
			input, err = &body, parseErr
		} else {
			err = albumEditionInvalid()
		}
	} else if err == nil {
		offset, revision, err = parseAlbumEditionPage(r.URL.RawQuery)
	}
	if err != nil {
		writeCoreFailure(w, r, albumEditionInvalid(), "")
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	result, err := s.albumEditionReview(ctx, r.Header.Get("Authorization"), asset, offset, revision, input)
	var postgres *pgconn.PgError
	if errors.As(err, &postgres) && (postgres.Code == "40001" || postgres.Code == "40P01") {
		err = albumEditionConflict()
	}
	if err != nil {
		writeCoreFailure(w, r, err, "앨범 발매판 정보를 처리할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
	return true
}

func parseAlbumEditionPage(raw string) (int, string, error) {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return 0, "", err
	}
	var offset int
	for key, values := range q {
		if len(values) != 1 {
			return 0, "", albumEditionInvalid()
		}
		switch key {
		case "offset":
			offset, err = strconv.Atoi(values[0])
			if err != nil || offset < 0 {
				return 0, "", albumEditionInvalid()
			}
		case "preview_revision":
			if !desktopValidSHA(values[0]) {
				return 0, "", albumEditionInvalid()
			}
		default:
			return 0, "", albumEditionInvalid()
		}
	}
	return offset, q.Get("preview_revision"), nil
}

func (s *server) albumEditionReview(ctx context.Context, auth, asset string, offset int, pageRevision string, input *albumEditionInput) (any, error) {
	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	if input != nil {
		options = pgx.TxOptions{IsoLevel: pgx.ReadCommitted}
	}
	tx, err := s.pool.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticateAdmin(ctx, tx, auth)
	if err != nil {
		return nil, err
	}
	plan, err := readAlbumEditionPlan(ctx, tx, actor, asset, input != nil)
	if err != nil {
		return nil, err
	}
	if input == nil {
		if pageRevision != "" && (plan.Revision == nil || *plan.Revision != pageRevision) {
			return nil, albumEditionConflict()
		}
		start := min(offset, len(plan.Items))
		plan.Items = plan.Items[start:min(start+albumEditionPageSize, len(plan.Items))]
		return plan.albumEditionPreview, tx.Commit(ctx)
	}
	if plan.Status != "ready" || plan.Revision == nil || *plan.Revision != input.Revision {
		return nil, albumEditionConflict()
	}
	if len(plan.tracks[input.Keep]) == 0 {
		return nil, albumEditionInvalid()
	}
	if err = applyAlbumEditionPlan(ctx, tx, &plan, input.Keep); err != nil {
		return nil, err
	}
	return map[string]any{"release_id": plan.Release, "groups": plan.Groups}, tx.Commit(ctx)
}

func readAlbumEditionPlan(ctx context.Context, tx pgx.Tx, actor principal, asset string, apply bool) (albumEditionPlan, error) {
	plan := albumEditionPlan{
		albumEditionPreview: albumEditionPreview{
			Status: "blocked", PageSize: albumEditionPageSize,
			BlockReasons: []string{}, Groups: []albumEditionGroup{}, Items: []albumEditionItem{},
		},
		tracks: map[string][]string{}, scopes: map[string]map[string]bool{},
	}
	const anchor = `SELECT f.library_id,t.release_id FROM file_assets f
JOIN release_tracks t ON t.id=f.release_track_id WHERE f.id=$1`
	err := tx.QueryRow(ctx, anchor, asset).Scan(&plan.library, &plan.Release)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !hasLibrary(actor.Libraries, plan.library)) {
		return plan, &coreHTTPError{404, "곡을 찾을 수 없습니다."}
	}
	if err != nil {
		return plan, err
	}

	var libraryStatus, groupingKey, releaseLibrary string
	var remote bool
	librarySQL := `SELECT status,EXISTS(SELECT 1 FROM remote_sources WHERE library_id=l.id) FROM libraries l WHERE id=$1`
	releaseSQL := `SELECT library_id,grouping_key,title FROM releases WHERE id=$1`
	if apply {
		// Scanners and manual album writers coordinate on the library/release.
		librarySQL += " FOR UPDATE OF l"
		releaseSQL += " FOR UPDATE"
	}
	if err = tx.QueryRow(ctx, librarySQL, plan.library).Scan(&libraryStatus, &remote); err != nil {
		return plan, err
	}
	if apply {
		var library, release string
		err = tx.QueryRow(ctx, anchor, asset).Scan(&library, &release)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (library != plan.library || release != plan.Release)) {
			return plan, albumEditionConflict()
		}
		if err != nil {
			return plan, err
		}
	}
	if err = tx.QueryRow(ctx, releaseSQL, plan.Release).Scan(&releaseLibrary, &groupingKey, &plan.albumTitle); err != nil {
		return plan, err
	}
	var crossLibrary, redirected bool
	if err = tx.QueryRow(ctx, `SELECT
 EXISTS(SELECT 1 FROM release_tracks t JOIN file_assets f ON f.release_track_id=t.id WHERE t.release_id=$1 AND f.library_id<>$2),
 EXISTS(SELECT 1 FROM release_redirects WHERE source_id=$1 OR target_id=$1)`, plan.Release, plan.library).Scan(&crossLibrary, &redirected); err != nil {
		return plan, err
	}
	if releaseLibrary != plan.library || crossLibrary {
		// Do not describe tracks or shared settings from a different scope.
		plan.BlockReasons = append(plan.BlockReasons, "cross_library_membership")
		return plan, nil
	}
	if remote {
		plan.BlockReasons = append(plan.BlockReasons, "remote_release")
	}
	if libraryStatus == "unavailable" || libraryStatus == "not_scanned" {
		plan.BlockReasons = append(plan.BlockReasons, "library_unavailable")
	}
	if redirected {
		plan.BlockReasons = append(plan.BlockReasons, "redirected_release")
	}
	if len(plan.BlockReasons) != 0 {
		return plan, nil
	}

	// Read the existing index only. Missing files still carry stored evidence.
	// Retain each asset in the paged preview, but move each track only once.
	rows, err := tx.Query(ctx, `SELECT t.id,COALESCE(f.id,''),COALESCE(f.status,''),
 COALESCE(f.tags->>'title',''),COALESCE(f.content_hash,''),COALESCE(f.relative_path,''),
 jsonb_build_array(f.tags->'musicbrainz_release_id',f.tags->'disc_number',f.tags->'track_number',f.tags->'album'),
 f.id IS NOT NULL AND EXISTS(SELECT 1 FROM remote_assets a WHERE a.asset_id=f.id)
 FROM release_tracks t LEFT JOIN file_assets f ON f.release_track_id=t.id
 WHERE t.release_id=$1 ORDER BY t.id,f.id`, plan.Release)
	if err != nil {
		return plan, err
	}
	defer rows.Close()

	groups := map[string]albumEditionGroup{}
	assetTracks := map[string]string{}
	reasons := map[string]bool{}
	signature := []any{"album-edition-review-v1", plan.library, libraryStatus, plan.Release, groupingKey, plan.albumTitle}
	for rows.Next() {
		var item albumEditionItem
		var tagBytes json.RawMessage
		var contentHash, relative string
		var remoteAsset bool
		if err = rows.Scan(&item.Track, &item.Asset, &item.Availability, &item.Title, &contentHash, &relative, &tagBytes, &remoteAsset); err != nil {
			return plan, err
		}
		if item.Asset == "" {
			reasons["unindexed_track"] = true
			assetTracks[item.Track] = ""
			signature = append(signature, []any{item.Track})
			continue
		}
		if remoteAsset {
			reasons["remote_release"] = true
		}
		var tags []any
		if err = tracksDecode(tagBytes, &tags); err != nil || len(tags) != 4 {
			return plan, errors.New("invalid stored album edition metadata")
		}
		item.Disc, item.Number = tags[1], tags[2]
		edition := scanLocalMusicBrainzReleaseID(tags[0])
		item.Reason = "musicbrainz_release_id"
		if edition == "" {
			values, parseErr := scanLocalAlbumStrings(tags[0])
			item.Reason = "missing_release_id"
			if parseErr != nil || len(values) != 0 {
				item.Reason = "ambiguous_release_id"
			}
			reasons["unresolved_release_id"] = true
		} else {
			item.Edition = &edition
			group := groups[edition]
			group.Edition = edition
			group.AssetCount++
			groups[edition] = group
			scope := ""
			if album, ok := tags[3].(string); ok && album != "" && relative != "" {
				scope = scanLocalAlbumScope(relative, album)
			}
			if plan.scopes[edition] == nil {
				plan.scopes[edition] = map[string]bool{}
			}
			plan.scopes[edition][scope] = true
		}
		if prior, seen := assetTracks[item.Track]; seen && prior != edition {
			reasons["conflicting_track_release_ids"] = true
		}
		assetTracks[item.Track] = edition
		plan.Items = append(plan.Items, item)
		signature = append(signature, []any{item.Track, item.Asset, item.Availability, item.Title, contentHash, relative, tags})
	}
	if err = rows.Err(); err != nil {
		return plan, err
	}
	rows.Close()

	var preferencesHash, statesHash, overridesHash string
	err = tx.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM album_user_state WHERE release_id=$1),
 (SELECT count(*) FROM artwork_states WHERE release_id=$1),
 (SELECT count(*) FROM artwork_overrides WHERE release_id=$1),
 (SELECT encode(sha256(convert_to(coalesce(jsonb_agg(jsonb_build_array(user_id,version,"values") ORDER BY user_id)::text,''),'UTF8')),'hex') FROM album_user_state WHERE release_id=$1),
 (SELECT encode(sha256(convert_to(coalesce(jsonb_agg(jsonb_build_array(user_id,version,hidden) ORDER BY user_id)::text,''),'UTF8')),'hex') FROM artwork_states WHERE release_id=$1),
 (SELECT encode(sha256(convert_to(coalesce(jsonb_agg(jsonb_build_array(user_id,digest) ORDER BY user_id)::text,''),'UTF8')),'hex') FROM artwork_overrides WHERE release_id=$1)`, plan.Release).
		Scan(&plan.Impact.Preferences, &plan.Impact.States, &plan.Impact.Overrides, &preferencesHash, &statesHash, &overridesHash)
	if err != nil {
		return plan, err
	}
	for track, edition := range assetTracks {
		if edition != "" {
			plan.tracks[edition] = append(plan.tracks[edition], track)
		}
	}
	for edition, group := range groups {
		group.TrackCount = len(plan.tracks[edition])
		plan.Groups = append(plan.Groups, group)
	}
	sort.Slice(plan.Groups, func(i, j int) bool { return plan.Groups[i].Edition < plan.Groups[j].Edition })
	plan.Total, plan.TrackCount = len(plan.Items), len(assetTracks)
	for reason := range reasons {
		plan.BlockReasons = append(plan.BlockReasons, reason)
	}
	sort.Strings(plan.BlockReasons)
	revision, err := scanArtistHash(append(signature, []any{preferencesHash, statesHash, overridesHash}))
	if err != nil {
		return plan, err
	}
	plan.Revision = &revision
	if len(plan.BlockReasons) == 0 {
		plan.Status = "not_mixed"
		if len(plan.Groups) >= 2 {
			plan.Status = "ready"
		}
	}
	return plan, nil
}

func manualAlbumEditionKey(scopes map[string]bool, edition, release string) string {
	if len(scopes) == 1 && !scopes[""] {
		for scope := range scopes {
			id := sha256.Sum256([]byte(release))
			return manualAlbumEditionAnchor(scope, edition) + hex.EncodeToString(id[:])[:13]
		}
	}
	// Mark the existing placement as manual without choosing one folder.
	return albumManualEditionPrefix + release
}

func applyAlbumEditionPlan(ctx context.Context, tx pgx.Tx, plan *albumEditionPlan, keep string) error {
	for i := range plan.Groups {
		group := &plan.Groups[i]
		if group.Edition == keep {
			group.Release = plan.Release
			if _, err := tx.Exec(ctx, `UPDATE releases SET grouping_key=$2 WHERE id=$1`, plan.Release, manualAlbumEditionKey(plan.scopes[group.Edition], group.Edition, plan.Release)); err != nil {
				return err
			}
			continue
		}
		id, err := documentID()
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO releases(id,library_id,grouping_key,title) VALUES($1,$2,$3,$4)`,
			id, plan.library, manualAlbumEditionKey(plan.scopes[group.Edition], group.Edition, id), plan.albumTitle); err != nil {
			return err
		}
		tracks := plan.tracks[group.Edition]
		sort.Strings(tracks)
		updated, err := tx.Exec(ctx, `UPDATE release_tracks SET release_id=$1 WHERE release_id=$2 AND id=ANY($3::varchar[])`,
			id, plan.Release, tracks)
		if err != nil {
			return err
		}
		if updated.RowsAffected() != int64(len(tracks)) {
			return albumEditionConflict()
		}
		group.Release = id
	}
	if _, err := tx.Exec(ctx, `UPDATE libraries SET catalog_revision=catalog_revision+1 WHERE id=$1`, plan.library); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE playback_sessions SET version=version+1,queue_version=queue_version+1`)
	return err
}
