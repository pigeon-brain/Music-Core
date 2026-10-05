package main

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const playbackDefaultSessionName = "기본 세션"

func playbackCurrentID(ctx context.Context, tx pgx.Tx, owner string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `SELECT id FROM playback_sessions WHERE owner_id=$1 AND name=$2`, owner, playbackDefaultSessionName).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// Python ensure_current recovers an IntegrityError only when a competing
// default session now exists. Reauthenticate after rollback before returning it.
func (s *server) playbackCurrentAfterConflict(ctx context.Context, authorization, owner string, conflict error) (map[string]any, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return nil, err
	}
	id, err := playbackCurrentID(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	if id == "" {
		return nil, conflict
	}
	row, err := playbackOwned(ctx, tx, actor, actor.Digest == hex.EncodeToString(s.adminDigest[:]), id, false)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return row, nil
}

func (s *server) ensurePlaybackCurrent(ctx context.Context, authorization string) (map[string]any, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return nil, err
	}
	id, err := playbackCurrentID(ctx, tx, actor.User)
	if err != nil {
		return nil, err
	}
	if id == "" {
		id, err = documentID()
		if err != nil {
			return nil, err
		}
		playbackID, err := documentID()
		if err != nil {
			return nil, err
		}
		err = playbackInsertSession(ctx, tx, playbackNewRow(id, actor.User, playbackDefaultSessionName, playbackID, time.Now()))
		if err != nil {
			var constraint *pgconn.PgError
			if errors.As(err, &constraint) && strings.HasPrefix(constraint.Code, "23") {
				_ = tx.Rollback(ctx)
				return s.playbackCurrentAfterConflict(ctx, authorization, actor.User, err)
			}
			return nil, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.playbackRefresh(ctx, authorization, id)
}

// The HTTP boundary supplies a validated UUID/name. Preserve create's original
// distinction: existing ID mismatch is 409; a new owner/name uniqueness failure
// remains a database error and does not resolve to a different session ID.
func (s *server) createPlaybackSession(ctx context.Context, authorization, id, name string) (map[string]any, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return nil, err
	}
	name = documentStrip(name)
	if name == "" {
		return nil, &coreHTTPError{400, "세션 이름을 입력하세요."}
	}
	var owner, storedName string
	err = tx.QueryRow(ctx, `SELECT owner_id,name FROM playback_sessions WHERE id=$1`, id).Scan(&owner, &storedName)
	if err == nil {
		if owner != actor.User || storedName != name {
			return nil, &coreHTTPError{409, "이미 등록된 세션 ID입니다."}
		}
	} else if errors.Is(err, pgx.ErrNoRows) {
		playbackID, err := documentID()
		if err != nil {
			return nil, err
		}
		if err = playbackInsertSession(ctx, tx, playbackNewRow(id, actor.User, name, playbackID, time.Now())); err != nil {
			return nil, err
		}
	} else {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.playbackRefresh(ctx, authorization, id)
}
