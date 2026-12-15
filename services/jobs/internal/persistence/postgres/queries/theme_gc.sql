-- name: LockThemeGC :exec
SELECT pg_advisory_xact_lock(1464819720);

-- name: ExpireThemeUploads :exec
UPDATE theme_uploads SET state='expired'
WHERE (id) IN (SELECT id FROM theme_uploads WHERE state IN ('prepared','transferring') AND expires_at<=now() ORDER BY expires_at LIMIT 100);

-- name: ExpireThemePreviews :exec
DELETE FROM preview_sessions WHERE id IN (SELECT id FROM preview_sessions WHERE expires_at<=now() ORDER BY expires_at LIMIT 100);

-- name: PruneThemeUploads :exec
DELETE FROM theme_uploads WHERE (id) IN (SELECT id FROM theme_uploads WHERE state NOT IN ('prepared','transferring') AND updated_at<now()-interval '30 days' ORDER BY updated_at LIMIT 100);

-- name: PruneThemePublications :exec
DELETE FROM theme_publications WHERE (id) IN (SELECT id FROM theme_publications WHERE created_at<now()-interval '30 days' ORDER BY created_at LIMIT 100);

-- name: PruneDeveloperAttempts :exec
DELETE FROM developer_attempts WHERE device_hash IN (SELECT device_hash FROM developer_attempts WHERE expires_at<=now() ORDER BY expires_at LIMIT 100);

-- name: PruneDeveloperGrants :exec
DELETE FROM developer_grants WHERE id IN (SELECT id FROM developer_grants WHERE revoked OR expires_at<=now() ORDER BY expires_at LIMIT 100);

-- name: PruneThemeRevisions :exec
DELETE FROM theme_revisions WHERE id IN (
 SELECT r.id FROM theme_revisions r JOIN themes t ON t.id=r.theme_id
 WHERE r.theme_version<>t.version
 AND r.theme_version < COALESCE((SELECT x.theme_version FROM theme_revisions x WHERE x.theme_id=r.theme_id ORDER BY x.theme_version DESC OFFSET 49 LIMIT 1),0)
 AND NOT EXISTS(SELECT 1 FROM preview_sessions p WHERE p.revision_id=r.id AND p.expires_at>now())
 AND NOT EXISTS(SELECT 1 FROM theme_schedules s WHERE s.revision_id=r.id AND s.state='pending')
 AND NOT EXISTS(SELECT 1 FROM theme_publication_pins p WHERE p.revision_id=r.id)
 AND NOT EXISTS(SELECT 1 FROM theme_uploads u WHERE ((u.base_revision_id=r.id AND u.state IN ('prepared','transferring') AND u.expires_at>now()) OR (u.revision_id=r.id AND u.state='committed' AND u.updated_at>=now()-interval '30 days')))
 ORDER BY r.created_at,r.id LIMIT 100
);

-- name: MarkUnreferencedThemeBlobs :exec
INSERT INTO theme_gc_candidates(sha256)
SELECT b.sha256 FROM theme_blobs b WHERE NOT EXISTS(SELECT 1 FROM theme_body_references r WHERE r.sha256=b.sha256)
AND NOT EXISTS(SELECT 1 FROM theme_gc_candidates c WHERE c.sha256=b.sha256)
ORDER BY b.sha256 LIMIT 100 ON CONFLICT DO NOTHING;

-- name: MarkUnreferencedThemeAssets :exec
INSERT INTO theme_gc_candidates(sha256)
SELECT sum FROM unnest(@hashes::bytea[]) x(sum) WHERE NOT EXISTS(SELECT 1 FROM theme_body_references r WHERE r.sha256=x.sum)
ON CONFLICT DO NOTHING;

-- name: MatureThemeGCCandidates :many
SELECT c.sha256 FROM theme_gc_candidates c WHERE first_unreferenced_at<now()-interval '48 hours'
AND NOT EXISTS(SELECT 1 FROM theme_body_references r WHERE r.sha256=c.sha256)
ORDER BY first_unreferenced_at,c.sha256 LIMIT 100;

-- name: DeleteCollectedThemeBlobs :exec
DELETE FROM theme_blobs WHERE sha256=ANY(@hashes::bytea[]);

-- name: DeleteCollectedThemeCandidates :exec
DELETE FROM theme_gc_candidates WHERE sha256=ANY(@hashes::bytea[]);

-- name: ThemeStagingOwners :many
SELECT x.store_id::uuid AS store_id,x.operation_id::uuid AS operation_id, (s.store_id IS NOT NULL)::boolean AS store_exists,
 (u.id IS NOT NULL)::boolean AS operation_exists,
 COALESCE(u.state IN ('prepared','transferring') AND u.expires_at>now(),false)::boolean AS active
FROM (SELECT unnest(@stores::uuid[]) AS store_id,unnest(@operations::uuid[]) AS operation_id) x
LEFT JOIN store_identity s ON s.store_id=x.store_id
LEFT JOIN theme_uploads u ON u.id=x.operation_id;

-- name: PruneThemeCreations :exec
DELETE FROM theme_creation_receipts WHERE (operation_id) IN (
 SELECT operation_id FROM theme_creation_receipts WHERE created_at<now()-interval '30 days'
 ORDER BY created_at LIMIT 100
);
