package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Track preferences, user tags and history apply to a recording even when its
// media is temporarily missing. Streaming checks availability separately.
func accessibleRecording(ctx context.Context, tx pgx.Tx, actor principal, id string) (string, error) {
	var recording string
	err := tx.QueryRow(ctx, `SELECT rt.recording_id FROM file_assets f
 JOIN release_tracks rt ON rt.id=f.release_track_id
 WHERE f.id=$1 AND f.library_id=ANY($2::varchar[])`, id, actor.Libraries).Scan(&recording)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", &coreHTTPError{404, "곡을 찾을 수 없습니다."}
	}
	return recording, err
}
