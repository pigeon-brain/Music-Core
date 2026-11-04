-- Review hints only: punctuation is not proof that a name should be split.
-- Restrict both counts and same-name evidence before comparing identities.
WITH scope AS MATERIALIZED (
 SELECT ta.artist_id id, ta.credited_name name, ta.name_key, ta.source,
        f.id asset, rt.release_id album, a.musicbrainz_id,
        coalesce(ai.override::jsonb <> 'null'::jsonb, false) manual,
        coalesce(ai.file_credits::jsonb->'evidence' <> 'null'::jsonb, false) evidence
 FROM track_artists ta
 JOIN file_assets f ON f.id=ta.asset_id
 JOIN release_tracks rt ON rt.id=f.release_track_id
 JOIN libraries l ON l.id=f.library_id
 JOIN artists a ON a.id=ta.artist_id
 LEFT JOIN artist_indexes ai ON ai.asset_id=f.id
 WHERE f.library_id=ANY($1::varchar[])
   AND l.status NOT IN ('unavailable','not_scanned')
   AND f.status='available' AND f.catalog_duplicate=false
   AND ta.role IN ('primary','featured','remixer')
), names AS MATERIALIZED (
 SELECT name_key, count(DISTINCT musicbrainz_id)>1 different_ids,
        count(DISTINCT id)>1 AND bool_or(musicbrainz_id IS NULL) unresolved
 FROM scope GROUP BY name_key
), groups AS (
 SELECT s.id, min(s.name) name, min(s.name_key) name_key,
        min(s.musicbrainz_id) musicbrainz_id,
        count(DISTINCT asset) tracks, count(DISTINCT album) albums, min(asset) cover_id,
        array_agg(DISTINCT s.name ORDER BY s.name) names,
        count(DISTINCT asset) FILTER (WHERE manual OR source='manual') manual_tracks,
        count(DISTINCT asset) FILTER (WHERE source='artists_tag') structured_tracks,
        count(DISTINCT asset) FILTER (WHERE evidence) evidence_tracks,
        array_remove(ARRAY[
          CASE WHEN bool_or(s.name ~* '[&,;、＆，；]|[[:space:]](feat[.]|ft[.]|featuring[[:space:]])') THEN 'separator' END,
          CASE WHEN bool_or(n.different_ids) THEN 'different_ids' END,
          CASE WHEN bool_or(n.unresolved) THEN 'unresolved' END
        ],NULL) reasons,
        bool_or($2='' OR s.name_key LIKE '%' ||
          replace(replace(replace($2,'!','!!'),'%','!%'),'_','!_') || '%' ESCAPE '!') matches
 FROM scope s JOIN names n USING(name_key) GROUP BY s.id
), candidates AS MATERIALIZED (
 SELECT * FROM groups WHERE cardinality(reasons)>0 AND matches
 AND ($5='' OR $5=ANY(reasons))
), page AS (
 SELECT id,name,musicbrainz_id,tracks,albums,cover_id,names,
        manual_tracks,structured_tracks,evidence_tracks,reasons
 FROM candidates ORDER BY name_key,id OFFSET $3 LIMIT $4
)
SELECT (SELECT count(*) FROM candidates),coalesce(json_agg(page),'[]'::json) FROM page
