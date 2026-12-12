WITH files AS NOT MATERIALIZED (
 SELECT f.id AS asset,rt.release_id AS album
 FROM file_assets f JOIN release_tracks rt ON rt.id=f.release_track_id
 WHERE f.library_id=ANY(ARRAY(SELECT l.id FROM libraries l WHERE l.id=ANY($1::varchar[])
 AND l.status NOT IN ('unavailable','not_scanned'))) AND f.status='available' AND f.catalog_duplicate=false
), scope AS NOT MATERIALIZED (
 SELECT ta.artist_id AS id,ta.credited_name AS name,ta.name_key,f.asset,f.album
 FROM track_artists ta JOIN files f ON f.asset=ta.asset_id
 WHERE ta.role IN ('primary','featured','remixer')
), matched AS MATERIALIZED (
 SELECT DISTINCT id FROM scope WHERE $2<>''
 AND name_key LIKE '%' || replace(replace(replace($2,'!','!!'),'%','!%'),'_','!_') || '%' ESCAPE '!'
), selected AS NOT MATERIALIZED (
 SELECT * FROM scope WHERE $2=''
 UNION ALL
 SELECT s.* FROM scope s JOIN matched m ON m.id=s.id WHERE $2<>''
), groups AS MATERIALIZED (
 SELECT id,min(name) AS name,min(name_key) AS name_key,count(DISTINCT asset) AS tracks,
 count(DISTINCT album) AS albums,min(asset) AS cover_id
 FROM selected
 GROUP BY id
), homonyms AS MATERIALIZED (
 SELECT name FROM groups GROUP BY name HAVING count(*)>1
), ordered AS NOT MATERIALIZED (
 SELECT a.id,g.name,a.musicbrainz_id,g.tracks,g.albums,g.cover_id,
 h.name IS NOT NULL AS homonym
 FROM groups g JOIN artists a ON a.id=g.id LEFT JOIN homonyms h ON h.name=g.name
 ORDER BY g.name_key,a.id
), page AS (
 SELECT * FROM ordered OFFSET $3 LIMIT $4
)
SELECT total,coalesce((SELECT json_agg(page) FROM page),'[]'::json),
 CASE WHEN $5>0 AND total<=$5 THEN coalesce((SELECT json_agg(ordered) FROM ordered),'[]'::json) END
FROM (SELECT count(*) AS total FROM groups) stats
