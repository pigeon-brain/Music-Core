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
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var errLocalScanFenceSnapshot = errors.New("local scan publication snapshot changed")

type scanLocalLibrary struct {
	ID, Name, Root, Identity, Status string
	Last                             *string
	Report                           []byte
	Revision                         int64
}

type scanLocalExisting struct{ ID, Track, Relative, Size, Mtime, Hash, Status, Album, Release string }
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
		return s.scanLocalLibrary(ctx, library, job, scanOperation{}, progress)
	}
	return nil, errMediaLegacy
}

func scanLocalGroup(relative string, tags map[string]any) (string, error) {
	album, ok := tags["album"].(string)
	if !ok {
		return "", scanValueError("앨범 메타데이터가 올바르지 않습니다.")
	}
	digest := scanLocalAlbumScope(relative, album)
	if edition := scanLocalMusicBrainzReleaseID(tags["musicbrainz_release_id"]); edition != "" {
		prefix := scanLocalEditionGroupPrefix + strings.ReplaceAll(edition, "-", "") + ":"
		return prefix + digest[:64-len(prefix)], nil
	}
	return digest, nil
}

func scanLocalAlbumScope(relative, album string) string {
	parent := path.Dir(relative)
	normalizedAlbum := normalized(album)
	for folder := parent; folder != "." && folder != "/"; folder = path.Dir(folder) {
		if normalizedAlbum != "" && normalized(path.Base(folder)) == normalizedAlbum {
			parent = folder
			break
		}
	}
	digest := sha256.Sum256([]byte(parent + "\n" + album))
	return hex.EncodeToString(digest[:])
}

func manualAlbumEditionAnchor(scope, edition string) string {
	digest := sha256.Sum256([]byte(scope + ":" + edition))
	return albumManualEditionPrefix + hex.EncodeToString(digest[:16]) + ":"
}

func findManualAlbumEdition(ctx context.Context, tx pgx.Tx, library, relative string, tags map[string]any) (string, error) {
	edition := scanLocalMusicBrainzReleaseID(tags["musicbrainz_release_id"])
	if edition == "" {
		return "", nil
	}
	album, ok := tags["album"].(string)
	if !ok || album == "" {
		return "", nil
	}
	anchor := manualAlbumEditionAnchor(scanLocalAlbumScope(relative, album), edition)
	// Multiple corrections may deliberately keep the same scoped evidence
	// in separate releases. A future scan cannot choose between them.
	var release string
	err := tx.QueryRow(ctx, `SELECT COALESCE(min(id),'') FROM
 (SELECT id FROM releases WHERE library_id=$1 AND grouping_key BETWEEN $2 AND $3
  AND grouping_key LIKE $4 LIMIT 2) candidates
 HAVING count(*)=1`, library, anchor+"0000000000000", anchor+"fffffffffffff", anchor+"%").Scan(&release)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return release, err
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

func (s *server) scanLocalLibrary(ctx context.Context, library, job string, operation scanOperation, progress func(map[string]any) error) (map[string]any, error) {
	if !s.localScanEnabled() {
		return nil, errMediaLegacy
	}
	read, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer read.Rollback(ctx)
	if err = fenceScanRetry(ctx, read, job, library); err != nil {
		return nil, err
	}
	before, err := scanLocalReadLibrary(ctx, read, library, false)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, scanValueError("로컬 라이브러리를 찾을 수 없습니다.")
	}
	if err != nil {
		return nil, err
	}
	folder := operation.FolderPath
	if folder != "" && before.Status == "unavailable" {
		return nil, scanCategorize(scanStorageUnavailable, &coreHTTPError{409, "음악 폴더를 다시 연결하고 라이브러리 전체를 스캔해 주세요."})
	}
	rows, err := read.Query(ctx, scanLocalAssetSnapshotSQL, library, folder)
	if err != nil {
		return nil, err
	}
	existing := map[string]scanLocalExisting{}
	available := 0
	for rows.Next() {
		var item scanLocalExisting
		if err = scanLocalReadAssetSnapshot(rows, &item); err != nil {
			rows.Close()
			return nil, err
		}
		existing[item.Relative] = item
		if item.Status == "available" {
			available++
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if err = read.Commit(ctx); err != nil {
		return nil, err
	}
	report := map[string]any{"started_at": playbackStamp(time.Now()), "added": 0, "updated": 0, "moved": 0, "missing": 0, "unchanged": 0, "errors": []any{}}
	fs, staged, walkErr := s.stageLocalScan(ctx, before, operation, existing, available, report["started_at"].(string), progress)
	if fs != nil {
		defer fs.finish(ctx)
	}
	if staged.stage != nil {
		defer staged.stage.close()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if errors.Is(walkErr, errOriginalUnsupported) {
		return nil, errMediaLegacy
	}
	if walkErr != nil {
		if !errors.Is(walkErr, errOriginalUnavailable) {
			return nil, walkErr
		}
		if folder != "" {
			return nil, scanCategorize(scanFailureCodeOf(walkErr), scanLocalScopeUnavailable())
		}
		if staged.report != nil {
			report = staged.report
		}
		report["status"], report["message"] = "unavailable", "음악 폴더의 연결 또는 루트 식별 정보를 확인하세요. 누락 판정은 보류했습니다."
		return s.publishLocalUnavailable(ctx, before, job, report, scanFailureCodeOf(walkErr))
	}
	report = staged.report
	if progress != nil {
		if err := progress(staged.progress.view("indexing", operation)); err != nil {
			return nil, err
		}
	}
	result, err := s.publishLocalScan(ctx, before, job, folder, fs, staged, existing, report)
	if errors.Is(err, errLocalScanFenceSnapshot) && ctx.Err() == nil {
		// A writer committed while the fence waited. The failed attempt did
		// not consume staged data or change the report.
		result, err = s.publishLocalScan(ctx, before, job, folder, fs, staged, existing, report)
		if errors.Is(err, errLocalScanFenceSnapshot) {
			return nil, scanLocalFenceConflict()
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if errors.Is(err, errOriginalUnavailable) || errors.Is(err, errOriginalChanged) {
		code := scanFailureCodeOf(err)
		if folder != "" {
			return nil, scanCategorize(code, scanLocalScopeUnavailable())
		}
		// Publication has rolled back before entering this separate status-only
		// transaction. Never report rolled-back adds/merges as published work.
		for _, key := range []string{"added", "updated", "moved", "missing"} {
			report[key] = 0
		}
		for _, key := range []string{"album_groups", "album_group_version", "artist_identity_updates", "artist_tag_version", "artist_tag_files", "r128_tag_version", "root_identity_verified", "finished_at"} {
			delete(report, key)
		}
		report["status"], report["message"] = "unavailable", "스캔 게시 중 음악 폴더의 연결이 바뀌었습니다. 누락 판정은 보류했습니다."
		return s.publishLocalUnavailable(ctx, before, job, report, code)
	}
	return result, err
}

func scanLocalFenceConflict() error {
	return scanCategorize(scanSourceChanged, &coreHTTPError{409, "스캔 중 앨범 설정 또는 카탈로그가 변경됐습니다. 스캔을 다시 실행하세요."})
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
		var postgres *pgconn.PgError
		if errors.As(err, &postgres) && postgres.Code == "40001" {
			return errLocalScanFenceSnapshot
		}
		return err
	}
	if !scanLocalSameLibrary(before, current) {
		return scanCategorize(scanSourceChanged, &coreHTTPError{409, "라이브러리 설정 또는 카탈로그가 변경됐습니다. 스캔을 다시 실행하세요."})
	}
	if err = fenceScanRetry(ctx, tx, job, before.ID); err != nil {
		return err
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

func (s *server) publishLocalUnavailable(ctx context.Context, before scanLocalLibrary, job string, report map[string]any, failure scanFailureCode) (map[string]any, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err = s.scanLocalFence(ctx, tx, before, job); err != nil {
		if errors.Is(err, errLocalScanFenceSnapshot) {
			return nil, scanLocalFenceConflict()
		}
		return nil, err
	}
	var prior map[string]any
	if tracksDecode(before.Report, &prior) == nil {
		if version := playbackInteger(prior["artist_tag_version"]); version > 0 {
			report["artist_tag_version"] = version
		}
		if scanLocalOne(prior["r128_tag_version"]) {
			report["r128_tag_version"] = 1
		}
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
		jobProgress, err := scanTerminalProgress(encoded, failure, nil)
		if err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `UPDATE scan_jobs SET status='failed',finished_at=$2,progress=$3,error=NULL WHERE id=$1 AND status='running'`, job, playbackStamp(time.Now()), jobProgress); err != nil {
			return nil, err
		}
	}
	if err = s.scanLocalCommit(ctx, tx); err != nil {
		return nil, err
	}
	return report, nil
}

const scanLocalAssetSnapshotSQL = `SELECT a.id,a.release_track_id,a.relative_path,a.size,a.mtime_ns,a.content_hash,a.status,
 coalesce(a.tags->>'album',''),t.release_id
FROM file_assets a JOIN release_tracks t ON t.id=a.release_track_id
WHERE a.library_id=$1 AND ($2='' OR starts_with(a.relative_path,$2||'/'))`

func scanLocalReadAssetSnapshot(row pgx.Row, item *scanLocalExisting) error {
	return row.Scan(&item.ID, &item.Track, &item.Relative, &item.Size, &item.Mtime,
		&item.Hash, &item.Status, &item.Album, &item.Release)
}

func scanLocalScopeUnavailable() error {
	return &coreHTTPError{409, "선택한 폴더가 비어 있거나 연결이 바뀌었습니다. 기존 곡 목록을 유지했습니다."}
}

func rollbackScanPublication(ctx context.Context, tx pgx.Tx) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = tx.Rollback(cleanup)
}

func (s *server) publishLocalScan(ctx context.Context, before scanLocalLibrary, job, folder string, fs *scanLocalFS, staged scanLocalReadResult, existing map[string]scanLocalExisting, report map[string]any) (map[string]any, error) {
	stage, seen, failed, newHashes := staged.stage, staged.seen, staged.failed, staged.newHashes
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return nil, err
	}
	defer rollbackScanPublication(ctx, tx)
	if err = s.scanLocalFence(ctx, tx, before, job); err != nil {
		return nil, err
	}
	if err = fs.call(ctx, func(root *scanLocalRoot) error { return root.validatePublication() }); err != nil {
		return nil, err
	}
	// Compare and lock the small identity snapshot, never the metadata payload.
	policy, err := readArtistNamePolicy(ctx, tx, before.ID)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, scanLocalAssetSnapshotSQL+` FOR UPDATE OF a`, before.ID, folder)
	if err != nil {
		return nil, err
	}
	count := 0
	for rows.Next() {
		var item scanLocalExisting
		if err = scanLocalReadAssetSnapshot(rows, &item); err != nil {
			rows.Close()
			return nil, err
		}
		if old, ok := existing[item.Relative]; !ok || old != item {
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
	protectedAlbums := map[string]bool{}
	decoder := json.NewDecoder(io.NewSectionReader(stage.file, 0, stage.bytes))
	decoder.UseNumber()
	var release, releaseGroup string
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
		// An edition-only metadata change cannot detach an existing track.
		// Preserve ordinary album title/folder edits when the source album
		// has neither competing editions nor state owned by a user.
		attach := !found
		if found && asset.Album != "" &&
			scanLocalAlbumScope(asset.Relative, asset.Album) != scanLocalAlbumScope(item.Relative, item.Tags["album"].(string)) {
			protect, checked := protectedAlbums[asset.Release]
			if !checked {
				protect, err = scanLocalProtectExistingAlbum(ctx, tx, asset.Release)
				if err != nil {
					return nil, err
				}
				protectedAlbums[asset.Release] = protect
			}
			attach = !protect
		}
		if attach && (release == "" || releaseGroup != item.Group) {
			release, err = findManualAlbumEdition(ctx, tx, before.ID, item.Relative, item.Tags)
			if err != nil {
				return nil, err
			}
			if release == "" {
				releaseID, err := documentID()
				if err != nil {
					return nil, err
				}
				if err = tx.QueryRow(ctx, `INSERT INTO releases(id,library_id,grouping_key,title) VALUES($1,$2,$3,$4) ON CONFLICT(library_id,grouping_key) DO UPDATE SET grouping_key=excluded.grouping_key RETURNING id`, releaseID, before.ID, item.Group, item.Tags["album"]).Scan(&release); err != nil {
					return nil, err
				}
			}
			releaseGroup = item.Group
		}
		tags, err := json.Marshal(item.Tags)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(item.Raw)
		if err != nil {
			return nil, err
		}
		batch := &pgx.Batch{}
		if found {
			if attach && asset.Release != release {
				batch.Queue(`UPDATE release_tracks SET release_id=$2 WHERE id=$1`, asset.Track, release)
			}
			batch.Queue(`UPDATE file_assets SET relative_path=$2,size=$3,mtime_ns=$4,content_hash=$5,status='available',tags=$6,raw_tags=$7,search_text=$8 WHERE id=$1`, asset.ID, item.Relative, item.Size, item.Mtime, item.Digest, tags, raw, item.Search)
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
			batch.Queue(`INSERT INTO recordings(id) VALUES($1)`, recording)
			batch.Queue(`INSERT INTO release_tracks(id,release_id,recording_id) VALUES($1,$2,$3)`, asset.Track, release, recording)
			batch.Queue(`INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,catalog_duplicate,tags,raw_tags,search_text,added_at) VALUES($1,$2,$3,$4,$5,$6,$7,'available',false,$8,$9,$10,$11)`, asset.ID, before.ID, asset.Track, item.Relative, item.Size, item.Mtime, item.Digest, tags, raw, item.Search, playbackStamp(time.Now()))
			report["added"] = report["added"].(int) + 1
		}
		if err = tx.SendBatch(ctx, batch).Close(); err != nil {
			return nil, err
		}
		if err = scanIndexTrackArtists(ctx, tx, asset.ID, asset.Track, !found, item.Tags, item.Raw, policy); err != nil {
			return nil, err
		}
		if err = scanRefreshCatalog(ctx, tx, asset.ID, item.Tags); err != nil {
			return nil, err
		}
	}
	// The missing count describes the resulting catalog. Only a change of
	// availability, including an unchanged file coming back, invalidates views.
	catalogChanged := scanLocalFilesWritten(report)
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
			catalogChanged = true
		}
	}
	report["status"] = "complete"
	if len(failed) > 0 {
		report["status"] = "partial"
	}
	if folder == "" {
		var prior map[string]any
		if err = tracksDecode(before.Report, &prior); err != nil {
			return nil, err
		}
		pending, _ := prior["album_groups"].(map[string]any)
		doAlbums := len(failed) == 0 && (before.Status != "complete" || !scanLocalOne(prior["album_group_version"]) || catalogChanged || tracksTruth(prior["scoped_scan_pending"]) || tracksTruth(pending["deferred"]) || tracksTruth(pending["conflicts"]))
		if err = fs.call(ctx, func(root *scanLocalRoot) error { return root.validate() }); err != nil {
			return nil, err
		}
		if scanLocalOne(prior["r128_tag_version"]) {
			report["r128_tag_version"] = 1
		} else if len(failed) == 0 {
			report["r128_tag_version"] = 1
			if len(existing) > 0 {
				count, backfillErr := scanBackfillR128Tags(ctx, tx, before.ID)
				if backfillErr != nil {
					return nil, backfillErr
				}
				catalogChanged = catalogChanged || count > 0
			}
		}
		artistTagVersion := playbackInteger(prior["artist_tag_version"])
		if artistTagVersion > 0 {
			report["artist_tag_version"] = artistTagVersion
		}
		if artistTagVersion < scanArtistTagBackfillVersion && len(failed) == 0 {
			report["artist_tag_version"] = scanArtistTagBackfillVersion
			if len(existing) > 0 {
				count, backfillErr := scanBackfillArtistTags(ctx, tx, before.ID, policy, artistTagVersion < scanExtraArtistTagVersion)
				if backfillErr != nil {
					return nil, backfillErr
				}
				report["artist_tag_files"] = count
				catalogChanged = catalogChanged || count > 0
			}
		}
		reconciled, err := scanReconcileLocal(ctx, tx, before.ID, doAlbums, fs)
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
	}
	if staged.identity != before.Identity {
		report["root_identity_verified"] = true
	}
	report["finished_at"] = playbackStamp(time.Now())
	encoded, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	bump := 0
	if folder == "" {
		if before.Status != report["status"] || catalogChanged {
			bump = 1
		}
		if _, err = tx.Exec(ctx, `UPDATE libraries SET status=$2,last_scan=$3,scan_report=$4,catalog_revision=catalog_revision+$5,root_identity=$6 WHERE id=$1`, before.ID, report["status"], report["finished_at"], encoded, bump, staged.identity); err != nil {
			return nil, err
		}
	} else if catalogChanged {
		bump = 1
		// Full-library reconciliation can touch other folders. Preserve the
		// last full scan's status and defer that work to the next full scan.
		if _, err = tx.Exec(ctx, `UPDATE libraries SET catalog_revision=catalog_revision+1,
 scan_report=(scan_report::jsonb || '{"scoped_scan_pending":true}'::jsonb)::json WHERE id=$1`, before.ID); err != nil {
			return nil, err
		}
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
	if err = fs.call(ctx, func(root *scanLocalRoot) error { return root.validatePublication() }); err != nil {
		return nil, err
	}
	if err = s.scanLocalCommit(ctx, tx); err != nil {
		return nil, err
	}
	return report, nil
}

func scanLocalFilesWritten(report map[string]any) bool {
	for _, key := range []string{"added", "updated", "moved"} {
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
