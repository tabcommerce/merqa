-- The shopper's cart, kept natively. One row per cart session: `selection` is what the shopper chose
-- (lines, codes, note, addresses, delivery), `quote` the amounts Go last computed for it. Go is the only
-- writer and the only calculator; nothing here calls out of the database.

-- name: ReadCart :one
SELECT checkout_id, revision, selection, quote, quote_expires, changed_at
FROM commerce.checkout_cart_commits
WHERE source_id = sqlc.arg(source_id) AND session_hash = sqlc.arg(session_hash);

-- name: LockCart :one
-- Serializes the writers of one cart session (two tabs, a double submit).
SELECT checkout_id, revision, selection, quote, quote_expires, changed_at
FROM commerce.checkout_cart_commits
WHERE source_id = sqlc.arg(source_id) AND session_hash = sqlc.arg(session_hash)
FOR UPDATE;

-- name: CreateCart :one
INSERT INTO commerce.checkout_cart_commits(source_id, session_hash, revision, generation, selection, quote_digest, quote, quote_expires, abandon_at)
VALUES (sqlc.arg(source_id), sqlc.arg(session_hash), 1, 1, sqlc.arg(selection)::jsonb, sqlc.arg(quote_digest)::bytea,
        sqlc.arg(quote)::jsonb, sqlc.arg(quote_expires)::timestamptz, sqlc.arg(abandon_at)::timestamptz)
ON CONFLICT (source_id, session_hash) DO NOTHING
RETURNING checkout_id, revision;

-- name: SaveCart :execrows
-- A compare-and-set on the revision the writer read: a concurrent change wins and this one is retried.
UPDATE commerce.checkout_cart_commits
SET revision = revision + 1, change_id = gen_random_uuid(), selection = sqlc.arg(selection)::jsonb, quote_digest = sqlc.arg(quote_digest)::bytea,
    quote = sqlc.arg(quote)::jsonb, quote_expires = sqlc.arg(quote_expires)::timestamptz, changed_at = statement_timestamp(),
    abandon_at = sqlc.arg(abandon_at)::timestamptz
WHERE source_id = sqlc.arg(source_id) AND session_hash = sqlc.arg(session_hash)
  AND revision = sqlc.arg(revision)::bigint;

-- name: DeleteCart :execrows
DELETE FROM commerce.checkout_cart_commits
WHERE source_id = sqlc.arg(source_id) AND session_hash = sqlc.arg(session_hash);




-- name: DecrementStock :many
-- The conditional decrement: a balance that no longer covers its quantity changes nothing and returns no row,
-- so the caller compares the rows it gets with the rows it asked for and refuses the order on a difference.
UPDATE commerce.stock_balances b
SET quantity = b.quantity - w.quantity
FROM jsonb_to_recordset(sqlc.arg(wanted)::jsonb) AS w(owner_id bigint, location_id bigint, quantity bigint)
WHERE b.owner_id = w.owner_id AND b.location_id = w.location_id
  AND w.quantity > 0 AND b.quantity >= w.quantity
RETURNING b.owner_id, b.location_id, (b.quantity + w.quantity)::bigint AS before_balance, b.quantity AS after_balance;

-- name: RestoreStock :many
-- Returns units to the balances an order was fulfilled from (a cancellation).
UPDATE commerce.stock_balances b
SET quantity = b.quantity + w.quantity
FROM jsonb_to_recordset(sqlc.arg(returned)::jsonb) AS w(owner_id bigint, location_id bigint, quantity bigint)
WHERE b.owner_id = w.owner_id AND b.location_id = w.location_id AND w.quantity > 0
RETURNING b.owner_id, b.location_id, (b.quantity - w.quantity)::bigint AS before_balance, b.quantity AS after_balance;

-- name: OwnerStockTotals :many
SELECT b.owner_id, sum(b.quantity)::bigint AS total
FROM commerce.stock_balances b
WHERE b.owner_id = ANY(sqlc.arg(owner_ids)::bigint[])
GROUP BY b.owner_id ORDER BY b.owner_id;

-- name: InsertStockMovements :exec
-- The ledger of every balance change.
INSERT INTO commerce.stock_movements(owner_id, location_id, before_balance, after_balance, owner_total, delta, reason, reference_kind, reference_id)
SELECT w.owner_id, w.location_id, w.before_balance, w.after_balance, w.owner_total, w.delta,
       sqlc.arg(reason)::text, sqlc.arg(reference_kind)::text, sqlc.arg(reference_id)::text
FROM jsonb_to_recordset(sqlc.arg(movements)::jsonb) AS w(owner_id bigint, location_id bigint, before_balance int, after_balance int, owner_total int, delta int)
ORDER BY w.owner_id, w.location_id;
