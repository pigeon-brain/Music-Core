package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

type scanRemoteStaged struct {
	ID       string         `json:"id"`
	Skip     bool           `json:"skip,omitempty"`
	Tags     map[string]any `json:"tags,omitempty"`
	Raw      map[string]any `json:"raw,omitempty"`
	Revision string         `json:"revision,omitempty"`
	Group    string         `json:"group,omitempty"`
	Size     string         `json:"size,omitempty"`
	Cover    *string        `json:"cover,omitempty"`
	Search   string         `json:"search,omitempty"`
}

type scanStagePosition struct{ offset, length int64 }

type scanRemoteStage struct {
	file        *os.File
	directory   string
	writer      *bufio.Writer
	bytes       int64
	seen        map[[32]byte][]scanStagePosition
	seenCount   int
	files       int
	sourceBytes int
}

func newScanRemoteStage() (*scanRemoteStage, error) {
	directory, err := os.MkdirTemp("", "musiccore-go-scan-")
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(directory, "metadata.ndjson"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		os.RemoveAll(directory)
		return nil, err
	}
	return &scanRemoteStage{file: file, directory: directory, writer: bufio.NewWriterSize(file, 64<<10), seen: make(map[[32]byte][]scanStagePosition)}, nil
}

func (stage *scanRemoteStage) close() { _ = stage.file.Close(); _ = os.RemoveAll(stage.directory) }

func (stage *scanRemoteStage) add(library string, song map[string]any) error {
	if stage.seenCount >= 100000 {
		return scanValueError("한 번에 가져올 수 있는 곡 수를 초과했습니다.")
	}
	tags, raw, skip, err := scanRemoteMetadata(song)
	if err != nil {
		return scanValueError(err.Error())
	}
	id, _ := song["id"].(string)
	digest := sha256.Sum256([]byte(id))
	for _, position := range stage.seen[digest] {
		if err := stage.writer.Flush(); err != nil {
			return err
		}
		var previous scanRemoteStaged
		if err = json.NewDecoder(io.NewSectionReader(stage.file, position.offset, position.length)).Decode(&previous); err != nil {
			return err
		}
		if previous.ID == id {
			return scanValueError("Navidrome 검색 결과가 반복됐습니다. 이번 동기화를 취소합니다.")
		}
	}
	item := scanRemoteStaged{ID: id, Skip: skip}
	songBytes := 0
	if !skip {
		count, err := scanRemoteSongBytes(song)
		if err != nil {
			return scanValueError(err.Error())
		}
		if count > 128<<20-stage.sourceBytes {
			return scanValueError("원격 음악 목록이 128 MiB 한도를 초과했습니다.")
		}
		songBytes = count
		item.Tags, item.Raw = tags, raw
		item.Revision, err = scanRemoteRevision(library, id, raw)
		if err != nil {
			return scanValueError(err.Error())
		}
		key := sha256.Sum256([]byte("album:" + scanRemoteText(song["albumId"], "song:"+id)))
		item.Group = hex.EncodeToString(key[:])
		value, err := scanRemoteNumber(song["size"])
		if err != nil {
			return scanValueError(err.Error())
		}
		if value == nil {
			item.Size = "0"
		} else {
			item.Size, err = scanRemoteIntegerString(value)
			if err != nil {
				return err
			}
		}
		if cover := scanRemoteText(song["coverArt"], ""); cover != "" {
			item.Cover = &cover
		}
		item.Search, err = scanRemoteSearchText(tags)
		if err != nil {
			return scanValueError(err.Error())
		}
	}
	encoded, err := json.Marshal(item)
	if err != nil {
		return scanValueError("원격 메타데이터를 저장할 수 없습니다.")
	}
	encoded = append(encoded, '\n')
	// Derived staging contains two metadata views but no original audio/artwork.
	if int64(len(encoded)) > 512<<20-stage.bytes {
		return scanValueError("원격 스캔 임시 목록 크기 한도를 초과했습니다.")
	}
	position := scanStagePosition{stage.bytes, int64(len(encoded))}
	if _, err = stage.writer.Write(encoded); err != nil {
		return err
	}
	stage.seen[digest] = append(stage.seen[digest], position)
	stage.bytes += position.length
	stage.seenCount++
	if !skip {
		stage.sourceBytes += songBytes
		stage.files++
	}
	return nil
}

func scanRemoteIntegerString(value any) (string, error) {
	switch value := value.(type) {
	case json.Number:
		if _, err := strconv.ParseInt(string(value), 10, 64); err == nil {
			return string(value), nil
		}
		// Python int(float) truncates; integer json.Number must retain full precision.
		if !stringsContainsFloat(string(value)) {
			return string(value), nil
		}
		f, err := value.Float64()
		if err != nil {
			return "", scanValueError("원격 크기를 읽을 수 없습니다.")
		}
		return scanFloatInteger(f)
	case float64:
		return scanFloatInteger(value)
	case int:
		return strconv.Itoa(value), nil
	case int64:
		return strconv.FormatInt(value, 10), nil
	default:
		return "", scanValueError("원격 크기를 읽을 수 없습니다.")
	}
}

func stringsContainsFloat(value string) bool {
	for _, r := range value {
		if r == '.' || r == 'e' || r == 'E' {
			return true
		}
	}
	return false
}
func scanFloatInteger(value float64) (string, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "", scanValueError("원격 크기를 읽을 수 없습니다.")
	}
	integer, _ := big.NewFloat(value).Int(nil)
	return integer.String(), nil
}

func (s *server) scanRemoteLibrary(parent context.Context, library, job string, progress func(map[string]any) error) (map[string]any, error) {
	ctx, stop := context.WithTimeout(parent, 600*time.Second)
	defer stop()
	var before sourceRegistryRecord
	before.id = library
	err := s.pool.QueryRow(ctx, `SELECT s.kind,s.url,s.username,s.credential,s.enabled,s.generation,l.name FROM remote_sources s JOIN libraries l ON l.id=s.library_id WHERE s.library_id=$1`, library).Scan(&before.kind, &before.base, &before.username, &before.credential, &before.enabled, &before.generation, &before.name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, scanValueError("원격 저장소를 찾을 수 없습니다.")
	}
	if err != nil {
		return nil, err
	}
	if err = fenceScanRetry(ctx, s.pool, job, library); err != nil {
		return nil, err
	}
	if !before.enabled {
		return nil, scanCategorize(scanSourceChanged, &coreHTTPError{409, "이 음악 저장소의 연결이 꺼져 있습니다."})
	}
	if before.kind != "navidrome" || s.remote == nil {
		return nil, errMediaLegacy
	}
	base, err := sourceRegistryURL(before.base)
	if err != nil {
		return nil, errMediaLegacy
	}
	password, err := remoteSourcePassword(s.mediaSecret, library, before.credential)
	if err != nil {
		return nil, scanCategorize(scanAuthentication, err)
	}
	stage, err := newScanRemoteStage()
	if err != nil {
		return nil, err
	}
	defer stage.close()
	for offset := 0; offset < 1000000; offset += 500 {
		result, err := sourceRegistryRead(ctx, s.remote, base, before.username, password, "search3", url.Values{"query": {""}, "songCount": {"500"}, "songOffset": {strconv.Itoa(offset)}, "albumCount": {"0"}, "artistCount": {"0"}}, 0)
		if err != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil, ctx.Err()
			}
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, scanCategorize(scanTimeout, scanValueError("추천 요청 대기 시간이 끝났습니다."))
			}
			if failure := scanPublicHTTPFailure(err); failure != nil {
				return nil, scanCategorize(scanFailureCodeOf(err), scanValueError(failure.Message))
			}
			return nil, err
		}
		container, exists := result["searchResult3"]
		if exists {
			if _, ok := container.(map[string]any); !ok {
				return nil, scanCategorize(scanInvalidFormat, &scanFailure{"AttributeError", "원격 음악 응답 형식이 올바르지 않습니다."})
			}
		}
		var songs []any
		if container != nil {
			value := container.(map[string]any)["song"]
			if value != nil {
				var ok bool
				songs, ok = value.([]any)
				if !ok {
					return nil, scanCategorize(scanInvalidFormat, &scanFailure{"TypeError", "원격 음악 응답 형식이 올바르지 않습니다."})
				}
			}
		}
		if len(songs) == 0 {
			break
		}
		for _, value := range songs {
			song, ok := value.(map[string]any)
			if !ok {
				return nil, scanCategorize(scanInvalidFormat, scanValueError("서버가 유효하지 않은 곡 ID를 반환했습니다."))
			}
			prior := stage.files
			if err = stage.add(library, song); err != nil {
				var value *scanFailure
				if errors.As(err, &value) && value.kind == "ValueError" {
					err = scanCategorize(scanInvalidFormat, err)
				}
				return nil, err
			}
			if progress != nil && stage.files != prior && stage.files%500 == 0 {
				if err = progress(map[string]any{"stage": "reading", "files_seen": stage.files, "bytes_read": stage.sourceBytes}); err != nil {
					return nil, err
				}
			}
		}
		if offset+500 >= 1000000 {
			return nil, scanValueError("한 번에 가져올 수 있는 곡 수를 초과했습니다.")
		}
	}
	if progress != nil {
		if err = progress(map[string]any{"stage": "indexing", "files_seen": stage.files, "bytes_read": stage.sourceBytes}); err != nil {
			return nil, err
		}
	}
	if err = stage.writer.Flush(); err != nil {
		return nil, err
	}
	return s.publishRemoteScan(ctx, before, job, stage)
}

func (s *server) publishRemoteScan(ctx context.Context, before sourceRegistryRecord, job string, stage *scanRemoteStage) (map[string]any, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var current sourceRegistryRecord
	current.id = before.id
	err = tx.QueryRow(ctx, `SELECT s.kind,s.url,s.username,s.credential,s.enabled,s.generation,l.name FROM remote_sources s JOIN libraries l ON l.id=s.library_id WHERE s.library_id=$1 FOR UPDATE OF s,l`, before.id).Scan(&current.kind, &current.base, &current.username, &current.credential, &current.enabled, &current.generation, &current.name)
	if err != nil {
		return nil, err
	}
	if current != before {
		return nil, scanCategorize(scanSourceChanged, &coreHTTPError{409, "저장소 설정이 변경됐습니다. 목록을 다시 갱신하세요."})
	}
	if err = fenceScanRetry(ctx, tx, job, before.id); err != nil {
		return nil, err
	}
	if job != "" {
		var status string
		err = tx.QueryRow(ctx, `SELECT status FROM scan_jobs WHERE id=$1 AND library_id=$2 FOR UPDATE`, job, before.id).Scan(&status)
		if err != nil {
			return nil, err
		}
		if status != "running" {
			return nil, scanValueError("스캔 작업 소유권이 변경됐습니다.")
		}
	}
	// TEMP seen IDs and PostgreSQL anti-join avoid retaining all catalog rows.
	_, err = tx.Exec(ctx, `CREATE TEMP TABLE scan_remote_seen(id text PRIMARY KEY) ON COMMIT DROP`)
	if err != nil {
		return nil, err
	}
	report := map[string]any{"started_at": playbackStamp(time.Now()), "added": 0, "updated": 0, "unchanged": 0, "missing": 0, "errors": []any{}}
	decoder := json.NewDecoder(io.NewSectionReader(stage.file, 0, stage.bytes))
	decoder.UseNumber()
	for {
		var item scanRemoteStaged
		if err = decoder.Decode(&item); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, err
		}
		if item.Skip {
			continue
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO scan_remote_seen VALUES($1)`, item.ID); err != nil {
			return nil, err
		}
		releaseID, err := documentID()
		if err != nil {
			return nil, err
		}
		var release string
		err = tx.QueryRow(ctx, `INSERT INTO releases(id,library_id,grouping_key,title) VALUES($1,$2,$3,$4) ON CONFLICT(library_id,grouping_key) DO UPDATE SET title=excluded.title RETURNING id`, releaseID, before.id, item.Group, item.Tags["album"]).Scan(&release)
		if err != nil {
			return nil, err
		}
		var asset, track, oldRevision, status string
		err = tx.QueryRow(ctx, `SELECT a.id,a.release_track_id,ra.revision,a.status FROM remote_assets ra JOIN file_assets a ON a.id=ra.asset_id WHERE ra.source_id=$1 AND ra.external_id=$2 AND a.library_id=$1 FOR UPDATE OF a,ra`, before.id, item.ID).Scan(&asset, &track, &oldRevision, &status)
		if err == nil && oldRevision == item.Revision && status == "available" {
			report["unchanged"] = report["unchanged"].(int) + 1
			continue
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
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
		if asset != "" {
			if _, err = tx.Exec(ctx, `UPDATE release_tracks SET release_id=$2 WHERE id=$1`, track, release); err != nil {
				return nil, err
			}
			if _, err = tx.Exec(ctx, `UPDATE file_assets SET relative_path=$2,size=$3,mtime_ns='0',content_hash='',status='available',tags=$4,raw_tags=$5,search_text=$6 WHERE id=$1`, asset, item.ID, item.Size, tags, raw, item.Search); err != nil {
				return nil, err
			}
			report["updated"] = report["updated"].(int) + 1
		} else {
			recording, err := documentID()
			if err != nil {
				return nil, err
			}
			track, err = documentID()
			if err != nil {
				return nil, err
			}
			asset, err = documentID()
			if err != nil {
				return nil, err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO recordings(id) VALUES($1)`, recording); err != nil {
				return nil, err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO release_tracks(id,release_id,recording_id) VALUES($1,$2,$3)`, track, release, recording); err != nil {
				return nil, err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,catalog_duplicate,tags,raw_tags,search_text,added_at) VALUES($1,$2,$3,$4,$5,'0','','available',false,$6,$7,$8,$9)`, asset, before.id, track, item.ID, item.Size, tags, raw, item.Search, playbackStamp(time.Now())); err != nil {
				return nil, err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO remote_assets(asset_id,source_id,external_id,revision,cover_id) VALUES($1,$2,$3,$4,$5)`, asset, before.id, item.ID, item.Revision, item.Cover); err != nil {
				return nil, err
			}
			report["added"] = report["added"].(int) + 1
		}
		if _, err = tx.Exec(ctx, `UPDATE remote_assets SET revision=$2,cover_id=$3 WHERE asset_id=$1`, asset, item.Revision, item.Cover); err != nil {
			return nil, err
		}
		if err = scanIndexArtists(ctx, tx, asset, before.id, item.Tags, item.Raw); err != nil {
			return nil, err
		}
		if err = scanRefreshCatalog(ctx, tx, asset, item.Tags); err != nil {
			return nil, err
		}
	}
	changed, err := tx.Exec(ctx, `UPDATE file_assets a SET status='missing' FROM remote_assets r WHERE r.asset_id=a.id AND r.source_id=$1 AND a.library_id=$1 AND a.status<>'missing' AND NOT EXISTS(SELECT 1 FROM scan_remote_seen seen WHERE seen.id=r.external_id)`, before.id)
	if err != nil {
		return nil, err
	}
	report["missing"] = int(changed.RowsAffected())
	report["status"] = "complete"
	report["finished_at"] = playbackStamp(time.Now())
	modified := report["added"].(int)+report["updated"].(int)+report["missing"].(int) > 0
	encoded, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `UPDATE libraries SET status='complete',last_scan=$2,scan_report=$3,catalog_revision=catalog_revision+$4 WHERE id=$1`, before.id, report["finished_at"], encoded, func() int {
		if modified {
			return 1
		}
		return 0
	}()); err != nil {
		return nil, err
	}
	if modified {
		if _, err = tx.Exec(ctx, `UPDATE playback_sessions SET version=version+1,queue_version=queue_version+1`); err != nil {
			return nil, err
		}
	}
	if job != "" {
		if _, err = tx.Exec(ctx, `UPDATE scan_jobs SET status='complete',finished_at=$2,progress=$3,error=NULL WHERE id=$1 AND status='running'`, job, playbackStamp(time.Now()), encoded); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return report, nil
}

func scanRefreshCatalog(ctx context.Context, tx pgx.Tx, asset string, tags map[string]any) error {
	var credit map[string]any
	var raw []byte
	if err := tx.QueryRow(ctx, `SELECT "values" FROM artist_indexes WHERE asset_id=$1`, asset).Scan(&raw); err != nil {
		return err
	}
	if err := tracksDecode(raw, &credit); err != nil {
		return err
	}
	values := make(map[string]any, len(tags)+len(credit))
	for k, v := range tags {
		values[k] = v
	}
	for k, v := range credit {
		values[k] = v
	}
	texts := map[string][]string{}
	for _, key := range []string{"title", "artist", "album", "album_artist", "genre", "composer", "label", "codec"} {
		value := values[key]
		if value == nil {
			continue
		}
		if text, ok := value.(string); ok && text == "" {
			continue
		}
		items, ok := value.([]any)
		if !ok {
			if names, ok := value.([]string); ok {
				items = make([]any, len(names))
				for i, name := range names {
					items[i] = name
				}
			} else {
				items = []any{value}
			}
		}
		if len(items) == 0 {
			continue
		}
		for _, item := range items {
			text, err := discoveryRuleString(item, false)
			if err != nil {
				return err
			}
			texts[key] = append(texts[key], normalized(text))
		}
	}
	columns := []any{nil, nil, nil}
	for i, key := range []string{"title", "artist", "album"} {
		if value := values[key]; value != nil {
			if !tracksTruth(value) {
				value = ""
			}
			text, err := discoveryRuleString(value, false)
			if err != nil {
				return err
			}
			columns[i] = normalized(text)
		}
	}
	encoded, err := json.Marshal(texts)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO catalog_index(asset_id,title,artist,album,texts) VALUES($1,$2,$3,$4,$5) ON CONFLICT(asset_id) DO UPDATE SET title=excluded.title,artist=excluded.artist,album=excluded.album,texts=excluded.texts`, asset, columns[0], columns[1], columns[2], encoded)
	return err
}
