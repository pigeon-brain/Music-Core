-- Structural signature only: no row values, owners, ACLs or private paths.
WITH target AS (SELECT oid FROM pg_namespace WHERE nspname=current_schema()),
items AS (
 SELECT jsonb_build_array('table',c.relname,c.relkind,c.relpersistence,c.relrowsecurity,c.relforcerowsecurity)::text AS item
 FROM pg_class c WHERE c.relnamespace=(SELECT oid FROM target) AND c.relkind IN ('r','v','m','f','S','p')
 UNION ALL
 SELECT jsonb_build_array('column',c.relname,a.attnum,a.attname,format_type(a.atttypid,a.atttypmod),a.attnotnull,pg_get_expr(d.adbin,d.adrelid),a.attidentity,a.attgenerated)::text
 FROM pg_class c JOIN pg_attribute a ON a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped
 LEFT JOIN pg_attrdef d ON d.adrelid=c.oid AND d.adnum=a.attnum
 WHERE c.relnamespace=(SELECT oid FROM target) AND c.relkind IN ('r','v','m','f','p')
 UNION ALL
 SELECT jsonb_build_array('constraint',c.relname,k.conname,k.contype,pg_get_constraintdef(k.oid),k.convalidated,k.condeferrable,k.condeferred,
 CASE WHEN k.confrelid=0 THEN NULL ELSE rc.relnamespace=(SELECT oid FROM target) END)::text
 FROM pg_constraint k JOIN pg_class c ON c.oid=k.conrelid LEFT JOIN pg_class rc ON rc.oid=k.confrelid
 -- PostgreSQL 17 stores table NOT NULL only in pg_attribute.attnotnull;
 -- 18 additionally emits named pg_constraint rows. The column item above
 -- already checks attnotnull. Omit only validated, enforced, nondeferrable
 -- duplicates; retain unusual NOT NULL constraints so they still fail closed.
 WHERE c.relnamespace=(SELECT oid FROM target) AND
 (k.contype<>'n' OR NOT k.convalidated OR k.condeferrable OR k.condeferred
  OR coalesce(to_jsonb(k)->>'conenforced','true')<>'true')
 UNION ALL
 SELECT jsonb_build_array('index',c.relname,ic.relname,am.amname,i.indisunique,i.indisprimary,i.indisvalid,i.indisready,
 coalesce(to_jsonb(i)->>'indnullsnotdistinct','false'),i.indnatts,
 ARRAY(SELECT pg_get_indexdef(i.indexrelid,n,false) FROM generate_series(1,i.indnatts) n),
 pg_get_expr(i.indpred,i.indrelid))::text
 FROM pg_index i JOIN pg_class c ON c.oid=i.indrelid JOIN pg_class ic ON ic.oid=i.indexrelid JOIN pg_am am ON am.oid=ic.relam
 WHERE c.relnamespace=(SELECT oid FROM target)
 UNION ALL
 SELECT jsonb_build_array('trigger',c.relname,t.tgname)::text FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid
 WHERE c.relnamespace=(SELECT oid FROM target) AND NOT t.tgisinternal
 UNION ALL
 SELECT jsonb_build_array('function',p.proname)::text FROM pg_proc p WHERE p.pronamespace=(SELECT oid FROM target)
 UNION ALL
 SELECT jsonb_build_array('type',t.typname,t.typtype)::text FROM pg_type t WHERE t.typnamespace=(SELECT oid FROM target) AND t.typtype IN ('e','d')
)
SELECT item FROM items ORDER BY item COLLATE "C";
