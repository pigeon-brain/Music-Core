package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

//go:embed album_stats.sql
var albumStatsSQL string

type albumQuery struct {
	Query, Artist, ArtistID, ArtistRole, Genre, LibraryID, Format, Seed, Sort string
	Offset, Limit                                                             int
	Year                                                                      *int
	Favorite, Descending                                                      *bool
	MinRating                                                                 *float64
}

func normalized(s string) string { return cases.Fold().String(norm.NFKC.String(s)) }

func scopeID(ids []string) string {
	copyIDs := append([]string(nil), ids...)
	sort.Strings(copyIDs)
	copyIDs = unique(copyIDs)
	digest := sha256.Sum256([]byte("1\n" + strings.Join(copyIDs, "\n")))
	return hex.EncodeToString(digest[:])
}

func unique(ids []string) []string {
	result := make([]string, 0, len(ids))
	for _, id := range ids {
		if len(result) == 0 || result[len(result)-1] != id {
			result = append(result, id)
		}
	}
	return result
}

func parseQuery(v url.Values) (albumQuery, error) {
	q := albumQuery{Query: v.Get("query"), Artist: v.Get("artist"), ArtistID: v.Get("artist_id"), ArtistRole: v.Get("artist_role"),
		Genre: v.Get("genre"), LibraryID: v.Get("library_id"), Format: v.Get("format"),
		Seed: v.Get("seed"), Sort: v.Get("sort"), Limit: 48}
	if q.Sort == "" {
		q.Sort = "added"
	}
	if _, ok := sortKeys[q.Sort]; !ok {
		return q, fmt.Errorf("invalid sort")
	}
	for key, target := range map[string]*int{"offset": &q.Offset, "limit": &q.Limit} {
		if values, ok := v[key]; ok {
			value, err := strconv.Atoi(values[len(values)-1])
			if err != nil {
				return q, err
			}
			*target = value
		}
	}
	if q.Offset < 0 || q.Limit < 1 || q.Limit > 100 {
		return q, fmt.Errorf("invalid pagination")
	}
	for key, max := range map[string]int{"query": 500, "artist": 500, "genre": 500, "format": 50, "seed": 128} {
		if utf8.RuneCountInString(v.Get(key)) > max {
			return q, fmt.Errorf("text too long")
		}
	}
	for key, target := range map[string]**bool{"favorite": &q.Favorite, "descending": &q.Descending} {
		if values, ok := v[key]; ok {
			var value bool
			switch strings.ToLower(values[len(values)-1]) {
			case "true", "1", "on", "yes", "t", "y":
				value = true
			case "false", "0", "off", "no", "f", "n":
				value = false
			default:
				return q, fmt.Errorf("invalid boolean")
			}
			*target = &value
		}
	}
	if values, ok := v["year"]; ok {
		value, err := strconv.Atoi(values[len(values)-1])
		if err != nil || value < 0 || value > 9999 {
			return q, fmt.Errorf("invalid year")
		}
		q.Year = &value
	}
	if values, ok := v["min_rating"]; ok {
		value, err := strconv.ParseFloat(values[len(values)-1], 64)
		if err != nil || !(value >= 0.5 && value <= 5) {
			return q, fmt.Errorf("invalid rating")
		}
		q.MinRating = &value
	}
	for _, id := range []string{q.ArtistID, q.LibraryID} {
		if id != "" && !validUUID(id) {
			return q, fmt.Errorf("noncanonical UUID")
		}
	}
	if v.Has("artist_role") && (q.ArtistID == "" || !validArtistRole(q.ArtistRole)) {
		return q, fmt.Errorf("artist role requires a valid role and artist ID")
	}
	// FastAPI takes the last repeated query parameter. Route unusual repeated
	// text/UUID/sort parameters through its validator rather than changing semantics.
	for key, values := range v {
		if len(values) > 1 && key != "offset" && key != "limit" && key != "year" && key != "min_rating" && key != "favorite" && key != "descending" {
			return q, fmt.Errorf("repeated parameter")
		}
	}
	return q, nil
}

func validUUID(s string) bool {
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return false
	}
	_, err := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	return err == nil
}

var sortKeys = map[string]string{
	"title": "title_key COLLATE \"C\"", "artist": "artist_key COLLATE \"C\"",
	"added": "payload->>'added' COLLATE \"C\"", "count": "(payload->>'count')::bigint",
	"year": "(payload->>'year')::int", "duration": "(payload->>'duration')::double precision",
	"size_bytes": "(payload->>'size_bytes')::bigint", "play_count": "play_count", "rating": "rating",
	"favorite": "favorite", "random": "sha256(convert_to($13::text||':'||release_id,'UTF8'))",
}

const filteredSQL = `filtered AS MATERIALIZED (
 SELECT * FROM album_projection_items
 WHERE scope_id=$1
   AND ($4::text='' OR strpos(search_text,$4)>0)
   AND ($6::text='' AND ($5::text='' OR artist_names @> jsonb_build_array($5::text))
        OR $6::text<>'' AND artist_ids @> jsonb_build_array($6::text))
   AND ($7::text='' OR genres @> jsonb_build_array($7::text))
   AND ($8::int IS NULL OR (payload->>'year')::int=$8)
   AND ($10::text='' OR payload->'formats' @> jsonb_build_array($10::text))`

// The projection contains all credited artist IDs. Match the requested role
// against live credits using the same visible-asset scope as projection.sql.
const albumRoleSQL = `
   AND release_id IN (
     SELECT rt.release_id FROM track_artists ta
     JOIN file_assets f ON f.id=ta.asset_id
     JOIN release_tracks rt ON rt.id=f.release_track_id
     JOIN libraries l ON l.id=f.library_id
     WHERE ta.artist_id=$6 AND ta.role=$16 AND f.library_id=ANY($2::varchar[])
       AND ($9::text='' OR f.library_id=$9) AND f.status='available'
       AND NOT f.catalog_duplicate AND l.status NOT IN ('unavailable','not_scanned'))`

const enrichedSQL = `enriched AS (
 SELECT f.*, coalesce(s.play_count,0) AS play_count,
   coalesce((a.values->>'favorite')::boolean,s.favorite,false) AS favorite,
   coalesce((a.values->>'rating')::double precision,s.rating,0) AS rating,
   coalesce(a.version,0) AS preference_version
 FROM %s f LEFT JOIN stats s ON s.release=f.release_id
 LEFT JOIN album_user_state a ON a.release_id=f.release_id AND a.user_id=$3
)`

func (q albumQuery) statement() string {
	filtered := filteredSQL + "\n   AND ($9::text='' OR payload->'library_ids' @> jsonb_build_array($9::text))"
	if q.ArtistRole != "" {
		filtered = filteredSQL + albumRoleSQL
	}
	filtered += "\n)"
	direction := "ASC NULLS LAST"
	if q.Descending != nil && *q.Descending || q.Descending == nil && q.Sort == "added" {
		direction = "DESC NULLS FIRST"
	}
	order := sortKeys[q.Sort] + " " + direction + ", release_id COLLATE \"C\" " + direction
	argsNeeded := `, parameters AS (SELECT $2::varchar[], $3::text, $11::boolean, $12::double precision, $13::text)`
	if q.Sort == "play_count" || q.Sort == "rating" || q.Sort == "favorite" || q.Favorite != nil || q.MinRating != nil {
		pageStats := strings.ReplaceAll(albumStatsSQL, "stats AS MATERIALIZED", "page_stats AS MATERIALIZED")
		pageEnriched := strings.ReplaceAll(fmt.Sprintf(enrichedSQL, "page"), "enriched AS", "hydrated AS")
		pageEnriched = strings.ReplaceAll(pageEnriched, "LEFT JOIN stats s", "LEFT JOIN page_stats s")
		return "WITH " + filtered + argsNeeded + `, ` + rankingStats(q) + ", " + fmt.Sprintf(enrichedSQL, "filtered") + `, matched AS MATERIALIZED (
 SELECT * FROM enriched WHERE ($11::boolean IS NULL OR favorite=$11) AND ($12::double precision IS NULL OR rating>=$12)
), page AS MATERIALIZED (SELECT scope_id,release_id,payload,title_key,artist_key,search_text,genres,artist_ids,artist_names FROM matched ORDER BY ` + order + ` LIMIT $14 OFFSET $15),
 stats_targets AS (SELECT release_id FROM page), ` + pageStats + ", " + pageEnriched + `
 SELECT jsonb_build_object('total',(SELECT count(*) FROM matched),'items',coalesce((
 SELECT jsonb_agg(payload||jsonb_build_object('play_count',play_count,'favorite',favorite,'rating',rating,'preference_version',preference_version) ORDER BY ` + order + `) FROM hydrated),'[]'::jsonb))`
	}
	return "WITH " + filtered + argsNeeded + `, page AS MATERIALIZED (SELECT * FROM filtered ORDER BY ` + order + ` LIMIT $14 OFFSET $15),
 stats_targets AS (SELECT release_id FROM page), ` + albumStatsSQL + ", " + fmt.Sprintf(enrichedSQL, "page") + `
 SELECT jsonb_build_object('total',(SELECT count(*) FROM filtered),'items',coalesce((
 SELECT jsonb_agg(payload||jsonb_build_object('play_count',play_count,'favorite',favorite,'rating',rating,'preference_version',preference_version) ORDER BY ` + order + `) FROM enriched),'[]'::jsonb))`
}

func projectionReady(ctx context.Context, tx pgx.Tx, key string, ids []string) (bool, error) {
	var ready bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM album_projection_scopes WHERE id=$1 AND libraries=(
 SELECT coalesce(jsonb_agg(jsonb_build_array(id,last_scan,status,catalog_revision) ORDER BY id),'[]'::jsonb)
 FROM libraries WHERE id=ANY($2::varchar[])))`, key, ids).Scan(&ready)
	return ready, err
}

func browse(ctx context.Context, tx pgx.Tx, actor principal, q albumQuery) (json.RawMessage, error) {
	if q.ArtistID != "" {
		var id string
		err := tx.QueryRow(ctx, `SELECT coalesce((SELECT target_id FROM artist_redirects WHERE source_id=$1),$1::varchar)`, strings.ToLower(q.ArtistID)).Scan(&id)
		if err != nil {
			return nil, err
		}
		q.ArtistID = id
	}
	var result json.RawMessage
	args := []any{scopeID(actor.Libraries), actor.Libraries, actor.User,
		normalized(q.Query), normalized(strings.TrimSpace(q.Artist)), q.ArtistID, normalized(q.Genre), q.Year,
		strings.ToLower(q.LibraryID), strings.ToUpper(q.Format), q.Favorite, q.MinRating, q.Seed, q.Limit, q.Offset}
	if q.ArtistRole != "" {
		args = append(args, q.ArtistRole)
	}
	err := tx.QueryRow(ctx, q.statement(), args...).Scan(&result)
	return result, err
}
