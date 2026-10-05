package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	"github.com/jackc/pgx/v5"
)

func (s *server) writeTags(ctx context.Context, auth, asset string, input tagsInput) (map[string]any, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, auth)
	if err != nil {
		return nil, err
	}
	recording, err := accessibleRecording(ctx, tx, actor, asset)
	if err != nil {
		return nil, err
	}
	var version int64
	err = tx.QueryRow(ctx, `SELECT version FROM user_tags WHERE user_id=$1 AND recording_id=$2`, actor.User, recording).Scan(&version)
	missing := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !missing {
		return nil, err
	}
	if missing && input.Version != 0 {
		return nil, &coreHTTPError{409, "사용자 태그가 변경됐습니다. 새로고침하세요."}
	}
	raw, err := json.Marshal(input.Values)
	if err != nil {
		return nil, err
	}
	if missing {
		changed, err := tx.Exec(ctx, `INSERT INTO user_tags (user_id,recording_id,"values",version) VALUES ($1,$2,$3,1)
 ON CONFLICT (user_id,recording_id) DO NOTHING`, actor.User, recording, raw)
		if err != nil {
			return nil, err
		}
		if changed.RowsAffected() != 1 {
			return nil, &coreHTTPError{409, "이미 등록됐거나 다른 요청과 충돌했습니다. 새로고침하세요."}
		}
	} else {
		changed, err := tx.Exec(ctx, `UPDATE user_tags SET "values"=$3,version=version+1
 WHERE user_id=$1 AND recording_id=$2 AND version=$4`, actor.User, recording, raw, input.Version)
		if err != nil {
			return nil, err
		}
		if changed.RowsAffected() != 1 {
			return nil, &coreHTTPError{409, "다른 화면에서 태그가 변경됐습니다. 새로고침하세요."}
		}
	}
	texts := make(map[string][]string, len(input.Values))
	for key, values := range input.Values {
		if len(values) == 0 {
			continue
		}
		items := make([]string, len(values))
		for i, text := range values {
			items[i] = normalized(text)
		}
		texts[key] = items
	}
	raw, err = json.Marshal(texts)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO catalog_user_tags (user_id,recording_id,texts) VALUES ($1,$2,$3)
 ON CONFLICT (user_id,recording_id) DO UPDATE SET texts=excluded.texts`, actor.User, recording, raw)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"version": input.Version + 1}, nil
}

type listenEvent struct {
	User, Recording, Source, Session, Stamp string
	Seconds                                 float64
}

func historyEvent(ctx context.Context, tx pgx.Tx, id string) (*listenEvent, error) {
	var old listenEvent
	err := tx.QueryRow(ctx, `SELECT user_id,recording_id,source,session_id,played_at,listened_seconds
 FROM listen_events WHERE event_id=$1`, id).Scan(&old.User, &old.Recording, &old.Source, &old.Session, &old.Stamp, &old.Seconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &old, err
}

func (s *server) writeHistory(ctx context.Context, auth string, input historyInput, offline bool) (map[string]any, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, auth)
	if err != nil {
		return nil, err
	}
	if offline && input.User != actor.User {
		return nil, &coreHTTPError{403, "청취 기록의 계정과 현재 계정이 다릅니다."}
	}
	var recording string
	var duration []byte
	err = tx.QueryRow(ctx, `SELECT rt.recording_id,f.tags->'duration' FROM file_assets f
 JOIN release_tracks rt ON rt.id=f.release_track_id WHERE f.id=$1 AND f.library_id=ANY($2::varchar[])`, input.Asset, actor.Libraries).Scan(&recording, &duration)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, &coreHTTPError{404, "곡을 찾을 수 없습니다."}
	}
	if err != nil {
		return nil, err
	}
	identity := listenEvent{actor.User, recording, input.Source, input.Session, input.Stamp, input.Seconds}
	conflict := &coreHTTPError{409, "같은 이벤트 ID의 내용이 다릅니다."}
	if offline {
		conflict.Message = "같은 청취 ID의 곡·계정·시작 정보가 다릅니다."
	}
	advance := func(old *listenEvent) (map[string]any, error) {
		if old.User != identity.User || old.Recording != identity.Recording || old.Source != identity.Source || old.Session != identity.Session || old.Stamp != identity.Stamp || !offline && old.Seconds != identity.Seconds {
			return nil, conflict
		}
		if offline {
			// The SQL guard remains monotone when a newer checkpoint wins a race
			// after this transaction reads an earlier listened_seconds value.
			_, err = tx.Exec(ctx, `UPDATE listen_events SET listened_seconds=$2 WHERE event_id=$1 AND listened_seconds<$2`, input.Event, input.Seconds)
			if err != nil {
				return nil, err
			}
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, err
		}
		if offline {
			return map[string]any{"accepted": true, "counted": true}, nil
		}
		return map[string]any{"accepted": true, "duplicate": true}, nil
	}
	if offline {
		old, err := historyEvent(ctx, tx, input.Event)
		if err != nil {
			return nil, err
		}
		if old != nil {
			return advance(old)
		}
		threshold := 240.0
		var value any
		if len(duration) > 0 && tracksDecode(duration, &value) == nil {
			var seconds float64
			switch value := value.(type) {
			case json.Number:
				seconds, _ = value.Float64()
			case bool:
				if value {
					seconds = 1
				}
			}
			if seconds > 0 && !math.IsInf(seconds, 0) {
				threshold = math.Min(seconds/2, 240)
			}
		}
		if input.Seconds < threshold {
			return map[string]any{"accepted": true, "counted": false}, nil
		}
	}
	changed, err := tx.Exec(ctx, `INSERT INTO listen_events (event_id,user_id,recording_id,source,session_id,played_at,listened_seconds)
 VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (event_id) DO NOTHING`, input.Event, identity.User, identity.Recording, identity.Source, identity.Session, identity.Stamp, identity.Seconds)
	if err != nil {
		return nil, err
	}
	if changed.RowsAffected() == 0 {
		old, err := historyEvent(ctx, tx, input.Event)
		if err != nil {
			return nil, err
		}
		if old == nil {
			return nil, errors.New("concurrent history missing")
		}
		return advance(old)
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	if offline {
		return map[string]any{"accepted": true, "counted": true}, nil
	}
	return map[string]any{"accepted": true, "duplicate": false}, nil
}
