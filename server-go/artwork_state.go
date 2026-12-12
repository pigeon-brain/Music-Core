package main

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type artworkState struct {
	actor                        principal
	asset                        mediaAsset
	media                        *remoteMedia
	generation                   int64
	verified                     *offlineOriginal
	cover, release, customDigest string
	hidden, embedded, custom     bool
	customSize                   int64
}

func (s *server) readArtworkState(parent context.Context, authorization, id string, offline bool) (artworkState, error) {
	state := artworkState{}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return state, err
	}
	defer tx.Rollback(ctx)
	state.actor, err = s.authenticate(ctx, tx, authorization)
	if err != nil {
		return state, err
	}
	state.asset.ID = id
	// Read only source identity and override metadata. Large custom bytes are
	// fetched on a cache miss after admission, never on a conditional cache hit.
	err = tx.QueryRow(ctx, `SELECT a.library_id,a.relative_path,a.size,a.mtime_ns,
 COALESCE(remote.revision,a.content_hash,''),a.status,l.root,l.root_identity,l.status,
 remote.asset_id IS NOT NULL,COALESCE(remote.cover_id,''),track.release_id,
 COALESCE(hidden.hidden,false),COALESCE(a.tags::jsonb->'has_embedded_art'='true'::jsonb,false),
 COALESCE(octet_length(custom.data),0),COALESCE(custom.digest,'')
 FROM file_assets a JOIN libraries l ON l.id=a.library_id
 JOIN release_tracks track ON track.id=a.release_track_id
 LEFT JOIN remote_assets remote ON remote.asset_id=a.id
 LEFT JOIN artwork_states hidden ON hidden.release_id=track.release_id AND hidden.user_id=$2
 LEFT JOIN artwork_overrides custom ON custom.release_id=track.release_id AND custom.user_id=$2
 WHERE a.id=$1`, id, state.actor.User).Scan(&state.asset.Library, &state.asset.Relative, &state.asset.Size, &state.asset.Mtime,
		&state.asset.Revision, &state.asset.Status, &state.asset.Root, &state.asset.Identity, &state.asset.LibraryStatus,
		&state.asset.Remote, &state.cover, &state.release, &state.hidden, &state.embedded, &state.customSize, &state.customDigest)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !hasLibrary(state.actor.Libraries, state.asset.Library) {
		return state, &coreHTTPError{404, "곡을 찾을 수 없습니다."}
	}
	if err != nil {
		return state, err
	}
	state.custom = state.customSize > 0
	if offline {
		state.hidden, state.custom = false, false
		state.customDigest, state.customSize = "", 0
	}
	if state.asset.Remote && !state.hidden && !state.custom {
		state.media, err = s.readRemoteMedia(ctx, tx, state.asset)
		if err != nil {
			return state, err
		}
		err = tx.QueryRow(ctx, `SELECT generation FROM remote_sources WHERE library_id=$1`, state.asset.Library).Scan(&state.generation)
		if err != nil {
			return state, err
		}
		if offline {
			row := &offlineOriginal{Asset: id}
			err = tx.QueryRow(ctx, `SELECT source_revision,source_generation,sha256,size,verified_at FROM remote_originals WHERE asset_id=$1`, id).
				Scan(&row.Revision, &row.Generation, &row.Digest, &row.Size, &row.Verified)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return state, err
			}
			if err == nil {
				state.verified = row
			}
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return state, err
	}
	return state, nil
}

// Use the release's existing embedded candidate only after the requested
// track (including disc and album folders) has no usable image for this user.
func (s *server) artworkAlbumFallback(ctx context.Context, state artworkState) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `SELECT f.id FROM release_tracks rt JOIN file_assets f ON f.release_track_id=rt.id
 WHERE rt.release_id=$1 AND f.library_id=$2 AND f.id<>$3 AND f.status='available'
   AND NOT f.catalog_duplicate AND f.tags::jsonb->'has_embedded_art'='true'::jsonb
   AND NOT EXISTS (SELECT 1 FROM remote_assets r WHERE r.asset_id=f.id)
 ORDER BY f.id LIMIT 1`, state.release, state.asset.Library, state.asset.ID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (s *server) artworkCustom(ctx context.Context, state artworkState) ([]byte, error) {
	if state.customSize > 32<<20 {
		return nil, &coreHTTPError{413, "원본 사진은 32MiB까지 지원합니다."}
	}
	var data []byte
	// State may change after the initial read. Returning stale override bytes is
	// avoided by matching its digest/length and then reauthorizing the response.
	err := s.pool.QueryRow(ctx, `SELECT data FROM artwork_overrides WHERE user_id=$1 AND release_id=$2 AND digest=$3 AND octet_length(data)=$4`,
		state.actor.User, state.release, state.customDigest, state.customSize).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, &coreHTTPError{409, "커버 설정이 변경됐습니다. 다시 갱신하세요."}
	}
	return data, err
}

func artworkSameSource(before, after artworkState) bool {
	if before.actor.User != after.actor.User || before.asset.Library != after.asset.Library || before.asset.Revision != after.asset.Revision ||
		before.asset.Size != after.asset.Size || before.asset.Mtime != after.asset.Mtime ||
		before.asset.Status != after.asset.Status || before.asset.LibraryStatus != after.asset.LibraryStatus ||
		before.asset.Remote != after.asset.Remote || before.hidden != after.hidden || before.custom != after.custom ||
		before.release != after.release || before.customDigest != after.customDigest || before.customSize != after.customSize {
		return false
	}
	if before.asset.Remote && !before.hidden && !before.custom {
		return before.generation == after.generation && before.cover == after.cover &&
			before.media.base == after.media.base && before.media.username == after.media.username && before.media.password == after.media.password
	}
	return before.asset.Root == after.asset.Root && before.asset.Identity == after.asset.Identity && before.asset.Relative == after.asset.Relative
}
