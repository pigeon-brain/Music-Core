package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

//go:embed artists.sql
var artistsSQL string

//go:embed artist_detail.sql
var artistDetailSQL string

var errArtistUnsupported = errors.New("unsupported artist metadata")

type artistQuery struct {
	Query         string
	Offset, Limit int
}

func parseArtistQuery(values url.Values) (artistQuery, error) {
	q := artistQuery{Limit: 48}
	if values.Has("query") {
		q.Query = values["query"][len(values["query"])-1]
	}
	if utf8.RuneCountInString(q.Query) > 500 {
		return q, errors.New("artist query too long")
	}
	for name, target := range map[string]*int{"offset": &q.Offset, "limit": &q.Limit} {
		if values.Has(name) {
			value, err := strconv.Atoi(values[name][len(values[name])-1])
			if err != nil {
				return q, err
			}
			*target = value
		}
	}
	if q.Offset < 0 || q.Limit < 1 || q.Limit > 100 {
		return q, errors.New("invalid artist pagination")
	}
	return q, nil
}

type artistPage struct {
	total        int64
	items, cache json.RawMessage
}

func queryArtistPage(ctx context.Context, tx pgx.Tx, actor principal, q artistQuery, cacheLimit int) (artistPage, error) {
	var page artistPage
	err := tx.QueryRow(ctx, artistsSQL, actor.Libraries, normalized(q.Query), q.Offset, q.Limit, cacheLimit).
		Scan(&page.total, &page.items, &page.cache)
	return page, err
}

func queryArtists(ctx context.Context, tx pgx.Tx, actor principal, q artistQuery) (map[string]any, error) {
	page, err := queryArtistPage(ctx, tx, actor, q, 0)
	return map[string]any{"total": page.total, "items": page.items}, err
}

func artistTarget(ctx context.Context, tx pgx.Tx, id string) (string, error) {
	var target string
	err := tx.QueryRow(ctx, `SELECT target_id FROM artist_redirects WHERE source_id=$1`, id).Scan(&target)
	if errors.Is(err, pgx.ErrNoRows) {
		return id, nil
	}
	return target, err
}

func queryArtistDetail(ctx context.Context, tx pgx.Tx, actor principal, id string) (map[string]any, error) {
	aid, err := artistTarget(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	// local_detail canonicalizes once; artist_assets applies the stored redirect
	// once more. Preserve this existing contract rather than rewriting identity.
	assetsTarget, err := artistTarget(ctx, tx, aid)
	if err != nil {
		return nil, err
	}
	var mbid, updated, cover *string
	var profile, names, roles, peers, rawTags json.RawMessage
	var tracks, albums int64
	var duration float64
	err = tx.QueryRow(ctx, artistDetailSQL, actor.Libraries, assetsTarget, aid).Scan(&mbid, &profile, &updated, &tracks, &albums, &duration, &cover, &names, &roles, &peers, &rawTags)
	if err != nil {
		return nil, err
	}
	if tracks == 0 {
		return nil, &coreHTTPError{404, "아티스트를 찾을 수 없습니다."}
	}
	var aliases []string
	if err = json.Unmarshal(names, &aliases); err != nil {
		return nil, err
	}
	if len(aliases) == 0 {
		return nil, errArtistUnsupported
	}
	var tags []struct {
		Genre *string
		Year  *int
		Codec *string
	}
	if err = json.Unmarshal(rawTags, &tags); err != nil {
		return nil, err
	}
	genres, formats := map[string]struct{}{}, map[string]struct{}{}
	years := []int{}
	for _, tag := range tags {
		if tag.Genre != nil && *tag.Genre != "" {
			if strings.HasPrefix(*tag.Genre, "[") {
				var values []any
				if err = tracksDecode([]byte(*tag.Genre), &values); err != nil {
					return nil, err
				}
				for _, value := range values {
					if !tracksTruth(value) {
						continue
					}
					text, ok := value.(string)
					if !ok {
						return nil, errArtistUnsupported
					}
					genres[text] = struct{}{}
				}
			} else {
				genres[*tag.Genre] = struct{}{}
			}
		}
		if tag.Year != nil && *tag.Year != 0 {
			years = append(years, *tag.Year)
		}
		if tag.Codec != nil && *tag.Codec != "" {
			formats[cases.Upper(language.Und).String(*tag.Codec)] = struct{}{}
		}
	}
	sort.Ints(years)
	if len(years) > 0 {
		years = []int{years[0], years[len(years)-1]}
	}
	gs := projectionStrings(genres, false)
	if len(gs) > 12 {
		gs = gs[:12]
	}
	return map[string]any{"id": aid, "name": aliases[0], "aliases": aliases, "musicbrainz_id": mbid,
		"tracks": tracks, "albums": albums, "duration": duration, "cover_id": cover, "genres": gs,
		"years": years, "formats": projectionStrings(formats, false), "roles": roles, "collaborators": peers,
		"info": profile, "info_updated_at": updated}, nil
}

func (s *server) serveArtists(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) < 3 || len(parts) > 4 || parts[0] != "api" || parts[1] != "browse" || parts[2] != "artists" {
		return false
	}
	var q artistQuery
	id := ""
	if len(parts) == 4 {
		var err error
		id, err = tracksUUID(parts[3])
		if err != nil {
			return false
		}
	} else {
		values, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return false
		}
		q, err = parseArtistQuery(values)
		if err != nil {
			return false
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		writeCoreFailure(w, r, err, "아티스트를 조회할 수 없습니다.")
		return true
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, r.Header.Get("Authorization"))
	var result map[string]any
	if err == nil {
		if id == "" {
			result, err = s.artistList(ctx, tx, actor, q)
		} else {
			result, err = queryArtistDetail(ctx, tx, actor, id)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		var invalid *pgconn.PgError
		if errors.Is(err, errArtistUnsupported) || errors.As(err, &invalid) && strings.HasPrefix(invalid.Code, "22") {
			return false
		}
		writeCoreFailure(w, r, err, "아티스트를 조회할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Music-Core-Artists", "go-postgresql")
	_ = json.NewEncoder(w).Encode(result)
	return true
}
