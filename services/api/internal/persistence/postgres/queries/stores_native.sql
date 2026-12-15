-- What the stores module reads and writes about the store itself, beyond NativeShopFacts. Nothing here
-- reads a remote connection: the store's own rows are the only authority.

-- name: StoreShopSettings :one
-- The rest of what getShop answers: the unit product dimensions are entered in, and whether the merchant
-- prevents inventory updates. A store that never saved settings gets the defaults the settings form shows.
SELECT COALESCE(t.dimension_unit, 'cm')::text AS dimension_unit,
       COALESCE(t.inventory_locked, false)::boolean AS inventory_locked
FROM stores s
LEFT JOIN commerce.store_settings t ON true
WHERE s.singleton;

-- name: SaveStoreInventoryLock :one
-- "Prevent inventory updates" is the merchant's switch; the products module refuses stock writes while it
-- is on (NativeInventoryLocked) and Storefront reads it with the shop. The settings version is left alone:
-- no settings form holds this column, so an open form stays valid.
INSERT INTO commerce.store_settings AS s (inventory_locked)
VALUES (sqlc.arg(locked)::boolean)
ON CONFLICT (singleton) DO UPDATE SET inventory_locked = EXCLUDED.inventory_locked, updated_at = now()
RETURNING COALESCE(s.inventory_locked, false)::boolean AS inventory_locked;

-- name: StoreMayOpen :one
-- Whether the storefront password may be turned off: the store is neither paused nor leaving.
SELECT EXISTS (SELECT 1 FROM stores s WHERE s.singleton AND NOT s.billing_paused AND NOT s.edge_paused
  AND NOT EXISTS (SELECT 1 FROM store_exit e))::boolean AS may_open;

-- name: StorePaymentGateways :many
-- Checkout readiness by provider and mode across its grant generations.
SELECT provider, (mode='live')::boolean AS live,
       bool_or(state='active' AND checkout_selection='selected')::boolean AS enabled
FROM commerce.payment_grant_status
WHERE state <> 'unavailable'
GROUP BY provider, mode
ORDER BY provider, live DESC;
