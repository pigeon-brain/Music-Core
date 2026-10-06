package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

type artistEvidenceFetch func(entity, id, query string) (map[string]any, error)

func artistWordQuery(field, value string) string {
	words := []string{}
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			words = append(words, word.String())
			word.Reset()
		}
	}
	for _, r := range norm.NFKC.String(value) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) {
			word.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	if len(words) > 3 {
		words = words[:3]
	}
	for i, w := range words {
		words[i] = artistLiteralQuery(field, w)
	}
	return strings.Join(words, " AND ")
}

// Lookup is explicit, public-host-only and shared with the artist-info limiter.
// Request count, wall time and retained response bytes bound the entire preview.
func (m *artistMetadataRuntime) evidenceFetch(ctx context.Context) artistEvidenceFetch {
	started, requests, size := time.Now(), 0, 0
	cache := map[[3]string]map[string]any{}
	return func(entity, id, query string) (map[string]any, error) {
		key := [3]string{entity, id, query}
		if v, ok := cache[key]; ok {
			return v, nil
		}
		if requests >= 40 || time.Since(started) > 95*time.Second {
			return nil, errors.New("artist lookup budget exceeded")
		}
		include := map[string]string{"release": "recordings+artist-credits+artist-rels", "recording": "artist-credits+artist-rels+work-rels", "artist": "aliases", "work": "artist-rels"}[entity]
		if include == "" {
			return nil, errors.New("invalid evidence entity")
		}
		path := entity
		params := url.Values{"fmt": {"json"}}
		if id != "" {
			if artistEvidenceMBID(id) != id {
				return nil, errors.New("invalid evidence ID")
			}
			path += "/" + id
			params.Set("inc", include)
		} else {
			if query == "" {
				return nil, errors.New("missing evidence query")
			}
			params.Set("query", query)
			params.Set("limit", "25")
		}
		requests++
		value, e := m.musicbrainz(ctx, path, params, 2*1024*1024)
		if e != nil {
			return nil, e
		}
		if id != "" && artistEvidenceMBID(value["id"]) != id {
			return nil, errors.New("evidence identity mismatch")
		}
		if query != "" {
			rows, ok := value[entity+"s"].([]any)
			n, valid := value["count"].(json.Number)
			count, err := n.Int64()
			if !ok || !valid || err != nil || count < int64(len(rows)) || count < 0 {
				return nil, errors.New("invalid evidence search")
			}
		}
		raw, e := json.Marshal(value)
		if e != nil {
			return nil, e
		}
		size += len(raw)
		if size > 8*1024*1024 {
			return nil, errors.New("artist lookup retained bytes exceeded")
		}
		cache[key] = value
		return value, nil
	}
}

func artistProposalsForAlbum(assets []any, fetch artistEvidenceFetch, hint string) ([]any, error) {
	proposals := map[string]map[string]any{}
	order := []string{}
	set := func(p map[string]any) {
		id := artistString(p["asset_id"])
		if proposals[id] == nil {
			order = append(order, id)
		}
		proposals[id] = p
	}
	accepted := func(result map[string]any) {
		for _, v := range artistArray(result["proposals"]) {
			p := artistMap(v)
			if p["accepted"] == true {
				set(p)
			}
		}
	}
	releases := map[string]bool{}
	for _, v := range assets {
		a := artistMap(v)
		ids := artistSourceIDs(artistMap(a["tags"]), artistMap(a["raw_tags"]))
		if id, ok := ids["release_id"].(string); ok {
			releases[id] = true
		}
	}
	if hint != "" {
		release, e := fetch("release", hint, "")
		if e != nil {
			return nil, e
		}
		accepted(artistSelectedRelease(assets, release))
	} else if len(releases) == 1 {
		for id := range releases {
			release, e := fetch("release", id, "")
			if e != nil {
				return nil, e
			}
			accepted(artistReleaseProposals(assets, release, true, false))
		}
	} else if len(releases) == 0 {
		titles := map[string]bool{}
		for _, v := range assets {
			titles[documentStrip(artistString(artistMap(artistMap(v)["tags"])["album"]))] = true
		}
		if len(titles) == 1 && !titles[""] {
			title := ""
			for t := range titles {
				title = t
			}
			title = strings.Map(func(r rune) rune {
				if unicode.Is(unicode.Cf, r) {
					return -1
				}
				return r
			}, title)
			search, e := fetch("release", "", artistLiteralQuery("release", title))
			if e != nil {
				return nil, e
			}
			if artistPositive(search["count"]) == 0 && artistWordQuery("release", title) != "" {
				search, e = fetch("release", "", artistWordQuery("release", title))
				if e != nil {
					return nil, e
				}
			}
			candidates := []any{}
			if artistPositive(search["count"]) <= 25 {
				for _, v := range artistArray(search["releases"]) {
					item := artistMap(v)
					id := artistEvidenceMBID(item["id"])
					if id != nil && artistComparisonKey(item["title"]) == artistComparisonKey(title) {
						release, err := fetch("release", id.(string), "")
						if err != nil {
							return nil, err
						}
						candidates = append(candidates, release)
					}
				}
			}
			if len(candidates) > 0 {
				wrapper := false
				for _, v := range assets {
					s := documentStrip(artistString(artistMap(artistMap(v)["tags"])["title"]))
					if s != "" && strings.ContainsRune("“\"‘'", []rune(s)[0]) {
						wrapper = true
					}
				}
				if wrapper {
					for _, v := range candidates {
						for _, medium := range artistArray(artistMap(v)["media"]) {
							for _, track := range artistArray(artistMap(medium)["tracks"]) {
								t := artistMap(track)
								credits, exists := t["artist-credit"]
								if !exists {
									credits = artistMap(t["recording"])["artist-credit"]
								}
								for _, c := range artistArray(credits) {
									artist := artistMap(artistMap(c)["artist"])
									id := artistEvidenceMBID(artist["id"])
									if id != nil {
										if value, err := fetch("artist", id.(string), ""); err == nil {
											aliases := value["aliases"]
											if aliases == nil {
												aliases = []any{}
											}
											artist["aliases"] = aliases
										}
									}
								}
							}
						}
					}
				}
				result := artistReleaseConsensus(assets, candidates, false)
				if result["accepted"] != true {
					result = artistReleaseConsensus(assets, candidates, true)
				}
				accepted(result)
			}
		}
	}
	if hint == "" {
		for _, v := range assets {
			a := artistMap(v)
			aid := artistString(a["id"])
			if proposals[aid] != nil {
				continue
			}
			tags, raw := artistMap(a["tags"]), artistMap(a["raw_tags"])
			id := artistSourceIDs(tags, raw)["recording_id"]
			var p map[string]any
			if id != nil {
				rec, e := fetch("recording", id.(string), "")
				if e != nil {
					return nil, e
				}
				p = artistRecordingProposal(tags, rec, raw)
			} else {
				title, ok := tags["title"].(string)
				if !ok || documentStrip(title) == "" {
					continue
				}
				query := artistLiteralQuery("recording", title)
				if _, ok := tags["duration"].(json.Number); ok {
					if seconds := artistPositive(tags["duration"]); seconds > 0 {
						margin := artistDurationMargin(seconds) * 1000
						low := int64(seconds*1000 - margin)
						if low < 1 {
							low = 1
						}
						query += fmt.Sprintf(" AND dur:[%d TO %d]", low, int64(seconds*1000+margin))
					}
				}
				result, e := fetch("recording", "", query)
				if e != nil || artistPositive(result["count"]) > 25 {
					continue
				}
				p = artistSelectRecording(tags, artistArray(result["recordings"]), raw)
			}
			if p["accepted"] == true {
				p["asset_id"] = aid
				set(p)
			}
		}
	}
	for _, aid := range order {
		p := proposals[aid]
		evidence := artistMap(p["evidence"])
		id := artistString(evidence["recording_id"])
		if id == "" {
			continue
		}
		recording, e := fetch("recording", id, "")
		if e != nil {
			continue
		}
		sources := []map[string]any{recording}
		urls := []any{}
		if rid := artistString(evidence["release_id"]); rid != "" {
			release, err := fetch("release", rid, "")
			if err != nil {
				return nil, err
			}
			sources = append(sources, release)
		} else if ids := artistArray(evidence["candidate_release_ids"]); len(ids) > 0 {
			editions := []map[string]any{}
			for _, rid := range ids {
				release, err := fetch("release", artistString(rid), "")
				if err != nil {
					return nil, err
				}
				editions = append(editions, release)
			}
			common := []any{}
			for _, r := range artistArray(editions[0]["relations"]) {
				present := true
				for _, edition := range editions[1:] {
					found := false
					for _, other := range artistArray(edition["relations"]) {
						if reflect.DeepEqual(r, other) {
							found = true
							break
						}
					}
					if !found {
						present = false
						break
					}
				}
				if present {
					common = append(common, r)
				}
			}
			sources = append(sources, map[string]any{"relations": common})
		}
		for _, v := range artistArray(recording["relations"]) {
			r := artistMap(v)
			wid := artistEvidenceMBID(artistMap(r["work"])["id"])
			if r["target-type"] == "work" && r["type"] == "performance" && wid != nil {
				if work, err := fetch("work", wid.(string), ""); err == nil {
					sources = append(sources, work)
					urls = append(urls, "https://musicbrainz.org/work/"+wid.(string))
				}
			}
		}
		seen := map[string]bool{}
		for _, source := range sources {
			for _, v := range artistArray(source["relations"]) {
				r := artistMap(v)
				role := artistString(r["type"])
				if r["target-type"] != "artist" || !(role == "composer" || role == "lyricist" || role == "remixer" || role == "conductor") {
					continue
				}
				if _, ok := r["artist"].(map[string]any); !ok {
					continue
				}
				credits, people, err := artistExternalCredit([]any{map[string]any{"artist": r["artist"]}}, role)
				if err != "" {
					continue
				}
				key := role + ":" + credits[0].(map[string]any)["musicbrainz_id"].(string)
				if seen[key] {
					continue
				}
				seen[key] = true
				p["credits"] = append(artistArray(p["credits"]), credits...)
				evidence["participants"] = append(artistArray(evidence["participants"]), people...)
			}
		}
		all := append(artistArray(evidence["source_urls"]), urls...)
		dedup := []any{}
		seenURL := map[string]bool{}
		for _, u := range all {
			s := artistString(u)
			if !seenURL[s] {
				dedup = append(dedup, u)
				seenURL[s] = true
			}
		}
		evidence["source_urls"] = dedup
	}
	rows := []any{}
	for _, aid := range order {
		rows = append(rows, proposals[aid])
	}
	return rows, nil
}

func artistDurationMargin(seconds float64) float64 {
	margin := seconds * .01
	if margin < 2 {
		return 2
	}
	if margin > 5 {
		return 5
	}
	return margin
}
