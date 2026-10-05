package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type folderQuery struct {
	LibraryID, Path                          string
	Offset, Limit, FolderOffset, FolderLimit int64
}

type folderEntry struct {
	ID          string `json:"id"`
	LibraryID   string `json:"library_id"`
	Path        string `json:"path"`
	Name        string `json:"name"`
	HasChildren bool   `json:"has_children"`
}

type folderPage struct {
	LibraryID    *string       `json:"library_id"`
	Path         string        `json:"path"`
	Name         string        `json:"name"`
	ParentPath   *string       `json:"parent_path"`
	Folders      []folderEntry `json:"folders"`
	Items        []tracksItem  `json:"items"`
	Total        int64         `json:"total"`
	FolderTotal  int64         `json:"folder_total"`
	Offset       int64         `json:"offset"`
	Limit        int64         `json:"limit"`
	FolderOffset int64         `json:"folder_offset"`
	FolderLimit  int64         `json:"folder_limit"`
}

func parseFolderQuery(values url.Values) (folderQuery, error) {
	q := folderQuery{Limit: 100, FolderLimit: 100}
	last := func(key string) (string, bool) {
		rows := values[key]
		if len(rows) == 0 {
			return "", false
		}
		return rows[len(rows)-1], true
	}
	if value, ok := last("library_id"); ok {
		id, err := tracksUUID(value)
		if err != nil {
			return q, err
		}
		// tracksUUID supports broader legacy forms than Pydantic's UUID input.
		// Only known equivalent forms enter the native candidate.
		lower := strings.ToLower(value)
		if lower != id && lower != strings.ReplaceAll(id, "-", "") && lower != "{"+id+"}" && value != "urn:uuid:"+id && value != "urn:uuid:"+strings.ToUpper(id) {
			return q, errors.New("unsupported folder library UUID")
		}
		q.LibraryID = id
	}
	q.Path, _ = last("path")
	if !utf8.ValidString(q.Path) || utf8.RuneCountInString(q.Path) > 2000 {
		return q, errors.New("invalid folder path length")
	}
	for key, target := range map[string]*int64{"offset": &q.Offset, "limit": &q.Limit,
		"folder_offset": &q.FolderOffset, "folder_limit": &q.FolderLimit} {
		if value, ok := last(key); ok {
			n, err := playlistInteger(value)
			if err != nil || !n.IsInt64() || n.Sign() < 0 {
				return q, errors.New("invalid folder pagination")
			}
			*target = n.Int64()
		}
	}
	if q.Limit > 100 || q.FolderLimit > 100 {
		return q, errors.New("invalid folder page limit")
	}
	return q, nil
}

func relativeFolder(value string) error {
	if strings.HasPrefix(value, "/") || strings.Contains(value, `\`) || len(value) >= 2 &&
		(value[0] >= 'A' && value[0] <= 'Z' || value[0] >= 'a' && value[0] <= 'z') && value[1] == ':' {
		return &coreHTTPError{400, "폴더 경로는 라이브러리 안의 상대 경로여야 합니다."}
	}
	for _, r := range value {
		if r < 32 {
			return &coreHTTPError{400, "폴더 경로는 라이브러리 안의 상대 경로여야 합니다."}
		}
	}
	if value != "" {
		for _, part := range strings.Split(value, "/") {
			if part == "" || part == "." || part == ".." {
				return &coreHTTPError{400, "폴더 경로는 라이브러리 안의 상대 경로여야 합니다."}
			}
		}
	}
	return nil
}

func folderID(libraryID, path string) string {
	hash := sha256.Sum256([]byte(libraryID + "\x00" + path))
	return "folder_" + hex.EncodeToString(hash[:])
}

func folderPrefixPattern(prefix string) string {
	return strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(prefix) + "%"
}

// Navidrome be10f89c117925fabf10394b8d2962a370108b97 folder_repository.go
// selectFolder/CountAll and HasAudioOutsideFolders were reviewed for permission
// scoping and escaped literal prefixes. No GPL source is incorporated. Core
// derives virtual folders from its indexed physical assets and pages separately.
const folderLocalLibraries = `id=ANY($1::varchar[]) AND root NOT LIKE 'navidrome:%'
 AND NOT EXISTS (SELECT 1 FROM remote_sources r WHERE r.library_id=libraries.id)
 AND status NOT IN ('unavailable','not_scanned')`

const folderCandidates = `WITH candidates AS (
 SELECT id,substr(relative_path,$2::int) AS tail FROM file_assets
 WHERE library_id=$1 AND status='available' AND relative_path LIKE $3 ESCAPE '\'
) `

func queryFolders(ctx context.Context, tx pgx.Tx, actor principal, q folderQuery) (folderPage, error) {
	result := folderPage{Path: q.Path, Name: "폴더", Folders: []folderEntry{}, Items: []tracksItem{},
		Offset: q.Offset, Limit: q.Limit, FolderOffset: q.FolderOffset, FolderLimit: q.FolderLimit}
	if err := relativeFolder(q.Path); err != nil {
		return result, err
	}
	if q.LibraryID == "" {
		if q.Path != "" {
			return result, &coreHTTPError{400, "폴더 경로를 조회하려면 라이브러리를 선택하세요."}
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM libraries WHERE `+folderLocalLibraries, actor.Libraries).Scan(&result.FolderTotal); err != nil {
			return result, err
		}
		if q.FolderLimit == 0 {
			return result, nil
		}
		rows, err := tx.Query(ctx, `SELECT id,name,EXISTS (SELECT 1 FROM file_assets f WHERE f.library_id=libraries.id
 AND f.status='available' AND strpos(f.relative_path,'/')>0) FROM libraries WHERE `+folderLocalLibraries+
			` ORDER BY name,id OFFSET $2 LIMIT $3`, actor.Libraries, q.FolderOffset, q.FolderLimit)
		if err != nil {
			return result, err
		}
		defer rows.Close()
		for rows.Next() {
			var row folderEntry
			if err := rows.Scan(&row.LibraryID, &row.Name, &row.HasChildren); err != nil {
				return result, err
			}
			row.ID = folderID(row.LibraryID, "")
			result.Folders = append(result.Folders, row)
		}
		return result, rows.Err()
	}
	result.LibraryID = &q.LibraryID
	permitted := false
	for _, id := range actor.Libraries {
		if id == q.LibraryID {
			permitted = true
			break
		}
	}
	if !permitted {
		return result, &coreHTTPError{404, "라이브러리를 찾을 수 없습니다."}
	}
	var root, status string
	var remote bool
	err := tx.QueryRow(ctx, `SELECT name,root,status,EXISTS (SELECT 1 FROM remote_sources r WHERE r.library_id=libraries.id)
 FROM libraries WHERE id=$1`, q.LibraryID).Scan(&result.Name, &root, &status, &remote)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, &coreHTTPError{404, "라이브러리를 찾을 수 없습니다."}
	}
	if err != nil {
		return result, err
	}
	if strings.HasPrefix(root, "navidrome:") || remote {
		return result, &coreHTTPError{501, "이 서버 라이브러리는 폴더 경로를 제공하지 않습니다."}
	}
	if status == "unavailable" || status == "not_scanned" {
		return result, &coreHTTPError{409, "라이브러리를 사용할 수 없습니다. 폴더 연결과 스캔 상태를 확인하세요."}
	}
	prefix := ""
	if q.Path != "" {
		prefix = q.Path + "/"
		parent := ""
		if slash := strings.LastIndex(q.Path, "/"); slash >= 0 {
			parent, result.Name = q.Path[:slash], q.Path[slash+1:]
		} else {
			result.Name = q.Path
		}
		result.ParentPath = &parent
	}
	args := []any{q.LibraryID, utf8.RuneCountInString(prefix) + 1, folderPrefixPattern(prefix)}
	var candidates int64
	err = tx.QueryRow(ctx, folderCandidates+`SELECT
 (SELECT count(*) FROM candidates WHERE strpos(tail,'/')=0),
 (SELECT count(DISTINCT split_part(tail,'/',1)) FROM candidates WHERE strpos(tail,'/')>0),
 (SELECT count(*) FROM candidates)`, args...).Scan(&result.Total, &result.FolderTotal, &candidates)
	if err != nil {
		return result, err
	}
	if prefix != "" && candidates == 0 {
		return result, &coreHTTPError{404, "스캔된 폴더를 찾을 수 없습니다."}
	}
	if q.FolderLimit > 0 {
		rows, err := tx.Query(ctx, folderCandidates+`SELECT split_part(tail,'/',1) AS name,
 bool_or(strpos(substr(tail,strpos(tail,'/')+1),'/')>0) FROM candidates WHERE strpos(tail,'/')>0
 GROUP BY name ORDER BY name OFFSET $4 LIMIT $5`, append(args, q.FolderOffset, q.FolderLimit)...)
		if err != nil {
			return result, err
		}
		for rows.Next() {
			row := folderEntry{LibraryID: q.LibraryID}
			if err = rows.Scan(&row.Name, &row.HasChildren); err != nil {
				rows.Close()
				return result, err
			}
			row.Path = prefix + row.Name
			row.ID = folderID(q.LibraryID, row.Path)
			result.Folders = append(result.Folders, row)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return result, err
		}
	}
	if q.Limit > 0 && result.Total > 0 {
		rows, err := tx.Query(ctx, folderCandidates+`SELECT id FROM candidates WHERE strpos(tail,'/')=0
 ORDER BY tail,id OFFSET $4 LIMIT $5`, append(args, q.Offset, q.Limit)...)
		if err != nil {
			return result, err
		}
		ids := []string{}
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return result, err
			}
			ids = append(ids, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return result, err
		}
		if len(ids) > 0 {
			result.Items, err = hydrateTracks(ctx, tx, actor.User, ids)
			if err != nil {
				return result, err
			}
		}
	}
	return result, nil
}

func (s *server) serveFolders(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet || r.URL.Path != "/api/browse/folders" {
		return false
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return false
	}
	q, err := parseFolderQuery(values)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		writeCoreFailure(w, r, err, "폴더를 조회할 수 없습니다.")
		return true
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, r.Header.Get("Authorization"))
	var result folderPage
	if err == nil {
		result, err = queryFolders(ctx, tx, actor, q)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeCoreFailure(w, r, err, "폴더를 조회할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Music-Core-Folders", "go-postgresql")
	_ = json.NewEncoder(w).Encode(result)
	return true
}
