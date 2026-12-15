-- name: ExitThemeFacts :many
-- Only IDs and body references reached from the selected store may leave this query.
WITH facts AS (
 SELECT t.id::text AS parent, ''::text AS item, jsonb_build_object('id',t.id,'name',t.name,'role',t.role,'version',t.version,
  'created_at',to_char(t.created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
  'updated_at',to_char(t.updated_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"')) AS fact
 FROM themes t WHERE @section::text='library'
 UNION ALL
 SELECT f.theme_id::text,f.path,jsonb_build_object('parent',f.theme_id,'path',f.path,'sha256',encode(f.sha256,'hex'),'size',f.size)
 FROM themes t JOIN theme_files f ON f.theme_id=t.id
 WHERE @section::text='current-files'
 UNION ALL
 SELECT r.id::text,'',jsonb_build_object('id',r.id,'theme_id',r.theme_id,'version',r.theme_version,'predecessor_id',r.predecessor_id,
  'actor_id',r.actor_id,'source',r.source,'protocol_version',r.protocol_version,'digest',encode(r.digest,'hex'),
  'created_at',to_char(r.created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"'))
 FROM theme_revisions r WHERE @section::text='revisions'
 UNION ALL
 SELECT f.revision_id::text,f.path,jsonb_build_object('parent',f.revision_id,'path',f.path,'sha256',encode(f.sha256,'hex'),'size',f.size)
 FROM theme_revisions r JOIN theme_revision_files f ON f.revision_id=r.id
 WHERE @section::text='revision-files'
 UNION ALL
 SELECT o.theme_id::text,'',jsonb_build_object('theme_id',o.theme_id,'source_theme_id',o.source_theme_id,'source_revision_id',o.source_revision_id)
 FROM theme_origins o WHERE @section::text='origins'
 UNION ALL
 SELECT p.slot,'',jsonb_build_object('slot',p.slot,'revision_id',p.revision_id)
 FROM theme_publication_pins p WHERE @section::text='publication-slots'
 UNION ALL
 SELECT 'library:'||t.id,'',jsonb_build_object('kind','library','id',t.id,'starter_digest',encode(coalesce(t.starter_release,p.starter_digest),'hex'),
  'starter_version',coalesce(t.starter_version,p.starter_version),'catalog_entry_id',coalesce(t.catalog_entry_id,p.catalog_entry_id),
  'catalog_release_id',coalesce(t.catalog_release_id,p.catalog_release_id))
 FROM themes t LEFT JOIN theme_exit_provenance p ON p.kind='library' AND p.subject_id=t.id
 WHERE @section::text='provenance' AND (t.starter_release IS NOT NULL OR t.catalog_release_id IS NOT NULL OR p.subject_id IS NOT NULL)
 UNION ALL
 SELECT 'revisions:'||r.id,'',jsonb_build_object('kind','revisions','id',r.id,'starter_digest',encode(coalesce(r.starter_release,p.starter_digest),'hex'),
  'starter_version',coalesce(r.starter_version,p.starter_version),'catalog_entry_id',coalesce(r.catalog_entry_id,p.catalog_entry_id),
  'catalog_release_id',coalesce(r.catalog_release_id,p.catalog_release_id))
 FROM theme_revisions r LEFT JOIN theme_exit_provenance p ON p.kind='revisions' AND p.subject_id=r.id
 WHERE @section::text='provenance' AND (r.starter_release IS NOT NULL OR r.catalog_release_id IS NOT NULL OR p.subject_id IS NOT NULL)
)
SELECT parent,item,fact FROM facts
WHERE (parent COLLATE "C",item COLLATE "C")>(@after_parent::text,@after_item::text)
ORDER BY parent COLLATE "C", item COLLATE "C" LIMIT 256;

-- name: HoldExitThemeGenerations :many
WITH wanted AS (
 SELECT unnest(@hashes::bytea[]) AS sha256, unnest(@sizes::bigint[]) AS size
), picked AS (
 SELECT o.id FROM theme_content_objects o JOIN wanted w ON o.sha256=w.sha256 AND o.size=w.size
 WHERE o.kind='objects' AND o.verified AND NOT o.retiring ORDER BY o.sha256 FOR UPDATE OF o
)
UPDATE theme_content_objects o
SET protected_until=GREATEST(o.protected_until,clock_timestamp()+sqlc.arg(hold_seconds)::integer * interval '1 second'), candidate_at=NULL
FROM picked WHERE o.id=picked.id RETURNING o.id,o.sha256,o.size;

-- name: ReadExitThemeGenerations :many
SELECT o.id,o.sha256,o.size FROM theme_content_objects o
JOIN (SELECT unnest(@hashes::bytea[]) AS sha256, unnest(@sizes::bigint[]) AS size) w ON o.sha256=w.sha256 AND o.size=w.size
WHERE o.kind='objects' AND o.verified AND NOT o.retiring;

-- name: ExitThemeDocumentBodies :many
SELECT b.sha256,b.body FROM theme_blobs b
JOIN (SELECT unnest(@hashes::bytea[]) AS sha256, unnest(@sizes::bigint[]) AS size) w ON b.sha256=w.sha256 AND octet_length(b.body)=w.size;
