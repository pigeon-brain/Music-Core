WITH assets AS MATERIALIZED (
 SELECT f.id,f.tags,rt.release_id FROM file_assets f
 JOIN release_tracks rt ON rt.id=f.release_track_id JOIN libraries l ON l.id=f.library_id
 WHERE f.library_id=ANY($1::varchar[]) AND f.status='available' AND NOT f.catalog_duplicate
 AND l.status NOT IN ('unavailable','not_scanned') AND f.id IN (
 SELECT asset_id FROM track_artists WHERE artist_id=$2
 AND role IN ('primary','featured','album','composer','lyricist','remixer','conductor'))
), facts AS (
 SELECT count(*) AS tracks,count(DISTINCT release_id) AS albums,
 coalesce(sum((tags->>'duration')::double precision),0) AS duration,min(id) AS cover_id FROM assets
), names AS (
 SELECT DISTINCT credited_name AS name FROM track_artists WHERE artist_id=$3
 AND asset_id IN (SELECT id FROM assets) ORDER BY credited_name LIMIT 20
), roles AS (
 SELECT role,count(DISTINCT asset_id) AS count FROM track_artists WHERE artist_id=$3
 AND asset_id IN (SELECT id FROM assets) GROUP BY role
), peers AS (
 SELECT artist_id,min(credited_name) AS name,count(DISTINCT asset_id) AS tracks FROM track_artists
 WHERE asset_id IN (SELECT id FROM assets) AND artist_id<>$3
 AND role IN ('primary','featured','remixer') GROUP BY artist_id
 ORDER BY count(DISTINCT asset_id) DESC,min(credited_name) LIMIT 8
), tag_values AS (
 SELECT DISTINCT tags->>'genre' AS genre,(tags->>'year')::integer AS year,tags->>'codec' AS codec FROM assets
)
SELECT a.musicbrainz_id,p.values,p.updated_at,f.tracks,f.albums,f.duration,f.cover_id,
 coalesce((SELECT json_agg(name) FROM names),'[]'::json),
 coalesce((SELECT json_object_agg(role,count) FROM roles),'{}'::json),
 coalesce((SELECT json_agg(peers) FROM peers),'[]'::json),
 coalesce((SELECT json_agg(tag_values) FROM tag_values),'[]'::json)
FROM facts f LEFT JOIN artists a ON a.id=$3 LEFT JOIN artist_profiles p ON p.artist_id=$3
