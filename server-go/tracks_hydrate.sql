WITH page AS MATERIALIZED (
 SELECT id,ordinality AS position FROM unnest($1::varchar[]) WITH ORDINALITY AS selected(id,ordinality)
), recordings AS (
 SELECT DISTINCT rt.recording_id FROM page p JOIN file_assets f ON f.id=p.id
 JOIN release_tracks rt ON rt.id=f.release_track_id
), history AS (
 SELECT recording_id,count(*) AS count,max(played_at) AS last FROM listen_events
 WHERE user_id=$2 AND recording_id IN (SELECT recording_id FROM recordings) GROUP BY recording_id
), providers AS (
 SELECT asset_id,jsonb_agg(jsonb_build_object('instance',instance,'values',"values")) AS values
 FROM provider_user_state WHERE user_id=$2 AND asset_id IN (SELECT id FROM page) GROUP BY asset_id
)
SELECT f.id,f.library_id,rt.recording_id,rt.id,rt.release_id,f.relative_path,
 f.status='available' AND l.status NOT IN ('unavailable','not_scanned') AS available,
 f.tags,f.added_at,
 (SELECT jsonb_object_agg(key,value) FROM jsonb_each(ai.values::jsonb)
  WHERE key IN ('artist','album_artist','composer','artist_ids','album_artist_ids','composer_ids')) AS artists,
 coalesce(ut.values::jsonb,'{}'::jsonb),coalesce(ut.version,0),
 coalesce(own.values::jsonb,'{}'::jsonb),coalesce(ps.values,'[]'::jsonb),coalesce(h.count,0),h.last
FROM page p JOIN file_assets f ON f.id=p.id
JOIN release_tracks rt ON rt.id=f.release_track_id JOIN libraries l ON l.id=f.library_id
LEFT JOIN artist_indexes ai ON ai.asset_id=f.id
LEFT JOIN user_tags ut ON ut.user_id=$2 AND ut.recording_id=rt.recording_id
LEFT JOIN core_user_state own ON own.user_id=$2 AND own.recording_id=rt.recording_id
LEFT JOIN providers ps ON ps.asset_id=f.id LEFT JOIN history h ON h.recording_id=rt.recording_id
ORDER BY p.position
