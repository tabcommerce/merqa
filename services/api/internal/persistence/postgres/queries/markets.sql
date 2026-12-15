-- name: GetStoreMarkets :one
-- market-inheritance.md "Storage and delivery": the store's markets document, and whether its runtime copy
-- has not reached the store yet. No row: the store has no document.
SELECT m.version, m.markets, m.fx,
       COALESCE(r.delivered_revision < r.revision, false)::boolean AS pending
FROM store_markets m
LEFT JOIN store_runtime r ON true
;

-- name: SeedStoreMarkets :execrows
-- A store's first document (its default markets), at version 1. Two first reads at once store one.
INSERT INTO store_markets (markets, fx) VALUES ( @markets, @fx)
ON CONFLICT (singleton) DO NOTHING;

-- name: SaveStoreMarkets :one
-- The compare-and-set a markets save runs: the checked rows and provenance replace the document when it is
-- still at the version the client read. No row is returned for a stale version. A market's shipping policy
-- (inheritance.shipping) is not the save's to change: a market that is already stored keeps the policy
-- stored at this moment, also when SetMarketShippingPolicy wrote it after the save read the document.
UPDATE store_markets s
SET markets = (
      SELECT COALESCE(jsonb_agg(
               CASE WHEN o.item #> '{inheritance,shipping}' IS NOT NULL AND jsonb_typeof(n.item -> 'inheritance') = 'object'
                    THEN jsonb_set(n.item, '{inheritance,shipping}', o.item #> '{inheritance,shipping}')
                    ELSE n.item END
               ORDER BY n.ord), '[]'::jsonb)
      FROM jsonb_array_elements(@markets::jsonb) WITH ORDINALITY AS n(item, ord)
      LEFT JOIN jsonb_array_elements(s.markets) AS o(item) ON o.item ->> 'id' = n.item ->> 'id'),
    fx = @fx, version = s.version + 1, updated_at = now()
WHERE s.version = @expected_version
RETURNING s.version;

-- name: SetMarketShippingPolicy :execrows
-- shipping.md "Shipping source": one market's shipping policy (custom: its own options; inherit: its
-- parent's), written in its row and nowhere else. The document's version does not move: it is the market
-- form's compare-and-set, and the policy belongs to the shipping editor, whose changes are ordered by the
-- runtime revision. A row without a policy (a legacy market) has its currency, catalogs and domain/language
-- of its own, as the market rules read it. No row is updated when the store has no such non-primary market.
UPDATE store_markets s
SET markets = (
      SELECT jsonb_agg(
               CASE WHEN e.item ->> 'id' = @market_id::text
                    THEN jsonb_set(e.item, '{inheritance}',
                           CASE WHEN jsonb_typeof(e.item -> 'inheritance') = 'object' THEN e.item -> 'inheritance'
                                ELSE '{"currency": "custom", "catalogs": "custom", "domain_language": "custom"}'::jsonb END
                           || jsonb_build_object('shipping', @mode::text))
                    ELSE e.item END
               ORDER BY e.ord)
      FROM jsonb_array_elements(s.markets) WITH ORDINALITY AS e(item, ord)),
    updated_at = now()
WHERE EXISTS (SELECT 1 FROM jsonb_array_elements(s.markets) AS m(item)
              WHERE m.item ->> 'id' = @market_id::text AND m.item -> 'primary' IS DISTINCT FROM 'true'::jsonb);

-- name: GetMarketReadinessInputs :one
-- A single store snapshot, including the directory's revision fence. Reading
-- a new store must not seed markets or trigger delivery.
SELECT m.markets, r.directory, COALESCE(r.revision,0)::bigint AS revision,
       COALESCE(r.directory_revision,0)::bigint AS directory_revision,
       ARRAY(SELECT d.host FROM domains d WHERE d.kind='custom' ORDER BY d.host)::text[] AS custom_hosts,
       EXISTS (SELECT 1 FROM domains d) AS has_host,
       COALESCE((SELECT t.id FROM themes t WHERE t.role='main'),'00000000-0000-0000-0000-000000000000'::uuid)::uuid AS theme_id
FROM stores s LEFT JOIN store_markets m ON true
LEFT JOIN store_runtime r ON true WHERE s.singleton;
