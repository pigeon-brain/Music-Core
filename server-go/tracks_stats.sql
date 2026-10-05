tracks_history AS (
 SELECT recording_id,count(*) AS count,max(played_at) AS last
 FROM listen_events WHERE user_id=$2 AND recording_id IN (SELECT recording_id FROM tracks_candidates)
 GROUP BY recording_id
)
