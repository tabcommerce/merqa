-- name: NextLegacyThemeContent :many
WITH refs AS (
 SELECT sha256,size,path LIKE 'assets/%' AS asset,path NOT LIKE 'assets/%' AS inline_body FROM theme_files WHERE sha256 > @after_hash::bytea
 UNION ALL SELECT sha256,size,path LIKE 'assets/%',path NOT LIKE 'assets/%' FROM theme_revision_files WHERE sha256 > @after_hash::bytea
 UNION ALL SELECT sha256,size,path LIKE 'assets/%',path NOT LIKE 'assets/%' FROM starter_release_files WHERE sha256 > @after_hash::bytea
 UNION ALL SELECT sha256,size,path LIKE 'assets/%',path NOT LIKE 'assets/%' FROM theme_catalog_release_files WHERE sha256 > @after_hash::bytea
 UNION ALL SELECT sha256,size,true,false FROM font_faces WHERE sha256 > @after_hash::bytea
 UNION ALL SELECT f.sha256,f.size,f.kind='asset' AND NOT f.staged,f.kind<>'asset' AND NOT f.staged FROM theme_upload_files f
 JOIN theme_uploads u ON u.id=f.operation_id
 WHERE f.sha256 > @after_hash::bytea AND f.ready AND u.state IN ('prepared','transferring') AND u.expires_at>now()
), batch AS (
 SELECT sha256,min(size)::integer AS size,max(size)::integer AS maximum_size,bool_or(asset)::boolean AS public_asset,bool_or(inline_body)::boolean AS inline_body
 FROM refs GROUP BY sha256 ORDER BY sha256 LIMIT @batch_size::integer
)
SELECT b.sha256,b.size,b.maximum_size,b.public_asset,b.inline_body,o.id AS object_id,
 COALESCE(CASE WHEN stage.operation_id IS NOT NULL THEN (SELECT store_id FROM public.store_identity) END,'00000000-0000-0000-0000-000000000000'::uuid)::uuid AS stage_store,
 COALESCE(stage.operation_id,'00000000-0000-0000-0000-000000000000'::uuid)::uuid AS stage_operation
FROM batch b LEFT JOIN theme_content_objects o ON o.sha256=b.sha256 AND o.kind='objects' AND o.verified AND NOT o.retiring
LEFT JOIN LATERAL (
 SELECT f.operation_id FROM theme_upload_files f JOIN theme_uploads u ON u.id=f.operation_id
 WHERE f.sha256=b.sha256 AND f.ready AND f.staged AND u.expires_at>now() AND u.state IN ('prepared','transferring')
 ORDER BY u.expires_at DESC LIMIT 1
) stage ON true
ORDER BY b.sha256;

-- name: LegacyPlatformThemeBodies :many
SELECT sha256,body FROM theme_blobs WHERE sha256=ANY(@hashes::bytea[]) AND octet_length(body)<=1048576;

-- name: ReserveLegacyThemeContentBatch :many
INSERT INTO theme_content_objects(kind,sha256,size,protected_until)
SELECT 'objects',h.sha256,h.size,clock_timestamp()+interval '3 minutes'
FROM (SELECT unnest(@hashes::bytea[]) AS sha256,unnest(@sizes::bigint[]) AS size) h
ON CONFLICT(kind,sha256) DO UPDATE SET
 protected_until=GREATEST(theme_content_objects.protected_until,EXCLUDED.protected_until), candidate_at=NULL
WHERE NOT theme_content_objects.retiring AND theme_content_objects.size=EXCLUDED.size
RETURNING id,sha256,protected_until;

-- name: VerifyLegacyThemeContentBatch :many
UPDATE theme_content_objects o SET verified=true
FROM (SELECT unnest(@object_ids::uuid[]) AS id,unnest(@lease_ends::timestamptz[]) AS lease_end) v
WHERE o.id=v.id AND NOT o.retiring AND v.lease_end>clock_timestamp()
RETURNING o.id;

-- name: RestoreLegacyThemeBodyBatch :exec
INSERT INTO theme_blobs(sha256,body)
SELECT unnest(@hashes::bytea[]),unnest(@bodies::bytea[])
ON CONFLICT(sha256) DO UPDATE SET body=EXCLUDED.body;

-- name: CanonicalThemeStages :many
WITH staged AS (
 SELECT DISTINCT f.operation_id,f.sha256,f.size FROM theme_upload_files f
 JOIN theme_uploads u ON u.id=f.operation_id
 WHERE f.ready AND f.staged AND u.state IN ('prepared','transferring') AND u.expires_at>now()
 AND (f.operation_id,f.sha256)>(@after_operation::uuid,@after_hash::bytea)
 ORDER BY f.operation_id,f.sha256 LIMIT @batch_size::integer
)
SELECT (SELECT store_id FROM public.store_identity) AS store_id, s.operation_id,s.sha256,s.size,o.id AS object_id
FROM staged s LEFT JOIN theme_content_objects o ON o.kind='objects' AND o.sha256=s.sha256 AND o.verified AND NOT o.retiring
ORDER BY s.operation_id,s.sha256;

-- name: CanonicalPreviewOverlays :many
SELECT p.id,p.overlay_object_id,o.sha256,o.size
FROM preview_sessions p JOIN theme_content_objects o ON o.id=p.overlay_object_id
WHERE p.id > @after_id::uuid AND p.expires_at>now()
ORDER BY p.id LIMIT @batch_size::integer;

-- name: RestoreLegacyPreviewOverlayBatch :exec
UPDATE preview_sessions p SET overlay=v.body::jsonb,overlay_object_id=NULL,overlay_object_sequence=NULL
FROM (SELECT unnest(@session_ids::uuid[]) AS id,unnest(@object_ids::uuid[]) AS object_id,unnest(@bodies::text[]) AS body) v
WHERE p.id=v.id AND p.overlay_object_id=v.object_id AND p.expires_at>now();

-- name: NextReferencedPrivateThemeObjects :many
SELECT o.id,o.kind,o.sha256,o.size,o.verified,o.retiring FROM theme_content_objects o
WHERE o.id > @after_id::uuid AND (
 EXISTS(SELECT 1 FROM theme_catalog_releases r WHERE r.package_object_id=o.id)
 OR EXISTS(SELECT 1 FROM preview_sessions p WHERE p.overlay_object_id=o.id AND p.expires_at>now())
)
ORDER BY o.id LIMIT @batch_size::integer;
