-- name: GetRuntime :one
-- shipping.md "Runtime copy and delivery": the store's runtime document read by one statement, so its
-- sections are those of that revision: the shipping options (ordered by market then position) and, when
-- the store has a markets document, the markets section {version, markets, fx}. A store without a row is
-- at revision 0.
SELECT COALESCE(r.revision, 0)::bigint AS revision,
       COALESCE((
         SELECT jsonb_agg(jsonb_build_object('id', o.id, 'market_id', o.market_id, 'enabled', o.enabled, 'title', o.title,
                                             'free_over', o.free_over, 'rates', o.rates)
                          -- An address option keeps the shape every Bridge knows; only a pickup option adds keys.
                          || CASE WHEN o.delivery = 'pickup_point'
                               THEN jsonb_build_object('delivery', o.delivery, 'carriers', to_jsonb(o.carriers))
                               ELSE '{}'::jsonb END
                          ORDER BY o.market_id, o.position, o.id)
         FROM shipping_options o), '[]'::jsonb)::jsonb AS options,
       (SELECT jsonb_build_object('version', m.version, 'markets', m.markets, 'fx', m.fx)
        FROM store_markets m)::jsonb AS markets
FROM public.stores s
LEFT JOIN store_runtime r ON true;

-- name: BumpStoreRuntime :one
-- One more runtime revision, due for delivery now: every change to what the copy carries runs this in its
-- own transaction. (A shipping change uses AdvanceStoreRuntime, which also compares the revision.)
INSERT INTO store_runtime (revision) VALUES (1)
ON CONFLICT (singleton) DO UPDATE
  SET revision = store_runtime.revision + 1, changed_at = now(), due_at = now(), failures = 0
RETURNING revision;

-- name: GetRuntimeMarkets :one
-- What the store's own runtime is derived from, as one read: its revision, the revision last applied and the
-- markets document the storefront market directory comes from (NULL: the store has no document). A store
-- without a runtime row is at revision 0.
SELECT COALESCE(r.revision, 0)::bigint AS revision,
       COALESCE(r.delivered_revision, 0)::bigint AS delivered_revision,
       COALESCE(r.directory_revision, 0)::bigint AS directory_revision,
       (SELECT m.markets FROM store_markets m)::jsonb AS markets
FROM public.stores s
LEFT JOIN store_runtime r ON true;

-- name: RecordRuntimeDelivery :exec
-- The store's runtime is applied at @revision: the revision is marked delivered and the storefront market
-- directory derived from that revision's markets document (market-inheritance.md "Directory") is stored. A
-- derivation that finishes after a newer one never lowers the mark or replaces the newer directory.
UPDATE store_runtime r SET delivered_revision = GREATEST(r.delivered_revision, @revision::bigint), failures = 0,
  directory = CASE WHEN r.directory_revision < @revision::bigint THEN @directory::jsonb ELSE r.directory END,
  directory_revision = GREATEST(r.directory_revision, @revision::bigint)
;

-- name: GetMarketDirectory :one
-- The storefront market directory last derived for the store (market-inheritance.md "Directory"); NULL before
-- its runtime was first applied.
SELECT directory FROM store_runtime;
