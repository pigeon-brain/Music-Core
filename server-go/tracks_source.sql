-- Filtering/sorting follows CatalogSQL's scalar SQL contract. Page hydration
-- separately follows imported_state.merge_states (including null-key presence).
tracks_source_values AS (
 SELECT asset_id,instance LIKE 'musicbee:%' AS musicbee,
   greatest(coalesce(("values"->>'imported_play_count')::integer,
     ("values"->>'navidrome_play_count')::integer,0),0) AS count,
   coalesce("values"->>'imported_last_played',"values"->>'navidrome_last_played') AS last,
   CASE WHEN ("values"->>'favorite')::boolean IS TRUE THEN 1
     WHEN "values"::jsonb ? 'favorite' THEN 0 ELSE NULL END AS favorite,
   ("values"->>'rating')::double precision AS rating
 FROM provider_user_state WHERE user_id=$2 AND asset_id IN (SELECT id FROM tracks_candidates)
), tracks_source AS (
 SELECT asset_id,
   coalesce(max(count) FILTER (WHERE musicbee IS TRUE),0)::bigint+
   coalesce(max(count) FILTER (WHERE musicbee IS NOT TRUE),0)::bigint AS imported_play_count,
   max(last) AS imported_last_played,
   max(favorite) AS favorite,max(rating) AS rating,
   max(count) FILTER (WHERE musicbee IS TRUE) AS musicbee_play_count,
   max(last) FILTER (WHERE musicbee IS TRUE) AS musicbee_last_played,
   max(count) FILTER (WHERE musicbee IS NOT TRUE) AS navidrome_play_count,
   max(last) FILTER (WHERE musicbee IS NOT TRUE) AS navidrome_last_played
 FROM tracks_source_values GROUP BY asset_id
)
