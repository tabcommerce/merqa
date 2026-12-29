-- name: CartProducts :many
-- Everything Go needs to price and route the concrete items of a cart: the product, the variant when the
-- id names one, and the collections promotions and shipping rates select on. A concrete id is
-- a published variant's id, else a product's; a private variant has no row here, so it cannot be bought.
SELECT coalesce(p.metadata->'customization_fields','[]'::jsonb)::jsonb AS customization_fields,
       c.concrete_id::bigint AS concrete_id, p.id AS product_id, COALESCE(v.id, 0)::bigint AS variant_id,
       coalesce(cardinality(delivery.files)>0,false)::boolean AS digital,
       coalesce(delivery.acknowledgement,'')::text AS download_notice,
       coalesce(delivery.multiple,false)::boolean AS multiple,
       coalesce(p.vendor,'')::text AS vendor,
       ARRAY(SELECT t.slug FROM commerce.product_tags t JOIN commerce.product_tag_links l ON l.tag_id=t.id WHERE l.product_id=p.id ORDER BY t.id)::text[] AS product_tags,
       p.title, p.slug, p.product_kind, p.status, COALESCE(p.online_store, true)::boolean AS online_store,
       COALESCE(v.title, '')::text AS variant_title,
       COALESCE(NULLIF(v.sku, ''), p.sku, '')::text AS sku,
       COALESCE(CASE WHEN v.id IS NULL THEN p.regular_price ELSE v.regular_price END::text, '')::text AS regular_price,
       COALESCE(CASE WHEN v.id IS NULL THEN p.sale_price ELSE v.sale_price END::text, '')::text AS sale_price,
       coalesce(si.owner_id,0)::bigint AS owner_id,
       coalesce(si.backorders,'no')::text AS backorders,
       COALESCE(CASE WHEN v.id IS NULL THEN p.stock_status ELSE COALESCE(v.stock_status, p.stock_status) END, 'instock')::text AS stock_status,
       COALESCE(CASE WHEN v.id IS NULL THEN p.virtual ELSE COALESCE(v.virtual, p.virtual) END, false)::boolean AS virtual,
       COALESCE(COALESCE(v.weight, p.weight)::text, '')::text AS weight,
       COALESCE(p.tax_status, 'taxable')::text AS tax_status, COALESCE(p.tax_class, '')::text AS tax_class,
       commerce.product_images(p.id)::jsonb AS images, commerce.media_image(v.image_id)::jsonb AS variant_image,
       commerce.variant_selected_options(v.id)::jsonb AS option_values,
       COALESCE((SELECT jsonb_agg(jsonb_build_object('name', o.name, 'values', commerce.option_value_names(o.id)) ORDER BY o.position NULLS LAST, o.id)
                 FROM commerce.product_options o WHERE o.product_id = p.id), '[]'::jsonb)::jsonb AS options,
       (p.product_kind = 'variable' AND v.id IS NULL)::boolean AS needs_variant,
       COALESCE((SELECT array_agg(cp.collection_id ORDER BY cp.collection_id) FROM commerce.collection_products cp
                 WHERE cp.product_id = p.id), '{}')::bigint[] AS collections
FROM unnest(sqlc.arg(ids)::bigint[]) AS c(concrete_id)
LEFT JOIN commerce.product_variants v ON v.id = c.concrete_id AND v.status = 'publish'
JOIN commerce.products p ON p.id = COALESCE(v.product_id, c.concrete_id)
LEFT JOIN commerce.sale_inventory si ON si.product_id=p.id AND si.concrete_id=coalesce(v.id,p.id)
LEFT JOIN commerce.digital_delivery delivery ON delivery.product_id=p.id AND delivery.variant_id=coalesce(v.id,0)
WHERE NOT EXISTS (SELECT FROM commerce.product_variants hidden
                  WHERE hidden.id = c.concrete_id AND hidden.status <> 'publish')
ORDER BY c.concrete_id;

-- name: StockLocations :many
-- The store's active locations that fulfil online orders, best rank first.
SELECT l.location_id, l.rank, l.pickup_enabled, l.country_code
FROM commerce.stock_locations l
WHERE l.location_id > 0 AND l.active AND l.fulfills_online
ORDER BY l.rank, l.location_id;

-- name: StockBalances :many
-- A consistent, unlocked observation for quoting; the order transaction reads the same rows FOR UPDATE.
SELECT b.owner_id, b.location_id, b.quantity,
       (SELECT o.location_unverified FROM commerce.stock_owners o
        WHERE o.owner_id = b.owner_id)::boolean AS unverified
FROM commerce.stock_balances b
JOIN commerce.stock_locations l ON l.location_id = b.location_id
WHERE b.owner_id = ANY(sqlc.arg(owner_ids)::bigint[]) AND ((l.active AND l.fulfills_online) OR (b.location_id=0 AND b.quantity<0))
ORDER BY b.owner_id, b.location_id;

-- name: LockStockBalances :many
-- The order transaction's row locks, always taken in owner and location order so two orders cannot deadlock.
SELECT b.owner_id, b.location_id, b.quantity
FROM commerce.stock_balances b
JOIN commerce.stock_locations l ON l.location_id = b.location_id
WHERE b.owner_id = ANY(sqlc.arg(owner_ids)::bigint[]) AND ((l.active AND l.fulfills_online) OR (b.location_id=0 AND b.quantity<0))
ORDER BY b.owner_id, b.location_id
FOR UPDATE OF b;

-- name: StockHolds :many
-- Units other live checkouts hold, by owner and location.
SELECT h.owner_id, COALESCE(h.location_id, 0)::bigint AS location_id, sum(h.quantity)::bigint AS quantity
FROM commerce.stock_holds h
WHERE h.owner_id = ANY(sqlc.arg(owner_ids)::bigint[]) AND (h.expires_at IS NULL OR h.expires_at > sqlc.arg(at)::timestamptz)
  AND (coalesce(h.location_id,0)=0 OR EXISTS (SELECT FROM commerce.stock_locations l WHERE l.location_id=h.location_id AND l.active AND l.fulfills_online))
  AND h.checkout_id IS DISTINCT FROM sqlc.arg(checkout_id)::uuid
GROUP BY h.owner_id, COALESCE(h.location_id, 0)
ORDER BY h.owner_id, COALESCE(h.location_id, 0);

-- name: NativeShop :one
-- The store's name and its commerce settings; a store without a settings row gets the defaults.
SELECT s.name,
       COALESCE(t.currency, 'USD')::text AS currency,
       COALESCE(t.price_decimals, 2)::int AS price_decimals,
       COALESCE(t.weight_unit, 'kg')::text AS weight_unit,
       COALESCE(t.base_country, '')::text AS base_country,
       COALESCE(t.base_state, '')::text AS base_state,
       COALESCE(t.base_city, '')::text AS base_city,
       COALESCE(t.base_postcode, '')::text AS base_postcode,
       COALESCE(t.prices_include_tax, false)::boolean AS prices_include_tax,
       COALESCE(t.tax_based_on, 'shipping')::text AS tax_based_on,
       COALESCE(t.shipping_tax_class, 'inherit')::text AS shipping_tax_class,
       COALESCE(t.manage_stock_enabled, true)::boolean AS manage_stock_enabled,
       COALESCE(t.inventory_locked, false)::boolean AS inventory_locked,
       COALESCE(t.checkout_settings, '{}'::jsonb)::jsonb AS checkout_settings
FROM stores s LEFT JOIN commerce.store_settings t ON t.singleton
WHERE s.singleton;

-- name: NativeMarkets :one
SELECT m.markets, m.fx FROM store_markets m;

-- name: NativeCatalogs :one
-- The store's published price catalogs and their fixed item prices, for Go's market offer resolution.
SELECT COALESCE((SELECT jsonb_agg(d.value ORDER BY c.created_at,c.catalog_id)
                 FROM jsonb_array_elements(commerce.catalog_document()) d(value)
                 JOIN commerce.catalogs c ON c.catalog_id=d.value->>'id'
                 WHERE EXISTS (SELECT FROM commerce.catalog_settings)), '[]'::jsonb)::jsonb AS catalogs,
       COALESCE((SELECT jsonb_object_agg(g.catalog_id, g.items) FROM (
            SELECT cp.catalog_id, jsonb_object_agg(coalesce(si.variant_id,si.product_id)::text, jsonb_build_object('price', cp.price, 'compare_at_price', cp.compare_at_price, 'quantity_prices', cp.quantity_prices)) AS items
            FROM commerce.catalog_price_values cp JOIN commerce.sale_items si ON si.id=cp.sale_item_id
            WHERE (cp.price IS NOT NULL OR cp.compare_at_price IS NOT NULL OR cp.quantity_prices<>'[]') AND (cardinality(sqlc.arg(concrete_ids)::bigint[]) = 0 OR coalesce(si.variant_id,si.product_id) = ANY(sqlc.arg(concrete_ids)::bigint[]))
            GROUP BY cp.catalog_id) g), '{}'::jsonb)::jsonb AS item_prices;

-- name: NativeShippingOptions :many
SELECT o.id, o.market_id, o.title, o.free_over, o.rates, o.delivery, o.carriers
FROM shipping_options o WHERE o.enabled
ORDER BY o.position, o.id LIMIT 201;

-- name: NativeTaxRates :many
-- The store's whole rate table: Go matches the address and class (never a partial table).
SELECT r.id, COALESCE(r.country_code, '')::text AS country_code, COALESCE(r.state_code, '')::text AS state_code,
       COALESCE(r.postcode_pattern, '')::text AS postcode_pattern, COALESCE(r.city_pattern, '')::text AS city_pattern,
       COALESCE(r.tax_class, '')::text AS tax_class, COALESCE(r.name, '')::text AS name, COALESCE(r.rate::text, '0')::text AS rate,
       COALESCE(r.priority, 1)::int AS priority, COALESCE(r.compound, false)::boolean AS compound,
       COALESCE(r.shipping, true)::boolean AS shipping, COALESCE(r.position, 0)::int AS position
FROM commerce.tax_rates r
ORDER BY r.priority, r.position, r.id LIMIT 5001;
