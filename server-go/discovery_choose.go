package main

import (
	"crypto/sha512"
	"encoding/json"
	"errors"
	"math"
	"math/bits"
	"sort"
	"unicode/utf8"
)

// These are the already-validated recipe fields used by core.discovery.choose.
// Reference ownership, rule filtering and candidate collection belong to its caller.
type discoveryChooseSource struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Weight int    `json:"weight"`
}

type discoveryChooseRecipe struct {
	Sources   []discoveryChooseSource `json:"sources"`
	Count     int                     `json:"count"`
	ArtistGap int                     `json:"artist_gap"`
	AlbumGap  int                     `json:"album_gap"`
}

func discoveryQuotas(sources []discoveryChooseSource, count int) ([]int, error) {
	if len(sources) < 1 || len(sources) > 16 || count < 1 || count > 500 {
		return nil, errors.New("invalid discovery allocation")
	}
	total := 0
	for _, source := range sources {
		if source.Weight < 1 || source.Weight > 1000 {
			return nil, errors.New("invalid discovery source weight")
		}
		total += source.Weight
	}
	result := make([]int, len(sources))
	fractions := make([]float64, len(sources))
	order := make([]int, len(sources))
	remaining := count
	for i, source := range sources {
		// Python divides the integer product using binary64, then floors it.
		exact := float64(count*source.Weight) / float64(total)
		result[i] = int(math.Floor(exact))
		fractions[i] = exact - float64(result[i])
		order[i] = i
		remaining -= result[i]
	}
	sort.SliceStable(order, func(i, j int) bool { return fractions[order[i]] > fractions[order[j]] })
	for _, index := range order[:remaining] {
		result[index]++
	}
	return result, nil
}

func discoveryArtistKeys(track map[string]any) (map[string]struct{}, error) {
	metadata, ok := track["metadata"].(map[string]any)
	if !ok {
		return nil, errors.New("invalid discovery track metadata")
	}
	keys := make(map[string]struct{})
	ids := metadata["artist_ids"]
	if strings, typed := ids.([]string); typed {
		values := make([]any, len(strings))
		for i, value := range strings {
			values[i] = value
		}
		ids = values
	}
	if tracksTruth(ids) {
		var values []any
		switch ids := ids.(type) {
		case []any:
			values = ids
		case map[string]any:
			for id := range ids {
				values = append(values, id)
			}
		case string:
			// Python iterates a string by code point, even for this legacy shape.
			if !utf8.ValidString(ids) {
				return nil, errors.New("invalid discovery artist Unicode")
			}
			for _, id := range ids {
				values = append(values, string(id))
			}
		default:
			return nil, errors.New("unsupported discovery artist IDs")
		}
		for _, value := range values {
			id, ok := value.(string)
			if !ok || !utf8.ValidString(id) {
				return nil, errors.New("invalid discovery artist ID")
			}
			keys["id:"+id] = struct{}{}
		}
		return keys, nil
	}
	value := metadata["artist"]
	if !tracksTruth(value) {
		return keys, nil
	}
	values, ok := value.([]any)
	if strings, typed := value.([]string); typed {
		values = make([]any, len(strings))
		for i, text := range strings {
			values[i] = text
		}
	} else if !ok {
		values = []any{value}
	}
	for _, value := range values {
		if !tracksTruth(value) {
			continue
		}
		var text string
		switch value := value.(type) {
		case string:
			text = value
		case bool:
			text = "True" // False was discarded by Python truth testing above.
		case json.Number, int, int64, float64:
			var err error
			text, err = playbackCompactJSON(value)
			if err != nil {
				return nil, errors.New("unsupported discovery artist number")
			}
		default:
			// Python str(dict) depends on its original insertion order. Do not
			// silently invent a different key for non-catalog container values.
			return nil, errors.New("unsupported discovery artist label")
		}
		if !utf8.ValidString(text) {
			return nil, errors.New("invalid discovery artist Unicode")
		}
		keys[normalized(text)] = struct{}{}
	}
	return keys, nil
}

func chooseDiscovery(recipe discoveryChooseRecipe, pools [][]map[string]any, seed string,
	history []map[string]any, excludedRecordings []string, sourceTargets []int) (map[string]any, error) {
	targets, err := discoveryQuotas(recipe.Sources, recipe.Count)
	if err != nil {
		return nil, err
	}
	if len(pools) != len(recipe.Sources) || recipe.ArtistGap < 0 || recipe.ArtistGap > 100 || recipe.AlbumGap < 0 || recipe.AlbumGap > 100 {
		return nil, errors.New("invalid discovery pools or diversity windows")
	}
	if sourceTargets != nil {
		if len(sourceTargets) != len(recipe.Sources) {
			return nil, errors.New("invalid discovery source targets")
		}
		total := 0
		for _, target := range sourceTargets {
			if target < 0 || target > recipe.Count {
				return nil, errors.New("invalid discovery source targets")
			}
			total += target
		}
		if total != recipe.Count {
			return nil, errors.New("invalid discovery source targets")
		}
		targets = sourceTargets
	}
	rng, err := newDiscoveryRandom(seed)
	if err != nil {
		return nil, err
	}
	queues := make([][]map[string]any, len(pools))
	for i, pool := range pools {
		kind := recipe.Sources[i].Kind
		if kind != "library" && kind != "playlist" && kind != "sonic" {
			return nil, errors.New("invalid discovery source kind")
		}
		queues[i] = append([]map[string]any(nil), pool...)
		if kind != "sonic" {
			for at := len(pool) - 1; at > 0; at-- {
				other := rng.below(at + 1)
				queues[i][at], queues[i][other] = queues[i][other], queues[i][at]
			}
		}
	}
	used := make(map[string]bool, len(excludedRecordings)+recipe.Count)
	for _, recording := range excludedRecordings {
		used[recording] = true
	}
	artistCache := make(map[string]map[string]struct{})
	keys := func(track map[string]any) (map[string]struct{}, error) {
		id, ok := track["id"].(string)
		if !ok {
			return nil, errors.New("invalid discovery asset ID")
		}
		if cached, exists := artistCache[id]; exists {
			return cached, nil
		}
		result, err := discoveryArtistKeys(track)
		if err == nil {
			artistCache[id] = result
		}
		return result, err
	}
	artistWindow := make([]map[string]struct{}, 0, recipe.ArtistGap+1)
	albumWindow := make([]string, 0, recipe.AlbumGap+1)
	blockedArtists, blockedAlbums := make(map[string]int), make(map[string]int)
	album := func(track map[string]any) (string, error) {
		value := track["release_id"]
		if value == nil {
			return "", nil
		}
		id, ok := value.(string)
		if !ok {
			return "", errors.New("invalid discovery release ID")
		}
		return id, nil
	}
	remember := func(track map[string]any) error {
		if recipe.ArtistGap > 0 {
			artists, err := keys(track)
			if err != nil {
				return err
			}
			artistWindow = append(artistWindow, artists)
			for key := range artists {
				blockedArtists[key]++
			}
			if len(artistWindow) > recipe.ArtistGap {
				for key := range artistWindow[0] {
					blockedArtists[key]--
				}
				artistWindow = artistWindow[1:]
			}
		}
		if recipe.AlbumGap > 0 {
			id, err := album(track)
			if err != nil {
				return err
			}
			albumWindow = append(albumWindow, id)
			blockedAlbums[id]++
			if len(albumWindow) > recipe.AlbumGap {
				blockedAlbums[albumWindow[0]]--
				albumWindow = albumWindow[1:]
			}
		}
		return nil
	}
	if size := max(recipe.ArtistGap, recipe.AlbumGap); size > 0 {
		for _, track := range history[max(0, len(history)-size):] {
			if err := remember(track); err != nil {
				return nil, err
			}
		}
	}
	allowed := func(candidate map[string]any) (bool, error) {
		track, ok := candidate["track"].(map[string]any)
		if !ok {
			return false, errors.New("invalid discovery candidate")
		}
		recording, ok := track["recording_id"].(string)
		if !ok {
			return false, errors.New("invalid discovery recording ID")
		}
		if used[recording] {
			return false, nil
		}
		if recipe.ArtistGap > 0 {
			artists, err := keys(track)
			if err != nil {
				return false, err
			}
			for key := range artists {
				if blockedArtists[key] > 0 {
					return false, nil
				}
			}
		}
		if recipe.AlbumGap > 0 {
			id, err := album(track)
			if err != nil {
				return false, err
			}
			if id != "" && blockedAlbums[id] > 0 {
				return false, nil
			}
		}
		return true, nil
	}
	selected := make([]map[string]any, 0, recipe.Count)
	counts := make([]int, len(pools))
	for len(selected) < recipe.Count {
		priorities := make([]int, len(pools))
		priority := func(i int) float64 {
			if targets[i] == 0 {
				return 2
			}
			return float64(counts[i]) / float64(targets[i])
		}
		for i := range priorities {
			priorities[i] = i
		}
		sort.SliceStable(priorities, func(i, j int) bool { return priority(priorities[i]) < priority(priorities[j]) })
		picked := false
		for _, i := range priorities {
			if counts[i] >= targets[i] {
				continue
			}
			for at, candidate := range queues[i] {
				ok, err := allowed(candidate)
				if err != nil {
					return nil, err
				}
				if !ok {
					continue
				}
				queues[i] = append(queues[i][:at], queues[i][at+1:]...)
				item := make(map[string]any, len(candidate)+2)
				for key, value := range candidate {
					item[key] = value
				}
				item["source_index"], item["reason"] = i, recipe.Sources[i].Name
				selected = append(selected, item)
				track := candidate["track"].(map[string]any)
				used[track["recording_id"].(string)] = true
				if err := remember(track); err != nil {
					return nil, err
				}
				counts[i]++
				picked = true
				break
			}
			if picked {
				break
			}
		}
		if !picked {
			break
		}
	}
	sources := make([]map[string]any, len(pools))
	for i, source := range recipe.Sources {
		sources[i] = map[string]any{"name": source.Name, "weight": source.Weight, "requested": targets[i], "selected": counts[i], "candidates": len(pools[i])}
	}
	return map[string]any{"items": selected, "requested": recipe.Count, "selected": len(selected), "shortfall": recipe.Count - len(selected), "sources": sources}, nil
}

// A local MT19937 implements only the deterministic string-seed and bounded
// integer operations needed by Python Random(str(seed)).shuffle. No global
// generator, entropy source, security token generation or external code is used.
// Algorithm/behavior references (independently implemented, not copied):
// https://github.com/python/cpython/blob/v3.14.0/Lib/random.py (PSF-2.0)
// https://github.com/python/cpython/blob/v3.14.0/Modules/_randommodule.c
// (MT19937 algorithm; Matsumoto/Nishimura BSD notice in that file).
type discoveryRandom struct {
	words [624]uint32
	next  int
}

func newDiscoveryRandom(seed string) (*discoveryRandom, error) {
	if !utf8.ValidString(seed) {
		return nil, errors.New("invalid discovery seed Unicode")
	}
	digest := sha512.Sum512([]byte(seed))
	material := append([]byte(seed), digest[:]...)
	// int.from_bytes removes leading zero bytes before C splits into uint32s.
	for len(material) > 1 && material[0] == 0 {
		material = material[1:]
	}
	key := make([]uint32, (len(material)+3)/4)
	for i := 0; i < len(material); i++ {
		key[i/4] |= uint32(material[len(material)-1-i]) << (8 * (i % 4))
	}
	rng := &discoveryRandom{next: 624}
	rng.words[0] = 19650218
	for i := 1; i < len(rng.words); i++ {
		previous := rng.words[i-1]
		rng.words[i] = 1812433253*(previous^(previous>>30)) + uint32(i)
	}
	position := 1
	advance := func() {
		position++
		if position == len(rng.words) {
			rng.words[0] = rng.words[len(rng.words)-1]
			position = 1
		}
	}
	for step := 0; step < max(len(rng.words), len(key)); step++ {
		previous := rng.words[position-1]
		keyIndex := step % len(key)
		rng.words[position] = (rng.words[position] ^ ((previous ^ (previous >> 30)) * 1664525)) + key[keyIndex] + uint32(keyIndex)
		advance()
	}
	for step := 0; step < len(rng.words)-1; step++ {
		previous := rng.words[position-1]
		rng.words[position] = (rng.words[position] ^ ((previous ^ (previous >> 30)) * 1566083941)) - uint32(position)
		advance()
	}
	rng.words[0] = 0x80000000
	return rng, nil
}

func (rng *discoveryRandom) word() uint32 {
	if rng.next == len(rng.words) {
		for i := range rng.words {
			joined := (rng.words[i] & 0x80000000) | (rng.words[(i+1)%len(rng.words)] & 0x7fffffff)
			value := rng.words[(i+397)%len(rng.words)] ^ (joined >> 1)
			if joined&1 != 0 {
				value ^= 0x9908b0df
			}
			rng.words[i] = value
		}
		rng.next = 0
	}
	value := rng.words[rng.next]
	rng.next++
	value ^= value >> 11
	value ^= (value << 7) & 0x9d2c5680
	value ^= (value << 15) & 0xefc60000
	return value ^ (value >> 18)
}

func (rng *discoveryRandom) randbits(count int) uint64 {
	if count == 0 {
		return 0
	}
	if count <= 32 {
		return uint64(rng.word() >> (32 - count))
	}
	lower := uint64(rng.word())
	return lower | uint64(rng.word()>>(64-count))<<32
}

func (rng *discoveryRandom) below(limit int) int {
	count := bits.Len(uint(limit))
	for {
		value := rng.randbits(count)
		if value < uint64(limit) {
			return int(value)
		}
	}
}
