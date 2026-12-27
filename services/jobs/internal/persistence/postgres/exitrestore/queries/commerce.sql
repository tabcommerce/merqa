-- name: RestoreExitInventory :one
WITH records AS (
    SELECT v.entry->>'section' AS section, v.entry->'fact' AS fact FROM jsonb_array_elements(@entries::jsonb) AS v(entry)
), stock_locations AS (
    INSERT INTO commerce.stock_locations(location_id, rank, active, fulfills_online, pickup_enabled, country_code,name,address_fields)
    SELECT v.location_id, v.rank, v.active, v.fulfills_online, v.pickup_enabled, v.country_code, coalesce(v.name,''), coalesce(v.address_fields,'{}')
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.stock_locations,r.fact) v
    WHERE r.section = 'stock_locations'
    RETURNING 1
),
stock_owners AS (
    INSERT INTO commerce.stock_owners(owner_id, version, location_unverified)
    SELECT v.owner_id, v.version, v.location_unverified
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.stock_owners,r.fact) v
    WHERE r.section = 'stock_owners'
    RETURNING 1
),
stock_balances AS (
    INSERT INTO commerce.stock_balances(owner_id, location_id, quantity)
    SELECT v.owner_id, v.location_id, v.quantity
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.stock_balances,r.fact) v
    WHERE r.section = 'stock_balances'
    RETURNING 1
),
stock_commands AS (
    INSERT INTO commerce.stock_commands(command_id, owner_id, location_id, expected_version, expected_stock, delta, digest, state)
    SELECT v.command_id, v.owner_id, v.location_id, v.expected_version, v.expected_stock, v.delta, v.digest, v.state
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.stock_commands,r.fact) v
    WHERE r.section = 'stock_commands'
    RETURNING 1
)
SELECT ((SELECT count(*) FROM stock_locations) + (SELECT count(*) FROM stock_owners) + (SELECT count(*) FROM stock_balances) + (SELECT count(*) FROM stock_commands))::bigint;

-- name: RestoreExitDiscounts :one
WITH records AS (
    SELECT v.entry->>'section' AS section, v.entry->'fact' AS fact FROM jsonb_array_elements(@entries::jsonb) AS v(entry)
), discounts AS (
 INSERT INTO commerce.discounts (id, title, method, status, starts_at, ends_at, priority, market_ids, exclusive_group, combinable, cap_minor, currency, definition, expression, usage_limit, per_customer_limit, revision, created_at, updated_at)
 SELECT v.id, v.title, v.method, v.status, v.starts_at, v.ends_at, v.priority, v.market_ids, v.exclusive_group, v.combinable, v.cap_minor, v.currency, v.definition, v.expression, v.usage_limit, v.per_customer_limit, v.revision, v.created_at, v.updated_at
 FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.discounts,r.fact) v
 WHERE r.section = 'discounts' RETURNING 1
), discount_codes AS (
 INSERT INTO commerce.discount_codes (id, discount_id, code, archived_at, created_at)
 SELECT v.id, v.discount_id, v.code, v.archived_at, v.created_at
 FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.discount_codes,r.fact) v
 WHERE r.section = 'discount_codes' RETURNING 1
),
discount_usage AS (
 INSERT INTO commerce.discount_usage(discount_id, used)
 SELECT v.discount_id, v.used FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.discount_usage,r.fact) v
 WHERE r.section='discount_usage' RETURNING 1
),
discount_redemptions AS (
 INSERT INTO commerce.discount_redemptions(id, discount_id, code_id, order_id, customer_key, status, claimed_at, released_at)
 SELECT v.id, v.discount_id, v.code_id, v.order_id, v.customer_key, v.status, v.claimed_at, v.released_at FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.discount_redemptions,r.fact) v
 WHERE r.section='discount_redemptions' RETURNING 1
),
order_discount_allocations AS (
 INSERT INTO commerce.order_discount_allocations(order_line_id, discount_id, amount_minor, refunded_minor, occupied_quantity, is_gift)
 SELECT v.order_line_id, v.discount_id, v.amount_minor, v.refunded_minor, v.occupied_quantity, v.is_gift FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.order_discount_allocations,r.fact) v
 WHERE r.section='order_discount_allocations' RETURNING 1
)
SELECT ((SELECT count(*) FROM discounts) + (SELECT count(*) FROM discount_codes) + (SELECT count(*) FROM discount_usage) + (SELECT count(*) FROM discount_redemptions) + (SELECT count(*) FROM order_discount_allocations))::bigint;

-- name: RestoreExitCatalogs :one
WITH records AS (
    SELECT v.entry->>'section' AS section, v.entry->'fact' AS fact FROM jsonb_array_elements(@entries::jsonb) AS v(entry)
), catalog_settings AS (
    INSERT INTO commerce.catalog_settings(version, catalogs)
    SELECT v.version, v.catalogs
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.catalog_settings,r.fact) v
    WHERE r.section = 'catalog_settings'
    RETURNING 1
),
sale_items AS (
    INSERT INTO commerce.sale_items(id, product_id, variant_id)
    SELECT v.id, v.product_id, v.variant_id
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.sale_items,r.fact) v
    WHERE r.section = 'sale_items'
    RETURNING 1
),
catalog_prices AS (
    INSERT INTO commerce.catalog_prices(catalog_id, sale_item_id, price, compare_at_price, quantity_prices)
    SELECT v.catalog_id, v.sale_item_id, v.price, v.compare_at_price, v.quantity_prices
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.catalog_prices,r.fact) v
    WHERE r.section = 'catalog_prices'
    RETURNING 1
),
collection_publications AS (
    INSERT INTO commerce.collection_publications(term_id, published, revision)
    SELECT v.term_id, v.published, v.revision
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.collection_publications,r.fact) v
    WHERE r.section = 'collection_publications'
    RETURNING 1
)
SELECT ((SELECT count(*) FROM catalog_settings) + (SELECT count(*) FROM sale_items) + (SELECT count(*) FROM catalog_prices) + (SELECT count(*) FROM collection_publications))::bigint;

-- name: RestoreExitPriceHistory :one
WITH records AS (
    SELECT v.entry->>'section' AS section, v.entry->'fact' AS fact FROM jsonb_array_elements(@entries::jsonb) AS v(entry)
), price_intervals AS (
    INSERT INTO commerce.price_intervals(concrete_id, market, currency, scale, starts_at, ends_at, tax_basis, unit_minor)
    SELECT v.concrete_id, v.market, v.currency, v.scale, v.starts_at, v.ends_at, v.tax_basis, v.unit_minor
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.price_intervals,r.fact) v
    WHERE r.section = 'price_intervals'
    RETURNING 1
)
SELECT ((SELECT count(*) FROM price_intervals))::bigint;

-- name: RestoreExitPayments :execrows
WITH records AS (
    SELECT v.entry->>'section' AS section, v.entry->'fact' AS fact FROM jsonb_array_elements(@entries::jsonb) AS v(entry)
)
INSERT INTO exit_payment_facts(section,row_key,fact)
SELECT r.section, jsonb_build_array(t.provider, t.live), jsonb_build_object(
       'provider', t.provider, 'live', t.live, 'status', t.status,
       'provider_account_id', t.provider_account_id, 'charges_enabled', t.charges_enabled, 'bound_at', t.bound_at,
       'updated_at', t.updated_at)
FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::store_payment_connections,r.fact) t
WHERE r.section = 'connections'
UNION ALL
SELECT r.section, jsonb_build_array(t.id), jsonb_build_object(
       'id', t.id, 'source', t.source, 'checkout_id', t.checkout_id,
       'quote_revision', t.quote_revision, 'attempt_id', t.attempt_id, 'provider', t.provider,
       'mode', t.mode, 'merchant', t.merchant, 'connection_generation', t.connection_generation,
       'provider_order', t.provider_order, 'payment_reference', t.payment_reference, 'currency', t.currency,
       'captured_minor', t.captured_minor, 'original_lines', t.original_lines, 'recorded_at', t.recorded_at,
       'woo_order_id', t.woo_order_id, 'disputes', t.disputes, 'currency_scale', t.currency_scale)
FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.payment_capture_history,r.fact) t
WHERE r.section = 'captures'
UNION ALL
SELECT r.section, jsonb_build_array(t.id), jsonb_build_object(
       'id', t.id, 'receipt_id', t.receipt_id, 'actor_id', t.actor_id,
       'amount_minor', t.amount_minor, 'prior_refunded', t.prior_refunded, 'lines', t.lines,
       'kind', t.kind, 'state', t.state, 'refund_reference', t.refund_reference,
       'woo_refund_id', t.woo_refund_id, 'created_at', t.created_at)
FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.payment_refund_history,r.fact) t
WHERE r.section = 'refunds'
UNION ALL
SELECT r.section,jsonb_build_array(t.source_id,t.checkout_id),jsonb_build_object('source_id', t.source_id, 'checkout_id', t.checkout_id, 'revision', t.revision, 'generation', t.generation, 'change_id', t.change_id, 'selection', t.selection, 'quote_digest', t.quote_digest, 'quote', t.quote, 'quote_expires', t.quote_expires, 'changed_at', t.changed_at, 'abandon_at', t.abandon_at, 'recovery_id',t.recovery_id,'announced_change',t.announced_change,'announced_consent',t.announced_consent,'announced_at',t.announced_at,'preference_at', t.preference_at, 'consent_version', t.consent_version, 'marketing', t.marketing, 'consent_expires', t.consent_expires)
FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.checkout_cart_commits,r.fact) t
WHERE r.section='cart_commits' AND t.source_id IS NOT NULL AND t.checkout_id IS NOT NULL AND t.revision>0
UNION ALL
SELECT r.section, jsonb_build_array(t.checkout_id, t.quote_revision, t.attempt_id), jsonb_build_object('checkout_id', t.checkout_id, 'quote_revision', t.quote_revision, 'attempt_id', t.attempt_id,
       'source', t.source, 'generation', t.generation, 'frozen_quote', t.frozen_quote,
       'origin_installation', t.origin_installation, 'native_completed_at', t.native_completed_at, 'inventory_identity', t.inventory_identity, 'location_phase', coalesce(t.location_phase,'none'), 'consent_subject', t.consent_subject, 'consent_version', t.consent_version,
       'consent_purpose', t.consent_purpose, 'consent_granted', t.consent_granted, 'cart_change_id', t.cart_change_id,
       'abandon_at', t.abandon_at, 'abandoned_at', t.abandoned_at, 'provider', t.provider,
       'mode', t.mode, 'merchant', t.merchant, 'connection_generation', t.connection_generation,
       'provider_ref', t.provider_ref, 'woo_order_id', t.woo_order_id, 'order_version', t.order_version,
       'funds', t.funds, 'stock', t.stock, 'projection', t.projection,
       'eligibility', t.eligibility, 'version', t.version, 'created_at', t.created_at)
FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.checkout_attempts,r.fact) t
WHERE r.section = 'checkout_attempts' AND t.checkout_id IS NOT NULL AND t.quote_revision > 0 AND t.attempt_id > 0
UNION ALL
SELECT r.section, jsonb_build_array(t.checkout_id, t.quote_revision, t.attempt_id, r.fact->>'history_id'), jsonb_build_object('history_id', r.fact->>'history_id',
       'checkout_id', t.checkout_id, 'quote_revision', t.quote_revision, 'attempt_id', t.attempt_id,
       'operation', t.operation, 'expected_version', t.expected_version, 'actor', t.actor,
       'actor_id', t.actor_id, 'reason', t.reason, 'expected_holds', t.expected_holds,
       'expected_order_version', t.expected_order_version, 'original_receipt', t.original_receipt, 'state', t.state,
       'created_at', t.created_at, 'completed_at', t.completed_at)
FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.checkout_commands,r.fact) t
WHERE r.section = 'checkout_commands' AND t.checkout_id IS NOT NULL AND t.quote_revision > 0 AND t.attempt_id > 0 AND (r.fact->>'history_id') ~ '^[0-9a-f]{64}$';
