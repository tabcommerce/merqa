-- name: NamedStockReview :many
-- One snapshot of an owner: its version and every balance. No row: the owner tracks no stock.
SELECT o.version, b.location_id, b.quantity
FROM commerce.stock_owners o
LEFT JOIN commerce.stock_balances b ON b.owner_id = o.owner_id
WHERE o.owner_id = @owner_id
ORDER BY b.location_id;

-- name: LockNamedStockOwner :one
-- Every command of an owner takes this row first, as the products module does, so two never interleave.
SELECT o.version FROM commerce.stock_owners o
WHERE o.owner_id = @owner_id
FOR UPDATE;

-- name: LockNamedOwnerBalances :many
-- In location order, the order the Storefront order transaction locks balances in.
SELECT b.location_id, b.quantity FROM commerce.stock_balances b
WHERE b.owner_id = @owner_id
ORDER BY b.location_id
FOR UPDATE;

-- name: OpenNamedStockBalance :execrows
-- The first stock of an owner at an active location starts from 0. No row: there is no such active location.
INSERT INTO commerce.stock_balances(owner_id,location_id,quantity)
SELECT @owner_id::bigint, l.location_id, 0 FROM commerce.stock_locations l
WHERE l.location_id = @location_id AND l.active
ON CONFLICT (owner_id,location_id) DO NOTHING;

-- name: NamedOwnerHolds :many
-- Units open orders and checkouts hold, by location (0 is Unassigned).
SELECT coalesce(h.location_id,0)::bigint AS location_id, sum(h.quantity)::bigint AS quantity
FROM commerce.stock_holds h
WHERE h.owner_id = @owner_id::bigint AND (h.expires_at IS NULL OR h.expires_at > now())
GROUP BY coalesce(h.location_id,0);

-- name: ReadNamedStockCommand :one
SELECT CASE WHEN EXISTS(SELECT FROM commerce.stock_owners o WHERE o.inventory_id=c.inventory_id)
            THEN c.digest ELSE ''::bytea END::bytea AS digest
FROM commerce.stock_commands c WHERE c.command_id=$1;

-- name: InsertNamedStockCommand :exec
-- A command is written with its balances in one transaction, so it is only ever applied.
INSERT INTO commerce.stock_commands(command_id,owner_id,location_id,expected_version,expected_stock,delta,digest,state)
VALUES($1,$2,$3,$4,$5,$6,$7,'applied');

-- name: SetNamedStockBalances :execrows
UPDATE commerce.stock_balances b SET quantity=c.quantity
FROM (SELECT unnest(@locations::bigint[]) AS location_id, unnest(@quantities::bigint[]) AS quantity) c
WHERE b.owner_id = @owner_id AND b.location_id=c.location_id;

-- name: TouchNamedStockOwner :exec
UPDATE commerce.stock_owners SET version=gen_random_uuid() WHERE owner_id=$1;

-- name: RecordNamedStockMovements :exec
-- One ledger line per balance a command changed, referring to the request that made it.
INSERT INTO commerce.stock_movements(owner_id,location_id,before_balance,after_balance,owner_total,delta,reason,reference_kind,reference_id)
SELECT @owner_id::bigint, m.location_id, m.before_balance::int, (m.before_balance + m.delta)::int, (@owner_total::bigint)::int, m.delta::int,
       @reason::text, 'request', @request_id::text
FROM (SELECT unnest(@locations::bigint[]) AS location_id, unnest(@befores::bigint[]) AS before_balance, unnest(@deltas::bigint[]) AS delta) m;
