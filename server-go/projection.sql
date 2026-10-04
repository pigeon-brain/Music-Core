-- Derived album data only. The committed release and credit relationships are
-- authoritative, including grouping, structured names and manual overrides.
WITH scoped AS MATERIALIZED (
 SELECT f.id, f.library_id, rt.release_id, f.added_at,
   f.tags->>'album' AS title, f.tags->>'year' AS year,
   (f.tags->>'has_embedded_art')::boolean AS has_art,
   (f.tags->>'duration')::double precision AS duration, f.size::bigint AS size_bytes,
   f.tags->>'genre' AS genre, f.tags->>'codec' AS codec,
   CASE WHEN (f.tags->>'disc_number')::integer>0
        THEN (f.tags->>'disc_number')::integer ELSE 1 END AS disc
 FROM file_assets f JOIN release_tracks rt ON rt.id=f.release_track_id
 JOIN libraries l ON l.id=f.library_id
 WHERE f.library_id=ANY($1::varchar[]) AND f.status='available'
   AND f.catalog_duplicate=false AND l.status NOT IN ('unavailable','not_scanned')
), albums AS (
 SELECT release_id, min(id) AS first, min(id) FILTER (WHERE has_art) AS art,
   count(*) AS count, coalesce(sum(duration),0) AS duration,
   coalesce(sum(size_bytes),0) AS size_bytes, max(added_at) AS added,
   coalesce(array_agg(DISTINCT genre) FILTER (WHERE genre<>''),ARRAY[]::text[]) AS genres,
   coalesce(array_agg(DISTINCT codec) FILTER (WHERE codec<>''),ARRAY[]::text[]) AS formats
 FROM scoped GROUP BY release_id
), disc_rows AS (
 SELECT release_id, disc, count(*) AS count, min(id) AS first,
   min(id) FILTER (WHERE has_art) AS art
 FROM scoped GROUP BY release_id,disc
), discs AS (
 SELECT release_id, count(*) AS disc_count,
   jsonb_agg(jsonb_build_object('number',disc,'label','CD '||disc::text,
     'count',count,'cover_id',coalesce(art,first)) ORDER BY disc) AS discs
 FROM disc_rows GROUP BY release_id HAVING count(*)>1
), credit_rows AS (
 SELECT s.release_id, ta.artist_id, ta.credited_name, ta.name_key, ta.role,
   bool_or(ta.role='album') OVER (PARTITION BY ta.asset_id) AS has_album
 FROM scoped s JOIN track_artists ta ON ta.asset_id=s.id
 WHERE ta.role IN ('primary','featured','album','composer','lyricist','remixer','conductor')
), distinct_credits AS (
 SELECT DISTINCT release_id, artist_id, credited_name, name_key,
   role='album' OR (NOT has_album AND role IN ('primary','featured')) AS display
 FROM credit_rows
), credits AS (
 SELECT release_id, jsonb_agg(jsonb_build_object('id',artist_id,'name',credited_name,
   'key',name_key,'display',display)) AS values
 FROM distinct_credits GROUP BY release_id
)
SELECT a.release_id,
 jsonb_build_object('id',a.release_id,'title',coalesce(nullif(f.title,''),'알 수 없는 앨범'),
   'year',f.year::integer,'count',a.count,'duration',a.duration,'size_bytes',a.size_bytes,
   'cover_id',coalesce(a.art,a.first),'has_art',a.art IS NOT NULL,'added',a.added,
   'library_ids',jsonb_build_array(f.library_id)) ||
 CASE WHEN d.disc_count IS NULL THEN '{}'::jsonb
   ELSE jsonb_build_object('disc_count',d.disc_count,'discs',d.discs) END AS payload,
 a.genres,a.formats,coalesce(c.values,'[]'::jsonb)
FROM albums a JOIN scoped f ON f.id=a.first
LEFT JOIN discs d ON d.release_id=a.release_id
LEFT JOIN credits c ON c.release_id=a.release_id
