-- name: RequestPrivacyErasure :one
-- Durable from this commit: Jobs erases the subject's rows and reports when
-- every private copy is gone. No row is returned for a caller who is not a
-- current owner, for a store with 100 open requests, and for a subject whose
-- erasure is already open (the caller then reads that one).
INSERT INTO commerce.privacy_erasures (requested_by,email,customer_source_id,customer_id)
SELECT sqlc.arg(owner_id)::uuid,sqlc.arg(email)::text,sqlc.narg(customer_source_id)::uuid,sqlc.narg(customer_id)::bigint
WHERE EXISTS (SELECT FROM memberships m WHERE m.user_id=sqlc.arg(owner_id)::uuid AND m.role='owner' AND m.suspended_at IS NULL)
  AND (SELECT count(*) FROM commerce.privacy_erasures e WHERE e.state<>'completed')<100
ON CONFLICT (email,coalesce(customer_source_id,'00000000-0000-0000-0000-000000000000'),coalesce(customer_id,0)) WHERE state<>'completed' DO NOTHING
RETURNING id;

-- name: OpenPrivacyErasure :one
SELECT e.id FROM commerce.privacy_erasures e
WHERE e.state<>'completed' AND e.email=sqlc.arg(email)::text
  AND e.customer_source_id IS NOT DISTINCT FROM sqlc.narg(customer_source_id)::uuid
  AND e.customer_id IS NOT DISTINCT FROM sqlc.narg(customer_id)::bigint;

-- name: PrivacyErasure :one
SELECT e.id,e.state,e.email,coalesce(e.customer_id,0)::bigint AS customer_id,e.requested_at,e.scanned_at,e.completed_at,e.attempts
FROM commerce.privacy_erasures e
WHERE e.id=sqlc.arg(id)
  AND EXISTS (SELECT FROM memberships m WHERE m.user_id=sqlc.arg(owner_id)::uuid AND m.role='owner' AND m.suspended_at IS NULL);

-- name: PrivacyErasures :many
-- The store's latest requests. A completed one no longer names its subject.
SELECT e.id,e.state,e.email,coalesce(e.customer_id,0)::bigint AS customer_id,e.requested_at,e.scanned_at,e.completed_at,e.attempts
FROM commerce.privacy_erasures e
WHERE EXISTS (SELECT FROM memberships m WHERE m.user_id=sqlc.arg(owner_id)::uuid AND m.role='owner' AND m.suspended_at IS NULL)
ORDER BY e.requested_at DESC,e.id LIMIT 50;

-- name: PrivacyOwner :one
SELECT EXISTS (SELECT FROM memberships m WHERE m.user_id=sqlc.arg(owner_id)::uuid AND m.role='owner' AND m.suspended_at IS NULL) AS owner;
