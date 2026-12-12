package main

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

const discoveryInstance = "navidrome-primary"

type discoverySource struct {
	discoveryChooseSource
	Playlist, Seed, Fallback string
	Rule                     *tracksRule
}

func discoverySettings(recipe map[string]any) (discoveryChooseRecipe, []discoverySource, *tracksRule, error) {
	choose := discoveryChooseRecipe{Count: int(playbackInteger(recipe["count"])), ArtistGap: int(playbackInteger(recipe["artist_gap"])), AlbumGap: int(playbackInteger(recipe["album_gap"]))}
	parseRule := func(value any) (*tracksRule, error) {
		if value == nil {
			return nil, nil
		}
		nodes := 0
		return tracksParseRule(value, 0, &nodes)
	}
	rule, err := parseRule(recipe["rule"])
	if err != nil {
		return choose, nil, nil, err
	}
	values, ok := recipe["sources"].([]any)
	if !ok {
		return choose, nil, nil, errors.New("invalid discovery sources")
	}
	sources := make([]discoverySource, len(values))
	for i, value := range values {
		source, ok := value.(map[string]any)
		if !ok {
			return choose, nil, nil, errors.New("invalid discovery source")
		}
		sources[i].Name, _ = source["name"].(string)
		sources[i].Kind, _ = source["kind"].(string)
		sources[i].Weight = int(playbackInteger(source["weight"]))
		sources[i].Playlist, _ = source["playlist_id"].(string)
		sources[i].Seed, _ = source["seed_asset_id"].(string)
		sources[i].Fallback, _ = source["fallback"].(string)
		sources[i].Rule, err = parseRule(source["rule"])
		if err != nil {
			return choose, nil, nil, err
		}
		choose.Sources = append(choose.Sources, sources[i].discoveryChooseSource)
	}
	if _, err = discoveryQuotas(choose.Sources, choose.Count); err != nil {
		return choose, nil, nil, err
	}
	return choose, sources, rule, nil
}

type discoverySeed struct {
	External string
	Found    bool
}

func discoverySeedExternal(ctx context.Context, tx pgx.Tx, id string) (discoverySeed, error) {
	var external string
	err := tx.QueryRow(ctx, `SELECT external_id FROM provider_mappings WHERE instance=$1 AND asset_id=$2 ORDER BY external_id LIMIT 1`, discoveryInstance, id).Scan(&external)
	if errors.Is(err, pgx.ErrNoRows) {
		return discoverySeed{}, nil
	}
	return discoverySeed{External: external, Found: err == nil}, err
}

// Context-aware provider interface is limited to the existing sonic operation.
// Server settings create the real adapter. Preview cannot supply its address.
type discoveryProvider interface {
	sonicCandidates(context.Context, string, int) ([]sonicCandidate, error)
}
type discoveryRuntime struct {
	provider discoveryProvider
	coreIDs  bool
}

func (r *discoveryRuntime) seed(ctx context.Context, tx pgx.Tx, id string) (discoverySeed, error) {
	if r == nil || !r.coreIDs {
		return discoverySeedExternal(ctx, tx, id)
	}
	var found bool
	err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM file_assets WHERE id=$1)", id).Scan(&found)
	return discoverySeed{External: id, Found: found}, err
}

type discoveryAuthenticate func(context.Context, pgx.Tx) (principal, error)

func (s *server) previewDiscovery(ctx context.Context, authorization string, body discoveryPreviewInput, exclude []string, targets []int) (map[string]any, error) {
	return s.previewDiscoveryAs(ctx, func(ctx context.Context, tx pgx.Tx) (principal, error) { return s.authenticate(ctx, tx, authorization) }, body, exclude, targets)
}

// No transaction or connection remains leased across external provider I/O.
// Re-authenticate and recheck references against a new snapshot afterwards.
func (s *server) previewDiscoveryAs(ctx context.Context, auth discoveryAuthenticate, body discoveryPreviewInput, exclude []string, targets []int) (map[string]any, error) {
	choose, sources, rule, err := discoverySettings(body.Recipe)
	if err != nil {
		return nil, err
	}
	if targets != nil {
		total := 0
		if len(targets) != len(sources) {
			return nil, errors.New("invalid discovery source targets")
		}
		for _, n := range targets {
			if n < 0 || n > choose.Count {
				return nil, errors.New("invalid discovery source targets")
			}
			total += n
		}
		if total != choose.Count {
			return nil, errors.New("invalid discovery source targets")
		}
	}
	providerCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	seeds := make([]discoverySeed, len(sources))
	readSeeds := func() error {
		defer tx.Rollback(ctx)
		actor, err := auth(ctx, tx)
		if err != nil {
			return err
		}
		if err = checkMixRecipeReferences(ctx, tx, actor, body.Recipe); err != nil {
			return err
		}
		for i, source := range sources {
			if source.Kind == "sonic" && (targets == nil || targets[i] > 0) {
				if seeds[i], err = s.discovery.seed(ctx, tx, source.Seed); err != nil {
					return err
				}
			}
		}
		return tx.Commit(ctx)
	}
	if err = readSeeds(); err != nil {
		return nil, err
	}
	remote := map[string][]sonicCandidate{}
	failed := map[string]bool{}
	for i, source := range sources {
		if source.Kind != "sonic" || !seeds[i].Found || (targets != nil && targets[i] == 0) {
			continue
		}
		if _, ok := remote[seeds[i].External]; ok || failed[seeds[i].External] {
			continue
		}
		if s.discovery == nil || s.discovery.provider == nil {
			failed[seeds[i].External] = true
			continue
		}
		candidates, err := s.discovery.provider.sonicCandidates(providerCtx, seeds[i].External, 1000)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			failed[seeds[i].External] = true
			continue
		}
		remote[seeds[i].External] = candidates
	}
	tx, err = s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := auth(ctx, tx)
	if err != nil {
		return nil, err
	}
	if err = checkMixRecipeReferences(ctx, tx, actor, body.Recipe); err != nil {
		return nil, err
	}
	result, err := discoveryPreviewSnapshot(ctx, tx, actor, body, choose, sources, rule, exclude, targets, seeds, remote, failed, time.Now().UTC(), s.discovery)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return result, nil
}

func discoveryPreviewSnapshot(ctx context.Context, tx pgx.Tx, actor principal, body discoveryPreviewInput,
	choose discoveryChooseRecipe, sources []discoverySource, rule *tracksRule, exclude []string, targets []int,
	seeds []discoverySeed, remote map[string][]sonicCandidate, failed map[string]bool, now time.Time, runtime *discoveryRuntime) (map[string]any, error) {
	// History and exclusions refer to the available, nonduplicate catalog only.
	historyFields := map[string]bool{}
	if choose.ArtistGap > 0 {
		historyFields["artist"], historyFields["artist_ids"] = true, true
	}
	recentPool, err := discoveryMetadataPool(ctx, tx, actor, body.RecentAssetIDs, nil, historyFields, now)
	if err != nil {
		return nil, err
	}
	byID := map[string]map[string]any{}
	for _, candidate := range recentPool {
		track := candidate["track"].(map[string]any)
		byID[track["id"].(string)] = track
	}
	history := []map[string]any{}
	for _, id := range body.RecentAssetIDs {
		if track := byID[id]; track != nil {
			history = append(history, track)
		}
	}
	excludedIDs := append([]string{}, exclude...)
	for _, value := range body.Recipe["exclude_asset_ids"].([]any) {
		excludedIDs = append(excludedIDs, value.(string))
	}
	for _, source := range sources {
		if source.Seed != "" {
			excludedIDs = append(excludedIDs, source.Seed)
		}
	}
	excludedPool, err := discoveryMetadataPool(ctx, tx, actor, excludedIDs, nil, map[string]bool{}, now)
	if err != nil {
		return nil, err
	}
	excluded := map[string]bool{}
	for _, candidate := range excludedPool {
		excluded[candidate["track"].(map[string]any)["recording_id"].(string)] = true
	}
	limit := int(playbackInteger(body.Recipe["exclude_recent"]))
	if limit > 0 {
		for _, recording := range body.RecentAdditionRecordings {
			excluded[recording] = true
		}
		start := len(history) - limit
		if start < 0 {
			start = 0
		}
		for _, track := range history[start:] {
			excluded[track["recording_id"].(string)] = true
		}
		rows, err := tx.Query(ctx, `SELECT recording_id FROM listen_events WHERE user_id=$1 ORDER BY played_at DESC,event_id LIMIT $2`, actor.User, limit)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			excluded[id] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	excludedRecordings := make([]string, 0, len(excluded))
	for id := range excluded {
		excludedRecordings = append(excludedRecordings, id)
	}
	fields := discoveryRuleFields(rule)
	if choose.ArtistGap > 0 {
		fields["artist"], fields["artist_ids"] = true, true
	}
	for _, source := range sources {
		if source.Fallback == "metadata" {
			fields["artist"], fields["artist_ids"], fields["genre"] = true, true, true
		}
		for key := range discoveryRuleFields(source.Rule) {
			fields[key] = true
		}
	}
	pools := make([][]map[string]any, len(sources))
	warnings := []string{}
	var libraryPool []map[string]any
	for i, source := range sources {
		pools[i] = []map[string]any{}
		if targets != nil && targets[i] == 0 {
			continue
		}
		var subset []string
		method := source.Kind
		scores := map[string]float64{}
		switch source.Kind {
		case "playlist":
			item, err := ownedPlaylist(ctx, tx, actor.User, source.Playlist)
			if err != nil {
				return nil, err
			}
			subset, err = playbackPlaylistIDs(ctx, tx, actor, item, now)
			if err != nil {
				return nil, err
			}
		case "sonic":
			subset = []string{}
			current, err := runtime.seed(ctx, tx, source.Seed)
			if err != nil {
				return nil, err
			}
			if !current.Found {
				if source.Fallback != "metadata" || current != seeds[i] {
					message := ": 기준 곡이 Navidrome에 연결되지 않았습니다."
					if runtime != nil && runtime.coreIDs {
						message = ": 기준 곡이 AudioMuse에 연결되지 않았습니다."
					}
					warnings = append(warnings, source.Name+message)
					continue
				}
				break
			}
			if current != seeds[i] || (failed[current.External] && source.Fallback != "metadata") {
				warnings = append(warnings, source.Name+": 음향 추천 연결을 확인하세요. 이 소스는 채우지 않았습니다.")
				continue
			}
			candidates := remote[current.External]
			external := make([]string, len(candidates))
			for j, candidate := range candidates {
				external[j] = candidate.ExternalID
			}
			mappingQuery := `SELECT external_id,asset_id FROM provider_mappings WHERE instance=$1 AND external_id=ANY($2::varchar[])`
			mappingArgs := []any{discoveryInstance, external}
			if runtime != nil && runtime.coreIDs {
				mappingQuery = `SELECT id,id FROM file_assets WHERE id=ANY($1::varchar[])`
				mappingArgs = []any{external}
			}
			rows, err := tx.Query(ctx, mappingQuery, mappingArgs...)
			if err != nil {
				return nil, err
			}
			mappings := map[string]string{}
			for rows.Next() {
				var external, id string
				if err = rows.Scan(&external, &id); err != nil {
					rows.Close()
					return nil, err
				}
				mappings[external] = id
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return nil, err
			}
			for _, candidate := range candidates {
				if id := mappings[candidate.ExternalID]; id != "" {
					previous, ok := scores[id]
					if !ok || candidate.Similarity > previous {
						scores[id] = candidate.Similarity
					}
				}
			}
			for id := range scores {
				subset = append(subset, id)
			}
			sort.Slice(subset, func(a, b int) bool {
				left, right := subset[a], subset[b]
				if scores[left] == scores[right] {
					return left < right
				}
				return scores[left] > scores[right]
			})
		}
		var pool []map[string]any
		if source.Kind == "library" && libraryPool != nil {
			pool = libraryPool
		} else {
			// Sonic's no-candidate warning precedes rule and recording exclusions.
			pool, err = discoveryMetadataPool(ctx, tx, actor, subset, nil, fields, now)
			if err != nil {
				return nil, err
			}
			if source.Kind == "library" {
				libraryPool = pool
			}
		}
		if source.Kind == "sonic" && len(pool) == 0 {
			if source.Fallback == "metadata" {
				if libraryPool == nil {
					libraryPool, err = discoveryMetadataPool(ctx, tx, actor, nil, nil, fields, now)
					if err != nil {
						return nil, err
					}
				}
				seedPool, err := discoveryMetadataPool(ctx, tx, actor, []string{source.Seed}, nil, fields, now)
				if err != nil {
					return nil, err
				}
				pool, err = discoveryMetadataAffinity(seedPool, libraryPool, body.Seed)
				if err != nil {
					return nil, err
				}
				method = "metadata"
				scores = map[string]float64{}
				if len(pool) > 0 {
					warnings = append(warnings, source.Name+": 음향 분석 대신 아티스트·장르 후보를 사용합니다.")
				} else {
					warnings = append(warnings, source.Name+": 비슷한 아티스트·장르의 접근 가능한 곡이 없습니다.")
				}
			} else {
				warnings = append(warnings, source.Name+": 분석된 추천 후보가 없거나 Core의 접근 가능한 곡과 연결되지 않았습니다.")
			}
		}
		for _, candidate := range pool {
			track := candidate["track"].(map[string]any)
			values := track["metadata"].(map[string]any)
			for _, condition := range []*tracksRule{rule, source.Rule} {
				if condition == nil {
					continue
				}
				allowed, err := evaluateDiscoveryRule(condition, values, now)
				if err != nil {
					return nil, err
				}
				if allowed == nil || !*allowed {
					track = nil
					break
				}
			}
			if track == nil || excluded[track["recording_id"].(string)] {
				continue
			}
			var similarity any
			if score, ok := scores[track["id"].(string)]; ok {
				similarity = score
			}
			pools[i] = append(pools[i], map[string]any{"track": track, "similarity": similarity, "method": method})
			if method == "metadata" && len(pools[i]) == 1000 {
				break
			}
		}
	}
	result, err := chooseDiscovery(choose, pools, body.Seed, history, excludedRecordings, targets)
	if err != nil {
		return nil, err
	}
	if err = hydrateDiscoverySelection(ctx, tx, actor.User, result); err != nil {
		return nil, err
	}
	result["seed"], result["warnings"], result["source"] = body.Seed, warnings, "Core rule and diversity policy"
	// Use the same decoded JSON shape for HTTP and AutoDJ's stored state helpers.
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	var normalized map[string]any
	err = tracksDecode(raw, &normalized)
	return normalized, err
}
