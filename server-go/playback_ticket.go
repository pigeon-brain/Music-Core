package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

func playbackCurrentEntry(row map[string]any) (map[string]any, error) {
	queue, err := playbackQueue(row["queue"])
	if err != nil {
		return nil, err
	}
	for _, entry := range queue {
		if entry["id"] == row["current_entry_id"] {
			return entry, nil
		}
	}
	return nil, &coreHTTPError{409, "현재 재생할 곡이 없습니다."}
}

// FormatFloat rounds the actual binary float, rather than a multiplication
// that can move a value across a half-way boundary. This matches round(x, 3).
func playbackTicketStart(start float64, duration any) (float64, error) {
	length := playbackQualityNumber(duration)
	if !math.IsNaN(length) && length != 0 {
		if start > length {
			return 0, &coreHTTPError{400, "곡 길이 밖으로 이동할 수 없습니다."}
		}
		start = math.Min(start, math.Max(0, length-.1))
	}
	return strconv.ParseFloat(strconv.FormatFloat(start, 'f', 3, 64), 64)
}

func playbackTicketCandidates(row map[string]any) ([]map[string]any, error) {
	queue, err := playbackQueue(row["queue"])
	if err != nil {
		return nil, err
	}
	index := -1
	for i, entry := range queue {
		if entry["id"] == row["current_entry_id"] {
			index = i
			break
		}
	}
	if index < 0 || row["repeat_mode"] == "one" {
		return []map[string]any{}, nil
	}
	candidates := append([]map[string]any{}, queue[index+1:min(index+3, len(queue))]...)
	if row["repeat_mode"] == "all" && !tracksTruth(row["shuffled"]) {
		candidates = append(candidates, queue[:min(2-len(candidates), len(queue))]...)
	}
	return candidates, nil
}

var playbackResourceInteger = regexp.MustCompile(`^[+-]?[0-9](?:_?[0-9])*$`)

func playbackResourceSize(size string) (*big.Int, error) {
	text := []rune(documentStrip(size))
	for i, r := range text {
		for _, item := range unicode.Digit.R16 {
			if r >= rune(item.Lo) && r <= rune(item.Hi) && (r-rune(item.Lo))%rune(item.Stride) == 0 {
				text[i] = '0' + (r-rune(item.Lo))/rune(item.Stride)%10
				break
			}
		}
		for _, item := range unicode.Digit.R32 {
			if r >= rune(item.Lo) && r <= rune(item.Hi) && (r-rune(item.Lo))%rune(item.Stride) == 0 {
				text[i] = '0' + (r-rune(item.Lo))/rune(item.Stride)%10
				break
			}
		}
	}
	value := string(text)
	if len(value) > 4300 || !playbackResourceInteger.MatchString(value) {
		return nil, errors.New("invalid playback resource size")
	}
	integer, ok := new(big.Int).SetString(strings.ReplaceAll(value, "_", ""), 10)
	if !ok {
		return nil, errors.New("invalid playback resource size")
	}
	return integer, nil
}

func playbackOfflineResource(asset playbackStreamAsset) (map[string]any, error) {
	bytes, err := playbackResourceSize(asset.Media.Size)
	if err != nil {
		return nil, errors.New("invalid playback resource size")
	}
	var hash any = asset.Hash
	revision := asset.Hash
	if asset.HashIsNull {
		hash = nil
		revision = "None"
	}
	return map[string]any{"asset_id": asset.Asset.ID, "sha256": hash,
		"bytes": json.Number(bytes.String()), "content_url": "/api/offline/assets/" + asset.Asset.ID + "/content?revision=" + revision}, nil
}

func (s *server) playbackCurrentTicket(ctx context.Context, authorization, sessionID string, body map[string]any, runtime *playbackQualityRuntime, ticket bool) (map[string]any, error) {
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
	row, err := playbackOwned(ctx, tx, actor, admin, sessionID, false)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if err = playbackVerifyLease(row, body, now); err != nil {
		return nil, err
	}
	entry, err := playbackCurrentEntry(row)
	if err != nil {
		return nil, err
	}
	asset, err := readPlaybackStreamAsset(ctx, tx, actor, admin, entry)
	if err != nil {
		return nil, err
	}
	if ticket {
		// Remote resolution checks current registered-source credentials before
		// policy negotiation; no provider network I/O occurs in this transaction.
		if asset.Media.Remote {
			_, err = s.readRemoteMedia(ctx, tx, asset.Media)
		} else {
			err = playbackCheckOriginal(asset)
		}
		if err != nil {
			var media *mediaFailure
			if errors.As(err, &media) {
				return nil, &coreHTTPError{media.status, media.message}
			}
			return nil, err
		}
	}
	explicit, _ := body["context"].(map[string]any)
	decision, err := decisionPlaybackQuality(ctx, tx, row, asset.Asset, explicit, runtime, now)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"playback_id": row["playback_id"], "entry_id": row["current_entry_id"], "stream": decision}
	if ticket {
		start, err := playbackTicketStart(playbackQualityNumber(body["start"]), asset.Asset.Metadata["duration"])
		if err != nil {
			return nil, err
		}
		var stream any
		actualStart := float64(0)
		if tracksTruth(decision["profile"]) {
			stream = map[string]any{"profile": decision["profile"], "start": start}
			actualStart = start
		}
		actual := playbackQualityMap(decision)
		actual["start"] = actualStart
		session, _ := row["id"].(string)
		playbackID, _ := row["playback_id"].(string)
		remembered := runtime.runtime(session, playbackInteger(row["output_generation"]), playbackID, now)
		if explicit != nil || tracksTruth(remembered["context"]) {
			runtime.remember(session, playbackInteger(row["output_generation"]), playbackID, nil, actual, now)
		}
		upcoming := []any{}
		seen := map[string]bool{asset.Asset.ID: true}
		candidates, err := playbackTicketCandidates(row)
		if err != nil {
			return nil, err
		}
		for _, candidate := range candidates {
			id, _ := candidate["asset_id"].(string)
			if seen[id] {
				continue
			}
			seen[id] = true
			following, err := readPlaybackStreamAsset(ctx, tx, actor, admin, candidate)
			if err != nil {
				return nil, err
			}
			if following.Media.Remote {
				continue // checked_original rejects remote offline content with 409.
			}
			err = playbackCheckOriginal(following)
			if err == nil && stream == nil {
				var nextDecision map[string]any
				nextDecision, err = decisionPlaybackQuality(ctx, tx, row, following.Asset, nil, runtime, now)
				if err == nil && !tracksTruth(nextDecision["profile"]) {
					resource, resourceErr := playbackOfflineResource(following)
					if resourceErr != nil {
						return nil, resourceErr
					}
					upcoming = append(upcoming, resource)
				}
			}
			var httpError *coreHTTPError
			if err != nil && !errors.As(err, &httpError) {
				return nil, err
			}
		}
		claims := mediaClaims{Asset: asset.Asset.ID, Auth: actor.Digest, Expires: float64(now.Unix() + 21600),
			Playback: map[string]any{"session": session, "generation": row["output_generation"], "playback": playbackID}}
		if !asset.HashIsNull || asset.Media.Remote {
			claims.Revision, err = json.Marshal(asset.Media.Revision)
			if err != nil {
				return nil, err
			}
		}
		if stream != nil {
			claims.Stream, err = json.Marshal(stream)
			if err != nil {
				return nil, err
			}
		}
		encoded, err := s.encodeMediaTicket(claims)
		if err != nil {
			return nil, err
		}
		var current any
		if stream == nil && asset.Hash != "" {
			current, err = playbackOfflineResource(asset)
			if err != nil {
				return nil, err
			}
		}
		result["url"] = "/api/media/" + asset.Asset.ID + "?ticket=" + encoded
		result["transport_revision"], result["stream"] = row["transport_revision"], actual
		result["cache_current"], result["cache_next"] = current, upcoming
		// Original identity also permits resuming a converted stream from an
		// already saved original. It does not enable original-byte prefetch.
		if !asset.Media.Remote && asset.Hash != "" {
			resource, resourceErr := playbackOfflineResource(asset)
			if resourceErr != nil {
				return nil, resourceErr
			}
			result["offline_current"] = resource
		} else if asset.Media.Remote {
			state, stateErr := s.offlineState(ctx, tx, authorization, asset.Asset.ID, false)
			if stateErr != nil {
				return nil, stateErr
			}
			if offlineValid(state.verified, state.asset.Revision, state.generation, float64(now.Unix()), true) {
				original := state.verified
				result["offline_current"] = map[string]any{"asset_id": original.Asset, "sha256": original.Digest,
					"bytes": original.Size, "content_url": "/api/offline/assets/" + original.Asset + "/content?revision=" + original.Digest}
			}
		}
	}
	output, _ := row["output_id"].(string)
	quality, err := playbackQualityView(ctx, tx, actor.User, &output, runtime.runtime(sessionID, playbackInteger(row["output_generation"]), row["playback_id"].(string), now))
	if err != nil {
		return nil, err
	}
	result["quality_version"] = quality["version"]
	return result, tx.Commit(ctx)
}
