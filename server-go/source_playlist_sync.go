package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"time"

	"github.com/fernet/fernet-go"
	"github.com/jackc/pgx/v5"
)

type sourcePlaylistLink struct {
	Playlist                    string  `json:"playlist_id"`
	Source                      string  `json:"source_id"`
	External                    string  `json:"external_id"`
	Username                    string  `json:"username"`
	Configured                  bool    `json:"configured"`
	Auto                        bool    `json:"auto_enabled"`
	Status                      string  `json:"status"`
	Checked                     *string `json:"checked_at"`
	Error                       *string `json:"error"`
	Version                     int64   `json:"synced_version"`
	Skip                        bool    `json:"skip_unmatched"`
	Owner, Credential, Revision string  `json:"-"`
}

const sourcePlaylistLinkColumns = `playlist_id,source_id,external_id,username,configured,auto_enabled,status,checked_at,error,synced_version,skip_unmatched,owner_id,coalesce(credential,''),source_revision`

func scanSourcePlaylistLink(row pgx.Row) (*sourcePlaylistLink, error) {
	var v sourcePlaylistLink
	err := row.Scan(&v.Playlist, &v.Source, &v.External, &v.Username, &v.Configured, &v.Auto, &v.Status, &v.Checked, &v.Error, &v.Version, &v.Skip, &v.Owner, &v.Credential, &v.Revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}
func sourcePlaylistLinkMissing() error {
	return sourcePlaylistError(404, "연결된 재생목록을 찾을 수 없습니다.")
}
func sourcePlaylistLinkSame(a, b *sourcePlaylistLink) bool {
	return a.Playlist == b.Playlist && a.Source == b.Source && a.External == b.External && a.Username == b.Username && a.Configured == b.Configured && a.Version == b.Version && a.Skip == b.Skip && a.Owner == b.Owner && a.Credential == b.Credential && a.Revision == b.Revision
}
func (s *server) sourcePlaylistKey() *fernet.Key {
	hash := sha256.New()
	_, _ = hash.Write([]byte("music-core:playlist-user-credentials:v1\x00"))
	_, _ = hash.Write(s.mediaSecret)
	var key fernet.Key
	copy(key[:], hash.Sum(nil))
	return &key
}
func (s *server) sealSourcePlaylistPassword(playlist, source, user, password string) (string, error) {
	if !sourceRegistryPasswordValid(password) {
		return "", sourcePlaylistError(400, "자동 갱신할 Navidrome 비밀번호를 입력하세요.")
	}
	raw, err := json.Marshal([]string{playlist, source, user, password})
	if err != nil {
		return "", err
	}
	value, err := fernet.EncryptAndSign(raw, s.sourcePlaylistKey())
	return string(value), err
}
func (s *server) openSourcePlaylistPassword(link *sourcePlaylistLink) (string, error) {
	invalid := errors.New("stored playlist credential unavailable")
	if len(link.Credential) > 128*1024 {
		return "", invalid
	}
	decoded, err := remoteFernetBytes(link.Credential)
	if err != nil || len(decoded) < 73 || decoded[0] != 0x80 || (len(decoded)-57)%16 != 0 {
		return "", invalid
	}
	raw := fernet.VerifyAndDecrypt([]byte(base64.URLEncoding.EncodeToString(decoded)), 0, []*fernet.Key{s.sourcePlaylistKey()})
	if raw == nil {
		return "", invalid
	}
	padding := len(decoded) - 57 - len(raw)
	if padding < 1 || padding > 16 || !documentJSONUnicode(raw) {
		return "", invalid
	}
	var payload []string
	if tracksDecode(raw, &payload) != nil || len(payload) != 4 || payload[0] != link.Playlist || payload[1] != link.Source || payload[2] != link.Username || !sourceRegistryPasswordValid(payload[3]) {
		return "", invalid
	}
	return payload[3], nil
}
func (s *server) attachSourcePlaylist(ctx context.Context, tx pgx.Tx, actor principal, in sourcePlaylistInput, preview sourcePlaylistPreview, c sourcePlaylistConnection) (any, error) {
	target, err := scanPlaylist(tx.QueryRow(ctx, `SELECT `+playlistColumns+` FROM playlists WHERE id=$1 FOR UPDATE`, in.Playlist))
	if err != nil {
		return nil, err
	}
	if target == nil || target.User != actor.User || target.Kind != "STATIC" {
		return nil, sourcePlaylistError(404, "본인의 일반 재생목록을 찾을 수 없습니다.")
	}
	if target.Version != in.Version {
		return nil, sourcePlaylistError(409, "Core 목록이 바뀌었습니다. 다시 미리 보세요.")
	}
	if !reflect.DeepEqual(target.Entries, preview.entries()) {
		return nil, sourcePlaylistError(409, "Core 목록 내용이 원본 미리보기와 다릅니다.")
	}
	old, err := scanSourcePlaylistLink(tx.QueryRow(ctx, `SELECT `+sourcePlaylistLinkColumns+` FROM source_playlist_links WHERE playlist_id=$1 FOR UPDATE`, in.Playlist))
	if err != nil {
		return nil, err
	}
	if old != nil && old.Owner != actor.User {
		return nil, sourcePlaylistLinkMissing()
	}
	var credential any
	if !in.Configured {
		sealed, e := s.sealSourcePlaylistPassword(in.Playlist, in.Source, c.Username, in.Password)
		if e != nil {
			return nil, e
		}
		credential = sealed
	}
	_, err = tx.Exec(ctx, `INSERT INTO source_playlist_links(playlist_id,owner_id,source_id,external_id,username,configured,credential,skip_unmatched,source_revision,synced_version,auto_enabled,status,checked_at,error) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,true,'current',$11,NULL)
 ON CONFLICT(playlist_id) DO UPDATE SET source_id=excluded.source_id,external_id=excluded.external_id,username=excluded.username,configured=excluded.configured,credential=excluded.credential,skip_unmatched=excluded.skip_unmatched,source_revision=excluded.source_revision,synced_version=excluded.synced_version,auto_enabled=true,status='current',checked_at=excluded.checked_at,error=NULL`, in.Playlist, actor.User, in.Source, in.External, c.Username, in.Configured, credential, in.Skip, preview.Revision, target.Version, playbackStamp(time.Now()))
	if err != nil {
		return nil, documentWriteError(err)
	}
	return scanSourcePlaylistLink(tx.QueryRow(ctx, `SELECT `+sourcePlaylistLinkColumns+` FROM source_playlist_links WHERE playlist_id=$1`, in.Playlist))
}
func (s *server) manageSourcePlaylistLink(ctx context.Context, auth, id, action string, enabled bool) (any, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, auth)
	if err != nil {
		return nil, err
	}
	var result any
	if action == "links" {
		rows, e := tx.Query(ctx, `SELECT `+sourcePlaylistLinkColumns+` FROM source_playlist_links WHERE owner_id=$1 ORDER BY playlist_id`, actor.User)
		if e != nil {
			return nil, e
		}
		items := []*sourcePlaylistLink{}
		for rows.Next() {
			v, e := scanSourcePlaylistLink(rows)
			if e != nil {
				rows.Close()
				return nil, e
			}
			items = append(items, v)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		result = items
	} else {
		link, e := scanSourcePlaylistLink(tx.QueryRow(ctx, `SELECT `+sourcePlaylistLinkColumns+` FROM source_playlist_links WHERE playlist_id=$1 FOR UPDATE`, id))
		if e != nil {
			return nil, e
		}
		if link == nil || link.Owner != actor.User {
			return nil, sourcePlaylistLinkMissing()
		}
		if action == "detach" {
			_, err = tx.Exec(ctx, `DELETE FROM source_playlist_links WHERE playlist_id=$1 AND owner_id=$2`, id, actor.User)
			result = map[string]any{"unlinked": true, "playlist_id": id}
		} else {
			_, err = tx.Exec(ctx, `UPDATE source_playlist_links SET auto_enabled=$2 WHERE playlist_id=$1`, id, enabled)
			link.Auto = enabled
			result = link
		}
		if err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return result, nil
}
func (s *server) refreshOwnedSourcePlaylist(ctx context.Context, auth, id string) (any, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, auth)
	if err != nil {
		return nil, err
	}
	row, err := scanSourcePlaylistLink(tx.QueryRow(ctx, `SELECT `+sourcePlaylistLinkColumns+` FROM source_playlist_links WHERE playlist_id=$1`, id))
	if err != nil {
		return nil, err
	}
	if row == nil || row.Owner != actor.User {
		return nil, sourcePlaylistLinkMissing()
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.refreshSourcePlaylist(ctx, id, false, auth)
}
func sourcePlaylistHasGrant(ctx context.Context, tx pgx.Tx, row *sourcePlaylistLink) (bool, error) {
	if row.Owner == "owner" {
		return true, nil
	}
	var allowed bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM api_tokens WHERE user_id=$1 AND revoked=false AND library_ids::jsonb ? $2)`, row.Owner, row.Source).Scan(&allowed)
	return allowed, err
}
func (s *server) sourcePlaylistSyncConnection(ctx context.Context, tx pgx.Tx, row *sourcePlaylistLink, locked bool) (sourcePlaylistConnection, string, error) {
	var c sourcePlaylistConnection
	allowed, err := sourcePlaylistHasGrant(ctx, tx, row)
	if err != nil {
		return c, "", err
	}
	if !allowed {
		return c, "permission", nil
	}
	var source sourceRegistryRecord
	query := `SELECT s.library_id,s.kind,s.url,s.username,s.credential,s.enabled,s.generation,l.name FROM remote_sources s JOIN libraries l ON l.id=s.library_id WHERE s.library_id=$1`
	if locked {
		var id string
		if e := tx.QueryRow(ctx, `SELECT id FROM libraries WHERE id=$1 FOR SHARE`, row.Source).Scan(&id); e != nil {
			if errors.Is(e, pgx.ErrNoRows) {
				return c, "source_offline", nil
			}
			return c, "", e
		}
		query += " FOR SHARE OF s"
	}
	err = tx.QueryRow(ctx, query, row.Source).Scan(&source.id, &source.kind, &source.base, &source.username, &source.credential, &source.enabled, &source.generation, &source.name)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !source.enabled {
		return c, "source_offline", nil
	}
	if err != nil {
		return c, "", err
	}
	c.sourceRegistryRecord = source
	if source.kind != "navidrome" {
		return c, "credential", nil
	}
	if c.base, err = remoteSourceURL(c.base); err != nil {
		return c, "credential", nil
	}
	registered, err := remoteSourcePassword(s.mediaSecret, row.Source, source.credential)
	if err != nil {
		return c, "credential", nil
	}
	c.Username = row.Username
	if row.Configured {
		c.Username, c.Password = source.username, registered
	} else {
		c.Password, err = s.openSourcePlaylistPassword(row)
		if err != nil {
			return c, "credential", nil
		}
	}
	return c, "", nil
}
func (s *server) refreshSourcePlaylist(parent context.Context, id string, automatic bool, authorization string) (any, error) {
	ctx, cancel := context.WithTimeout(parent, 40*time.Second)
	defer cancel()
	read, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer read.Rollback(ctx)
	before, err := scanSourcePlaylistLink(read.QueryRow(ctx, `SELECT `+sourcePlaylistLinkColumns+` FROM source_playlist_links WHERE playlist_id=$1`, id))
	if err != nil {
		return nil, err
	}
	if before == nil {
		return nil, sourcePlaylistLinkMissing()
	}
	if automatic && !before.Auto {
		return before, nil
	}
	if authorization != "" {
		actor, e := s.authenticate(ctx, read, authorization)
		if e != nil {
			return nil, e
		}
		if actor.User != before.Owner {
			return nil, sourcePlaylistLinkMissing()
		}
	}
	target, err := scanPlaylist(read.QueryRow(ctx, `SELECT `+playlistColumns+` FROM playlists WHERE id=$1`, id))
	if err != nil {
		return nil, err
	}
	status := ""
	if target == nil || target.User != before.Owner || target.Kind != "STATIC" || target.Version != before.Version {
		status = "conflict"
	}
	var connection sourcePlaylistConnection
	if status == "" {
		connection, status, err = s.sourcePlaylistSyncConnection(ctx, read, before, false)
		if err != nil {
			return nil, err
		}
	}
	if err = read.Commit(ctx); err != nil {
		return nil, err
	}
	in := sourcePlaylistInput{Source: before.Source, External: before.External, Configured: before.Configured, Username: before.Username}
	var provider map[string]any
	var failure *string
	if status == "" {
		value, e := s.sourcePlaylistProvider(ctx, connection, in, "preview")
		if e != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			status = "source_error"
			kind := "HTTPException"
			failure = &kind
		} else {
			provider = value.(map[string]any)
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	// Locks follow publication order: library/source, target playlist, link.
	current, currentStatus, err := s.sourcePlaylistSyncConnection(ctx, tx, before, true)
	if err != nil {
		return nil, err
	}
	target, err = scanPlaylist(tx.QueryRow(ctx, `SELECT `+playlistColumns+` FROM playlists WHERE id=$1 FOR UPDATE`, id))
	if err != nil {
		return nil, err
	}
	row, err := scanSourcePlaylistLink(tx.QueryRow(ctx, `SELECT `+sourcePlaylistLinkColumns+` FROM source_playlist_links WHERE playlist_id=$1 FOR UPDATE`, id))
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, sourcePlaylistLinkMissing()
	}
	if !sourcePlaylistLinkSame(before, row) || automatic && !row.Auto {
		return row, nil
	}
	if authorization != "" {
		actor, e := s.authenticate(ctx, tx, authorization)
		if e != nil {
			return nil, e
		}
		if actor.User != row.Owner {
			return nil, sourcePlaylistLinkMissing()
		}
	}
	if currentStatus != "" {
		status = currentStatus
		failure = nil
	} else if connection.id != "" && !sameSourcePlaylistConnection(connection, current) {
		return row, nil
	}
	if target == nil || target.User != row.Owner || target.Kind != "STATIC" || target.Version != row.Version {
		status = "conflict"
		failure = nil
	}
	if status == "" {
		preview, e := sourcePlaylistMap(ctx, tx, in, provider, row.Username)
		if e != nil {
			status = "source_error"
			kind := "ValueError"
			failure = &kind
		} else if preview.Missing > 0 && !row.Skip {
			status = "missing"
		} else {
			entries := preview.entries()
			if !reflect.DeepEqual(entries, target.Entries) {
				raw, e := json.Marshal(entries)
				if e != nil {
					return nil, e
				}
				changed, e := tx.Exec(ctx, `UPDATE playlists SET entries=$2,version=version+1 WHERE id=$1 AND owner_id=$3 AND kind='STATIC' AND version=$4`, id, raw, row.Owner, row.Version)
				if e != nil {
					return nil, e
				}
				if changed.RowsAffected() != 1 {
					status = "conflict"
				} else {
					row.Version++
				}
			}
			if status == "" {
				status = "current"
				row.Revision = preview.Revision
			}
		}
	}
	checked := playbackStamp(time.Now())
	row.Status, row.Error, row.Checked = status, failure, &checked
	if _, err = tx.Exec(ctx, `UPDATE source_playlist_links SET source_revision=$2,synced_version=$3,status=$4,error=$5,checked_at=$6 WHERE playlist_id=$1`, id, row.Revision, row.Version, row.Status, row.Error, row.Checked); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return row, nil
}
func (s *server) runDueSourcePlaylist(ctx context.Context, interval time.Duration) (string, error) {
	var id string
	cutoff := playbackStamp(time.Now().Add(-interval))
	err := s.pool.QueryRow(ctx, `SELECT playlist_id FROM source_playlist_links WHERE auto_enabled=true AND (checked_at IS NULL OR checked_at<=$1) ORDER BY checked_at NULLS LAST,playlist_id LIMIT 1`, cutoff).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	_, err = s.refreshSourcePlaylist(ctx, id, true, "")
	return id, err
}
