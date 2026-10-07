package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type propertyArtworkCandidate struct {
	Filename string `json:"filename"`
	Size     int64  `json:"size_bytes"`
}

type propertyFiles interface {
	candidates() []propertyArtworkCandidate
	revalidate(context.Context, mediaAsset) error
	close()
}

type propertiesSnapshot struct {
	state artworkActionState
	value map[string]any
}

func propertyModifiedAt(ns string, remote bool) (any, error) {
	if remote {
		return nil, nil
	}
	n, valid := new(big.Int).SetString(ns, 10)
	if !valid {
		return nil, errors.New("invalid stored timestamp")
	}
	if n.Sign() <= 0 {
		return nil, nil
	}
	// Match datetime.fromtimestamp(int(ns)/1e9): Python first rounds the integer
	// to a float, then the fractional seconds to nearest-even microseconds.
	f, _ := new(big.Float).SetInt(n).Float64()
	seconds, fraction := math.Modf(f / 1e9)
	if seconds > 253402300799 || seconds < 0 {
		return nil, errors.New("stored timestamp outside datetime range")
	}
	stamp := time.Unix(int64(seconds), int64(math.RoundToEven(fraction*1e6))*1000).UTC()
	if stamp.Year() > 9999 {
		return nil, errors.New("stored timestamp outside datetime range")
	}
	layout := "2006-01-02T15:04:05+00:00"
	if stamp.Nanosecond() != 0 {
		layout = "2006-01-02T15:04:05.000000+00:00"
	}
	return stamp.Format(layout), nil
}

func (s *server) propertySnapshot(ctx context.Context, auth, id string, album, location bool) (propertiesSnapshot, error) {
	result := propertiesSnapshot{}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	if location {
		result.state.actor, err = s.authenticate(ctx, tx, auth)
		if err != nil {
			return result, err
		}
		result.state.asset, err = readMediaAsset(ctx, tx, id)
		if err != nil {
			return result, err
		}
		asset := result.state.asset
		if !hasLibrary(result.state.actor.Libraries, asset.Library) {
			return result, &coreHTTPError{404, "곡을 찾을 수 없습니다."}
		}
		if asset.Remote {
			return result, &coreHTTPError{409, "이 원격 저장소는 파일 위치를 제공하지 않습니다."}
		}
		if _, err := originalPathParts(asset.Relative); err != nil {
			return result, &coreHTTPError{409, "원본 파일 경로가 올바르지 않습니다. 다시 스캔하세요."}
		}
		var name string
		if err = tx.QueryRow(ctx, `SELECT name FROM libraries WHERE id=$1`, asset.Library).Scan(&name); err != nil {
			return result, err
		}
		root := ""
		if result.state.actor.Digest == hex.EncodeToString(s.adminDigest[:]) {
			root = asset.Root
		}
		result.value = map[string]any{"library_id": asset.Library, "library_name": name, "asset_id": id, "relative_path": asset.Relative, "root": root, "windows_root": ""}
		return result, tx.Commit(ctx)
	}
	result.state, err = s.artworkActionState(ctx, tx, auth, id, false)
	if err != nil {
		return result, err
	}
	asset := result.state.asset
	if !asset.Remote {
		if _, err := originalPathParts(asset.Relative); err != nil {
			return result, &coreHTTPError{409, "원본 파일 경로가 올바르지 않습니다. 다시 스캔하세요."}
		}
	}
	admin := result.state.actor.Digest == hex.EncodeToString(s.adminDigest[:])
	var name, added string
	var raw json.RawMessage
	var custom bool
	err = tx.QueryRow(ctx, `SELECT l.name,f.added_at,f.raw_tags,EXISTS(SELECT 1 FROM artwork_overrides a WHERE a.user_id=$2 AND a.release_id=$3)
 FROM file_assets f JOIN libraries l ON l.id=f.library_id WHERE f.id=$1`, id, result.state.actor.User, result.state.release).Scan(&name, &added, &raw, &custom)
	if err != nil {
		return result, err
	}
	items, err := hydrateTracks(ctx, tx, result.state.actor.User, []string{id})
	if err != nil {
		return result, err
	}
	if len(items) != 1 {
		return result, &coreHTTPError{404, "곡을 찾을 수 없습니다."}
	}
	item := items[0]
	size, valid := new(big.Int).SetString(asset.Size, 10)
	if !valid {
		return result, errors.New("invalid stored file size")
	}
	modified, err := propertyModifiedAt(asset.Mtime, asset.Remote)
	if err != nil {
		return result, err
	}
	path := asset.Relative
	if admin && !asset.Remote {
		path = filepath.Join(asset.Root, asset.Relative)
	}
	result.value = map[string]any{"asset_id": id, "release_id": result.state.release, "metadata": item.Metadata,
		"file_tags": raw, "user_tags": item.UserTags, "user_tags_version": item.UserTagsVersion,
		"path": path, "relative_path": asset.Relative, "size_bytes": json.Number(size.String()), "added_at": added,
		"modified_at": modified, "library_name": name, "artwork_state": artworkActionData(result.state),
		"custom_artwork": custom, "artwork_candidates": []propertyArtworkCandidate{}, "tracks": []any{}, "total_tracks": 1}
	if album {
		var totals json.RawMessage
		err = tx.QueryRow(ctx, `SELECT jsonb_build_object('total_tracks',count(f.id),'album_size_bytes',sum(f.size::bigint),'album_duration',sum((f.tags->>'duration')::double precision))
 FROM file_assets f JOIN release_tracks rt ON rt.id=f.release_track_id
 WHERE rt.release_id=$1 AND f.library_id=$2 AND f.status='available' AND f.catalog_duplicate=false`, result.state.release, asset.Library).Scan(&totals)
		if err != nil {
			return result, err
		}
		var values map[string]any
		if err = tracksDecode(totals, &values); err != nil {
			return result, err
		}
		for key, value := range values {
			result.value[key] = value
		}
		raw, err := queryTracks(ctx, tx, result.state.actor, tracksQuery{ReleaseID: result.state.release, SortBy: "title", Limit: 100, IncludeUnavailable: true})
		if err != nil {
			return result, err
		}
		var page struct{ Items []tracksItem }
		if err = tracksDecode(raw, &page); err != nil {
			return result, err
		}
		tracks := make([]map[string]any, 0, len(page.Items))
		for _, item := range page.Items {
			tracks = append(tracks, map[string]any{"id": item.ID, "title": item.Metadata["title"], "path": item.Path})
		}
		result.value["tracks"] = tracks
	}
	return result, tx.Commit(ctx)
}

func propertySnapshotKey(value propertiesSnapshot) ([]byte, error) {
	scope := append([]string(nil), value.state.actor.Libraries...)
	sort.Strings(scope)
	return json.Marshal([]any{value.state.actor.Digest, value.state.actor.User, scope, value.state.asset, value.state.release, value.value})
}

func (s *server) readAssetProperties(ctx context.Context, auth, id string, album, location bool) (map[string]any, error) {
	before, err := s.propertySnapshot(ctx, auth, id, album, location)
	if err != nil {
		return nil, err
	}
	var files propertyFiles
	var windowsRoot string
	if location {
		if before.value["root"] != "" {
			windowsRoot, err = propertyWindowsRoot(ctx, before.state.asset.Root)
			if err != nil {
				return nil, err
			}
		}
	} else if !before.state.asset.Remote && before.state.asset.Status == "available" && before.state.asset.LibraryStatus != "unavailable" && before.state.asset.LibraryStatus != "not_scanned" {
		files, err = openPropertyFiles(ctx, before.state.asset)
		if err != nil {
			return nil, err
		}
		defer files.close()
	}
	if files == nil && (!location || before.value["root"] == "") {
		return before.value, nil
	}
	// Directory/mount work happens outside DB leases. Recheck the current grants
	// and the complete visible snapshot before returning private/user metadata.
	current, err := s.propertySnapshot(ctx, auth, id, album, location)
	if err != nil {
		return nil, err
	}
	left, err := propertySnapshotKey(before)
	if err != nil {
		return nil, err
	}
	right, err := propertySnapshotKey(current)
	if err != nil {
		return nil, err
	}
	if string(left) != string(right) {
		return nil, &coreHTTPError{409, "곡 정보나 저장소 연결이 변경됐습니다. 다시 조회하세요."}
	}
	if files != nil {
		if err = files.revalidate(ctx, current.state.asset); err != nil {
			return nil, err
		}
		current.value["artwork_candidates"] = files.candidates()
	}
	if location {
		current.value["windows_root"] = windowsRoot
	}
	return current.value, nil
}

func (s *server) serveAssetProperties(w http.ResponseWriter, r *http.Request) bool {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) != 4 || parts[0] != "api" || parts[1] != "assets" || parts[2] == "" || (parts[3] != "properties" && parts[3] != "file-location") {
		return false
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		detail(w, 405, "Method Not Allowed")
		return true
	}
	album := false
	if parts[3] == "properties" {
		if values, exists := r.URL.Query()["album"]; exists {
			var err error
			album, err = tracksBool(values[len(values)-1])
			if err != nil {
				detail(w, 422, "앨범 속성 조회 조건이 올바르지 않습니다.")
				return true
			}
		}
	}
	ctx, stop := context.WithTimeout(r.Context(), 20*time.Second)
	defer stop()
	value, err := s.readAssetProperties(ctx, r.Header.Get("Authorization"), parts[2], album, parts[3] == "file-location")
	if err != nil {
		if errors.Is(err, errOriginalUnsupported) || errors.Is(err, errMediaLegacy) {
			if s.upstream != nil {
				return false
			}
		}
		var media *mediaFailure
		if errors.As(err, &media) {
			detail(w, media.status, media.message)
		} else {
			writeCoreFailure(w, r, err, "곡 정보·파일 위치를 조회하지 못했습니다.")
		}
	} else {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		writePlaybackJSONStatus(w, r, 200, value)
	}
	return true
}
