-- name: AdvanceRecoverySession :execrows
INSERT INTO commerce.recovery_sessions (source_id, session_hash, revision, mutated_at)
VALUES ( @source_id, @session_hash, @revision, @mutated_at)
ON CONFLICT (source_id, session_hash) DO UPDATE
SET revision = EXCLUDED.revision, mutated_at = GREATEST(recovery_sessions.mutated_at, EXCLUDED.mutated_at)
WHERE recovery_sessions.revision < EXCLUDED.revision;

-- name: LockOpenRecovery :one
SELECT id, state, expires_at FROM commerce.recovery_generations
WHERE source_id = @source_id AND session_hash = @session_hash
AND state IN ('active','abandoned','restoring','interrupted') FOR UPDATE;

-- name: InsertRecoveryGeneration :exec
INSERT INTO commerce.recovery_generations (source_id, session_hash, email, lines, state, created_at, mutated_at, expires_at)
VALUES ( @source_id, @session_hash, @email, @lines, 'active', @mutated_at, @mutated_at, @expires_at);

-- name: RefreshRecoveryGeneration :exec
UPDATE commerce.recovery_generations SET email = @email, lines = @lines, mutated_at = GREATEST(mutated_at, @mutated_at::timestamp with time zone),
    version = version + 1, state = 'active', token_hash = NULL, token_until = NULL
WHERE source_id = @source_id AND id = @id AND state IN ('active','abandoned');

-- name: CloseRecoveryCapture :exec
UPDATE commerce.recovery_generations SET state = @state, version = version + 1,
    token_hash = NULL, token_until = NULL, attempt_id = NULL, lease_until = NULL
WHERE source_id = @source_id AND id = @id;

-- name: LockRecoveryCapability :one
-- suppressed: the recovery's e-mail address has placed an order since the recovery began, so it gets no link.
SELECT g.state, g.version, g.expires_at, g.token_hash, g.token_until, g.attempt_id,
    (e.order_id IS NOT NULL)::boolean AS suppressed
FROM commerce.recovery_generations g
JOIN commerce.checkout_recovery_entries e USING (source_id, id)
WHERE g.source_id = @source_id AND g.id = @id AND g.session_hash IS NOT NULL FOR UPDATE OF g;

-- name: WriteRecoveryCapability :exec
UPDATE commerce.recovery_generations SET token_hash = @token_hash, token_until = @token_until, version = version + 1
WHERE source_id = @source_id AND id = @id AND state = 'abandoned';

-- name: ClaimRecoveryAttempt :exec
UPDATE commerce.recovery_generations SET state = 'restoring', attempt_id = @attempt_id, lease_until = @lease_until,
    token_hash = NULL, token_until = NULL, version = version + 1
WHERE source_id = @source_id AND id = @id AND state = 'abandoned';

-- name: ConvertOrderedRecoveries :exec
WITH ordered AS (SELECT g.source_id,g.id FROM commerce.recovery_generations g
    WHERE g.state IN ('active','abandoned')
      AND EXISTS(SELECT FROM commerce.checkout_recovery_entries e WHERE e.source_id = g.source_id AND e.id = g.id AND e.order_id IS NOT NULL)
    ORDER BY g.id LIMIT 100 FOR UPDATE OF g SKIP LOCKED)
UPDATE commerce.recovery_generations g SET state='converted',version=version+1,token_hash=NULL,token_until=NULL
FROM ordered s WHERE (g.source_id,g.id)=(s.source_id,s.id);

-- name: AdvanceDueRecoveries :exec
WITH due AS (
    SELECT g.source_id, g.id FROM commerce.recovery_generations g
    WHERE g.session_hash IS NOT NULL AND g.expires_at > @as_of AND
        ((g.state = 'active' AND g.mutated_at <= @abandon_before) OR (g.state = 'restoring' AND g.lease_until <= @as_of))
    ORDER BY g.expires_at, g.id LIMIT 100 FOR UPDATE SKIP LOCKED
)
UPDATE commerce.recovery_generations r SET state = CASE r.state WHEN 'active' THEN 'abandoned' ELSE 'interrupted' END,
    lease_until = NULL, version = r.version + 1 FROM due
WHERE r.source_id = due.source_id AND r.id = due.id;

-- name: PurgeExpiredRecoveries :exec
WITH due AS (
    SELECT g.source_id, g.id FROM commerce.recovery_generations g
    WHERE g.expires_at <= @as_of
    ORDER BY g.expires_at, g.id LIMIT 100 FOR UPDATE SKIP LOCKED
)
DELETE FROM commerce.recovery_generations r USING due
WHERE r.source_id = due.source_id AND r.id = due.id;

-- name: PurgeExpiredRecoverySessions :exec
WITH due AS (
    SELECT s.source_id, s.session_hash FROM commerce.recovery_sessions s
    WHERE s.mutated_at <= @cutoff
    ORDER BY s.mutated_at, s.session_hash LIMIT 100 FOR UPDATE SKIP LOCKED
)
DELETE FROM commerce.recovery_sessions r USING due
WHERE r.source_id = due.source_id AND r.session_hash = due.session_hash;

-- name: NativeCheckoutRecoveries :many
-- The store's checkout recoveries, read from the rows the storefront's cart writes under the store's own
-- source (source_id is nativesource.ID): no connection row is consulted. The amounts are the cart's last
-- quote summary. A recovery whose e-mail address has placed an order since it began reads as converted,
-- and that order is the recovered one.
SELECT e.id, e.resource_id, e.email, e.lines, e.state::text AS state, e.version, e.created_at, e.mutated_at, e.expires_at, e.token_until, e.lease_until,
       coalesce(e.currency,'')::text AS currency, coalesce(e.total,'')::text AS total, coalesce(e.scale,'')::text AS decimals,
       coalesce(e.confirmed,false)::boolean AS confirmed, coalesce(e.order_id,0)::bigint AS order_id,
       count(*) OVER() AS total_count
FROM commerce.checkout_recovery_entries e
WHERE e.source_id = @source_id
  AND (sqlc.arg(resource_id)::bigint=0 OR e.resource_id=sqlc.arg(resource_id))
  AND (sqlc.arg(state_filter)::text='' OR e.state=sqlc.arg(state_filter))
  AND (sqlc.arg(search)::text='' OR strpos(lower(e.email),lower(sqlc.arg(search)))>0)
ORDER BY e.mutated_at DESC, e.id LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(skip_rows)::bigint;

-- name: RecoveryLineItems :many
-- The products behind a recovery's cart lines, for their names and pictures. An id is a variant's, else a
-- product's (the cart's concrete item id); an id that names neither has no row.
SELECT w.id::bigint AS id, p.id AS product_id, COALESCE(v.id, 0)::bigint AS variant_id, p.title,
       COALESCE(v.title, '')::text AS variant_title,
       COALESCE(NULLIF(v.image->>'src', ''),
                (SELECT i.val->>'src' FROM jsonb_array_elements(CASE WHEN jsonb_typeof(p.images) = 'array' THEN p.images ELSE '[]'::jsonb END)
                     WITH ORDINALITY AS i(val, n) WHERE COALESCE(i.val->>'src', '') <> '' ORDER BY i.n LIMIT 1), '')::text AS image_url
FROM unnest(sqlc.arg(ids)::bigint[]) AS w(id)
LEFT JOIN commerce.product_variants v ON v.id = w.id
JOIN commerce.products p ON p.id = COALESCE(v.product_id, w.id);
