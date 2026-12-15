-- name: GetShippingState :one
-- shipping.md "Runtime copy and delivery": the store's runtime revision, the revision last applied and its
-- options (ordered by market then position) read by one statement, so the options are those of that
-- revision. A store without a row is at revision 0. With them, the store's market rows (market-inheritance.md
-- "Storage and delivery"): shipping reads its markets from the store's document. A store without a document
-- has no rows.
SELECT COALESCE(r.revision, 0)::bigint AS revision,
       COALESCE(r.delivered_revision, 0)::bigint AS delivered_revision,
       COALESCE(r.last_intent, '')::text AS last_intent,
       COALESCE((
         SELECT jsonb_agg(jsonb_build_object('id', o.id, 'market_id', o.market_id, 'enabled', o.enabled, 'title', o.title,
                                             'free_over', o.free_over, 'rates', o.rates, 'delivery', o.delivery,
                                             'carriers', to_jsonb(o.carriers))
                          ORDER BY o.market_id, o.position, o.id)
         FROM shipping_options o WHERE o.delivery = 'address'), '[]'::jsonb)::jsonb AS options,
       m.markets AS market_rows
FROM public.stores s
LEFT JOIN store_runtime r ON true
LEFT JOIN store_markets m ON true;

-- name: GetShippingDestinations :one
-- Where the store ships and where its tax depends on a state, from its own settings. The general settings
-- hold the sell-to and ship-to choices as the settings form stores them (commerce-settings.md "General": a
-- choice, and a country list as a JSON array in a string); a store that never saved them sells and ships
-- everywhere. state_tax_countries are the countries of the tax rates that name a state while tax follows the
-- shipping address (pickup-points.md "Tax"); '' is a rate with a state and no country.
SELECT COALESCE(t.checkout_settings #>> '{general,sell_to}', 'all')::text AS sell_to,
       COALESCE(t.checkout_settings #>> '{general,sell_countries}', '[]')::text AS sell_countries,
       COALESCE(t.checkout_settings #>> '{general,exclude_countries}', '[]')::text AS exclude_countries,
       COALESCE(t.checkout_settings #>> '{general,ship_to}', '')::text AS ship_to,
       COALESCE(t.checkout_settings #>> '{general,ship_countries}', '[]')::text AS ship_countries,
       ARRAY(SELECT DISTINCT COALESCE(r.country_code, '')
             FROM commerce.tax_rates r
             WHERE COALESCE(r.state_code, '') <> ''
               AND COALESCE(t.tax_based_on, 'shipping') = 'shipping'
             ORDER BY 1)::text[] AS state_tax_countries
FROM public.stores s
LEFT JOIN commerce.store_settings t ON true;

-- name: AdvanceStoreRuntime :one
-- The compare-and-set every shipping change starts with: one more revision when the store is still at the
-- revision the client read, due for delivery now. No row is returned for a stale revision. The row lock it
-- takes orders the store's changes.
INSERT INTO store_runtime (revision, last_intent)
SELECT 1, @last_intent::text
WHERE @expected_revision::bigint = 0 OR EXISTS (SELECT 1 FROM store_runtime)
ON CONFLICT (singleton) DO UPDATE
  SET revision = store_runtime.revision + 1, changed_at = now(), due_at = now(), failures = 0, last_intent = excluded.last_intent
  WHERE store_runtime.revision = @expected_revision::bigint
RETURNING revision;

-- name: CreateShippingOption :one
-- A new option goes to the end of its market's list.
INSERT INTO shipping_options (market_id, position, enabled, title, free_over, rates, delivery, carriers)
SELECT @market_id::text,
       COALESCE((SELECT max(o.position) FROM shipping_options o WHERE o.market_id = @market_id::text), 0) + 1,
       @enabled::boolean, @title::text, @free_over::text, @rates::jsonb, @delivery::text, @carriers::text[]
RETURNING id;

-- name: UpdateShippingOption :execrows
UPDATE shipping_options SET enabled = @enabled, title = @title, free_over = @free_over, rates = @rates,
  delivery = @delivery::text, carriers = @carriers::text[]
WHERE market_id = @market_id AND id = @id;

-- name: DeleteShippingOption :execrows
DELETE FROM shipping_options WHERE market_id = @market_id AND id = @id;

-- name: ReorderShippingOptions :execrows
-- @ids is the market's options in their new order.
UPDATE shipping_options o SET position = v.position::integer
FROM unnest(@ids::bigint[]) WITH ORDINALITY AS v(id, position)
WHERE o.market_id = @market_id AND o.id = v.id;

-- name: CopyShippingOptions :execrows
-- A market starting to customize gets its source's options under new ids, in the same order.
INSERT INTO shipping_options (market_id, position, enabled, title, free_over, rates, delivery, carriers)
SELECT @market_id::text, o.position, o.enabled, o.title, o.free_over, o.rates, o.delivery, o.carriers
FROM shipping_options o
WHERE o.market_id = @source_id::text AND o.delivery = 'address'
ORDER BY o.position, o.id;

-- name: DeleteShippingOptionsOfRemovedMarkets :execrows
-- Deleting a market deletes its options: every option of a market not in @keep goes. It runs in the
-- transaction that stores the markets.
DELETE FROM shipping_options WHERE NOT (market_id = ANY(@keep::text[]));
