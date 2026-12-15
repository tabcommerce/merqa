-- Storefront is read-only on the platform database (architecture §4.5).

-- name: GetDomain :one
-- primary_host is where the host redirects: empty on the primary and on domains markets are served on.
SELECT d.host, i.store_id, d.kind, s.password_enabled, s.password, s.password_message, s.password_token,
 CASE WHEN d.is_primary OR d.serves_market THEN '' ELSE COALESCE((SELECT p.host FROM domains p WHERE p.is_primary),'') END::text AS primary_host
FROM domains d CROSS JOIN store_identity i CROSS JOIN stores s WHERE d.host = sqlc.arg(host) AND NOT s.edge_paused AND s.suspended_at IS NULL AND NOT (sqlc.arg(include_service_pauses)::boolean AND s.billing_paused);

-- name: UnsubscribeStoreByHost :one
-- One-click unsubscribe (notifications.md "One-click unsubscribe"): any domain of the store, whatever the
-- store's pause or suspension, so a paused store still honours an unsubscribe.
SELECT i.store_id FROM domains d CROSS JOIN store_identity i WHERE d.host = $1;

-- name: GetMainTheme :one
SELECT id, version FROM themes WHERE role = 'main';

-- name: GetTheme :one
SELECT id, version FROM themes WHERE id = $1;

-- name: ListThemeFiles :many
SELECT path, sha256 FROM theme_files WHERE theme_id = $1;

-- name: GetBlobs :many
SELECT sha256, body FROM theme_blobs WHERE sha256 = ANY(@sha256s::bytea[]);

-- name: GetPreviewSessionByToken :one
SELECT p.id,i.store_id,p.theme_id,p.kind,
 (CASE WHEN sqlc.arg(omit_overlay)::boolean THEN '{}'::jsonb ELSE p.overlay END)::jsonb AS "overlay",p.sequence,p.custom_data_grant,p.expires_at,p.revision_id,COALESCE(r.theme_version,0)::bigint AS pinned_version,
 p.overlay_object_id,o.sha256 AS overlay_sha256,COALESCE(o.size,0)::bigint AS overlay_size
FROM preview_sessions p CROSS JOIN store_identity i LEFT JOIN theme_revisions r ON r.id=p.revision_id AND r.theme_id=p.theme_id
LEFT JOIN theme_content_objects o ON o.id=p.overlay_object_id AND o.verified AND NOT o.retiring
WHERE p.token_hash=sqlc.arg(token_hash) AND p.expires_at>now()
 AND NOT EXISTS(SELECT 1 FROM stores s WHERE sqlc.arg(include_service_pauses)::boolean AND s.billing_paused)
 AND (p.kind='editor' OR r.id IS NOT NULL)
 AND NOT EXISTS(SELECT 1 FROM store_exit e WHERE e.phase<>'connected');

-- name: GetCacheGeneration :one
SELECT generation FROM edge_cache_state;

-- name: ListVersionThemeFiles :many
SELECT f.path,f.sha256 FROM theme_revisions r JOIN theme_revision_files f ON f.revision_id=r.id
WHERE r.theme_id=$1 AND r.theme_version=$2 ORDER BY f.path COLLATE "C";

-- name: ListMarketDomains :many
SELECT host FROM domains WHERE kind='custom' ORDER BY host;

-- name: GetCanonicalThemeBlobs :many
SELECT id,sha256,size FROM theme_content_objects
WHERE kind='objects' AND sha256=ANY(@sha256s::bytea[]) AND verified AND NOT retiring;

-- name: OneClickRecorded :one
-- notifications.md "One-click unsubscribe": the token's request exists (any state; oneclick_unsubscribes_token).
SELECT EXISTS (
    SELECT 1 FROM oneclick_unsubscribes l
    WHERE l.kind = sqlc.arg(kind)::text AND l.token_hash = sqlc.arg(token_hash)::bytea
)::boolean AS recorded;

-- name: OneClickPending :one
-- The store's requests that still hold a credential, counted up to cap only (oneclick_unsubscribes_due_idx).
SELECT count(*)::int FROM (
    SELECT 1 FROM oneclick_unsubscribes c WHERE c.state IN ('pending', 'failed')
    LIMIT sqlc.arg(cap)::int
) bounded;

-- name: RecordOneClickUnsubscribe :execrows
-- Recorded before the 200; nothing when the token's request already exists (a concurrent click).
INSERT INTO oneclick_unsubscribes (kind, token_hash, sealed)
VALUES (sqlc.arg(kind)::text, sqlc.arg(token_hash)::bytea, sqlc.arg(sealed)::bytea)
ON CONFLICT (kind, token_hash) DO NOTHING;

-- name: SealingKeyDirectory :one
-- Jobs' sealing public keys, current first (notifications.md "One-click unsubscribe").
SELECT public_keys FROM sealing_key_directory WHERE service = 'jobs';
