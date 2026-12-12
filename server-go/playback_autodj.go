package main

import (
	"encoding/json"
	"errors"
	"math/big"
	"strconv"
	"strings"
	"time"
)

func parsePlaybackAutoDJInput(raw []byte) (map[string]any, error) {
	var fields map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
		return nil, errors.New("invalid AutoDJ input")
	}
	result := map[string]any{"recipe_id": nil, "target": json.Number("20"), "low_water": json.Number("5"), "sonic_seed_mode": "fixed"}
	for key, value := range fields {
		var err error
		switch key {
		case "command_id":
			value, err = playbackUUID(value)
		case "recipe_id":
			if value != nil {
				value, err = playbackUUID(value)
			}
		case "expected_version":
			value, err = playbackOutputInteger(value, 1, 0)
		case "target":
			value, err = playbackOutputInteger(value, 2, 100)
		case "low_water":
			value, err = playbackOutputInteger(value, 0, 30)
		case "enabled":
			value, err = tracksBool(value)
		case "sonic_seed_mode":
			if !playbackOutputChoice(value, "fixed", "current", "queue_tail") {
				err = errors.New("invalid sonic seed mode")
			}
		default:
			err = errors.New("unknown AutoDJ input field")
		}
		if err != nil {
			return nil, err
		}
		result[key] = value
	}
	for _, key := range []string{"command_id", "expected_version", "enabled"} {
		if _, exists := fields[key]; !exists {
			return nil, errors.New("missing AutoDJ input field")
		}
	}
	return result, nil
}

func playbackAutoDJIdentityHash(body map[string]any) (string, error) {
	payload := playbackClone(body).(map[string]any)
	if payload["sonic_seed_mode"] == "fixed" {
		delete(payload, "sonic_seed_mode")
	}
	return playbackIdentityHash("autodj", payload)
}

type playbackAutoDJRecipe struct {
	ID, Owner, Name string
	Version         any
	Config          map[string]any
}

// Caller handles owned(lock), receipt replay, references(normalizedRecipe), and
// commit_command in that order. This returns an uncommitted, isolated snapshot.
func playbackAutoDJConfigureState(row, body map[string]any, recipe *playbackAutoDJRecipe, owner, digest string, now time.Time) (map[string]any, map[string]any, error) {
	if !playbackPreparedEqual(row["version"], body["expected_version"]) {
		return nil, nil, &coreHTTPError{409, "재생 큐가 변경됐습니다. 다시 확인하세요."}
	}
	state := playbackClone(row).(map[string]any)
	if !tracksTruth(body["enabled"]) {
		config, _ := state["auto_dj"].(map[string]any)
		if config == nil {
			config = map[string]any{}
		}
		config["enabled"], config["message"] = false, "꺼짐"
		delete(config, "continuation")
		state["auto_dj"] = config
		return state, nil, nil
	}
	if row["repeat_mode"] != "off" || tracksTruth(row["shuffled"]) {
		return nil, nil, &coreHTTPError{409, "AutoDJ를 켜려면 반복과 셔플을 끄세요."}
	}
	queue, err := playbackQueue(row["queue"])
	if err != nil {
		return nil, nil, err
	}
	if len(queue) == 0 {
		return nil, nil, &coreHTTPError{409, "먼저 곡이나 믹스를 재생하세요."}
	}
	if playbackInteger(body["low_water"]) >= playbackInteger(body["target"]) {
		return nil, nil, &coreHTTPError{422, "채우기 기준은 유지할 곡 수보다 작아야 합니다."}
	}
	if body["recipe_id"] == nil || recipe == nil || recipe.Owner != owner || recipe.ID != body["recipe_id"] {
		return nil, nil, &coreHTTPError{404, "저장한 믹스를 선택하세요."}
	}
	normalized, err := normalizeMixRecipe(recipe.Config)
	if err != nil {
		return nil, nil, err
	}
	sources := normalized["sources"].([]any)
	sonic := false
	for _, source := range sources {
		if source.(map[string]any)["kind"] == "sonic" {
			sonic = true
		}
	}
	if body["sonic_seed_mode"] != "fixed" && !sonic {
		return nil, nil, &coreHTTPError{422, "음향 추천 소스가 있는 믹스에서 기준 곡을 바꿀 수 있습니다."}
	}
	counts := make([]any, len(sources))
	for i := range counts {
		counts[i] = json.Number("0")
	}
	state["auto_dj"] = map[string]any{"enabled": true, "recipe_id": recipe.ID, "recipe_name": recipe.Name, "recipe_version": playbackClone(recipe.Version),
		"recipe": playbackClone(recipe.Config), "target": body["target"], "low_water": body["low_water"], "credential_digest": digest,
		"sonic_seed_mode": body["sonic_seed_mode"], "last_seed": nil, "distribution": map[string]any{"version": 1, "counts": counts, "since": playbackStamp(now)},
		"message": "남은 곡 수를 확인합니다.", "added": 0, "last_fill": nil}
	if previous, ok := row["auto_dj"].(map[string]any); ok {
		next := state["auto_dj"].(map[string]any)
		for key, limit := range map[string]int{"addition_history": autoDJAdditionHistoryLimit, "recent_addition_recordings": autoDJRepeatExclusionLimit} {
			if values := recentAutoDJValues(previous, key, limit); len(values) > 0 {
				next[key] = playbackClone(values)
			}
		}
	}
	return state, normalized, nil
}

func playbackAutoDJCounts(config map[string]any, size int) ([]any, error) {
	counts := make([]any, size)
	if config["distribution"] == nil {
		for i := range counts {
			counts[i] = json.Number("0")
		}
		return counts, nil
	}
	balance, ok := config["distribution"].(map[string]any)
	if !ok {
		return nil, errors.New("AutoDJ 소스별 추가 기록을 확인하세요.")
	}
	values, ok := balance["counts"].([]any)
	if !ok || len(values) != size || !playbackPreparedEqual(balance["version"], 1) {
		return nil, errors.New("AutoDJ 소스별 추가 기록을 확인하세요.")
	}
	for i, value := range values {
		n, valid := playbackAutoDJCount(value)
		if !valid {
			return nil, errors.New("AutoDJ 소스별 추가 기록을 확인하세요.")
		}
		counts[i] = json.Number(n.String())
	}
	return counts, nil
}

// Carry committed deficits using arbitrary precision integer arithmetic. Ties
// choose the first source, exactly like max(range(...), key=credit).
func playbackAutoDJTargets(weights []any, count int, selected []any) ([]int, error) {
	if len(weights) == 0 || len(weights) != len(selected) {
		return nil, errors.New("Invalid source allocation")
	}
	w, chosen := make([]*big.Int, len(weights)), make([]*big.Int, len(weights))
	total, completed := new(big.Int), new(big.Int)
	for i := range weights {
		var ok bool
		w[i], ok = playbackAutoDJCount(weights[i])
		if !ok || w[i].Sign() == 0 {
			return nil, errors.New("Invalid source allocation")
		}
		chosen[i], ok = playbackAutoDJCount(selected[i])
		if !ok {
			return nil, errors.New("Invalid source allocation")
		}
		total.Add(total, w[i])
		completed.Add(completed, chosen[i])
	}
	credit := make([]*big.Int, len(weights))
	result := make([]int, len(weights))
	for i := range credit {
		credit[i] = new(big.Int).Sub(new(big.Int).Mul(completed, w[i]), new(big.Int).Mul(chosen[i], total))
	}
	for n := 0; n < count; n++ {
		index := 0
		for i := range credit {
			credit[i].Add(credit[i], w[i])
			if credit[i].Cmp(credit[index]) > 0 {
				index = i
			}
		}
		result[index]++
		credit[index].Sub(credit[index], total)
	}
	return result, nil
}

type playbackAutoDJRefillPlan struct {
	Version                any
	Index                  int
	Waiting                bool
	Config, Settings, Seed map[string]any
	Counts                 []any
	Targets                []int
	Recent, Exclude        []string
	Mode                   string
}

func playbackAutoDJAwaiting(row map[string]any, queue []map[string]any, now time.Time) bool {
	if !playbackAwaitingAutoDJ(row, queue, now) {
		return false
	}
	config, _ := row["auto_dj"].(map[string]any)
	pending, _ := config["continuation"].(map[string]any)
	return playbackPreparedEqual(pending["transport_revision"], row["transport_revision"]) && playbackPreparedEqual(pending["output_generation"], row["output_generation"])
}

// Run initial owner/credential/whole-queue authorization before resolving Seed
// (require_available) and calling preview. Nil means no refill is due.
func playbackAutoDJRefillSnapshot(row map[string]any, now time.Time) (*playbackAutoDJRefillPlan, error) {
	if row == nil {
		return nil, nil
	}
	config, _ := row["auto_dj"].(map[string]any)
	if !tracksTruth(config["enabled"]) || !playbackViewConnected(row, now) {
		return nil, nil
	}
	queue, err := playbackQueue(row["queue"])
	if err != nil {
		return nil, err
	}
	waiting := playbackAutoDJAwaiting(row, queue, now)
	if row["desired_state"] != "playing" && !waiting {
		return nil, nil
	}
	if row["repeat_mode"] != "off" || tracksTruth(row["shuffled"]) {
		return nil, errors.New("반복과 셔플을 끄면 다시 채웁니다.")
	}
	index := playbackIndex(queue, row["current_entry_id"])
	if index < 0 {
		return nil, nil
	}
	remaining := len(queue) - index - 1
	if int64(remaining) > playbackInteger(config["low_water"]) {
		return nil, nil
	}
	settings, err := normalizeMixRecipe(config["recipe"])
	if err != nil {
		return nil, err
	}
	count := int(playbackInteger(config["target"])) - remaining
	if waiting {
		count++
	}
	settings["count"] = count
	sources := settings["sources"].([]any)
	counts, err := playbackAutoDJCounts(config, len(sources))
	if err != nil {
		return nil, err
	}
	weights := make([]any, len(sources))
	for i, source := range sources {
		weights[i] = source.(map[string]any)["weight"]
	}
	targets, err := playbackAutoDJTargets(weights, count, counts)
	if err != nil {
		return nil, err
	}
	plan := &playbackAutoDJRefillPlan{Version: playbackClone(row["version"]), Index: index, Waiting: waiting, Config: playbackClone(config).(map[string]any), Settings: settings, Counts: counts, Targets: targets, Mode: "fixed", Recent: []string{}, Exclude: []string{}}
	if mode, exists := config["sonic_seed_mode"]; exists {
		var ok bool
		plan.Mode, ok = mode.(string)
		if !ok {
			return nil, errPlaybackSessionUnsupported
		}
	}
	if plan.Mode != "fixed" {
		at := len(queue) - 1
		if plan.Mode == "current" {
			at = index
		}
		plan.Seed = playbackClone(queue[at]).(map[string]any)
		id, err := playbackUUID(plan.Seed["asset_id"])
		if err != nil {
			return nil, err
		}
		for _, source := range sources {
			s := source.(map[string]any)
			if s["kind"] == "sonic" {
				s["seed_asset_id"] = id
			}
		}
	}
	for i, entry := range queue {
		id := entry["asset_id"].(string)
		plan.Exclude = append(plan.Exclude, id)
		if i >= len(queue)-1000 {
			plan.Recent = append(plan.Recent, id)
		}
	}
	return plan, nil
}

// Fresh authorization must follow this check. SQL must repeat id/version and
// lease_until > now; waiting also repeats continuation.expires_at > now. Output
// generation/transport/playback binding is enforced by awaiting_autodj.
func playbackAutoDJRefillMatches(row map[string]any, plan *playbackAutoDJRefillPlan, now time.Time) bool {
	if row == nil || plan == nil || !playbackPreparedEqual(row["version"], plan.Version) || !playbackViewConnected(row, now) {
		return false
	}
	if plan.Waiting {
		queue, err := playbackQueue(row["queue"])
		return err == nil && playbackAutoDJAwaiting(row, queue, now)
	}
	return row["desired_state"] == "playing"
}

func playbackAutoDJDeficits(preview map[string]any) (string, error) {
	sources, ok := preview["sources"].([]any)
	if !ok {
		return "", errPlaybackSessionUnsupported
	}
	parts := []string{}
	for _, value := range sources {
		source, ok := value.(map[string]any)
		if !ok {
			return "", errPlaybackSessionUnsupported
		}
		selected, a := playbackAutoDJCount(source["selected"])
		requested, b := playbackAutoDJCount(source["requested"])
		name, c := source["name"].(string)
		if !a || !b || !c {
			return "", errPlaybackSessionUnsupported
		}
		if selected.Cmp(requested) < 0 {
			parts = append(parts, name+" "+selected.String()+"/"+requested.String())
		}
	}
	runes := []rune(strings.Join(parts, ", "))
	if len(runes) > 200 {
		runes = runes[:200]
	}
	return string(runes), nil
}

// Caller checks stopped, reauthorizes the fresh whole queue, then verifies all
// added assets require_available before the guarded write. No allocation is
// consumed until that write succeeds. Nil state is a stale result to discard.
func playbackAutoDJRefillState(row map[string]any, plan *playbackAutoDJRefillPlan, preview map[string]any, seedTitle any, now time.Time, newID func() string) (map[string]any, error) {
	items, ok := preview["items"].([]any)
	if !ok {
		return nil, errPlaybackSessionUnsupported
	}
	deficits, err := playbackAutoDJDeficits(preview)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		warnings, ok := preview["warnings"].([]any)
		if !ok {
			return nil, errPlaybackSessionUnsupported
		}
		texts := make([]string, len(warnings))
		for i, w := range warnings {
			var valid bool
			texts[i], valid = w.(string)
			if !valid {
				return nil, errPlaybackSessionUnsupported
			}
		}
		runes := []rune(strings.Join(texts, " "))
		if len(runes) > 200 {
			runes = runes[:200]
		}
		return nil, errors.New("비중을 유지할 후보가 부족합니다. " + deficits + " " + string(runes))
	}
	if !playbackAutoDJRefillMatches(row, plan, now) {
		return nil, nil
	}
	queue, err := playbackQueue(row["queue"])
	if err != nil {
		return nil, err
	}
	start := plan.Index - 1000
	if start < 0 {
		start = 0
	}
	if start > len(queue) {
		return nil, errPlaybackSessionUnsupported
	}
	queue = playbackClone(queue[start:]).([]map[string]any)
	if len(queue)+len(items) > 5000 {
		return nil, errors.New("재생 큐 한도에 도달했습니다. 다음 곡 수를 줄이세요.")
	}
	counts := playbackClone(plan.Counts).([]any)
	sources := plan.Settings["sources"].([]any)
	added := make([]map[string]any, len(items))
	for i, value := range items {
		item, ok := value.(map[string]any)
		if !ok {
			return nil, errPlaybackSessionUnsupported
		}
		track, ok := item["track"].(map[string]any)
		if !ok {
			return nil, errPlaybackSessionUnsupported
		}
		n, valid := playbackAutoDJCount(item["source_index"])
		if !valid || !n.IsInt64() || n.Int64() >= int64(len(sources)) {
			return nil, errPlaybackSessionUnsupported
		}
		index := int(n.Int64())
		var seedID, seedMode any
		if item["method"] == "sonic" || item["method"] == "metadata" {
			seedID = sources[index].(map[string]any)["seed_asset_id"]
			if seedID == nil {
				seedID = "None"
			}
			seedMode = plan.Mode
		}
		origin := map[string]any{"kind": "autodj", "recipe_id": plan.Config["recipe_id"], "recipe_name": plan.Config["recipe_name"], "recipe_version": plan.Config["recipe_version"], "reason": item["reason"], "method": item["method"], "similarity": item["similarity"], "source_index": item["source_index"], "seed_asset_id": seedID, "seed_mode": seedMode, "evaluated_at": playbackStamp(now)}
		added[i] = map[string]any{"id": newID(), "asset_id": track["id"], "origin": playbackClone(origin)}
		count, _ := playbackAutoDJCount(counts[index])
		counts[index] = json.Number(new(big.Int).Add(count, big.NewInt(1)).String())
	}
	config := playbackClone(plan.Config).(map[string]any)
	total, valid := playbackAutoDJCount(config["added"])
	if config["added"] == nil {
		total = big.NewInt(0)
		valid = true
	}
	if !valid {
		return nil, errPlaybackSessionUnsupported
	}
	config["added"] = json.Number(new(big.Int).Add(total, big.NewInt(int64(len(added)))).String())
	config["last_fill"] = playbackStamp(now)
	config["last_seed"] = nil
	if plan.Seed != nil {
		config["last_seed"] = map[string]any{"asset_id": plan.Seed["asset_id"], "title": playbackClone(seedTitle)}
	}
	balance, _ := config["distribution"].(map[string]any)
	since := balance["since"]
	if !tracksTruth(since) {
		since = playbackStamp(now)
	}
	config["distribution"] = map[string]any{"version": 1, "counts": counts, "since": since}
	config["message"] = strconv.Itoa(len(added)) + "곡 추가"
	for _, entry := range added {
		if entry["origin"].(map[string]any)["method"] == "metadata" {
			config["message"] = config["message"].(string) + " · 아티스트·장르 추천"
			break
		}
	}
	if tracksTruth(preview["shortfall"]) {
		config["message"] = config["message"].(string) + " · 부족 소스: " + deficits
	}
	delete(config, "continuation")
	state := playbackClone(row).(map[string]any)
	state["queue"] = append(queue, added...)
	state["auto_dj"] = config
	version, _ := playbackAutoDJCount(plan.Version)
	if version == nil {
		return nil, errPlaybackSessionUnsupported
	}
	state["version"] = json.Number(new(big.Int).Add(version, big.NewInt(1)).String())
	state["updated_at"] = playbackStamp(now)
	if plan.Waiting {
		playbackSelect(state, added[0]["id"], "playing", now, newID)
	}
	if playbackJSONEqual(row["queue"], state["queue"]) {
		state["queue_version"] = row["queue_version"]
	} else {
		n, ok := playbackAutoDJCount(row["queue_version"])
		if !ok {
			return nil, errPlaybackSessionUnsupported
		}
		state["queue_version"] = json.Number(new(big.Int).Add(n, big.NewInt(1)).String())
	}
	return state, nil
}

// Error CAS uses only id/version, with a 30s scheduler backoff even if unchanged.
// Preview HTTP errors disable on 401/403/404; fresh reauthorization always disables.
func playbackAutoDJErrorState(row map[string]any, message string, disable bool, now time.Time) (map[string]any, error) {
	state := playbackClone(row).(map[string]any)
	config, ok := state["auto_dj"].(map[string]any)
	if !ok {
		return nil, errPlaybackSessionUnsupported
	}
	config["message"] = message
	if disable {
		config["enabled"] = false
		delete(config, "continuation")
	}
	if playbackJSONEqual(row["auto_dj"], config) {
		return nil, nil
	}
	n, ok := playbackAutoDJCount(row["version"])
	if !ok {
		return nil, errPlaybackSessionUnsupported
	}
	state["version"] = json.Number(new(big.Int).Add(n, big.NewInt(1)).String())
	state["updated_at"] = playbackStamp(now)
	return state, nil
}
