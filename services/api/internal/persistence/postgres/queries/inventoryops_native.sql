-- name: AdminInventoryLocations :many
-- The named locations. Unassigned (location 0) is a balance, not a place a merchant manages.
SELECT l.location_id, coalesce(nullif(l.name,''),(SELECT name FROM stores WHERE singleton),'')::text AS name, l.address_fields, l.rank, l.active, l.fulfills_online, l.pickup_enabled, l.country_code
FROM commerce.stock_locations l
WHERE l.location_id > 0
ORDER BY l.active DESC, l.rank, l.location_id;

-- name: InventoryStockOwner :one
-- The product or variant an owner id names (both draw their ids from one sequence), whether it tracks
-- its own stock, and the inventory lock of the store.
SELECT o.name::text AS name, o.sku::text AS sku, o.managed::boolean AS managed,
       EXISTS (SELECT FROM commerce.store_settings s WHERE s.inventory_locked)::boolean AS locked
FROM (
    SELECT p.title AS name, coalesce(p.sku,'') AS sku, coalesce(p.manage_stock,false) AS managed
    FROM commerce.products p WHERE p.id = @owner_id
    UNION ALL
    SELECT concat_ws(' - ', p.title, nullif(v.title,'')), coalesce(v.sku,''), coalesce(v.manage_stock,false)
    FROM commerce.product_variants v JOIN commerce.products p ON p.id = v.product_id
    WHERE v.id = @owner_id
) o;

-- name: AdminInventoryMovements :many
-- The latest ledger lines of the owner, whoever wrote them: an Admin adjustment, a request here, an order.
SELECT m.id, coalesce(m.location_id,0)::bigint AS location_id, coalesce(m.delta,0)::int AS delta,
       coalesce(m.before_balance,0)::int AS before_balance, coalesce(m.after_balance,0)::int AS after_balance,
       coalesce(m.owner_total,0)::int AS owner_total, coalesce(m.reason,'')::text AS kind,
       (CASE WHEN m.reference_kind IN ('order','document') AND m.reference_id ~ '^[0-9]{1,18}$' THEN m.reference_id::bigint ELSE 0 END)::bigint AS reference_id,
       (CASE WHEN m.reference_kind = 'request' THEN m.reference_id ELSE '' END)::text AS request_id,
       date_part('epoch', m.created_at)::bigint AS created_at
FROM commerce.stock_movements m JOIN commerce.stock_owners o ON o.inventory_id=m.inventory_id
WHERE m.owner_id = @owner_id::bigint
ORDER BY m.id DESC LIMIT 100;

-- name: PrepareInventoryReceipt :execrows
-- A request id is prepared once, for one action and target, and may be applied for five minutes.
INSERT INTO commerce.inventory_operation_receipts(request_id,action,target_id,status,expires_at,inventory_id)
VALUES( @request_id, @action::text, @target_id::bigint, 'prepared', now() + interval '5 minutes',
    CASE WHEN @action::text IN ('stock.count','stock.allocate','stock.set_total')
         THEN (SELECT o.inventory_id FROM commerce.stock_owners o WHERE o.owner_id = @target_id::bigint) END)
ON CONFLICT (request_id) DO NOTHING;

-- name: LockInventoryReceipt :one
-- Waits for an apply in flight, so a request being applied is never reported as expired.
SELECT coalesce(action,'')::text AS action, coalesce(target_id,0)::bigint AS target_id, intent_digest,
       coalesce(status,'')::text AS status, coalesce(resource_id,0)::bigint AS resource_id,
       coalesce(date_part('epoch', expires_at),0)::bigint AS deadline,
       coalesce(expires_at <= now(), false)::boolean AS past_deadline,
       (coalesce(action,'') IN ('stock.count','stock.allocate','stock.set_total') AND NOT EXISTS(
            SELECT FROM commerce.stock_owners o WHERE o.inventory_id=r.inventory_id))::boolean AS retired
FROM commerce.inventory_operation_receipts r WHERE request_id=$1
FOR UPDATE;

-- name: ApplyInventoryReceipt :exec
UPDATE commerce.inventory_operation_receipts
SET status = 'applied', intent_digest = @intent_digest, resource_id = @resource_id::bigint, updated_at = now()
WHERE request_id = @request_id AND status='prepared';

-- name: LockInventoryLocations :exec
SELECT pg_advisory_xact_lock(hashtextextended('stock-locations', 0));

-- name: CreateInventoryLocation :one
INSERT INTO commerce.stock_locations(location_id, rank, active, fulfills_online, country_code, name, address_fields)
SELECT coalesce(max(location_id),0)+1, coalesce(max(rank),0)+1, @active::boolean, @fulfills_online::boolean, @country_code::text, @name::text, @address_fields::jsonb
FROM commerce.stock_locations RETURNING location_id;

-- name: UpdateInventoryLocation :exec
UPDATE commerce.stock_locations SET name= @name, active= @active, fulfills_online= @fulfills_online, country_code= @country_code,
 pickup_enabled=pickup_enabled AND @active AND @fulfills_online AND @country_code <> '',
 address_fields= @address_fields, rank=CASE WHEN NOT active AND @active THEN (SELECT max(l.rank)+1 FROM commerce.stock_locations l) ELSE rank END
WHERE commerce.stock_locations.location_id= @location_id;

-- name: SeedSetupLocation :exec
INSERT INTO commerce.stock_locations(location_id,rank,name)
SELECT 1,coalesce(max(rank),0)+1,(SELECT name FROM stores WHERE singleton) FROM commerce.stock_locations
ON CONFLICT(location_id) DO UPDATE SET name=excluded.name WHERE commerce.stock_locations.name='';

-- name: OffsetInventoryRanks :exec
UPDATE commerce.stock_locations SET rank=rank+(SELECT max(l.rank) FROM commerce.stock_locations l)
WHERE active AND location_id>0;

-- name: SaveInventoryRanks :exec
UPDATE commerce.stock_locations l SET rank=ordering.pos::integer
FROM unnest(@ids::bigint[]) WITH ORDINALITY AS ordering(id,pos) WHERE l.location_id=ordering.id;
