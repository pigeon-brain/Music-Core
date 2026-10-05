package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
	"strings"

	"github.com/jackc/pgx/v5"
)

//go:embed tracks_hydrate.sql
var tracksHydrateSQL string

type tracksItem struct {
	ID              string         `json:"id"`
	LibraryID       string         `json:"library_id"`
	RecordingID     string         `json:"recording_id"`
	ReleaseTrackID  string         `json:"release_track_id"`
	ReleaseID       string         `json:"release_id"`
	Path            string         `json:"path"`
	Available       bool           `json:"available"`
	Metadata        map[string]any `json:"metadata"`
	UserTags        map[string]any `json:"user_tags"`
	UserTagsVersion int64          `json:"user_tags_version"`
}

type tracksProvider struct {
	Instance string         `json:"instance"`
	Values   map[string]any `json:"values"`
}

func tracksTruth(value any) bool {
	if value == nil {
		return false
	}
	switch value := value.(type) {
	case bool:
		return value
	case string:
		return value != ""
	case json.Number:
		number, valid := new(big.Rat).SetString(string(value))
		return valid && number.Sign() != 0
	case []any:
		return len(value) > 0
	case map[string]any:
		return len(value) > 0
	}
	return !reflect.ValueOf(value).IsZero()
}

func tracksLatest(left, right any) any {
	if left == nil {
		return right
	}
	if right == nil || left.(string) >= right.(string) {
		return left
	}
	return right
}

func tracksMergedProviders(rows []tracksProvider) (map[string]any, error) {
	merged := map[string]any{}
	counts := map[string]*big.Int{}
	for _, row := range rows {
		source := "navidrome"
		if strings.HasPrefix(row.Instance, "musicbee:") {
			source = "musicbee"
		}
		if value, exists := row.Values["favorite"]; exists {
			merged["favorite"] = tracksTruth(merged["favorite"]) || tracksTruth(value)
		}
		if value := row.Values["rating"]; value != nil {
			number, ok := value.(json.Number)
			if !ok {
				return nil, errors.New("invalid provider rating")
			}
			rating, valid := new(big.Rat).SetString(string(number))
			if !valid {
				return nil, errors.New("invalid provider rating")
			}
			previous := new(big.Rat)
			if before, exists := merged["rating"]; exists {
				previous.SetString(string(before.(json.Number)))
			}
			if rating.Cmp(previous) > 0 {
				merged["rating"] = number
			} else {
				if _, exists := merged["rating"]; !exists {
					merged["rating"] = json.Number("0")
				}
			}
		}
		value, exists := row.Values["imported_play_count"]
		if !exists {
			value = row.Values["navidrome_play_count"]
		}
		if !tracksTruth(value) {
			value = json.Number("0")
		}
		count, err := tracksInteger(value, false)
		if err != nil {
			return nil, err
		}
		if count.Sign() < 0 {
			count.SetInt64(0)
		}
		if counts[source] == nil || count.Cmp(counts[source]) > 0 {
			counts[source] = count
		}
		value, exists = row.Values["imported_last_played"]
		if !exists {
			value = row.Values["navidrome_last_played"]
		}
		last := tracksTimestamp(value)
		merged[source+"_last_played"] = tracksLatest(merged[source+"_last_played"], last)
		merged["imported_last_played"] = tracksLatest(merged["imported_last_played"], last)
	}
	if len(rows) > 0 {
		total := new(big.Int)
		for service, count := range counts {
			merged[service+"_play_count"] = json.Number(count.String())
			total.Add(total, count)
		}
		merged["imported_play_count"] = json.Number(total.String())
	}
	return merged, nil
}

func hydrateTracks(ctx context.Context, tx pgx.Tx, user string, ids []string) ([]tracksItem, error) {
	rows, err := tx.Query(ctx, tracksHydrateSQL, ids, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]tracksItem, 0, len(ids))
	for rows.Next() {
		var item tracksItem
		var metadata, artists, userTags, preferences, providers json.RawMessage
		var added string
		var count int64
		var last *string
		if err := rows.Scan(&item.ID, &item.LibraryID, &item.RecordingID, &item.ReleaseTrackID, &item.ReleaseID,
			&item.Path, &item.Available, &metadata, &added, &artists, &userTags, &item.UserTagsVersion,
			&preferences, &providers, &count, &last); err != nil {
			return nil, err
		}
		var sourceRows []tracksProvider
		if err := tracksDecode(providers, &sourceRows); err != nil {
			return nil, err
		}
		source, err := tracksMergedProviders(sourceRows)
		if err != nil {
			return nil, err
		}
		item.Metadata = map[string]any{}
		for _, raw := range []json.RawMessage{metadata, artists} {
			var values map[string]any
			if len(raw) > 0 {
				if err := tracksDecode(raw, &values); err != nil {
					return nil, err
				}
			}
			for key, value := range values {
				item.Metadata[key] = value
			}
		}
		for key, value := range source {
			item.Metadata[key] = value
		}
		var own map[string]any
		if err := tracksDecode(preferences, &own); err != nil {
			return nil, err
		}
		for key, value := range own {
			item.Metadata[key] = value
		}
		if err := tracksDecode(userTags, &item.UserTags); err != nil {
			return nil, err
		}
		item.Metadata["added_at"] = added
		item.Metadata["play_count"] = count
		item.Metadata["last_played"] = last
		total := big.NewInt(count)
		if imported, exists := source["imported_play_count"]; exists {
			n, _ := tracksInteger(imported, false)
			total.Add(total, n)
		}
		item.Metadata["total_play_count"] = json.Number(total.String())
		var ownTimestamp any
		if last != nil {
			ownTimestamp = tracksTimestamp(*last)
		}
		item.Metadata["total_last_played"] = tracksLatest(ownTimestamp, source["imported_last_played"])
		for key, value := range item.UserTags {
			item.Metadata["user."+key] = value
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
