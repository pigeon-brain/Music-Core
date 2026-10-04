-- Port of core/album_stats.py, preserving service-alias and recording MAX rules.
album_candidates AS MATERIALIZED (
    SELECT f.id AS asset, rt.release_id AS release, rt.recording_id AS recording,
           (f.tags->>'favorite')::boolean AS favorite,
           (f.tags->>'rating')::double precision AS rating
    FROM file_assets f JOIN release_tracks rt ON rt.id=f.release_track_id
    JOIN libraries l ON l.id=f.library_id
    WHERE f.library_id=ANY($2::varchar[]) AND f.status='available'
      AND l.status NOT IN ('unavailable','not_scanned')
      AND rt.release_id IN (SELECT release_id FROM stats_targets)
), history AS MATERIALIZED (
    SELECT recording_id, count(*) AS plays FROM listen_events
    WHERE user_id=$3 AND recording_id IN (SELECT recording FROM album_candidates)
    GROUP BY recording_id
), imported AS MATERIALIZED (
    SELECT asset_id,
           coalesce(max(greatest(coalesce(("values"->>'imported_play_count')::bigint,
                                         ("values"->>'navidrome_play_count')::bigint,0),0))
                    FILTER (WHERE instance LIKE 'musicbee:%'),0)::numeric
           + coalesce(max(greatest(coalesce(("values"->>'imported_play_count')::bigint,
                                           ("values"->>'navidrome_play_count')::bigint,0),0))
                      FILTER (WHERE instance NOT LIKE 'musicbee:%'),0)::numeric AS plays,
           max(CASE WHEN ("values"->>'favorite')::boolean IS TRUE THEN 1
                    WHEN "values"::jsonb ? 'favorite' THEN 0 ELSE NULL END) AS favorite,
           max(("values"->>'rating')::double precision) AS rating
    FROM provider_user_state WHERE user_id=$3 AND asset_id IN (SELECT asset FROM album_candidates)
    GROUP BY asset_id
), records AS MATERIALIZED (
    SELECT c.release, c.recording,
           max(coalesce(h.plays,0)+coalesce(i.plays,0)) AS plays,
           max(CASE WHEN (CASE WHEN own."values"::jsonb ? 'favorite' THEN (own."values"->>'favorite')::boolean
                              ELSE coalesce(i.favorite=1,c.favorite) END) IS TRUE THEN 1 ELSE 0 END) AS favorite,
           max(CASE WHEN own."values"::jsonb ? 'rating' THEN (own."values"->>'rating')::double precision
                    ELSE coalesce(i.rating,c.rating) END) AS rating
    FROM album_candidates c LEFT JOIN history h ON h.recording_id=c.recording
    LEFT JOIN imported i ON i.asset_id=c.asset
    LEFT JOIN core_user_state own ON own.recording_id=c.recording AND own.user_id=$3
    GROUP BY c.release,c.recording
), stats AS MATERIALIZED (
    SELECT release, sum(plays) AS play_count, max(favorite)=1 AS favorite, max(rating) AS rating
    FROM records GROUP BY release
)
