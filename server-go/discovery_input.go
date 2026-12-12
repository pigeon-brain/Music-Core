package main

import (
	"errors"
	"fmt"
)

type discoveryPreviewInput struct {
	Recipe                   map[string]any `json:"recipe"`
	Seed                     string         `json:"seed"`
	RecentAssetIDs           []string       `json:"recent_asset_ids"`
	RecentAdditionRecordings []string       `json:"-"`
}

// The saved recipe normalizer uses the older catalog UUID helper. Preview's
// actual Pydantic UUID fields reject malformed braces/hyphens rather than fixing
// them. Preflight just those fields with the existing strict playback helper.
func discoveryRecipeUUIDs(value any) error {
	fields, ok := value.(map[string]any)
	if !ok {
		return nil
	} // normalizeMixRecipe reports structure errors.
	if sources, ok := fields["sources"].([]any); ok {
		for _, value := range sources {
			source, ok := value.(map[string]any)
			if !ok {
				continue
			}
			for _, key := range []string{"playlist_id", "seed_asset_id"} {
				if value := source[key]; value != nil {
					if _, err := playbackUUID(value); err != nil {
						return err
					}
				}
			}
		}
	}
	if ids, ok := fields["exclude_asset_ids"].([]any); ok {
		for _, value := range ids {
			if _, err := playbackUUID(value); err != nil {
				return err
			}
		}
	}
	return nil
}

// Invalid inputs delegate with their original bytes to Python's detailed 422
// validation. In particular, never replace null defaults, remove unknown keys,
// deduplicate UUID arrays, round huge rule values or repair lossy Unicode.
func parseDiscoveryPreviewInput(raw []byte) (discoveryPreviewInput, error) {
	input := discoveryPreviewInput{RecentAssetIDs: []string{}}
	var fields map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
		return input, errors.New("invalid discovery preview body")
	}
	for key, value := range fields {
		var err error
		switch key {
		case "recipe":
			if err = discoveryRecipeUUIDs(value); err == nil {
				input.Recipe, err = normalizeMixRecipe(value)
			}
		case "seed":
			input.Seed, err = playbackUUID(value)
		case "recent_asset_ids":
			ids, ok := value.([]any)
			if !ok || len(ids) > 1000 {
				return input, errors.New("invalid discovery recent assets")
			}
			input.RecentAssetIDs = make([]string, len(ids))
			for i, value := range ids {
				if input.RecentAssetIDs[i], err = playbackUUID(value); err != nil {
					return input, err
				}
			}
		default:
			err = fmt.Errorf("unknown discovery preview field %s", key)
		}
		if err != nil {
			return input, err
		}
	}
	if input.Recipe == nil {
		return input, errors.New("missing discovery recipe")
	}
	if _, exists := fields["seed"]; !exists {
		seed, err := documentID()
		if err != nil {
			return input, err
		}
		input.Seed, err = playbackUUID(seed)
		if err != nil {
			return input, err
		}
	}
	return input, nil
}
