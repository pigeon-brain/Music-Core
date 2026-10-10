package main

import (
	"sort"
	"strings"
)

// Optional fallback for song-based AutoDJ. No acoustic score is invented and
// unrelated library tracks are never used to fill a shortfall. The caller owns
// permissions, availability, rules, history and diversity filtering.
func discoveryMetadataAffinity(seedPool, library []map[string]any, seed string) ([]map[string]any, error) {
	if len(seedPool) != 1 {
		return nil, nil
	}
	track := seedPool[0]["track"].(map[string]any)
	artists, err := discoveryArtistKeys(track)
	if err != nil {
		return nil, err
	}
	genres := discoveryGenreKeys(track["metadata"].(map[string]any)["genre"])
	type ranked struct {
		candidate map[string]any
		score     int
	}
	rows := []ranked{}
	for _, candidate := range library {
		other := candidate["track"].(map[string]any)
		otherArtists, err := discoveryArtistKeys(other)
		if err != nil {
			return nil, err
		}
		score := 0
		for key := range artists {
			if _, ok := otherArtists[key]; ok {
				score = 2
				break
			}
		}
		otherGenres := discoveryGenreKeys(other["metadata"].(map[string]any)["genre"])
		for key := range genres {
			if otherGenres[key] {
				score++
				break
			}
		}
		if score > 0 {
			rows = append(rows, ranked{candidate, score})
		}
	}
	// Equal-affinity results vary with the existing Preview/AutoDJ seed while
	// stronger matches stay ahead. Sonic pools are otherwise not shuffled.
	rng, err := newDiscoveryRandom(seed)
	if err != nil {
		return nil, err
	}
	for at := len(rows) - 1; at > 0; at-- {
		other := rng.below(at + 1)
		rows[at], rows[other] = rows[other], rows[at]
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].score > rows[j].score })
	pool := make([]map[string]any, len(rows))
	for i, row := range rows {
		pool[i] = row.candidate
	}
	return pool, nil
}

func discoveryGenreKeys(value any) map[string]bool {
	keys := map[string]bool{}
	add := func(value any) {
		if text, ok := value.(string); ok {
			if key := strings.TrimSpace(normalized(text)); key != "" {
				keys[key] = true
			}
		}
	}
	switch value := value.(type) {
	case []any:
		for _, item := range value {
			add(item)
		}
	case []string:
		for _, item := range value {
			add(item)
		}
	default:
		add(value)
	}
	return keys
}
