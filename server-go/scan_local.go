package main

// The publish policy follows core.scanner._scan/album_group_key and
// core.scan_staging.ScanStaging: tags live in a disposable disk spool until a
// complete walk succeeds; extraction failures remain seen and suppress missing.
import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type scanLocalLibrary struct {
	ID, Name, Root, Identity, Status string
	Last                             *string
	Report                           []byte
	Revision                         int64
}

type scanLocalExisting struct{ ID, Track, Size, Mtime, Hash, Status string }
type scanLocalStaged struct {
	Relative, Size, Mtime, Digest, Group, Search string
	Tags, Raw                                    map[string]any
}
type scanLocalStage struct {
	file      *os.File
	directory string
	writer    *bufio.Writer
	bytes     int64
	count     int
}

func newScanLocalStage() (*scanLocalStage, error) {
	directory, err := os.MkdirTemp("", "musiccore-go-local-scan-")
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(directory, "metadata.ndjson"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		_ = os.RemoveAll(directory)
		return nil, err
	}
	return &scanLocalStage{file: f, directory: directory, writer: bufio.NewWriterSize(f, 64<<10)}, nil
}
func (stage *scanLocalStage) close() { _ = stage.file.Close(); _ = os.RemoveAll(stage.directory) }
func (stage *scanLocalStage) add(item scanLocalStaged) error {
	encoded, err := json.Marshal(item)
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	if int64(len(encoded)) > 512<<20-stage.bytes {
		return scanValueError("로컬 스캔 임시 메타데이터가 512 MiB 한도를 초과했습니다. 카탈로그를 변경하지 않았습니다.")
	}
	if _, err = stage.writer.Write(encoded); err != nil {
		return err
	}
	stage.bytes += int64(len(encoded))
	stage.count++
	return nil
}

func (s *server) localScanEnabled() bool {
	return (runtime.GOOS == "linux" || runtime.GOOS == "windows") && s.metadata != nil
}

func (s *server) scanLibrary(ctx context.Context, library, job string, progress func(map[string]any) error) (map[string]any, error) {
	var kind string
	err := s.pool.QueryRow(ctx, `SELECT coalesce(s.kind,'local') FROM libraries l LEFT JOIN remote_sources s ON s.library_id=l.id WHERE l.id=$1`, library).Scan(&kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, scanValueError("라이브러리를 찾을 수 없습니다.")
	}
	if err != nil {
		return nil, err
	}
	if kind == "navidrome" {
		return s.scanRemoteLibrary(ctx, library, job, progress)
	}
	if kind == "local" && s.localScanEnabled() {
		return s.scanLocalLibrary(ctx, library, job, progress)
	}
	return nil, errMediaLegacy
}

func scanLocalGroup(relative string, tags map[string]any) (string, error) {
	album, ok := tags["album"].(string)
	if !ok {
		return "", scanValueError("앨범 메타데이터가 올바르지 않습니다.")
	}
	parent := path.Dir(relative)
	normalizedAlbum := normalized(album)
	for folder := parent; folder != "." && folder != "/"; folder = path.Dir(folder) {
		if normalizedAlbum != "" && normalized(path.Base(folder)) == normalizedAlbum {
			parent = folder
			break
		}
	}
	digest := sha256.Sum256([]byte(parent + "\n" + album))
	return hex.EncodeToString(digest[:]), nil
}

func scanLocalSearch(tags map[string]any, relative string) (string, error) {
	fields := []string{"title", "album", "artist", "album_artist", "genre", "composer", "label", "year", "track_number", "disc_number", "bpm", "duration", "sample_rate", "bit_depth", "channels", "bitrate", "codec", "musicbrainz_recording_id", "musicbrainz_release_id", "isrc", "replaygain_track_gain", "replaygain_album_gain", "has_embedded_art"}
	parts := make([]string, 0, len(fields)+1)
	for _, field := range fields {
		value, ok := tags[field]
		if !ok {
			return "", scanValueError("로컬 검색 메타데이터가 완전하지 않습니다.")
		}
		text, err := discoveryRuleString(value, false)
		if err != nil {
			return "", err
		}
		parts = append(parts, text)
	}
	parts = append(parts, relative)
	return normalized(strings.Join(parts, " ")), nil
}

func scanLocalReadLibrary(ctx context.Context, tx interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, library string, lock bool) (scanLocalLibrary, error) {
	var item scanLocalLibrary
	query := `SELECT l.id,l.name,l.root,l.root_identity,l.status,l.last_scan,l.scan_report,l.catalog_revision FROM libraries l WHERE l.id=$1 AND NOT EXISTS(SELECT 1 FROM remote_sources s WHERE s.library_id=l.id)`
	if lock {
		query += " FOR UPDATE OF l"
	}
	err := tx.QueryRow(ctx, query, library).Scan(&item.ID, &item.Name, &item.Root, &item.Identity, &item.Status, &item.Last, &item.Report, &item.Revision)
	return item, err
}

func scanLocalSameLibrary(a, b scanLocalLibrary) bool {
	if a.ID != b.ID || a.Name != b.Name || a.Root != b.Root || a.Identity != b.Identity || a.Status != b.Status || a.Revision != b.Revision || (a.Last == nil) != (b.Last == nil) {
		return false
	}
	if a.Last != nil && *a.Last != *b.Last {
		return false
	}
	// PostgreSQL json/jsonb formatting can differ between sessions.
	var left, right any
	if tracksDecode(a.Report, &left) != nil || tracksDecode(b.Report, &right) != nil {
		return false
	}
	l, _ := json.Marshal(left)
	r, _ := json.Marshal(right)
	return bytes.Equal(l, r)
}

func (s *server) scanLocalLibrary(ctx context.Context, library, job string, progress func(map[string]any) error) (map[string]any, error) {
	if !s.localScanEnabled() {
		return nil, errMediaLegacy
	}
	read, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer read.Rollback(ctx)
	before, err := scanLocalReadLibrary(ctx, read, library, false)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, scanValueError("로컬 라이브러리를 찾을 수 없습니다.")
	}
	if err != nil {
		return nil, err
	}
	rows, err := read.Query(ctx, `SELECT id,release_track_id,relative_path,size,mtime_ns,content_hash,status FROM file_assets WHERE library_id=$1`, library)
	if err != nil {
		return nil, err
	}
	existing := map[string]scanLocalExisting{}
	for rows.Next() {
		var item scanLocalExisting
		var relative string
		if err = rows.Scan(&item.ID, &item.Track, &relative, &item.Size, &item.Mtime, &item.Hash, &item.Status); err != nil {
			rows.Close()
			return nil, err
		}
		existing[relative] = item
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if err = read.Commit(ctx); err != nil {
		return nil, err
	}
	stage, err := newScanLocalStage()
	if err != nil {
		return nil, err
	}
	defer stage.close()
	report := map[string]any{"started_at": playbackStamp(time.Now()), "added": 0, "updated": 0, "moved": 0, "missing": 0, "unchanged": 0, "errors": []any{}}
	seen := map[string]bool{}
	failed := map[string]bool{}
	newHashes := map[string]int{}
	readBytes := int64(0)
	lastProgress := time.Time{}
	notify := func(step string, force bool) error {
		if progress == nil || !force && time.Since(lastProgress) < 5*time.Second {
			return ctx.Err()
		}
		lastProgress = time.Now()
		return progress(map[string]any{"stage": step, "files_seen": len(seen), "files_read": stage.count, "bytes_read": readBytes, "unchanged": report["unchanged"], "error_count": len(failed)})
	}
	if err = notify("reading", true); err != nil {
		return nil, err
	}
	root, walkErr := openLocalScanRoot(before.Root, before.Identity)
	if root != nil {
		defer root.close()
	}
	if errors.Is(walkErr, errOriginalUnsupported) {
		return nil, errMediaLegacy
	}
	if walkErr == nil {
		walkErr = root.walk(ctx, func(file scanLocalFile) error {
			seen[file.Relative] = true
			if err := notify("reading", false); err != nil {
				return err
			}
			if old, ok := existing[file.Relative]; ok && old.Size == file.Size && old.Mtime == file.MtimeNS {
				report["unchanged"] = report["unchanged"].(int) + 1
				return nil
			}
			tags, raw, err := s.metadata.extract(ctx, file, path.Base(strings.TrimSuffix(filepath.ToSlash(before.Root), "/")))
			var digest string
			if err == nil {
				digest, err = hashLocalScanFile(ctx, file)
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				failed[file.Relative] = true
				report["errors"] = append(report["errors"].([]any), map[string]any{"path": file.Relative, "message": scanFailureKind(err)})
				return nil
			}
			group, err := scanLocalGroup(file.Relative, tags)
			if err != nil {
				return err
			}
			search, err := scanLocalSearch(tags, file.Relative)
			if err != nil {
				return err
			}
			if err = stage.add(scanLocalStaged{Relative: file.Relative, Size: file.Size, Mtime: file.MtimeNS, Digest: digest, Group: group, Search: search, Tags: tags, Raw: raw}); err != nil {
				return err
			}
			if _, ok := existing[file.Relative]; !ok {
				newHashes[digest]++
			}
			count, err := strconv.ParseInt(file.Size, 10, 64)
			if err != nil || count < 0 || count > math.MaxInt64-readBytes {
				return scanValueError("스캔 읽기 크기를 계산할 수 없습니다.")
			}
			readBytes += count
			return nil
		})
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if walkErr == nil && len(existing) > 0 && len(seen) == 0 {
		walkErr = errOriginalUnavailable
	}
	if walkErr != nil {
		if !errors.Is(walkErr, errOriginalUnavailable) {
			return nil, walkErr
		}
		report["status"], report["message"] = "unavailable", "음악 폴더의 연결 또는 루트 식별 정보를 확인하세요. 누락 판정은 보류했습니다."
		return s.publishLocalUnavailable(ctx, before, job, report)
	}
	if err = notify("indexing", true); err != nil {
		return nil, err
	}
	if err = stage.writer.Flush(); err != nil {
		return nil, err
	}
	result, err := s.publishLocalScan(ctx, before, job, root, stage, existing, seen, failed, newHashes, report)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if errors.Is(err, errOriginalUnavailable) || errors.Is(err, errOriginalChanged) {
		// Publication has rolled back before entering this separate status-only
		// transaction. Never report rolled-back adds/merges as published work.
		for _, key := range []string{"added", "updated", "moved", "missing"} {
			report[key] = 0
		}
		for _, key := range []string{"album_groups", "album_group_version", "artist_identity_updates", "finished_at"} {
			delete(report, key)
		}
		report["status"], report["message"] = "unavailable", "스캔 게시 중 음악 폴더의 연결이 바뀌었습니다. 누락 판정은 보류했습니다."
		return s.publishLocalUnavailable(ctx, before, job, report)
	}
	return result, err
}

func (s *server) scanLocalFence(ctx context.Context, tx pgx.Tx, before scanLocalLibrary, job string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.scans != nil && s.scans.ctx.Err() != nil {
		return s.scans.ctx.Err()
	}
	current, err := scanLocalReadLibrary(ctx, tx, before.ID, true)
	if err != nil {
		return err
	}
	if !scanLocalSameLibrary(before, current) {
		return &coreHTTPError{409, "라이브러리 설정 또는 카탈로그가 변경됐습니다. 스캔을 다시 실행하세요."}
	}
	if job != "" {
		var status string
		if err = tx.QueryRow(ctx, `SELECT status FROM scan_jobs WHERE id=$1 AND library_id=$2 FOR UPDATE`, job, before.ID).Scan(&status); err != nil {
			return err
		}
		if status != "running" {
			return scanValueError("스캔 작업 소유권이 변경됐습니다.")
		}
	}
	return nil
}

func (s *server) scanLocalCommit(ctx context.Context, tx pgx.Tx) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.scans != nil && s.scans.ctx.Err() != nil {
		return s.scans.ctx.Err()
	}
	return tx.Commit(ctx)
}

func (s *server) publishLocalUnavailable(ctx context.Context, before scanLocalLibrary, job string, report map[string]any) (map[string]any, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err = s.scanLocalFence(ctx, tx, before, job); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	bump := 0
	if before.Status != "unavailable" {
		bump = 1
	}
	if _, err = tx.Exec(ctx, `UPDATE libraries SET status='unavailable',scan_report=$2,catalog_revision=catalog_revision+$3 WHERE id=$1`, before.ID, encoded, bump); err != nil {
		return nil, err
	}
	if bump != 0 {
		if _, err = tx.Exec(ctx, `UPDATE playback_sessions SET version=version+1,queue_version=queue_version+1`); err != nil {
			return nil, err
		}
	}
	if job != "" {
		if _, err = tx.Exec(ctx, `UPDATE scan_jobs SET status='failed',finished_at=$2,progress=$3,error=NULL WHERE id=$1 AND status='running'`, job, playbackStamp(time.Now()), encoded); err != nil {
			return nil, err
		}
	}
	if err = s.scanLocalCommit(ctx, tx); err != nil {
		return nil, err
	}
	return report, nil
}

func (s *server) publishLocalScan(ctx context.Context, before scanLocalLibrary, job string, root *scanLocalRoot, stage *scanLocalStage, existing map[string]scanLocalExisting, seen, failed map[string]bool, newHashes map[string]int, report map[string]any) (map[string]any, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err = s.scanLocalFence(ctx, tx, before, job); err != nil {
		return nil, err
	}
	if err = root.validate(); err != nil {
		return nil, err
	}
	// Compare and lock the small identity snapshot, never the metadata payload.
	policy, err := readArtistNamePolicy(ctx, tx, before.ID)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT id,release_track_id,relative_path,size,mtime_ns,content_hash,status FROM file_assets WHERE library_id=$1 FOR UPDATE`, before.ID)
	if err != nil {
		return nil, err
	}
	count := 0
	for rows.Next() {
		var item scanLocalExisting
		var relative string
		if err = rows.Scan(&item.ID, &item.Track, &relative, &item.Size, &item.Mtime, &item.Hash, &item.Status); err != nil {
			rows.Close()
			return nil, err
		}
		if old, ok := existing[relative]; !ok || old != item {
			rows.Close()
			return nil, scanValueError("스캔 중 기존 파일 목록이 변경됐습니다. 다시 스캔하세요.")
		}
		count++
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if count != len(existing) {
		return nil, scanValueError("스캔 중 기존 파일 목록이 변경됐습니다. 다시 스캔하세요.")
	}
	missingHashes := map[string][]scanLocalExisting{}
	for relative, item := range existing {
		if !seen[relative] {
			missingHashes[item.Hash] = append(missingHashes[item.Hash], item)
		}
	}
	movedIDs := map[string]bool{}
	decoder := json.NewDecoder(io.NewSectionReader(stage.file, 0, stage.bytes))
	decoder.UseNumber()
	for {
		var item scanLocalStaged
		if err = decoder.Decode(&item); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, err
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		asset, found := existing[item.Relative]
		moved := false
		if !found && len(missingHashes[item.Digest]) == 1 && newHashes[item.Digest] == 1 {
			asset = missingHashes[item.Digest][0]
			found, moved = true, true
			movedIDs[asset.ID] = true
		}
		releaseID, err := documentID()
		if err != nil {
			return nil, err
		}
		var release string
		if err = tx.QueryRow(ctx, `INSERT INTO releases(id,library_id,grouping_key,title) VALUES($1,$2,$3,$4) ON CONFLICT(library_id,grouping_key) DO UPDATE SET grouping_key=excluded.grouping_key RETURNING id`, releaseID, before.ID, item.Group, item.Tags["album"]).Scan(&release); err != nil {
			return nil, err
		}
		tags, err := json.Marshal(item.Tags)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(item.Raw)
		if err != nil {
			return nil, err
		}
		if found {
			if _, err = tx.Exec(ctx, `UPDATE release_tracks SET release_id=$2 WHERE id=$1`, asset.Track, release); err != nil {
				return nil, err
			}
			if _, err = tx.Exec(ctx, `UPDATE file_assets SET relative_path=$2,size=$3,mtime_ns=$4,content_hash=$5,status='available',tags=$6,raw_tags=$7,search_text=$8 WHERE id=$1`, asset.ID, item.Relative, item.Size, item.Mtime, item.Digest, tags, raw, item.Search); err != nil {
				return nil, err
			}
			key := "updated"
			if moved {
				key = "moved"
			}
			report[key] = report[key].(int) + 1
		} else {
			recording, err := documentID()
			if err != nil {
				return nil, err
			}
			asset.Track, err = documentID()
			if err != nil {
				return nil, err
			}
			asset.ID, err = documentID()
			if err != nil {
				return nil, err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO recordings(id) VALUES($1)`, recording); err != nil {
				return nil, err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO release_tracks(id,release_id,recording_id) VALUES($1,$2,$3)`, asset.Track, release, recording); err != nil {
				return nil, err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,catalog_duplicate,tags,raw_tags,search_text,added_at) VALUES($1,$2,$3,$4,$5,$6,$7,'available',false,$8,$9,$10,$11)`, asset.ID, before.ID, asset.Track, item.Relative, item.Size, item.Mtime, item.Digest, tags, raw, item.Search, playbackStamp(time.Now())); err != nil {
				return nil, err
			}
			report["added"] = report["added"].(int) + 1
		}
		if err = scanIndexArtists(ctx, tx, asset.ID, before.ID, item.Tags, item.Raw, policy); err != nil {
			return nil, err
		}
		if err = scanRefreshCatalog(ctx, tx, asset.ID, item.Tags); err != nil {
			return nil, err
		}
	}
	for relative, item := range existing {
		if movedIDs[item.ID] {
			continue
		}
		status := item.Status
		if seen[relative] && !failed[relative] {
			status = "available"
		} else if !seen[relative] && len(failed) == 0 {
			status = "missing"
			report["missing"] = report["missing"].(int) + 1
		}
		if status != item.Status {
			if _, err = tx.Exec(ctx, `UPDATE file_assets SET status=$2 WHERE id=$1`, item.ID, status); err != nil {
				return nil, err
			}
		}
	}
	report["status"] = "complete"
	if len(failed) > 0 {
		report["status"] = "partial"
	}
	var prior map[string]any
	if err = tracksDecode(before.Report, &prior); err != nil {
		return nil, err
	}
	pending, _ := prior["album_groups"].(map[string]any)
	doAlbums := len(failed) == 0 && (before.Status != "complete" || !scanLocalOne(prior["album_group_version"]) || scanLocalModified(report) || tracksTruth(pending["deferred"]) || tracksTruth(pending["conflicts"]))
	if err = root.validate(); err != nil {
		return nil, err
	}
	reconciled, err := scanReconcileLocal(ctx, tx, before.ID, doAlbums)
	if err != nil {
		return nil, err
	}
	for key, value := range reconciled {
		report[key] = value
	}
	if _, ok := report["artist_identity_updates"]; !ok {
		return nil, scanValueError("아티스트 재조정 결과가 없습니다.")
	}
	if len(failed) == 0 {
		if !doAlbums {
			report["album_groups"] = map[string]any{"merged": 0, "duplicates": 0, "deferred": 0, "conflicts": 0, "skipped_unchanged": true}
		}
		if _, ok := report["album_groups"]; !ok {
			return nil, scanValueError("앨범 재조정 결과가 없습니다.")
		}
		report["album_group_version"] = 1
	}
	report["finished_at"] = playbackStamp(time.Now())
	encoded, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	bump := 0
	if before.Status != report["status"] || scanLocalModified(report) {
		bump = 1
	}
	if _, err = tx.Exec(ctx, `UPDATE libraries SET status=$2,last_scan=$3,scan_report=$4,catalog_revision=catalog_revision+$5 WHERE id=$1`, before.ID, report["status"], report["finished_at"], encoded, bump); err != nil {
		return nil, err
	}
	if bump != 0 {
		if _, err = tx.Exec(ctx, `UPDATE playback_sessions SET version=version+1,queue_version=queue_version+1`); err != nil {
			return nil, err
		}
	}
	if job != "" {
		if _, err = tx.Exec(ctx, `UPDATE scan_jobs SET status=$2,finished_at=$3,progress=$4,error=NULL WHERE id=$1 AND status='running'`, job, report["status"], report["finished_at"], encoded); err != nil {
			return nil, err
		}
	}
	if err = root.validate(); err != nil {
		return nil, err
	}
	if err = s.scanLocalCommit(ctx, tx); err != nil {
		return nil, err
	}
	return report, nil
}

func scanLocalModified(report map[string]any) bool {
	for _, key := range []string{"added", "updated", "moved", "missing"} {
		if value, _ := report[key].(int); value != 0 {
			return true
		}
	}
	return false
}
func scanLocalOne(value any) bool {
	switch value := value.(type) {
	case float64:
		return value == 1
	case int:
		return value == 1
	case json.Number:
		return value == "1"
	}
	return false
}
