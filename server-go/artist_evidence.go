package main

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Comparison only. Credited/canonical names remain unchanged in stored output.
func artistComparisonKey(value any) string {
	text, ok := value.(string)
	if !ok {
		return ""
	}
	text = norm.NFKD.String(cases.Fold().String(norm.NFKC.String(text)))
	var out strings.Builder
	latin := false
	for _, r := range text {
		if unicode.Is(unicode.Mn, r) {
			if !latin {
				out.WriteRune(r)
			}
			continue
		}
		latin = unicode.Is(unicode.Latin, r)
		if !unicode.IsSpace(r) && !unicode.IsPunct(r) && !unicode.Is(unicode.Cf, r) {
			out.WriteRune(r)
		}
	}
	return out.String()
}
func artistEvidenceMBID(value any) any {
	s, ok := value.(string)
	if !ok {
		return nil
	}
	id, e := tracksUUID(documentStrip(s))
	if e != nil {
		return nil
	}
	return id
}
func artistSourceIDs(tags, raw map[string]any) map[string]any {
	result := map[string]any{"recording_id": nil, "release_id": nil, "release_track_id": nil, "issues": []any{}}
	for _, spec := range []struct {
		field string
		keys  []string
	}{{"recording_id", []string{"musicbrainz_recording_id", "musicbrainz_trackid", "TXXX:MusicBrainz Track Id", "----:com.apple.iTunes:MusicBrainz Track Id"}}, {"release_id", []string{"musicbrainz_release_id", "musicbrainz_albumid", "TXXX:MusicBrainz Album Id", "----:com.apple.iTunes:MusicBrainz Album Id"}}, {"release_track_id", []string{"musicbrainz_release_track_id", "musicbrainz_releasetrackid", "TXXX:MusicBrainz Release Track Id", "----:com.apple.iTunes:MusicBrainz Release Track Id"}}} {
		keys := map[string]bool{}
		for _, k := range spec.keys {
			keys[artistComparisonKey(k)] = true
		}
		ids := map[any]bool{}
		for _, source := range []map[string]any{tags, raw} {
			for k, v := range source {
				if !keys[artistComparisonKey(k)] {
					continue
				}
				a, ok := v.([]any)
				if !ok {
					a = []any{v}
				}
				for _, item := range a {
					if item != nil && item != "" {
						ids[artistEvidenceMBID(item)] = true
					}
				}
			}
		}
		if ids[nil] || len(ids) > 1 {
			result["issues"] = append(result["issues"].([]any), spec.field+":invalid_or_conflicting")
		} else {
			for id := range ids {
				result[spec.field] = id
			}
		}
	}
	return result
}
func artistPositive(value any) float64 {
	if value == nil {
		return 0
	}
	if _, ok := value.(bool); ok {
		return 0
	}
	n, e := strconv.ParseFloat(artistString(value), 64)
	if e != nil || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
		return 0
	}
	return n
}
func artistDurationMatches(seconds, ms any) bool {
	a, b := artistPositive(seconds), artistPositive(ms)
	return a > 0 && b > 0 && math.Abs(a-b/1000) <= math.Max(2, math.Min(5, a*.01))
}
func artistEvidencePosition(v any) any {
	s := strings.SplitN(artistString(v), "/", 2)[0]
	n := artistPositive(s)
	if n == 0 || math.Trunc(n) != n || n > float64(1<<53) {
		return nil
	}
	return int64(n)
}
func artistRejected(reason string, extra ...map[string]any) map[string]any {
	v := map[string]any{"accepted": false, "confidence": "none", "reason": reason, "credits": []any{}, "evidence": map[string]any{}}
	for _, m := range extra {
		for k, x := range m {
			v[k] = x
		}
	}
	return v
}
func artistReleaseRejected(reason string) map[string]any {
	return artistRejected(reason, map[string]any{"matches": []any{}, "proposals": []any{}})
}
func artistExternalCredit(value any, role string) ([]any, []any, string) {
	roles := map[string]bool{"primary": true, "featured": true, "album": true, "composer": true, "lyricist": true, "remixer": true, "conductor": true}
	if !roles[role] {
		return []any{}, []any{}, "invalid_role"
	}
	array, ok := value.([]any)
	if !ok || len(array) == 0 {
		return []any{}, []any{}, "missing_artist_credit"
	}
	credits, people := []any{}, []any{}
	seen := map[any]bool{}
	for _, v := range array {
		item, ok := v.(map[string]any)
		if !ok {
			return []any{}, []any{}, "invalid_artist_credit"
		}
		artist, ok := item["artist"].(map[string]any)
		if !ok {
			return []any{}, []any{}, "invalid_artist_credit"
		}
		ident := artistEvidenceMBID(artist["id"])
		name := item["name"]
		if name == nil {
			name = artist["name"]
		}
		s, ok := name.(string)
		if ident == nil || !ok || documentStrip(s) == "" || seen[ident] {
			return []any{}, []any{}, "invalid_or_duplicate_artist_credit"
		}
		join := any("")
		if v, exists := item["joinphrase"]; exists {
			join = v
		}
		if _, ok = join.(string); !ok {
			return []any{}, []any{}, "invalid_artist_credit"
		}
		seen[ident] = true
		credits = append(credits, map[string]any{"name": documentStrip(s), "role": role, "position": len(credits), "musicbrainz_id": ident, "source": "musicbrainz"})
		aliases := []any{}
		for _, v := range artistArray(artist["aliases"]) {
			a, ok := v.(map[string]any)
			if !ok {
				continue
			}
			name, ok := a["name"].(string)
			if !ok || documentStrip(name) == "" {
				continue
			}
			primary := any(false)
			if v, exists := a["primary"]; exists {
				primary = v
			}
			aliases = append(aliases, map[string]any{"name": name, "locale": a["locale"], "type": a["type"], "primary": primary})
		}
		var canonical any
		if c, ok := artist["name"].(string); ok {
			canonical = c
		}
		people = append(people, map[string]any{"musicbrainz_id": ident, "credited_name": documentStrip(s), "canonical_name": canonical, "aliases": aliases, "joinphrase": join, "role": role, "source_url": "https://musicbrainz.org/artist/" + ident.(string)})
	}
	return credits, people, ""
}

var artistTitleWrapper = regexp.MustCompile(`(?is)^` + scanArtistWhitespace + `*[“"‘'](.+?)[”"’']` + scanArtistWhitespace + `+by` + scanArtistWhitespace + `+(.+?)` + scanArtistWhitespace + `*$`)

func artistTitleIdentity(local, external, credit any) bool {
	title := artistComparisonKey(external)
	if title == "" {
		return false
	}
	if artistComparisonKey(local) == title {
		return true
	}
	s, ok := local.(string)
	if !ok {
		return false
	}
	wrapper := artistTitleWrapper.FindStringSubmatch(s)
	if len(wrapper) != 3 {
		return false
	}
	_, people, e := artistExternalCredit(credit, "primary")
	if e != "" {
		return false
	}
	display, canonical := "", ""
	keys := map[string]bool{}
	for _, v := range people {
		p := v.(map[string]any)
		display += p["credited_name"].(string) + p["joinphrase"].(string)
		n := p["canonical_name"]
		if !tracksTruth(n) {
			n = p["credited_name"]
		}
		canonical += n.(string) + p["joinphrase"].(string)
	}
	keys[artistComparisonKey(display)] = true
	keys[artistComparisonKey(canonical)] = true
	if len(people) == 1 {
		for _, v := range people[0].(map[string]any)["aliases"].([]any) {
			key := artistComparisonKey(v.(map[string]any)["name"])
			if key != "" {
				keys[key] = true
			}
		}
	}
	left, right := artistComparisonKey(wrapper[1]), artistComparisonKey(wrapper[2])
	return left == title && right != "" && keys[right] || right == title && left != "" && keys[left]
}
func artistRecordingProposal(tags map[string]any, recording map[string]any, raw map[string]any) map[string]any {
	if tags == nil {
		return artistRejected("invalid_local_tags")
	}
	ids := artistSourceIDs(tags, raw)
	if len(ids["issues"].([]any)) > 0 {
		return artistRejected("conflicting_source_ids")
	}
	id := artistEvidenceMBID(recording["id"])
	if id == nil {
		return artistRejected("missing_recording_id")
	}
	if ids["recording_id"] == nil {
		return artistRejected("missing_tag_recording_id")
	}
	if ids["recording_id"] != id {
		return artistRejected("recording_id_mismatch")
	}
	if !artistTitleIdentity(tags["title"], recording["title"], recording["artist-credit"]) {
		return artistRejected("recording_title_mismatch")
	}
	if !artistDurationMatches(tags["duration"], recording["length"]) {
		return artistRejected("recording_duration_mismatch")
	}
	credits, people, e := artistExternalCredit(recording["artist-credit"], "primary")
	if e != "" {
		return artistRejected(e)
	}
	return artistAcceptedRecording(id, recording, credits, people, "confirmed_recording_id")
}
func artistAcceptedRecording(id any, recording map[string]any, credits, people []any, confidence string) map[string]any {
	return map[string]any{"accepted": true, "confidence": confidence, "reason": nil, "credits": credits, "evidence": map[string]any{"recording_id": id, "release_id": nil, "release_track_id": nil, "source_urls": []any{"https://musicbrainz.org/recording/" + id.(string)}, "participants": people, "credit_scope": "recording", "title": recording["title"], "duration_ms": recording["length"]}}
}

type artistReleaseTrack struct {
	track              map[string]any
	title              any
	key, recording, id string
	disc, position     any
	duration           any
}

func artistReleaseTracks(release map[string]any) ([]artistReleaseTrack, string) {
	media, ok := release["media"].([]any)
	if !ok || len(media) == 0 {
		return nil, "missing_release_tracks"
	}
	out := []artistReleaseTrack{}
	ids := map[any]bool{}
	discs := map[any]bool{}
	for _, v := range media {
		m, ok := v.(map[string]any)
		if !ok || artistEvidencePosition(m["position"]) == nil {
			return nil, "invalid_release_media"
		}
		disc := artistEvidencePosition(m["position"])
		if discs[disc] {
			return nil, "duplicate_release_media"
		}
		discs[disc] = true
		tracks, ok := m["tracks"].([]any)
		if !ok {
			return nil, "missing_release_tracks"
		}
		if m["track-count"] != nil && artistEvidencePosition(m["track-count"]) != int64(len(tracks)) {
			return nil, "incomplete_release_media"
		}
		positions := map[any]bool{}
		for _, v := range tracks {
			t, ok := v.(map[string]any)
			if !ok {
				return nil, "invalid_release_track"
			}
			recording, ok := t["recording"].(map[string]any)
			if !ok {
				return nil, "invalid_release_track"
			}
			id, rid, position := artistEvidenceMBID(t["id"]), artistEvidenceMBID(recording["id"]), artistEvidencePosition(t["position"])
			title := t["title"]
			if !tracksTruth(title) {
				title = recording["title"]
			}
			key := artistComparisonKey(title)
			if id == nil || rid == nil || position == nil || key == "" {
				return nil, "incomplete_release_track"
			}
			if ids[id] || positions[position] {
				return nil, "duplicate_release_track"
			}
			ids[id], positions[position] = true, true
			duration := t["length"]
			if !tracksTruth(duration) {
				duration = recording["length"]
			}
			out = append(out, artistReleaseTrack{t, title, key, rid.(string), id.(string), disc, position, duration})
		}
	}
	if len(out) == 0 {
		return nil, "missing_release_tracks"
	}
	return out, ""
}
func artistTrackCredit(t artistReleaseTrack) (any, bool) {
	v, ok := t.track["artist-credit"]
	if ok {
		return v, true
	}
	return artistMap(t.track["recording"])["artist-credit"], false
}
func artistMatchReleaseTrack(tags, raw map[string]any, tracks []artistReleaseTrack, rid string, unordered bool) (*artistReleaseTrack, string) {
	ids := artistSourceIDs(tags, raw)
	if len(ids["issues"].([]any)) > 0 {
		return nil, "conflicting_source_ids"
	}
	if ids["release_id"] != nil && ids["release_id"] != rid {
		return nil, "release_id_mismatch"
	}
	if artistComparisonKey(tags["title"]) == "" {
		return nil, "missing_track_title"
	}
	matched := []artistReleaseTrack{}
	for _, t := range tracks {
		credit, _ := artistTrackCredit(t)
		if !artistTitleIdentity(tags["title"], t.title, credit) {
			continue
		}
		if ids["release_track_id"] != nil && ids["release_track_id"] != t.id || ids["recording_id"] != nil && ids["recording_id"] != t.recording {
			continue
		}
		if !unordered {
			disc, position := artistEvidencePosition(tags["disc_number"]), artistEvidencePosition(tags["track_number"])
			if disc != nil && disc != t.disc || position != nil && position != t.position {
				continue
			}
		}
		matched = append(matched, t)
	}
	if len(matched) == 0 {
		return nil, "track_identity_mismatch"
	}
	timed := []artistReleaseTrack{}
	for _, t := range matched {
		if artistDurationMatches(tags["duration"], t.duration) {
			timed = append(timed, t)
		}
	}
	if len(timed) == 0 {
		return nil, "track_duration_mismatch"
	}
	if len(timed) != 1 {
		return nil, "ambiguous_track"
	}
	return &timed[0], ""
}

type artistEvidenceMatch struct {
	asset map[string]any
	track artistReleaseTrack
}

func artistReleaseProposals(assets []any, release map[string]any, explicit, unordered bool) map[string]any {
	rid := artistEvidenceMBID(release["id"])
	if len(assets) == 0 || rid == nil {
		return artistReleaseRejected("missing_release_id")
	}
	seen := map[string]bool{}
	anchored, allAnchored := false, true
	for _, v := range assets {
		a, ok := v.(map[string]any)
		if !ok {
			return artistReleaseRejected("invalid_local_assets")
		}
		tags, ok := a["tags"].(map[string]any)
		if !ok || !tracksTruth(a["id"]) {
			return artistReleaseRejected("invalid_local_assets")
		}
		id := artistString(a["id"])
		if seen[id] {
			return artistReleaseRejected("duplicate_local_assets")
		}
		seen[id] = true
		ids := artistSourceIDs(tags, artistMap(a["raw_tags"]))
		if len(ids["issues"].([]any)) > 0 || ids["release_id"] != nil && ids["release_id"] != rid {
			return artistReleaseRejected("conflicting_source_ids")
		}
		anchored = anchored || ids["release_id"] == rid
		allAnchored = allAnchored && ids["release_id"] == rid
	}
	if explicit && !anchored {
		return artistReleaseRejected("missing_tag_release_id")
	}
	title := artistComparisonKey(release["title"])
	for _, v := range assets {
		if title == "" || artistComparisonKey(v.(map[string]any)["tags"].(map[string]any)["album"]) != title {
			return artistReleaseRejected("release_title_mismatch")
		}
	}
	tracks, e := artistReleaseTracks(release)
	if e != "" {
		return artistReleaseRejected(e)
	}
	matched := []artistEvidenceMatch{}
	proposals := []any{}
	used := map[string]bool{}
	counts := map[string]int{}
	unique := map[string]bool{}
	for _, t := range tracks {
		counts[t.key]++
	}
	for _, v := range assets {
		a := v.(map[string]any)
		t, reason := artistMatchReleaseTrack(a["tags"].(map[string]any), artistMap(a["raw_tags"]), tracks, rid.(string), unordered)
		if t == nil {
			p := artistRejected(reason)
			p["asset_id"] = artistString(a["id"])
			proposals = append(proposals, p)
			continue
		}
		if used[t.id] {
			return artistReleaseRejected("duplicate_local_track_match")
		}
		used[t.id] = true
		matched = append(matched, artistEvidenceMatch{a, *t})
		if counts[t.key] == 1 {
			unique[t.key] = true
		}
	}
	small := explicit && !unordered && len(assets) <= 2 && len(matched) == len(assets) && allAnchored
	if len(unique) < 3 && !small || float64(len(matched)) <= float64(len(assets))/2 {
		return artistReleaseRejected("insufficient_release_context")
	}
	album, albumPeople, e := artistExternalCredit(release["artist-credit"], "album")
	if e != "" {
		return artistReleaseRejected(e)
	}
	confidence := "matched_release_context"
	if anchored {
		confidence = "confirmed_release_id"
	}
	matches := []any{}
	order := "ordered"
	if unordered {
		order = "unordered"
	}
	for _, m := range matched {
		t := m.track
		credit, scoped := artistTrackCredit(t)
		credits, people, e := artistExternalCredit(credit, "primary")
		if e != "" {
			p := artistRejected(e)
			p["asset_id"] = artistString(m.asset["id"])
			proposals = append(proposals, p)
			continue
		}
		scope := "recording"
		if scoped {
			scope = "release_track"
		}
		tags := m.asset["tags"].(map[string]any)
		evidence := map[string]any{"recording_id": t.recording, "release_id": rid, "release_track_id": t.id, "source_urls": []any{"https://musicbrainz.org/release/" + rid.(string), "https://musicbrainz.org/recording/" + t.recording}, "participants": append(people, albumPeople...), "credit_scope": scope, "title": t.title, "duration_ms": t.duration, "disc_number": t.disc, "track_number": t.position, "local_disc_number": artistEvidencePosition(tags["disc_number"]), "local_track_number": artistEvidencePosition(tags["track_number"]), "matching_order": order, "matched_track_count": len(matched), "unique_title_count": len(unique), "local_track_count": len(assets), "release_track_count": len(tracks)}
		proposals = append(proposals, map[string]any{"asset_id": artistString(m.asset["id"]), "accepted": true, "confidence": confidence, "reason": nil, "credits": append(credits, album...), "evidence": evidence})
	}
	for _, m := range matched {
		matches = append(matches, map[string]any{"asset_id": artistString(m.asset["id"]), "release_track_id": m.track.id})
	}
	return map[string]any{"accepted": true, "confidence": confidence, "reason": nil, "credits": []any{}, "evidence": map[string]any{"release_id": rid, "source_urls": []any{"https://musicbrainz.org/release/" + rid.(string)}, "matching_order": order}, "matches": matches, "proposals": proposals}
}
func artistCreditKey(credits []any, display bool) string {
	values := []any{}
	for _, v := range credits {
		c := v.(map[string]any)
		row := []any{c["role"], c["musicbrainz_id"]}
		if display {
			row = append(row, c["name"])
		}
		values = append(values, row)
	}
	s, _ := scanArtistHash(values)
	return s
}
func artistMergeParticipants(groups [][]any) []any {
	out := []any{}
	indexes := map[string]int{}
	for _, group := range groups {
		for _, v := range group {
			p := v.(map[string]any)
			key, _ := scanArtistHash([]any{p["role"], p["musicbrainz_id"], p["credited_name"]})
			i, ok := indexes[key]
			if !ok {
				indexes[key] = len(out)
				out = append(out, scanArtistCopy(p))
				continue
			}
			saved := out[i].(map[string]any)
			for _, alias := range p["aliases"].([]any) {
				hash, _ := scanArtistHash(alias)
				found := false
				for _, prior := range saved["aliases"].([]any) {
					previous, _ := scanArtistHash(prior)
					if previous == hash {
						found = true
						break
					}
				}
				if !found {
					saved["aliases"] = append(saved["aliases"].([]any), scanArtistCopy(alias))
				}
			}
		}
	}
	return out
}
func artistSelectRecording(tags map[string]any, recordings []any, raw map[string]any) map[string]any {
	if tags == nil {
		return artistRejected("invalid_local_tags")
	}
	ids := artistSourceIDs(tags, raw)
	if len(ids["issues"].([]any)) > 0 {
		return artistRejected("conflicting_source_ids")
	}
	if ids["release_track_id"] != nil && ids["recording_id"] == nil {
		return artistRejected("release_track_identity_unverified")
	}
	plausible := []map[string]any{}
	unique := map[any]bool{}
	for _, v := range recordings {
		r, ok := v.(map[string]any)
		if !ok {
			continue
		}
		id := artistEvidenceMBID(r["id"])
		if ids["recording_id"] != nil && ids["recording_id"] != id {
			continue
		}
		if !artistTitleIdentity(tags["title"], r["title"], r["artist-credit"]) {
			continue
		}
		if id == nil || artistPositive(r["length"]) == 0 {
			return artistRejected("incomplete_recording_context")
		}
		if artistDurationMatches(tags["duration"], r["length"]) {
			plausible = append(plausible, r)
			unique[id] = true
		}
	}
	if len(plausible) == 0 {
		return artistRejected("no_confirmed_recording")
	}
	if len(unique) != 1 {
		return artistRejected("ambiguous_recording")
	}
	var credits []any
	groups := [][]any{}
	key := ""
	for i, r := range plausible {
		c, p, e := artistExternalCredit(r["artist-credit"], "primary")
		if e != "" {
			return artistRejected("invalid_artist_credit")
		}
		next := artistCreditKey(c, true)
		if i == 0 {
			key = next
			credits = c
		} else if next != key {
			return artistRejected("conflicting_recording_credit")
		}
		groups = append(groups, p)
	}
	return artistAcceptedRecording(artistEvidenceMBID(plausible[0]["id"]), plausible[0], credits, artistMergeParticipants(groups), "matched_recording_context")
}
func artistCreditsRole(credits []any, role string) []any {
	out := []any{}
	for _, v := range credits {
		if v.(map[string]any)["role"] == role {
			out = append(out, v)
		}
	}
	return out
}
func artistSortedSet(values map[string]bool) []any {
	keys := []string{}
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := []any{}
	for _, k := range keys {
		out = append(out, k)
	}
	return out
}

func artistSelectRelease(assets, releases []any, unordered bool) map[string]any {
	candidates, accepted := []any{}, []map[string]any{}
	for _, v := range releases {
		result := artistReleaseProposals(assets, artistMap(v), false, unordered)
		candidates = append(candidates, result)
		if result["accepted"] == true {
			accepted = append(accepted, result)
		}
	}
	if len(accepted) != 1 {
		reason := "no_confirmed_release"
		if len(accepted) > 0 {
			reason = "ambiguous_release"
		}
		r := artistReleaseRejected(reason)
		r["candidate_results"] = candidates
		return r
	}
	return accepted[0]
}
func artistReleaseConsensus(assets, releases []any, unordered bool) map[string]any {
	type edition struct {
		release, result map[string]any
		byID            map[string]map[string]any
	}
	accepted := []edition{}
	for _, v := range releases {
		release := artistMap(v)
		r := artistReleaseProposals(assets, release, false, unordered)
		if r["accepted"] != true {
			continue
		}
		byID := map[string]map[string]any{}
		for _, p := range r["proposals"].([]any) {
			m := p.(map[string]any)
			byID[m["asset_id"].(string)] = m
		}
		accepted = append(accepted, edition{release, r, byID})
	}
	if len(accepted) == 0 {
		return artistReleaseRejected("no_confirmed_release")
	}
	if len(accepted) == 1 {
		return accepted[0].result
	}
	proposals, matches := []any{}, []any{}
	order := "ordered"
	if unordered {
		order = "unordered"
	}
	for _, v := range assets {
		a := v.(map[string]any)
		id := artistString(a["id"])
		editions := []map[string]any{}
		primary := [][]any{}
		incomplete := false
		for _, ed := range accepted {
			p := ed.byID[id]
			if p == nil || p["accepted"] != true {
				incomplete = true
				break
			}
			editions = append(editions, p)
			primary = append(primary, artistCreditsRole(p["credits"].([]any), "primary"))
		}
		reject := func(reason string) { p := artistRejected(reason); p["asset_id"] = id; proposals = append(proposals, p) }
		if incomplete {
			reject("incomplete_recording_consensus")
			continue
		}
		recID := artistMap(editions[0]["evidence"])["recording_id"]
		identity := artistCreditKey(primary[0], false)
		conflict := false
		for i, p := range editions {
			if artistMap(p["evidence"])["recording_id"] != recID || artistCreditKey(primary[i], false) != identity {
				conflict = true
				break
			}
		}
		if conflict {
			reject("conflicting_recording_consensus")
			continue
		}
		recordings, peopleGroups := [][]any{}, [][]any{}
		display := ""
		for i, ed := range accepted {
			tracks, _ := artistReleaseTracks(ed.release)
			var recording any
			rtID := artistMap(editions[i]["evidence"])["release_track_id"]
			for _, t := range tracks {
				if t.id == rtID {
					recording = artistMap(t.track["recording"])["artist-credit"]
					break
				}
			}
			c, p, e := artistExternalCredit(recording, "primary")
			key := artistCreditKey(c, true)
			if e != "" || artistCreditKey(c, false) != identity || i > 0 && key != display {
				conflict = true
				break
			}
			display = key
			recordings = append(recordings, c)
			peopleGroups = append(peopleGroups, p)
		}
		if conflict {
			reject("conflicting_recording_credit")
			continue
		}
		credits := append([]any{}, recordings[0]...)
		people := artistMergeParticipants(peopleGroups)
		albums := [][]any{}
		albumKey := ""
		sameAlbum := true
		albumPeople := [][]any{}
		for i, p := range editions {
			album := artistCreditsRole(p["credits"].([]any), "album")
			key := artistCreditKey(album, true)
			if i > 0 && key != albumKey {
				sameAlbum = false
			}
			albumKey = key
			albums = append(albums, album)
			albumPeople = append(albumPeople, artistCreditsRole(artistMap(p["evidence"])["participants"].([]any), "album"))
		}
		if sameAlbum {
			credits = append(credits, albums[0]...)
			people = append(people, artistMergeParticipants(albumPeople)...)
		}
		urls := map[string]bool{}
		releaseIDs := []string{}
		for _, p := range editions {
			e := artistMap(p["evidence"])
			releaseIDs = append(releaseIDs, e["release_id"].(string))
			for _, u := range e["source_urls"].([]any) {
				urls[u.(string)] = true
			}
		}
		sort.Strings(releaseIDs)
		rids := []any{}
		for _, rid := range releaseIDs {
			rids = append(rids, rid)
		}
		first := artistMap(editions[0]["evidence"])
		tags := a["tags"].(map[string]any)
		evidence := map[string]any{"recording_id": recID, "release_id": nil, "release_track_id": nil, "source_urls": artistSortedSet(urls), "participants": people, "credit_scope": "recording_consensus", "candidate_release_ids": rids, "title": first["title"], "duration_ms": first["duration_ms"], "local_disc_number": artistEvidencePosition(tags["disc_number"]), "local_track_number": artistEvidencePosition(tags["track_number"]), "matching_order": order, "local_track_count": len(assets), "consensus_edition_count": len(accepted)}
		proposals = append(proposals, map[string]any{"asset_id": id, "accepted": true, "confidence": "matched_recording_context", "reason": nil, "credits": credits, "evidence": evidence})
		matches = append(matches, map[string]any{"asset_id": id, "recording_id": recID})
	}
	if len(matches) == 0 {
		r := artistReleaseRejected("conflicting_recording_consensus")
		r["proposals"] = proposals
		return r
	}
	urls := map[string]bool{}
	for _, ed := range accepted {
		for _, u := range artistMap(ed.result["evidence"])["source_urls"].([]any) {
			urls[u.(string)] = true
		}
	}
	return map[string]any{"accepted": true, "confidence": "matched_recording_context", "reason": nil, "credits": []any{}, "evidence": map[string]any{"release_id": nil, "release_track_id": nil, "source_urls": artistSortedSet(urls), "credit_scope": "recording_consensus", "matching_order": order}, "matches": matches, "proposals": proposals}
}

func artistSelectedRelease(assets []any, release map[string]any) map[string]any {
	rid := artistEvidenceMBID(release["id"])
	if len(assets) == 0 || rid == nil {
		return artistReleaseRejected("missing_release_id")
	}
	seen := map[string]bool{}
	for _, v := range assets {
		a, ok := v.(map[string]any)
		if !ok {
			return artistReleaseRejected("invalid_local_assets")
		}
		if _, ok = a["tags"].(map[string]any); !ok || !tracksTruth(a["id"]) {
			return artistReleaseRejected("invalid_local_assets")
		}
		id := artistString(a["id"])
		if seen[id] {
			return artistReleaseRejected("duplicate_local_assets")
		}
		seen[id] = true
	}
	tracks, e := artistReleaseTracks(release)
	if e != "" {
		return artistReleaseRejected(e)
	}
	for _, v := range release["media"].([]any) {
		if _, ok := v.(map[string]any)["track-count"]; !ok {
			return artistReleaseRejected("incomplete_release_media")
		}
	}
	if len(assets) != len(tracks) {
		return artistReleaseRejected("selected_release_track_count_mismatch")
	}
	type position struct{ disc, track int64 }
	byPosition := map[position]artistReleaseTrack{}
	for _, t := range tracks {
		byPosition[position{t.disc.(int64), t.position.(int64)}] = t
	}
	localPositions := map[position]bool{}
	options := map[string][]artistReleaseTrack{}
	localPosition := func(tags map[string]any) (position, bool) {
		d, p := artistEvidencePosition(tags["disc_number"]), artistEvidencePosition(tags["track_number"])
		if d == nil || p == nil {
			return position{}, false
		}
		return position{d.(int64), p.(int64)}, true
	}
	for _, v := range assets {
		a := v.(map[string]any)
		tags := a["tags"].(map[string]any)
		pos, ok := localPosition(tags)
		_, found := byPosition[pos]
		if !ok || !found || localPositions[pos] {
			return artistReleaseRejected("selected_release_position_mismatch")
		}
		localPositions[pos] = true
		ids := artistSourceIDs(tags, artistMap(a["raw_tags"]))
		if len(ids["issues"].([]any)) > 0 || ids["release_id"] != nil && ids["release_id"] != rid {
			return artistReleaseRejected("conflicting_source_ids")
		}
		candidates := []artistReleaseTrack{}
		for _, t := range tracks {
			if (ids["recording_id"] == nil || ids["recording_id"] == t.recording) && (ids["release_track_id"] == nil || ids["release_track_id"] == t.id) {
				candidates = append(candidates, t)
			}
		}
		if len(candidates) == 0 {
			return artistReleaseRejected("conflicting_source_ids")
		}
		if ids["recording_id"] != nil || ids["release_track_id"] != nil {
			anchors := []artistReleaseTrack{}
			for _, t := range tracks {
				c, _ := artistTrackCredit(t)
				if artistDurationMatches(tags["duration"], t.duration) && artistTitleIdentity(tags["title"], t.title, c) {
					anchors = append(anchors, t)
				}
			}
			if len(anchors) == 1 {
				has := false
				for _, t := range candidates {
					has = has || t.id == anchors[0].id
				}
				if !has {
					return artistReleaseRejected("conflicting_source_ids")
				}
			}
		}
		timed := []artistReleaseTrack{}
		for _, t := range candidates {
			if artistDurationMatches(tags["duration"], t.duration) {
				timed = append(timed, t)
			}
		}
		if len(timed) == 0 {
			return artistReleaseRejected("selected_release_duration_mismatch")
		}
		options[artistString(a["id"])] = timed
	}
	if len(localPositions) != len(byPosition) {
		return artistReleaseRejected("selected_release_position_mismatch")
	}
	assignments := map[string]artistReleaseTrack{}
	reserved := map[string]bool{}
	for _, v := range assets {
		a := v.(map[string]any)
		id := artistString(a["id"])
		tags := a["tags"].(map[string]any)
		exact := []artistReleaseTrack{}
		for _, t := range options[id] {
			c, _ := artistTrackCredit(t)
			if artistTitleIdentity(tags["title"], t.title, c) {
				exact = append(exact, t)
			}
		}
		if len(exact) == 1 {
			t := exact[0]
			if reserved[t.id] {
				return artistReleaseRejected("selected_release_ambiguous_match")
			}
			assignments[id] = t
			reserved[t.id] = true
		}
	}
	for _, v := range assets {
		a := v.(map[string]any)
		id := artistString(a["id"])
		if _, ok := assignments[id]; ok {
			continue
		}
		pos, _ := localPosition(a["tags"].(map[string]any))
		preferred := byPosition[pos]
		for _, t := range options[id] {
			if t.id == preferred.id && !reserved[t.id] {
				assignments[id] = t
				reserved[t.id] = true
				break
			}
		}
	}
	for len(assignments) < len(assets) {
		progress := false
		for _, v := range assets {
			a := v.(map[string]any)
			id := artistString(a["id"])
			if _, ok := assignments[id]; ok {
				continue
			}
			remaining := []artistReleaseTrack{}
			for _, t := range options[id] {
				if !reserved[t.id] {
					remaining = append(remaining, t)
				}
			}
			if len(remaining) == 0 {
				return artistReleaseRejected("selected_release_ambiguous_match")
			}
			if len(remaining) == 1 {
				assignments[id] = remaining[0]
				reserved[remaining[0].id] = true
				progress = true
			}
		}
		if !progress {
			return artistReleaseRejected("selected_release_ambiguous_match")
		}
	}
	album, albumPeople, e := artistExternalCredit(release["artist-credit"], "album")
	if e != "" {
		return artistReleaseRejected(e)
	}
	proposals, matches := []any{}, []any{}
	for _, v := range assets {
		a := v.(map[string]any)
		id := artistString(a["id"])
		tags := a["tags"].(map[string]any)
		t := assignments[id]
		c, scoped := artistTrackCredit(t)
		credits, people, e := artistExternalCredit(c, "primary")
		if e != "" {
			return artistReleaseRejected(e)
		}
		scope := "recording"
		if scoped {
			scope = "release_track"
		}
		pos, _ := localPosition(tags)
		evidence := map[string]any{"recording_id": t.recording, "release_id": rid, "release_track_id": t.id, "source_urls": []any{"https://musicbrainz.org/release/" + rid.(string), "https://musicbrainz.org/recording/" + t.recording}, "participants": append(people, albumPeople...), "credit_scope": scope, "local_title": tags["title"], "local_album": tags["album"], "source_title": t.title, "source_album": release["title"], "title_matches": artistTitleIdentity(tags["title"], t.title, c), "album_matches": artistComparisonKey(release["title"]) != "" && artistComparisonKey(tags["album"]) == artistComparisonKey(release["title"]), "title": t.title, "duration_ms": t.duration, "disc_number": t.disc, "track_number": t.position, "local_disc_number": artistEvidencePosition(tags["disc_number"]), "local_track_number": artistEvidencePosition(tags["track_number"]), "position_matches": pos == position{t.disc.(int64), t.position.(int64)}, "matching_order": "administrator_selected", "local_track_count": len(assets), "release_track_count": len(tracks)}
		proposals = append(proposals, map[string]any{"asset_id": id, "accepted": true, "confidence": "selected_release_review", "reason": nil, "credits": append(credits, album...), "evidence": evidence})
		matches = append(matches, map[string]any{"asset_id": id, "release_track_id": t.id})
	}
	return map[string]any{"accepted": true, "confidence": "selected_release_review", "reason": nil, "credits": []any{}, "evidence": map[string]any{"release_id": rid, "source_urls": []any{"https://musicbrainz.org/release/" + rid.(string)}, "matching_order": "administrator_selected"}, "matches": matches, "proposals": proposals}
}
