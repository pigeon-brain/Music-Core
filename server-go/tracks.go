package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

//go:embed tracks_stats.sql
var tracksHistorySQL string

//go:embed tracks_source.sql
var tracksSourceSQL string

type tracksPlan struct {
	args       []any
	candidates string
	filters    []string
	joins      []string
	joined     map[string]bool
	condition  string
	at         time.Time
}

func (p *tracksPlan) bind(value any) string {
	p.args = append(p.args, value)
	return fmt.Sprintf("$%d", len(p.args))
}

func (p *tracksPlan) join(name string) {
	if p.joined[name] {
		return
	}
	p.joined[name] = true
	switch name {
	case "index":
		p.joins = append(p.joins, "JOIN catalog_index ci ON ci.asset_id=f.id")
	case "tags":
		p.joins = append(p.joins, "LEFT JOIN catalog_user_tags ut ON ut.recording_id=rt.recording_id AND ut.user_id=$2")
	case "core":
		p.joins = append(p.joins, "LEFT JOIN core_user_state own ON own.recording_id=rt.recording_id AND own.user_id=$2")
	case "history":
		p.joins = append(p.joins, "LEFT JOIN tracks_history h ON h.recording_id=rt.recording_id")
	case "source":
		p.joins = append(p.joins, "LEFT JOIN tracks_source s ON s.asset_id=f.id")
	}
}

func (p *tracksPlan) value(field string) string {
	switch field {
	case "added_at":
		return "f.added_at"
	case "play_count", "last_played", "total_play_count", "total_last_played":
		p.join("history")
		if field == "play_count" {
			return "coalesce(h.count,0)"
		}
		if field == "last_played" {
			return "h.last"
		}
		p.join("source")
		if field == "total_play_count" {
			return "(coalesce(h.count,0)+coalesce(s.imported_play_count,0))"
		}
		return "(CASE WHEN h.last IS NULL THEN s.imported_last_played WHEN s.imported_last_played IS NULL THEN h.last WHEN h.last>=s.imported_last_played THEN h.last ELSE s.imported_last_played END)"
	case "rating", "favorite":
		p.join("core")
		p.join("source")
		if field == "rating" {
			return "(CASE WHEN own.values::jsonb ? 'rating' THEN (own.values->>'rating')::double precision ELSE coalesce(s.rating,(f.tags->>'rating')::double precision) END)"
		}
		return "(CASE WHEN own.values::jsonb ? 'favorite' THEN (own.values->>'favorite')::boolean ELSE coalesce(s.favorite::double precision=1,(f.tags->>'favorite')::boolean) END)"
	}
	if strings.HasPrefix(field, "imported_") || strings.HasPrefix(field, "musicbee_") || strings.HasPrefix(field, "navidrome_") {
		p.join("source")
		return "s." + field
	}
	// field has already been validated against the closed numeric field map.
	return "(f.tags->>'" + field + "')::double precision"
}

func (p *tracksPlan) rule(rule *tracksRule) (string, error) {
	if rule.Kind != "condition" {
		parts := make([]string, 0, len(rule.Children))
		for _, child := range rule.Children {
			part, err := p.rule(child)
			if err != nil {
				return "", err
			}
			parts = append(parts, "("+part+")")
		}
		if rule.Kind == "not" {
			return "NOT " + parts[0], nil
		}
		separator := " AND "
		if rule.Kind == "any" {
			separator = " OR "
		}
		return strings.Join(parts, separator), nil
	}
	custom := tracksCustomField(rule.Field)
	if custom || tracksFieldTypes[rule.Field] == "text" {
		column, key := "ci.texts", rule.Field
		if custom {
			p.join("tags")
			column, key = "ut.texts", strings.TrimPrefix(rule.Field, "user.")
		} else {
			p.join("index")
		}
		array := "(" + column + "::jsonb->" + p.bind(key) + "::text)"
		absent := "(" + array + " IS NULL OR " + array + "='[]'::jsonb)"
		if rule.Op == "missing" {
			return absent, nil
		}
		if rule.Op == "exists" {
			return "NOT " + absent, nil
		}
		param := p.bind(normalized(rule.Value.(string)))
		comparison := "item.value=" + param + "::text"
		if rule.Op == "contains" || rule.Op == "not_contains" {
			comparison = "strpos(item.value," + param + "::text)>0"
		}
		match := "EXISTS(SELECT 1 FROM jsonb_array_elements_text(" + array + ") AS item(value) WHERE " + comparison + ")"
		if rule.Op == "ne" || rule.Op == "not_contains" {
			match = "NOT " + match
		}
		return "CASE WHEN " + absent + " THEN NULL ELSE " + match + " END", nil
	}
	value := p.value(rule.Field)
	if rule.Op == "exists" {
		return value + " IS NOT NULL", nil
	}
	if rule.Op == "missing" {
		return value + " IS NULL", nil
	}
	if tracksFieldTypes[rule.Field] == "date" {
		days, _ := rule.Value.(json.Number).Float64()
		// datetime.timedelta also rejects dates outside its representable range.
		micros := math.RoundToEven(days * 86400 * 1e6)
		if micros > float64(math.MaxInt64) || micros < 0 {
			return "", errors.New("catalog date interval is out of range")
		}
		seconds, remainder := int64(micros)/1e6, int64(micros)%1e6
		cutoff := p.at.Add(-time.Duration(remainder)*time.Microsecond).AddDate(0, 0, -int(seconds/86400)).Add(-time.Duration(seconds%86400) * time.Second)
		if cutoff.Year() < 1 || cutoff.Year() > 9999 {
			return "", errors.New("catalog date interval is out of range")
		}
		operator := "<"
		if rule.Op == "newer_than_days" {
			operator = ">"
		}
		return "(" + value + ")::timestamptz" + operator + p.bind(cutoff), nil
	}
	operator := map[string]string{"eq": "=", "ne": "<>", "gt": ">", "gte": ">=", "lt": "<", "lte": "<="}[rule.Op]
	if flag, ok := rule.Value.(bool); ok {
		return value + operator + p.bind(flag) + "::boolean", nil
	}
	return value + operator + p.bind(string(rule.Value.(json.Number))) + "::numeric", nil
}

func newTracksPlan(actor principal, scope []string, q tracksQuery, at time.Time) (*tracksPlan, error) {
	p := &tracksPlan{args: []any{scope, actor.User}, joined: map[string]bool{}, at: at}
	filters := []string{"f.library_id=ANY($1::varchar[])"}
	if len(q.AssetIDs) == 0 {
		filters = append(filters, "f.catalog_duplicate=false")
	} else {
		filters = append(filters, "f.id=ANY("+p.bind(q.AssetIDs)+"::varchar[])")
	}
	if q.ReleaseID != "" {
		filters = append(filters, "rt.release_id="+p.bind(q.ReleaseID))
	}
	if q.ArtistID != "" || q.ArtistName != "" {
		filter := "ta.name_key=" + p.bind(normalized(strings.TrimFunc(q.ArtistName, func(r rune) bool { return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f) })))
		if q.ArtistID != "" {
			// Remove the unused artist-name parameter: PostgreSQL cannot infer its
			// type when the ID takes precedence over the supplied name.
			p.args = p.args[:len(p.args)-1]
			id := p.bind(q.ArtistID)
			filter = "ta.artist_id=coalesce((SELECT target_id FROM artist_redirects WHERE source_id=" + id + ")," + id + "::varchar)"
		}
		role := "ta.role IN ('primary','featured','album','composer','lyricist','remixer','conductor')"
		if q.ArtistRole != "" {
			role = "ta.role=" + p.bind(q.ArtistRole)
		}
		filters = append(filters, "f.id IN (SELECT ta.asset_id FROM track_artists ta WHERE "+role+" AND "+filter+")")
	}
	if q.Query != "" {
		param := p.bind(normalized(q.Query))
		filters = append(filters, "(strpos(f.search_text,"+param+"::text)>0 OR f.id IN (SELECT asset_id FROM track_artists WHERE strpos(name_key,"+param+"::text)>0))")
	}
	if !q.IncludeUnavailable {
		filters = append(filters, "f.status='available'", "l.status NOT IN ('unavailable','not_scanned')")
	}
	p.filters = filters
	p.candidates = `tracks_candidates AS MATERIALIZED (
 SELECT f.id,rt.recording_id FROM file_assets f
 JOIN release_tracks rt ON rt.id=f.release_track_id JOIN libraries l ON l.id=f.library_id
 WHERE ` + strings.Join(filters, " AND ") + ")"
	if q.Rule != nil {
		var err error
		p.condition, err = p.rule(q.Rule)
		if err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (p *tracksPlan) statement(columns, suffix string) string {
	ctes := []string{p.candidates}
	if p.joined["history"] {
		ctes = append(ctes, tracksHistorySQL)
	}
	if p.joined["source"] {
		ctes = append(ctes, tracksSourceSQL)
	}
	// Parameter $2 is intentionally present even for a query without user joins.
	ctes = append(ctes, "tracks_user AS (SELECT $2::text)")
	// The candidate CTE bounds statistics inputs. Rejoining its materialized IDs
	// to file_assets for every count/page forces a second full asset scan and
	// prevents the title index from stopping at the page limit. Query the scoped
	// base relations directly; retain the CTE only for statistics consumers.
	query := "WITH " + strings.Join(ctes, ",") + " SELECT " + columns + " FROM file_assets f JOIN release_tracks rt ON rt.id=f.release_track_id JOIN libraries l ON l.id=f.library_id " + strings.Join(p.joins, " ")
	conditions := append([]string{}, p.filters...)
	if p.condition != "" {
		conditions = append(conditions, "("+p.condition+")")
	}
	return query + " WHERE " + strings.Join(conditions, " AND ") + suffix
}

type catalogSelectionStorage struct {
	SelectedCount int64  `json:"selected_count"`
	KnownBytes    string `json:"known_bytes"`
	UnknownCount  int64  `json:"unknown_count"`
}

// queryTracks runs after authentication in the caller's read-only repeatable-
// read transaction. It reads only the selected page's JSON; user preferences,
// imported snapshots and history remain live. No Python producer is needed.
func queryTracks(ctx context.Context, tx pgx.Tx, actor principal, q tracksQuery) (json.RawMessage, error) {
	scope := actor.Libraries
	if len(q.LibraryIDs) > 0 {
		allowed := make(map[string]bool, len(actor.Libraries))
		for _, id := range actor.Libraries {
			allowed[id] = true
		}
		for _, id := range q.LibraryIDs {
			if !allowed[id] {
				return nil, errTracksForbidden
			}
		}
		scope = q.LibraryIDs
	}
	if q.ReleaseID != "" {
		seen := map[string]bool{}
		for {
			if seen[q.ReleaseID] {
				return nil, errTracksReleaseCycle
			}
			seen[q.ReleaseID] = true
			var target string
			err := tx.QueryRow(ctx, `SELECT target_id FROM release_redirects WHERE source_id=$1`, q.ReleaseID).Scan(&target)
			if errors.Is(err, pgx.ErrNoRows) {
				break
			}
			if err != nil {
				return nil, err
			}
			q.ReleaseID = target
		}
	}
	p, err := newTracksPlan(actor, scope, q, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	var total int64
	if err := tx.QueryRow(ctx, p.statement("count(*)", ""), p.args...).Scan(&total); err != nil {
		return nil, err
	}
	items := make([]tracksItem, 0)
	var storage *catalogSelectionStorage
	if q.SelectionLimit > 0 {
		storage = &catalogSelectionStorage{KnownBytes: "0"}
	}
	if total > 0 {
		var order string
		if q.SortBy == "title" || q.SortBy == "artist" || q.SortBy == "album" {
			p.join("index")
			order = "ci." + q.SortBy
		} else {
			order = p.value(q.SortBy)
		}
		direction := " ASC NULLS LAST"
		if q.Descending {
			direction = " DESC NULLS FIRST"
		}
		ordering := " ORDER BY " + order + direction + ", f.id" + direction
		if storage != nil {
			limit := fmt.Sprintf("$%d", len(p.args)+1)
			selection := p.statement("f.size", ordering+" LIMIT "+limit)
			aggregate := `SELECT count(*), COALESCE(sum(bytes) FILTER (WHERE bytes > 0), 0)::text,
                count(*) FILTER (WHERE bytes IS NULL OR bytes <= 0)
                FROM (SELECT CASE WHEN size ~ '^[0-9]+$' THEN size::numeric END AS bytes FROM (` + selection + `) selected) sized`
			if err := tx.QueryRow(ctx, aggregate, append(p.args, q.SelectionLimit)...).Scan(
				&storage.SelectedCount, &storage.KnownBytes, &storage.UnknownCount); err != nil {
				return nil, err
			}
		}
		limit, offset := p.bind(q.Limit), p.bind(q.Offset)
		rows, err := tx.Query(ctx, p.statement("f.id", ordering+" LIMIT "+limit+" OFFSET "+offset), p.args...)
		if err != nil {
			return nil, err
		}
		ids := make([]string, 0)
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			ids = append(ids, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		if len(ids) > 0 {
			items, err = hydrateTracks(ctx, tx, actor.User, ids)
			if err != nil {
				return nil, err
			}
		}
	}
	return json.Marshal(struct {
		Total   int64                    `json:"total"`
		Items   []tracksItem             `json:"items"`
		Storage *catalogSelectionStorage `json:"selection_storage,omitempty"`
	}{total, items, storage})
}
