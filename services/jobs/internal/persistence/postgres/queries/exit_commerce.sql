-- name: SetExitCommerceUTC :exec
SELECT set_config('TimeZone','UTC',true);

-- name: ExitInventoryPage :many
SELECT p.row_key::jsonb AS row_key, p.fact::jsonb AS fact FROM (
(
SELECT jsonb_build_array(t.location_id) AS row_key, row_number() OVER (ORDER BY t.location_id) AS position, jsonb_build_object(
       'location_id', t.location_id, 'rank', t.rank,
       'active', t.active, 'fulfills_online', t.fulfills_online, 'pickup_enabled', t.pickup_enabled,
       'country_code', t.country_code,'name',t.name,'address_fields',t.address_fields) AS fact
FROM commerce.stock_locations t
WHERE @section::text = 'stock_locations'
  AND (@after_key::jsonb IS NULL OR (t.location_id) > ((@after_key::jsonb->>0)::bigint))
ORDER BY t.location_id LIMIT 256
)
UNION ALL
(
-- Active identities are restored by the owner insert trigger.
SELECT jsonb_build_array(t.inventory_id) AS row_key, row_number() OVER (ORDER BY t.inventory_id) AS position, to_jsonb(t) AS fact
FROM commerce.stock_identities t
WHERE @section::text='stock_identities' AND t.retired_at IS NOT NULL
  AND (@after_key::jsonb IS NULL OR t.inventory_id>(@after_key::jsonb->>0)::uuid)
ORDER BY t.inventory_id LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.owner_id) AS row_key, row_number() OVER (ORDER BY t.owner_id) AS position, jsonb_build_object(
       'owner_id', t.owner_id, 'inventory_id',t.inventory_id, 'version', t.version,
       'location_unverified', t.location_unverified) AS fact
FROM commerce.stock_owners t
WHERE @section::text = 'stock_owners'
  AND (@after_key::jsonb IS NULL OR (t.owner_id) > ((@after_key::jsonb->>0)::bigint))
ORDER BY t.owner_id LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.owner_id, t.location_id) AS row_key, row_number() OVER (ORDER BY t.owner_id, t.location_id) AS position, jsonb_build_object(
       'owner_id', t.owner_id, 'location_id', t.location_id,
       'quantity', t.quantity) AS fact
FROM commerce.stock_balances t
WHERE @section::text = 'stock_balances'
  AND (@after_key::jsonb IS NULL OR (t.owner_id, t.location_id) > ((@after_key::jsonb->>0)::bigint, (@after_key::jsonb->>1)::bigint))
ORDER BY t.owner_id, t.location_id LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.command_id) AS row_key, row_number() OVER (ORDER BY t.command_id) AS position, jsonb_build_object(
       'command_id', t.command_id, 'owner_id', t.owner_id, 'inventory_id',t.inventory_id,
       'location_id', t.location_id, 'expected_version', t.expected_version, 'expected_stock', t.expected_stock,
       'delta', t.delta, 'digest', t.digest, 'state', t.state) AS fact
FROM commerce.stock_commands t
WHERE @section::text = 'stock_commands'
  AND (@after_key::jsonb IS NULL OR (t.command_id) > ((@after_key::jsonb->>0)::uuid))
ORDER BY t.command_id LIMIT 256
)
) p ORDER BY p.position LIMIT 256;

-- name: ExitDiscountsPage :many
SELECT p.row_key::jsonb AS row_key, p.fact::jsonb AS fact FROM (
(SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact FROM commerce.discounts t
 WHERE @section::text = 'discounts' AND (@after_key::jsonb IS NULL OR t.id > (@after_key::jsonb->>0)::bigint)
 ORDER BY t.id LIMIT 256)
 UNION ALL
(SELECT jsonb_build_array(t.id) AS row_key, (to_jsonb(t) - 'batch_id') AS fact FROM commerce.discount_codes t
 WHERE @section::text = 'discount_codes' AND (@after_key::jsonb IS NULL OR t.id > (@after_key::jsonb->>0)::bigint)
 ORDER BY t.id LIMIT 256)
 UNION ALL
(SELECT jsonb_build_array(t.discount_id) AS row_key, to_jsonb(t) AS fact
FROM commerce.discount_usage t WHERE @section::text='discount_usage'
AND (@after_key::jsonb IS NULL OR (t.discount_id)>((@after_key::jsonb->>0)::bigint))
ORDER BY t.discount_id LIMIT 256)
UNION ALL
(SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
FROM commerce.discount_redemptions t WHERE @section::text='discount_redemptions'
AND (@after_key::jsonb IS NULL OR (t.id)>((@after_key::jsonb->>0)::bigint))
ORDER BY t.id LIMIT 256)
UNION ALL
(SELECT jsonb_build_array(t.order_line_id, t.discount_id) AS row_key, to_jsonb(t) AS fact
FROM commerce.order_discount_allocations t WHERE @section::text='order_discount_allocations'
AND (@after_key::jsonb IS NULL OR (t.order_line_id, t.discount_id)>((@after_key::jsonb->>0)::bigint, (@after_key::jsonb->>1)::bigint))
ORDER BY t.order_line_id, t.discount_id LIMIT 256)
) p ORDER BY p.row_key LIMIT 256;

-- name: ExitCatalogsPage :many
SELECT p.row_key::jsonb AS row_key, p.fact::jsonb AS fact FROM (
(
SELECT jsonb_build_array(true) AS row_key, row_number() OVER (ORDER BY t.version) AS position, jsonb_build_object(
       'version', t.version) AS fact
FROM commerce.catalog_settings t
WHERE @section::text = 'catalog_settings'
  AND @after_key::jsonb IS NULL
ORDER BY t.version LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.id) AS row_key, row_number() OVER (ORDER BY t.id) AS position,
       jsonb_build_object('id',t.id,'product_id',t.product_id,'variant_id',t.variant_id) AS fact
FROM commerce.sale_items t
WHERE @section::text = 'sale_items' AND (@after_key::jsonb IS NULL OR t.id > (@after_key::jsonb->>0)::uuid)
ORDER BY t.id LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.catalog_id, t.sale_item_id) AS row_key, row_number() OVER (ORDER BY t.catalog_id, t.sale_item_id) AS position, jsonb_build_object(
       'catalog_id', t.catalog_id, 'sale_item_id', t.sale_item_id, 'price_version', t.price_version,
       'price_minor',t.price_minor,'compare_at_minor',t.compare_at_minor) AS fact
FROM commerce.catalog_prices t
WHERE @section::text = 'catalog_prices'
  AND (@after_key::jsonb IS NULL OR (t.catalog_id, t.sale_item_id) > ((@after_key::jsonb->>0)::text, (@after_key::jsonb->>1)::uuid))
ORDER BY t.catalog_id, t.sale_item_id LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.request_key) AS row_key, row_number() OVER (ORDER BY t.request_key) AS position,
       jsonb_build_object('request_key',t.request_key,'intent',t.intent,'response',t.response) AS fact
FROM commerce.catalog_price_receipts t WHERE @section::text='catalog_price_receipts'
 AND (@after_key::jsonb IS NULL OR t.request_key > (@after_key::jsonb->>0)::uuid)
ORDER BY t.request_key LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.catalog_id) AS row_key,row_number() OVER (ORDER BY t.catalog_id) AS position,
 jsonb_build_object('catalog_id',t.catalog_id,'currency',t.currency,'currency_decimals',t.currency_decimals,'position',t.position,'properties',t.properties,'created_at',t.created_at) AS fact
FROM commerce.catalogs t
WHERE @section::text='catalogs' AND (@after_key::jsonb IS NULL OR (t.catalog_id)>((@after_key::jsonb->>0)::text))
ORDER BY t.catalog_id LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.catalog_id,t.product_id) AS row_key,row_number() OVER (ORDER BY t.catalog_id,t.product_id) AS position,
 jsonb_build_object('catalog_id',t.catalog_id,'product_id',t.product_id,'position',t.position) AS fact
FROM commerce.catalog_products t
WHERE @section::text='catalog_products' AND (@after_key::jsonb IS NULL OR (t.catalog_id,t.product_id)>((@after_key::jsonb->>0)::text,(@after_key::jsonb->>1)::bigint))
ORDER BY t.catalog_id,t.product_id LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.catalog_id,t.market_id) AS row_key,row_number() OVER (ORDER BY t.catalog_id,t.market_id) AS position,
 jsonb_build_object('catalog_id',t.catalog_id,'market_id',t.market_id,'position',t.position) AS fact
FROM commerce.catalog_markets t
WHERE @section::text='catalog_markets' AND (@after_key::jsonb IS NULL OR (t.catalog_id,t.market_id)>((@after_key::jsonb->>0)::text,(@after_key::jsonb->>1)::text))
ORDER BY t.catalog_id,t.market_id LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.catalog_id,t.sale_item_id) AS row_key,row_number() OVER (ORDER BY t.catalog_id,t.sale_item_id) AS position,
 jsonb_build_object('catalog_id',t.catalog_id,'sale_item_id',t.sale_item_id,'variant_id',t.variant_id,'parent_position',t.parent_position,'position',t.position) AS fact
FROM commerce.catalog_exclusions t
WHERE @section::text='catalog_exclusions' AND (@after_key::jsonb IS NULL OR (t.catalog_id,t.sale_item_id)>((@after_key::jsonb->>0)::text,(@after_key::jsonb->>1)::uuid))
ORDER BY t.catalog_id,t.sale_item_id LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.catalog_id,t.sale_item_id,t.minimum_quantity) AS row_key,row_number() OVER (ORDER BY t.catalog_id,t.sale_item_id,t.minimum_quantity) AS position,
 jsonb_build_object('catalog_id',t.catalog_id,'sale_item_id',t.sale_item_id,'minimum_quantity',t.minimum_quantity,'price_minor',t.price_minor) AS fact
FROM commerce.catalog_price_tiers t
WHERE @section::text='catalog_price_tiers' AND (@after_key::jsonb IS NULL OR (t.catalog_id,t.sale_item_id,t.minimum_quantity)>((@after_key::jsonb->>0)::text,(@after_key::jsonb->>1)::uuid,(@after_key::jsonb->>2)::int))
ORDER BY t.catalog_id,t.sale_item_id,t.minimum_quantity LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.term_id) AS row_key, row_number() OVER (ORDER BY t.term_id) AS position, jsonb_build_object(
       'term_id', t.term_id, 'published', t.published,
       'revision', t.revision) AS fact
FROM commerce.collection_publications t
WHERE @section::text = 'collection_publications'
  AND (@after_key::jsonb IS NULL OR (t.term_id) > ((@after_key::jsonb->>0)::bigint))
ORDER BY t.term_id LIMIT 256
)
) p ORDER BY p.position LIMIT 256;

-- name: ExitPriceHistoryPage :many
SELECT p.row_key::jsonb AS row_key, p.fact::jsonb AS fact FROM (
(
SELECT jsonb_build_array(t.concrete_id, t.market, t.currency, t.scale, t.starts_at) AS row_key, row_number() OVER (ORDER BY t.concrete_id, t.market, t.currency, t.scale, t.starts_at) AS position, jsonb_build_object(
       'concrete_id', t.concrete_id, 'market', t.market,
       'currency', t.currency, 'scale', t.scale, 'starts_at', t.starts_at,
       'ends_at', t.ends_at, 'tax_basis', t.tax_basis, 'unit_minor', t.unit_minor) AS fact
FROM commerce.price_intervals t
WHERE @section::text = 'price_intervals'
  AND (@after_key::jsonb IS NULL OR (t.concrete_id, t.market, t.currency, t.scale, t.starts_at) > ((@after_key::jsonb->>0)::bigint, (@after_key::jsonb->>1)::text, (@after_key::jsonb->>2)::text, (@after_key::jsonb->>3)::integer, (@after_key::jsonb->>4)::timestamp with time zone))
ORDER BY t.concrete_id, t.market, t.currency, t.scale, t.starts_at LIMIT 256
)
) p ORDER BY p.position LIMIT 256;

-- name: ExitPaymentsPage :many
SELECT p.row_key::jsonb AS row_key, p.fact::jsonb AS fact FROM (
(
SELECT jsonb_build_array(t.provider, t.live) AS row_key, jsonb_build_object(
       'provider', t.provider, 'live', t.live, 'status', t.status,
       'provider_account_id', t.provider_account_id, 'charges_enabled', t.charges_enabled, 'bound_at', t.bound_at,
       'updated_at', t.updated_at) AS fact
FROM store_payment_connections t
WHERE @section::text = 'connections'
  AND (@after_key::jsonb IS NULL OR jsonb_build_array(t.provider, t.live) > @after_key::jsonb)
ORDER BY row_key LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.id) AS row_key, jsonb_build_object(
       'id', t.id, 'source', t.source, 'checkout_id', t.checkout_id,
       'quote_revision', t.quote_revision, 'attempt_id', t.attempt_id, 'provider', t.provider,
       'mode', t.mode, 'merchant', t.merchant, 'connection_generation', t.connection_generation,
       'provider_order', t.provider_order, 'payment_reference', t.payment_reference, 'currency', t.currency,
       'captured_minor', t.captured_minor, 'original_lines', t.original_lines, 'recorded_at', t.recorded_at,
       'woo_order_id', t.woo_order_id, 'disputes', t.disputes, 'currency_scale', t.currency_scale) AS fact
FROM commerce.payment_capture_history t
WHERE @section::text = 'captures'
  AND (@after_key::jsonb IS NULL OR jsonb_build_array(t.id) > @after_key::jsonb)
ORDER BY row_key LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.id) AS row_key, jsonb_build_object(
       'id', t.id, 'receipt_id', t.receipt_id, 'actor_id', t.actor_id,
       'amount_minor', t.amount_minor, 'prior_refunded', t.prior_refunded, 'lines', t.lines,
       'kind', t.kind, 'state', t.state, 'refund_reference', t.refund_reference,
       'woo_refund_id', t.woo_refund_id, 'created_at', t.created_at) AS fact
FROM commerce.payment_refund_history t
WHERE @section::text = 'refunds'
  AND (@after_key::jsonb IS NULL OR jsonb_build_array(t.id) > @after_key::jsonb)
ORDER BY row_key LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.source_id,t.checkout_id) AS row_key,jsonb_build_object('source_id', t.source_id, 'checkout_id', t.checkout_id, 'revision', t.revision, 'generation', t.generation, 'change_id', t.change_id, 'selection', t.selection, 'quote_digest', t.quote_digest, 'quote', t.quote, 'quote_expires', t.quote_expires, 'changed_at', t.changed_at, 'abandon_at', t.abandon_at, 'recovery_id',t.recovery_id,'announced_change',t.announced_change,'announced_consent',t.announced_consent,'announced_at',t.announced_at,'preference_at', t.preference_at, 'consent_version', t.consent_version, 'marketing', t.marketing, 'consent_expires', t.consent_expires) AS fact
FROM commerce.checkout_cart_commits t WHERE @section::text='cart_commits'
AND (@after_key::jsonb IS NULL OR jsonb_build_array(t.source_id,t.checkout_id) > @after_key::jsonb)
ORDER BY row_key LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.checkout_id, t.quote_revision, t.attempt_id) AS row_key, jsonb_build_object('checkout_id', t.checkout_id, 'quote_revision', t.quote_revision, 'attempt_id', t.attempt_id,
       'source', t.source, 'generation', t.generation, 'frozen_quote', t.frozen_quote,
       'origin_installation', t.origin_installation, 'native_completed_at', t.native_completed_at, 'inventory_identity', t.inventory_identity, 'location_phase', coalesce(t.location_phase,'none'), 'consent_subject', t.consent_subject, 'consent_version', t.consent_version,
       'consent_purpose', t.consent_purpose, 'consent_granted', t.consent_granted, 'cart_change_id', t.cart_change_id,
       'abandon_at', t.abandon_at, 'abandoned_at', t.abandoned_at, 'provider', t.provider,
       'mode', t.mode, 'merchant', t.merchant, 'connection_generation', t.connection_generation,
       'provider_ref', t.provider_ref, 'woo_order_id', t.woo_order_id, 'order_version', t.order_version,
       'funds', t.funds, 'stock', t.stock, 'projection', t.projection,
       'eligibility', t.eligibility, 'version', t.version, 'created_at', t.created_at) AS fact
FROM commerce.checkout_attempts t
WHERE @section::text = 'checkout_attempts'
  AND (@after_key::jsonb IS NULL OR jsonb_build_array(t.checkout_id, t.quote_revision, t.attempt_id) > @after_key::jsonb)
ORDER BY row_key LIMIT 256
)
UNION ALL
(
SELECT jsonb_build_array(t.checkout_id, t.quote_revision, t.attempt_id, encode(sha256(uuid_send(t.command_id)), 'hex')) AS row_key, jsonb_build_object('history_id', encode(sha256(uuid_send(t.command_id)), 'hex'),
       'checkout_id', t.checkout_id, 'quote_revision', t.quote_revision, 'attempt_id', t.attempt_id,
       'operation', t.operation, 'expected_version', t.expected_version, 'actor', t.actor,
       'actor_id', t.actor_id, 'reason', t.reason, 'expected_holds', t.expected_holds,
       'expected_order_version', t.expected_order_version, 'original_receipt', t.original_receipt, 'state', t.state,
       'created_at', t.created_at, 'completed_at', t.completed_at) AS fact
FROM commerce.checkout_commands t
WHERE @section::text = 'checkout_commands'
  AND (@after_key::jsonb IS NULL OR jsonb_build_array(t.checkout_id, t.quote_revision, t.attempt_id, encode(sha256(uuid_send(t.command_id)), 'hex')) > @after_key::jsonb)
ORDER BY row_key LIMIT 256
)
UNION ALL
(
SELECT p.row_key, p.fact FROM exit_payment_facts p
WHERE p.section = @section::text
  AND (@after_key::jsonb IS NULL OR p.row_key > @after_key::jsonb)
ORDER BY p.row_key LIMIT 256
)
) p ORDER BY p.row_key LIMIT 256;
