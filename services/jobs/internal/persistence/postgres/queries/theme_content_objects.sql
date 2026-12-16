-- name: ResetReferencedThemeContentCandidates :execrows
UPDATE theme_content_objects o SET candidate_at=NULL
WHERE o.id IN (
 SELECT x.id FROM theme_content_objects x WHERE x.candidate_at IS NOT NULL AND NOT x.retiring
 AND (NOT @snapshots_only::boolean OR x.kind='snapshots')
 AND (x.protected_until>now() OR EXISTS(SELECT 1 FROM preview_sessions p WHERE p.overlay_object_id=x.id)
 OR EXISTS(SELECT 1 FROM runtime_manifest_files f WHERE f.object_id=x.id)
 OR EXISTS(SELECT 1 FROM theme_snapshots s WHERE s.object_id=x.id)
 OR (x.kind='objects' AND EXISTS(SELECT 1 FROM theme_body_references r WHERE r.sha256=x.sha256))
 OR EXISTS(SELECT 1 FROM theme_catalog_releases r WHERE r.package_object_id=x.id))
 ORDER BY x.candidate_at,x.id LIMIT 100
);

-- name: MarkThemeContentCandidates :execrows
UPDATE theme_content_objects o SET candidate_at=now()
WHERE o.id IN (
 SELECT x.id FROM theme_content_objects x WHERE x.candidate_at IS NULL AND NOT x.retiring
 AND (NOT @snapshots_only::boolean OR x.kind='snapshots')
 AND x.protected_until<=now()
 AND NOT EXISTS(SELECT 1 FROM preview_sessions p WHERE p.overlay_object_id=x.id)
 AND NOT EXISTS(SELECT 1 FROM runtime_manifest_files f WHERE f.object_id=x.id)
 AND NOT EXISTS(SELECT 1 FROM theme_snapshots s WHERE s.object_id=x.id)
 AND NOT EXISTS(SELECT 1 FROM theme_catalog_releases r WHERE r.package_object_id=x.id)
 AND (x.kind<>'objects' OR NOT EXISTS(SELECT 1 FROM theme_body_references r WHERE r.sha256=x.sha256))
 ORDER BY x.protected_until,x.id LIMIT 100 FOR UPDATE SKIP LOCKED
) AND o.protected_until<=now();

-- name: ClaimThemeContentCandidates :many
UPDATE theme_content_objects o SET retiring=true
WHERE o.id IN (
 SELECT x.id FROM theme_content_objects x
 WHERE (NOT @snapshots_only::boolean OR x.kind='snapshots')
 AND NOT (x.id=ANY(@failed_ids::uuid[])) AND x.protected_until<=now() AND (x.retiring OR x.candidate_at<now()-interval '48 hours')
 AND NOT EXISTS(SELECT 1 FROM preview_sessions p WHERE p.overlay_object_id=x.id)
 AND NOT EXISTS(SELECT 1 FROM runtime_manifest_files f WHERE f.object_id=x.id)
 AND NOT EXISTS(SELECT 1 FROM theme_snapshots s WHERE s.object_id=x.id)
 AND NOT EXISTS(SELECT 1 FROM theme_catalog_releases r WHERE r.package_object_id=x.id)
 AND (x.retiring OR x.kind<>'objects' OR NOT EXISTS(SELECT 1 FROM theme_body_references r WHERE r.sha256=x.sha256))
 ORDER BY x.candidate_at,x.id LIMIT 20 FOR UPDATE SKIP LOCKED
) AND o.protected_until<=now()
RETURNING o.id,o.kind,o.sha256,o.size;

-- name: FinalizeThemeContentDeletion :exec
DELETE FROM theme_content_objects WHERE retiring AND id=ANY(@ids::uuid[]);
