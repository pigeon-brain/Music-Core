package main

import "fmt"

// Ranking needs only the measures used by the requested sort/filter. Full
// history/preferences are hydrated once the page is known (album_stats.sql).
// In particular, rating a library must not parse every file's play count or
// read the entire listener history when neither can affect its order.
func rankingStats(q albumQuery) string {
	plays := q.Sort == "play_count"
	favorite := q.Sort == "favorite" || q.Favorite != nil
	rating := q.Sort == "rating" || q.MinRating != nil
	tagFavorite, tagRating := "NULL::boolean", "NULL::double precision"
	providerPlays, providerFavorite, providerRating := "0::numeric", "NULL::integer", "NULL::double precision"
	ownFavorite, ownRating := "false", "0::double precision"
	recordPlays := "0::numeric"
	history, historyJoin, ownJoin := "", "", ""
	if plays {
		// The two service families contribute their largest alias count. Cast
		// before addition, matching sum(bigint)'s numeric overflow behavior.
		count := `greatest(coalesce(("values"->>'imported_play_count')::bigint,("values"->>'navidrome_play_count')::bigint,0),0)`
		providerPlays = fmt.Sprintf(`coalesce(max(%s) FILTER (WHERE instance LIKE 'musicbee:%%'),0)::numeric
 + coalesce(max(%s) FILTER (WHERE instance NOT LIKE 'musicbee:%%'),0)::numeric`, count, count)
		history = `rank_history AS MATERIALIZED (
 SELECT recording_id,count(*) AS plays FROM listen_events WHERE user_id=$3
 AND recording_id IN (SELECT recording FROM rank_candidates) GROUP BY recording_id),`
		historyJoin = " LEFT JOIN rank_history h ON h.recording_id=c.recording"
		recordPlays = "coalesce(h.plays,0)+coalesce(i.plays,0)"
	}
	if favorite {
		tagFavorite = "(f.tags->>'favorite')::boolean"
		providerFavorite = `CASE WHEN ("values"->>'favorite')::boolean IS TRUE THEN 1 WHEN "values"::jsonb ? 'favorite' THEN 0 ELSE NULL END`
		ownFavorite = `CASE WHEN own."values"::jsonb ? 'favorite' THEN (own."values"->>'favorite')::boolean ELSE coalesce(i.favorite=1,c.favorite) END`
	}
	if rating {
		tagRating = "(f.tags->>'rating')::double precision"
		providerRating = `("values"->>'rating')::double precision`
		ownRating = `CASE WHEN own."values"::jsonb ? 'rating' THEN (own."values"->>'rating')::double precision ELSE coalesce(i.rating,c.rating) END`
	}
	if favorite || rating {
		ownJoin = ` LEFT JOIN core_user_state own ON own.recording_id=c.recording AND own.user_id=$3`
	}
	prefix := fmt.Sprintf(`rank_candidates AS MATERIALIZED (
 SELECT f.id AS asset,rt.release_id AS release,rt.recording_id AS recording,%s AS favorite,%s AS rating
 FROM file_assets f JOIN release_tracks rt ON rt.id=f.release_track_id JOIN libraries l ON l.id=f.library_id
 WHERE f.library_id=ANY($2::varchar[]) AND f.status='available' AND l.status NOT IN ('unavailable','not_scanned')
 AND rt.release_id IN (SELECT release_id FROM filtered)
), %s rank_imported AS MATERIALIZED (
 SELECT asset_id,%s AS plays,max(%s) AS favorite,max(%s) AS rating
 FROM provider_user_state WHERE user_id=$3 AND asset_id IN (SELECT asset FROM rank_candidates) GROUP BY asset_id
), `, tagFavorite, tagRating, history, providerPlays, providerFavorite, providerRating)
	if !plays {
		// MAX across recordings and then the album is the same MAX across
		// its assets. Only listening counts need recording deduplication.
		return prefix + fmt.Sprintf(`stats AS MATERIALIZED (
 SELECT c.release,0::numeric AS play_count,
 max(CASE WHEN (%s) IS TRUE THEN 1 ELSE 0 END)=1 AS favorite,max(%s) AS rating
 FROM rank_candidates c LEFT JOIN rank_imported i ON i.asset_id=c.asset %s
 GROUP BY c.release
)`, ownFavorite, ownRating, ownJoin)
	}
	return prefix + fmt.Sprintf(`rank_records AS MATERIALIZED (
 SELECT c.release,c.recording,max(%s) AS plays,
 max(CASE WHEN (%s) IS TRUE THEN 1 ELSE 0 END) AS favorite,max(%s) AS rating
 FROM rank_candidates c LEFT JOIN rank_imported i ON i.asset_id=c.asset %s %s
 GROUP BY c.release,c.recording
), stats AS MATERIALIZED (
 SELECT release,sum(plays) AS play_count,max(favorite)=1 AS favorite,max(rating) AS rating FROM rank_records GROUP BY release
)`, recordPlays, ownFavorite, ownRating, historyJoin, ownJoin)
}
