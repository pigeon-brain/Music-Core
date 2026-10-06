package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/cases"
)

type stateImportJob struct {
	ID, User, Created, Status string
	Snapshot                  map[string]any
	Result                    any
}
type stateImportAsset struct {
	ID, Path, Status string
	Hash             any
}

func stateImportDigest(value any) (string, error) {
	raw, e := offlineManifestJSON(value)
	if e != nil {
		return "", e
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]), nil
}
func stateImportJSON(value any) ([]byte, error) {
	raw, e := offlineManifestJSON(value)
	return []byte(raw), e
}
func stateImportUUID() (string, error) {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", e
	}
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
func (s *server) stateImportActor(ctx context.Context, tx pgx.Tx, auth string, locked bool) (principal, error) {
	actor, e := s.authenticate(ctx, tx, auth)
	if e != nil || !locked || actor.Digest == hex.EncodeToString(s.adminDigest[:]) {
		return actor, e
	}
	var raw []byte
	e = tx.QueryRow(ctx, `SELECT user_id,library_ids FROM api_tokens WHERE digest=$1 AND NOT revoked FOR SHARE`, actor.Digest).Scan(&actor.User, &raw)
	if errors.Is(e, pgx.ErrNoRows) {
		return actor, errUnauthorized
	}
	if e == nil {
		e = json.Unmarshal(raw, &actor.Libraries)
	}
	return actor, e
}
func matchStateImport(ctx context.Context, tx pgx.Tx, actor principal, snapshot map[string]any, locked bool) ([]any, error) {
	library := snapshot["library_id"].(string)
	if !hasLibrary(actor.Libraries, library) {
		return nil, &coreHTTPError{403, "선택한 음악 폴더에 접근할 수 없습니다."}
	}
	query := `SELECT status FROM libraries WHERE id=$1`
	if locked {
		query += ` FOR SHARE`
	}
	var libraryStatus string
	if e := tx.QueryRow(ctx, query, library).Scan(&libraryStatus); e != nil {
		return nil, e
	}
	remote := snapshot["match_mode"] == "external_id"
	root, windows := "", false
	if !remote {
		raw, _ := snapshot["source_root"].(string)
		var absolute bool
		var e error
		root, absolute, windows, e = cleanM3UPath(raw, "")
		if e != nil || root != "" && !absolute {
			return nil, stateImportInvalid("원본 음악 폴더는 절대 경로로 입력하세요.")
		}
		root = strings.TrimRight(root, "/")
	}
	exact, folded, suffixes, provider := map[string][]stateImportAsset{}, map[string][]stateImportAsset{}, map[string][]stateImportAsset{}, map[string][]stateImportAsset{}
	q := `SELECT a.id,a.relative_path,a.content_hash,a.status FROM file_assets a WHERE a.library_id=$1 ORDER BY a.id`
	if remote {
		q = `SELECT a.id,r.external_id,r.revision,a.status FROM file_assets a JOIN remote_assets r ON r.asset_id=a.id WHERE a.library_id=$1 AND r.source_id=$1 ORDER BY a.id`
	}
	if locked {
		q += ` FOR SHARE OF a`
	}
	rows, e := tx.Query(ctx, q, library)
	if e != nil {
		return nil, e
	}
	for rows.Next() {
		var a stateImportAsset
		var hash *string
		if e = rows.Scan(&a.ID, &a.Path, &hash, &a.Status); e != nil {
			rows.Close()
			return nil, e
		}
		if hash != nil {
			a.Hash = *hash
		}
		path := a.Path
		if !remote {
			path, _, _, e = cleanM3UPath(path, "")
			if e != nil {
				rows.Close()
				return nil, stateImportInvalid("올바르지 않은 파일 경로")
			}
		}
		exact[path] = append(exact[path], a)
		if !remote {
			key := cases.Fold().String(path)
			folded[key] = append(folded[key], a)
			if tracksTruth(snapshot["auto_match"]) {
				parts := strings.Split(key, "/")
				for start := 0; start < len(parts)-1; start++ {
					key := strings.Join(parts[start:], "/")
					suffixes[key] = append(suffixes[key], a)
				}
			}
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	if !remote && snapshot["match_mode"] == "provider_id" {
		rows, e = tx.Query(ctx, `SELECT a.id,p.external_id,a.relative_path,a.content_hash,a.status FROM file_assets a JOIN provider_mappings p ON p.asset_id=a.id WHERE a.library_id=$1 AND p.instance=$2 ORDER BY a.id,p.external_id`, library, discoveryInstance)
		if e != nil {
			return nil, e
		}
		for rows.Next() {
			var a stateImportAsset
			var external string
			var hash *string
			if e = rows.Scan(&a.ID, &external, &a.Path, &hash, &a.Status); e != nil {
				rows.Close()
				return nil, e
			}
			if hash != nil {
				a.Hash = *hash
			}
			provider[external] = append(provider[external], a)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, e
		}
	}
	existing := map[string]map[string]any{}
	q = `SELECT p.asset_id,p."values" FROM provider_user_state p JOIN file_assets a ON a.id=p.asset_id WHERE p.user_id=$1 AND p.instance=$2 AND a.library_id=$3 ORDER BY p.asset_id`
	if locked {
		q += ` FOR UPDATE OF p`
	}
	rows, e = tx.Query(ctx, q, actor.User, snapshot["instance"], library)
	if e != nil {
		return nil, e
	}
	for rows.Next() {
		var id string
		var raw []byte
		var values map[string]any
		if e = rows.Scan(&id, &raw); e == nil {
			e = tracksDecode(raw, &values)
		}
		if e != nil {
			rows.Close()
			return nil, e
		}
		existing[id] = values
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	result := []any{}
	matched := map[string][]map[string]any{}
	sourceRows, ok := snapshot["rows"].([]any)
	if !ok {
		return nil, errors.New("invalid import snapshot")
	}
	for _, source := range sourceRows {
		row := map[string]any{}
		for k, v := range source.(map[string]any) {
			row[k] = v
		}
		row["status"], row["asset_id"] = "unmatched", nil
		if tracksTruth(row["errors"]) {
			row["status"] = "invalid"
			result = append(result, row)
			continue
		}
		var candidates []stateImportAsset
		if remote {
			external, _ := row["external_id"].(string)
			candidates = exact[external]
		} else {
			path, absolute, _, err := cleanM3UPath(row["path"].(string), "")
			if err != nil {
				row["status"], row["errors"] = "invalid", []any{"올바르지 않은 파일 경로"}
				result = append(result, row)
				continue
			}
			external, _ := row["external_id"].(string)
			candidates = provider[external]
			lookup := func(path string) []stateImportAsset {
				if len(exact[path]) > 0 {
					return exact[path]
				}
				return folded[cases.Fold().String(path)]
			}
			if len(candidates) == 0 && tracksTruth(snapshot["auto_match"]) && root == "" {
				candidates = lookup(path)
				if len(candidates) == 0 {
					parts := strings.Split(cases.Fold().String(path), "/")
					for start := 0; start < len(parts)-1; start++ {
						candidates = suffixes[strings.Join(parts[start:], "/")]
						if len(candidates) > 0 {
							break
						}
					}
				}
			} else if len(candidates) == 0 && absolute {
				left, right := path, root
				if windows {
					left, right = cases.Fold().String(path), cases.Fold().String(root)
				}
				if root == "" || !strings.HasPrefix(left, right+"/") {
					row["status"] = "unmapped_root"
					result = append(result, row)
					continue
				}
				// Slice by path components, not folded byte count: Unicode expansions
				// in Windows paths must not truncate a song name.
				parts := strings.Split(path, "/")
				count := len(strings.Split(root, "/"))
				if count >= len(parts) {
					row["status"] = "unmapped_root"
					result = append(result, row)
					continue
				}
				candidates = lookup(strings.Join(parts[count:], "/"))
			} else if len(candidates) == 0 {
				candidates = lookup(path)
			}
		}
		if len(candidates) == 1 {
			a := candidates[0]
			previous := existing[a.ID]
			if previous == nil {
				previous = map[string]any{}
			}
			row["asset_id"], row["asset_path"], row["asset_hash"], row["previous"], row["status"] = a.ID, a.Path, a.Hash, previous, "matched"
			if a.Status != "available" || libraryStatus == "unavailable" || libraryStatus == "not_scanned" {
				row["status"] = "unavailable"
			}
			matched[a.ID] = append(matched[a.ID], row)
		} else if len(candidates) > 1 {
			row["status"] = "ambiguous"
		}
		result = append(result, row)
	}
	for _, rows := range matched {
		if len(rows) > 1 {
			for _, row := range rows {
				row["status"] = "duplicate"
			}
		}
	}
	return result, nil
}
func stateImportSummary(rows []any) map[string]any {
	counts := map[string]any{}
	matched, favorites, rated, played := 0, 0, 0, 0
	for _, value := range rows {
		row := value.(map[string]any)
		status := row["status"].(string)
		n, _ := counts[status].(int)
		counts[status] = n + 1
		if status == "matched" {
			matched++
			values := row["values"].(map[string]any)
			if tracksTruth(values["favorite"]) {
				favorites++
			}
			if tracksTruth(values["rating"]) {
				rated++
			}
			if stateImportNumber(values["imported_play_count"]) > 0 {
				played++
			}
		}
	}
	counts["total"], counts["matched"], counts["skipped"], counts["favorites"], counts["rated"], counts["played_tracks"] = len(rows), matched, len(rows)-matched, favorites, rated, played
	return counts
}
func stateImportNumber(value any) float64 {
	switch n := value.(type) {
	case json.Number:
		v, _ := n.Float64()
		return v
	case float64:
		return n
	case int64:
		return float64(n)
	case int:
		return float64(n)
	}
	return 0
}
func stateImportReport(job stateImportJob, offset int, show string) map[string]any {
	snapshot := job.Snapshot
	rows := []any{}
	for _, v := range snapshot["matched"].([]any) {
		row := v.(map[string]any)
		if show == "all" || row["status"] != "matched" {
			rows = append(rows, row)
		}
	}
	page := []any{}
	for i := offset; i < len(rows) && i < offset+50; i++ {
		item := map[string]any{}
		for k, v := range rows[i].(map[string]any) {
			if k != "previous" && k != "asset_hash" {
				item[k] = v
			}
		}
		page = append(page, item)
	}
	return map[string]any{"id": job.ID, "status": job.Status, "source": snapshot["source"], "fields": snapshot["fields"], "revision": snapshot["revision"], "summary": snapshot["summary"], "rows": page, "row_total": len(rows), "offset": offset, "result": job.Result}
}
func createStateImport(ctx context.Context, tx pgx.Tx, actor principal, in stateImportInput, rows []any, fields []string, source, instance, mode string) (map[string]any, error) {
	snapshot := map[string]any{"library_id": in.Library, "source_root": in.Root, "instance": instance, "source": source, "fields": fields, "rows": rows, "match_mode": mode, "auto_match": in.Auto}
	// Previews never lock provider values: pruning an old job while an apply
	// owns that job and waits for values would invert the apply lock order.
	// The apply transaction repeats matching under its account/instance fence.
	matched, e := matchStateImport(ctx, tx, actor, snapshot, false)
	if e != nil {
		return nil, e
	}
	revision, e := stateImportDigest(matched)
	if e != nil {
		return nil, e
	}
	snapshot["matched"], snapshot["revision"], snapshot["summary"] = matched, revision, stateImportSummary(matched)
	if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "musiccore:state-import-preview:"+actor.User); e != nil {
		return nil, e
	}
	if _, e = tx.Exec(ctx, `DELETE FROM state_imports WHERE created_at<$1`, subsonicPythonStamp(time.Now().UTC().Add(-24*time.Hour))); e != nil {
		return nil, e
	}
	if _, e = tx.Exec(ctx, `DELETE FROM state_imports WHERE id IN (SELECT id FROM state_imports WHERE user_id=$1 ORDER BY created_at DESC,id OFFSET 4)`, actor.User); e != nil {
		return nil, e
	}
	job := stateImportJob{User: actor.User, Created: subsonicPythonStamp(time.Now().UTC()), Status: "preview", Snapshot: snapshot}
	job.ID, e = stateImportUUID()
	if e != nil {
		return nil, e
	}
	raw, e := stateImportJSON(snapshot)
	if e != nil {
		return nil, e
	}
	if _, e = tx.Exec(ctx, `INSERT INTO state_imports(id,user_id,created_at,status,snapshot,result) VALUES($1,$2,$3,'preview',$4,null)`, job.ID, job.User, job.Created, raw); e != nil {
		return nil, e
	}
	return stateImportReport(job, 0, "all"), nil
}
func readStateImport(ctx context.Context, tx pgx.Tx, actor principal, id string, locked bool) (stateImportJob, error) {
	job := stateImportJob{ID: id}
	var snapshot, result []byte
	q := `SELECT user_id,created_at,status,snapshot,result FROM state_imports WHERE id=$1 AND user_id=$2`
	if locked {
		q += ` FOR UPDATE`
	}
	e := tx.QueryRow(ctx, q, id, actor.User).Scan(&job.User, &job.Created, &job.Status, &snapshot, &result)
	if errors.Is(e, pgx.ErrNoRows) {
		return job, &coreHTTPError{404, "가져오기 미리보기를 찾을 수 없습니다."}
	}
	if e != nil {
		return job, e
	}
	if e = tracksDecode(snapshot, &job.Snapshot); e != nil {
		return job, e
	}
	if len(result) > 0 && string(result) != "null" {
		if e = tracksDecode(result, &job.Result); e != nil {
			return job, e
		}
	}
	created, e := stateImportDate(job.Created, "ymd", 0)
	if e != nil {
		return job, e
	}
	if created.Before(time.Now().UTC().Add(-24 * time.Hour)) {
		return job, &coreHTTPError{410, "미리보기가 만료됐습니다. 다시 확인하세요."}
	}
	if !hasLibrary(actor.Libraries, job.Snapshot["library_id"].(string)) {
		return job, &coreHTTPError{403, "음악 폴더 접근 권한이 바뀌었습니다."}
	}
	return job, nil
}
func applyStateImport(ctx context.Context, tx pgx.Tx, actor principal, id, revision string, skip bool) (any, error) {
	job, e := readStateImport(ctx, tx, actor, id, true)
	if e != nil {
		return nil, e
	}
	if revision != job.Snapshot["revision"] {
		return nil, &coreHTTPError{409, "미리보기 버전이 바뀌었습니다."}
	}
	if job.Status == "applied" {
		return job.Result, nil
	}
	if job.Status != "preview" {
		return nil, &coreHTTPError{409, "이미 적용 중입니다. 결과를 다시 확인하세요."}
	}
	instance := job.Snapshot["instance"].(string)
	if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "musiccore:state-import-apply:"+actor.User+":"+instance); e != nil {
		return nil, e
	}
	current, e := matchStateImport(ctx, tx, actor, job.Snapshot, true)
	if e != nil {
		return nil, e
	}
	hash, e := stateImportDigest(current)
	if e != nil {
		return nil, e
	}
	if hash != revision {
		return nil, &coreHTTPError{409, "음악 파일이나 이전 가져오기 값이 바뀌었습니다. 새 미리보기를 만드세요."}
	}
	counts := stateImportSummary(current)
	if counts["matched"] == 0 {
		return nil, &coreHTTPError{422, "연결된 곡이 없습니다. 원본 음악 폴더를 확인하세요."}
	}
	if counts["skipped"] != 0 && !skip {
		return nil, &coreHTTPError{409, "연결되지 않은 곡을 제외하고 적용할지 확인하세요."}
	}
	stamp := subsonicPythonStamp(time.Now().UTC())
	for _, v := range current {
		row := v.(map[string]any)
		if row["status"] != "matched" {
			continue
		}
		values := map[string]any{}
		for k, v := range row["previous"].(map[string]any) {
			values[k] = v
		}
		for key, value := range row["values"].(map[string]any) {
			if !tracksTruth(value) {
				continue
			}
			switch key {
			case "favorite":
				values[key] = tracksTruth(values[key]) || tracksTruth(value)
			case "rating":
				if stateImportNumber(value) > stateImportNumber(values[key]) {
					values[key] = value
				}
			case "imported_play_count":
				n := stateImportNumber(value)
				if old := stateImportNumber(values[key]); old > n {
					n = old
				}
				if old := stateImportNumber(values["navidrome_play_count"]); old > n {
					n = old
				}
				values[key] = int64(n)
			case "imported_last_played":
				last := value.(string)
				for _, k := range []string{key, "navidrome_last_played"} {
					if tracksTruth(values[k]) {
						date, e := stateImportDate(values[k], "ymd", 0)
						if e == nil {
							old := subsonicPythonStamp(date)
							if old > last {
								last = old
							}
						}
					}
				}
				values[key] = last
			default:
				values[key] = value
			}
		}
		if len(values) == 0 {
			continue
		}
		raw, e := stateImportJSON(values)
		if e != nil {
			return nil, e
		}
		if _, e = tx.Exec(ctx, `INSERT INTO provider_user_state(instance,user_id,asset_id,"values",fetched_at) VALUES($1,$2,$3,$4,$5) ON CONFLICT(instance,user_id,asset_id) DO UPDATE SET "values"=EXCLUDED."values",fetched_at=EXCLUDED.fetched_at`, instance, actor.User, row["asset_id"], raw, stamp); e != nil {
			return nil, e
		}
	}
	result := map[string]any{"applied": counts["matched"], "skipped": counts["skipped"], "source_writes": 0, "imported_at": stamp}
	raw, e := stateImportJSON(result)
	if e != nil {
		return nil, e
	}
	if _, e = tx.Exec(ctx, `UPDATE state_imports SET status='applied',result=$2 WHERE id=$1`, job.ID, raw); e != nil {
		return nil, e
	}
	service := "navidrome"
	if strings.HasPrefix(instance, "musicbee:") {
		service = "musicbee"
	}
	summary, e := stateImportJSON(map[string]any{"applied": counts["matched"], "skipped": counts["skipped"], "favorites": counts["favorites"], "played_tracks": counts["played_tracks"]})
	if e != nil {
		return nil, e
	}
	_, e = tx.Exec(ctx, `INSERT INTO state_import_receipts(user_id,library_id,service,imported_at,summary) VALUES($1,$2,$3,$4,$5) ON CONFLICT(user_id,library_id,service) DO UPDATE SET imported_at=EXCLUDED.imported_at,summary=EXCLUDED.summary WHERE state_import_receipts.imported_at<=EXCLUDED.imported_at`, actor.User, job.Snapshot["library_id"], service, stamp, summary)
	return result, e
}
