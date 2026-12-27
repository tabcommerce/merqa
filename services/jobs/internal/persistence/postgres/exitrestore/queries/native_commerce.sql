-- name: RestoreExitNativeCommerce :one
-- The offline target has one writer. Keep identity sequences ahead of imported keys.
WITH records AS (
    SELECT entry->>'section' AS section, entry->'fact' AS fact
    FROM jsonb_array_elements(@entries::jsonb) AS data(entry)
),
insert_store_settings AS (
    INSERT INTO commerce.store_settings(id, currency, price_decimals, weight_unit, dimension_unit, base_country, base_state,
        base_city, base_postcode, base_address, prices_include_tax, tax_based_on, shipping_tax_class,
        hold_stock_minutes, low_stock_threshold, manage_stock_enabled, inventory_locked,
        taxes_reviewed_at, checkout_settings, version, created_at, updated_at, support_enabled)
    SELECT v.id, v.currency, v.price_decimals, v.weight_unit, v.dimension_unit, v.base_country, v.base_state,
        v.base_city, v.base_postcode, v.base_address, v.prices_include_tax, v.tax_based_on,
        v.shipping_tax_class, v.hold_stock_minutes, v.low_stock_threshold, v.manage_stock_enabled,
        v.inventory_locked, v.taxes_reviewed_at, v.checkout_settings, v.version, v.created_at,
        v.updated_at, coalesce(v.support_enabled,false)
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.store_settings, r.fact) v
    WHERE r.section = 'store_settings'
    RETURNING id
),
insert_tax_rates AS (
    INSERT INTO commerce.tax_rates(id, country_code, state_code, postcode_pattern, city_pattern, tax_class, name, rate, priority,
        compound, shipping, position, version, created_at, updated_at)
    SELECT v.id, v.country_code, v.state_code, v.postcode_pattern, v.city_pattern, v.tax_class, v.name, v.rate,
        v.priority, v.compound, v.shipping, v.position, v.version, v.created_at, v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.tax_rates, r.fact) v
    WHERE r.section = 'tax_rates'
    RETURNING id
),
-- An archive written before stock_status became required may leave it out; such a row was read as in stock.
-- One written before manage_stock became required may hold NULL there; such a row did not track stock.
insert_products AS (
    INSERT INTO commerce.products(id, title, slug, status, online_store, product_kind, description, short_description, sku,
        regular_price, sale_price, manage_stock, stock_status, low_stock_threshold, backorders, virtual,
        downloadable, featured, weight, length, width, height, tax_status, tax_class, vendor,
        product_type, seo_title, seo_description, template_suffix, metadata,
        version, published_at, created_at, updated_at)
    SELECT v.id, v.title, v.slug, v.status, v.online_store, v.product_kind, v.description, v.short_description,
        v.sku, v.regular_price, v.sale_price, coalesce(v.manage_stock, false),
        CASE WHEN v.stock_status IN ('instock','outofstock','onbackorder') THEN v.stock_status ELSE 'instock' END, v.low_stock_threshold,
        v.backorders, v.virtual, v.downloadable, v.featured, v.weight, v.length, v.width, v.height,
        v.tax_status, v.tax_class, v.vendor, v.product_type, v.seo_title, v.seo_description,
        v.template_suffix, v.metadata, v.version, v.published_at, v.created_at,
        v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.products, r.fact) v
    WHERE r.section = 'products'
    RETURNING id
),
insert_product_media AS (
    INSERT INTO commerce.product_media(product_id,media_id,position)
    SELECT v.product_id,v.media_id,v.position FROM records r
    CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.product_media, r.fact) v
    WHERE r.section='product_media'
    RETURNING product_id
),
insert_product_options AS (
    INSERT INTO commerce.product_options(id, product_id, name, position)
    SELECT v.id, v.product_id, v.name, v.position
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.product_options, r.fact) v
    WHERE r.section = 'product_options'
    RETURNING id
),
insert_product_variants AS (
    INSERT INTO commerce.product_variants(id, product_id, title, sku, regular_price, sale_price, manage_stock, stock_status, backorders,
        virtual, weight, length, width, height, image_id, position, version, created_at,
        updated_at,status,metadata)
    SELECT v.id, v.product_id, v.title, v.sku, v.regular_price, v.sale_price, coalesce(v.manage_stock, false),
        CASE WHEN v.stock_status IN ('instock','outofstock','onbackorder') THEN v.stock_status ELSE 'instock' END,
        v.backorders, v.virtual, v.weight, v.length, v.width, v.height, v.image_id,
        v.position, v.version, v.created_at, v.updated_at, coalesce(v.status,'publish'), coalesce(v.metadata,'{}'::jsonb)
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.product_variants, r.fact) v
    WHERE r.section = 'product_variants'
    RETURNING id
),
insert_product_option_values AS (
    INSERT INTO commerce.product_option_values(id, option_id, name, position, metaobject_id)
    SELECT v.id, v.option_id, v.name, v.position, v.metaobject_id
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.product_option_values, r.fact) v
    WHERE r.section = 'product_option_values'
    RETURNING id
),
insert_variant_option_values AS (
    INSERT INTO commerce.variant_option_values(variant_id, option_id, option_value_id)
    SELECT v.variant_id, v.option_id, v.option_value_id
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.variant_option_values, r.fact) v
    WHERE r.section = 'variant_option_values'
    RETURNING variant_id
),
insert_product_brands AS (
    INSERT INTO commerce.product_brands(id, name, slug, description, image_id, version, created_at, updated_at)
    SELECT v.id, v.name, v.slug, v.description, v.image_id, v.version, v.created_at, v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.product_brands, r.fact) v
    WHERE r.section = 'product_brands'
    RETURNING id
),
insert_product_brand_links AS (
    INSERT INTO commerce.product_brand_links(product_id, brand_id)
    SELECT v.product_id, v.brand_id
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.product_brand_links, r.fact) v
    WHERE r.section = 'product_brand_links'
    RETURNING 1
),
insert_product_tags AS (
    INSERT INTO commerce.product_tags(id, name, slug, description, version, created_at, updated_at)
    SELECT v.id, v.name, v.slug, v.description, v.version, v.created_at, v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.product_tags, r.fact) v
    WHERE r.section = 'product_tags'
    RETURNING id
),
insert_product_tag_links AS (
    INSERT INTO commerce.product_tag_links(product_id, tag_id)
    SELECT v.product_id, v.tag_id
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.product_tag_links, r.fact) v
    WHERE r.section = 'product_tag_links'
    RETURNING 1
),
insert_collections AS (
    INSERT INTO commerce.collections(id, title, slug, description, image_id, mode, storefront_visible, sort_order, rules, sources,
        seo_title, seo_description, template_suffix, version, created_at, updated_at)
    SELECT v.id, v.title, v.slug, v.description, v.image_id, v.mode, v.storefront_visible, v.sort_order, v.rules,
        v.sources, v.seo_title, v.seo_description, v.template_suffix, v.version, v.created_at,
        v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.collections, r.fact) v
    WHERE r.section = 'collections'
    RETURNING id
),
insert_collection_products AS (
    INSERT INTO commerce.collection_products(collection_id, product_id, position, manual)
    SELECT v.collection_id, v.product_id, v.position, v.manual
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.collection_products, r.fact) v
    WHERE r.section = 'collection_products'
    RETURNING 1
),
insert_content_entries AS (
    INSERT INTO commerce.content_entries(id, kind, blog_id, title, slug, status, excerpt, body_html, author_name, image_id, tags,
        seo_title, seo_description, template_suffix, version, published_at, created_at, updated_at)
    SELECT v.id, v.kind, v.blog_id, v.title, v.slug, v.status, v.excerpt, v.body_html, v.author_name, v.image_id,
        v.tags, v.seo_title, v.seo_description, v.template_suffix, v.version, v.published_at,
        v.created_at, v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.content_entries, r.fact) v
    WHERE r.section = 'content_entries'
    RETURNING id
),
insert_menus AS (
    INSERT INTO commerce.menus(id, handle, title, items, version, created_at, updated_at)
    SELECT v.id, v.handle, v.title, v.items, v.version, v.created_at, v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.menus, r.fact) v
    WHERE r.section = 'menus'
    RETURNING id
),
insert_media_files AS (
    INSERT INTO commerce.media_files(id, name, filename, mime_type, storage_key, url, preview_url, alt_text, size_bytes, width,
        height, sha256, idempotency_key, version, created_at, updated_at)
    SELECT v.id, v.name, v.filename, v.mime_type, v.storage_key, v.url, v.preview_url, v.alt_text, v.size_bytes,
        v.width, v.height, v.sha256, v.idempotency_key, v.version, v.created_at, v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.media_files, r.fact) v
    WHERE r.section = 'media_files'
    RETURNING id
),
insert_customers AS (
    INSERT INTO commerce.customers(id, discount_subject_id, email, first_name, last_name, phone, accepts_marketing, note, tags, metadata,
        default_billing_address_id, default_shipping_address_id, version, created_at, updated_at)
    SELECT v.id, v.discount_subject_id, v.email, v.first_name, v.last_name, v.phone, v.accepts_marketing, v.note, v.tags, v.metadata,
        v.default_billing_address_id, v.default_shipping_address_id, v.version, v.created_at,
        v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.customers, r.fact) v
    WHERE r.section = 'customers'
    RETURNING id
),
insert_customer_addresses AS (
    INSERT INTO commerce.customer_addresses(id, customer_id, kind, first_name, last_name, company, address1, address2, city, state,
        postcode, country_code, phone, created_at, updated_at)
    SELECT v.id, v.customer_id, v.kind, v.first_name, v.last_name, v.company, v.address1, v.address2, v.city,
        v.state, v.postcode, v.country_code, v.phone, v.created_at, v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.customer_addresses, r.fact) v
    WHERE r.section = 'customer_addresses'
    RETURNING id
),
insert_stock_movements AS (
    INSERT INTO commerce.stock_movements(id, inventory_id, owner_title, owner_id, location_id, before_balance, after_balance, owner_total, delta, reason,
        reference_kind, reference_id, created_at)
    SELECT v.id, v.inventory_id, v.owner_title, v.owner_id, v.location_id, v.before_balance, v.after_balance, v.owner_total, v.delta, v.reason,
        v.reference_kind, v.reference_id, v.created_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.stock_movements, r.fact) v
    WHERE r.section = 'stock_movements'
    RETURNING id
),
insert_stock_documents AS (
    INSERT INTO commerce.stock_documents(id, kind, status, source_location_id, destination_location_id, supplier_or_ref, expected_date,
        note, version, created_at, updated_at)
    SELECT v.id, v.kind, v.status, v.source_location_id, v.destination_location_id, v.supplier_or_ref,
        v.expected_date, v.note, v.version, v.created_at, v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.stock_documents, r.fact) v
    WHERE r.section = 'stock_documents'
    RETURNING id
),
insert_stock_document_lines AS (
    INSERT INTO commerce.stock_document_lines(document_id, owner_id, product_title, sku, ordered_qty, dispatched_qty, received_qty,
        returned_qty)
    SELECT v.document_id, v.owner_id, v.product_title, v.sku, v.ordered_qty, v.dispatched_qty, v.received_qty,
        v.returned_qty
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.stock_document_lines, r.fact) v
    WHERE r.section = 'stock_document_lines'
    RETURNING 1
),
insert_orders AS (
    INSERT INTO commerce.orders(id, number, order_key, checkout_marketing_until, checkout_id, customer_id, archived, tags, guest_checkout, business_purchase, source, order_state, funds_state,
        stock_state, fulfillment_holds, market_id, locale, currency, price_decimals, shop_currency, shop_price_decimals, shop_total_minor, exchange_rate,
        prices_include_tax, payment_method, payment_method_title, provider_reference, billing_address,
        shipping_address, pickup_point, subtotal_amount, discount_total, discount_tax, shipping_total,
        shipping_tax, tax_total, total_amount, refunded_total, location_needed, customer_note,
        replacement_for_return_id, version, paid_at, completed_at, cancelled_at, created_at, updated_at,
        shop_subtotal_minor, shop_discount_minor, shop_discount_tax_minor, shop_shipping_minor, shop_shipping_tax_minor, shop_tax_minor, shop_refunded_minor)
    SELECT v.id, v.number, v.order_key, v.checkout_marketing_until, v.checkout_id, v.customer_id, v.archived, v.tags, v.guest_checkout, v.business_purchase, v.source, v.order_state, v.funds_state,
        v.stock_state, v.fulfillment_holds, v.market_id, v.locale, v.currency, v.price_decimals,
        v.shop_currency, v.shop_price_decimals, v.shop_total_minor, v.exchange_rate, v.prices_include_tax, v.payment_method, v.payment_method_title,
        v.provider_reference, v.billing_address, v.shipping_address, v.pickup_point, v.subtotal_amount,
        v.discount_total, v.discount_tax, v.shipping_total, v.shipping_tax, v.tax_total, v.total_amount,
        v.refunded_total, v.location_needed, v.customer_note, v.replacement_for_return_id, v.version,
        v.paid_at, v.completed_at, v.cancelled_at, v.created_at, v.updated_at,
        v.shop_subtotal_minor, v.shop_discount_minor, v.shop_discount_tax_minor, v.shop_shipping_minor, v.shop_shipping_tax_minor, v.shop_tax_minor, v.shop_refunded_minor
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.orders, r.fact) v
    -- The writer exports the entire UTC row. Require even nullable keys and
    -- reject unknown fields or casts which would silently change the facts.
    WHERE r.section = 'orders' AND to_jsonb(v) = r.fact
    RETURNING id
),
insert_stock_holds AS (
    -- Parents were restored first. A skipped row makes the checked batch
    -- count fail instead of silently freeing reserved inventory.
    INSERT INTO commerce.stock_holds(id,order_id,checkout_id,owner_id,location_id,quantity,expires_at,created_at)
    SELECT v.id,v.order_id,v.checkout_id,v.owner_id,v.location_id,v.quantity,v.expires_at,v.created_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.stock_holds,r.fact) v
    WHERE r.section='stock_holds' AND to_jsonb(v)=r.fact
      AND EXISTS (SELECT FROM commerce.stock_owners s WHERE s.owner_id=v.owner_id)
      AND (coalesce(v.location_id,0)=0 OR EXISTS (SELECT FROM commerce.stock_locations l WHERE l.location_id=v.location_id))
      AND (v.order_id IS NULL OR EXISTS (SELECT FROM commerce.orders o WHERE o.id=v.order_id
           AND (v.checkout_id IS NULL OR o.checkout_id IS NULL OR o.checkout_id=v.checkout_id)))
    RETURNING 1
),
insert_order_lines AS (
    INSERT INTO commerce.order_lines(order_id, id, product_id, variant_id, owner_id, title, variant_title, sku, image_url,
        quantity, virtual, backorders, unit_price, subtotal_net, total_net, subtotal_tax, total_tax,
        taxes_by_rate, deducted_qty, customization,
        shop_unit_price_minor, shop_subtotal_net_minor, shop_total_net_minor, shop_subtotal_tax_minor, shop_total_tax_minor)
    SELECT v.order_id, v.id, v.product_id, v.variant_id, v.owner_id, v.title, v.variant_title, v.sku, v.image_url,
        v.quantity, v.virtual, v.backorders, v.unit_price, v.subtotal_net, v.total_net, v.subtotal_tax,
        v.total_tax, v.taxes_by_rate, v.deducted_qty, v.customization,
        v.shop_unit_price_minor, v.shop_subtotal_net_minor, v.shop_total_net_minor, v.shop_subtotal_tax_minor, v.shop_total_tax_minor
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.order_lines, r.fact) v
    WHERE r.section = 'order_lines' AND to_jsonb(v) = r.fact
    RETURNING id
),
insert_order_shipping_lines AS (
    INSERT INTO commerce.order_shipping_lines(order_id, id, rate_id, method_title, amount, tax, taxes_by_rate, shipments,
        shop_amount_minor, shop_tax_minor)
    SELECT v.order_id, v.id, v.rate_id, v.method_title, v.amount, v.tax, v.taxes_by_rate, v.shipments,
        v.shop_amount_minor, v.shop_tax_minor
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.order_shipping_lines, r.fact) v
    WHERE r.section = 'order_shipping_lines' AND to_jsonb(v) = r.fact
    RETURNING id
),
insert_order_discounts AS (
    INSERT INTO commerce.order_discounts(order_id, id, rule_id, code, title, discount_amount, discount_tax,
        shop_discount_minor, shop_discount_tax_minor)
    SELECT v.order_id, v.id, v.rule_id, v.code, v.title, v.discount_amount, v.discount_tax,
        v.shop_discount_minor, v.shop_discount_tax_minor
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.order_discounts, r.fact) v
    WHERE r.section = 'order_discounts' AND to_jsonb(v) = r.fact
    RETURNING id
),
insert_order_fulfillment_plans AS (
    INSERT INTO commerce.order_fulfillment_plans(order_id, position, line_id, owner_id, location_id, quantity, backorder, refund_unshipped, refund_shipped)
    SELECT v.order_id, v.position, v.line_id, v.owner_id, v.location_id, v.quantity, v.backorder, v.refund_unshipped, v.refund_shipped
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.order_fulfillment_plans, r.fact) v
    WHERE r.section = 'order_fulfillment_plans'
    RETURNING 1
),
insert_order_fulfillments AS (
    INSERT INTO commerce.order_fulfillments(order_id, id, location_id, status, tracking_company, tracking_number, tracking_url,
        notify_customer, created_at, updated_at)
    SELECT v.order_id, v.id, v.location_id, v.status, v.tracking_company, v.tracking_number, v.tracking_url,
        v.notify_customer, v.created_at, v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.order_fulfillments, r.fact) v
    WHERE r.section = 'order_fulfillments'
    RETURNING 1
),
insert_order_fulfillment_lines AS (
    INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,position,quantity)
    SELECT v.order_id,v.fulfillment_id,v.line_id,v.position,v.quantity
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.order_fulfillment_lines,r.fact) v
    WHERE r.section='order_fulfillment_lines'
    RETURNING 1
),
insert_stock_restock_pending AS (
    INSERT INTO commerce.stock_restock_pending(id,order_id,command_id,line_id,owner_id,location_id,quantity)
    SELECT v.id,v.order_id,v.command_id,v.line_id,v.owner_id,v.location_id,v.quantity
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.stock_restock_pending,r.fact) v
    WHERE r.section='stock_restock_pending'
    RETURNING 1
),
insert_order_returns AS (
    INSERT INTO commerce.order_returns(order_id, id, status, reason, replacement_order_id, created_at, updated_at)
    SELECT v.order_id, v.id, v.status, v.reason, v.replacement_order_id, v.created_at, v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.order_returns, r.fact) v
    WHERE r.section = 'order_returns'
    RETURNING 1
),
insert_order_refunds AS (
    INSERT INTO commerce.order_refunds(order_id, id, ledger_refund_id, kind, provider_reference, reason, amount, tax_amount,
        refund_shipping, restocked, created_at,
        shop_amount_minor, shop_tax_minor)
    SELECT v.order_id, v.id, v.ledger_refund_id, v.kind, v.provider_reference, v.reason, v.amount, v.tax_amount,
        v.refund_shipping, v.restocked, v.created_at,
        v.shop_amount_minor, v.shop_tax_minor
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.order_refunds, r.fact) v
    WHERE r.section = 'order_refunds' AND to_jsonb(v) = r.fact
    ORDER BY v.id
    RETURNING id
),
insert_order_refund_allocations AS (
    INSERT INTO commerce.order_refund_allocations(id, order_id, refund_id, line_id, shipping_id, quantity, net, tax, taxes_by_rate,
        shop_net_minor, shop_tax_minor, matched_return_qty, cancelled_qty)
    SELECT v.id, v.order_id, v.refund_id, v.line_id, v.shipping_id, v.quantity, v.net, v.tax, v.taxes_by_rate,
        v.shop_net_minor, v.shop_tax_minor, v.matched_return_qty, v.cancelled_qty
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.order_refund_allocations, r.fact) v
    WHERE r.section = 'order_refund_allocations' AND to_jsonb(v) = r.fact
    ORDER BY v.id
    RETURNING id
),
insert_withdrawals AS (
 INSERT INTO commerce.withdrawal_receipts(id, request_key, intent, statement, locale, market, received_at, order_id, matched, handled_by, handled_at, customer_event, merchant_event)
 SELECT v.id, v.request_key, v.intent, v.statement, v.locale, v.market, v.received_at, v.order_id, v.matched, v.handled_by, v.handled_at, v.customer_event, v.merchant_event FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.withdrawal_receipts,r.fact) v WHERE r.section='withdrawal_receipts'
 RETURNING id
),
insert_order_notes AS (
    INSERT INTO commerce.order_notes(order_id, id, author_kind, author_name, customer_visible, body, email_meta, email_html,
        event_key, created_at,kind,params)
    SELECT v.order_id, v.id, v.author_kind, v.author_name, v.customer_visible, v.body, v.email_meta, v.email_html,
        v.event_key, v.created_at,v.kind,v.params
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.order_notes, r.fact) v
    WHERE r.section = 'order_notes'
    RETURNING id
),
insert_order_return_lines AS (
    INSERT INTO commerce.order_return_lines(order_id, fulfillment_id, return_id, line_id, authorized_qty, received_qty, restocked_qty, damaged_qty, other_qty)
    SELECT v.order_id, v.fulfillment_id, v.return_id, v.line_id, v.authorized_qty, v.received_qty, v.restocked_qty, v.damaged_qty, v.other_qty
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.order_return_lines, r.fact) v
    WHERE r.section = 'order_return_lines'
    RETURNING 1
),
insert_purchase_plans AS (
    INSERT INTO commerce.purchase_plans(id, product_id, variant_id, market_id, currency, current_version, enrolling, frozen, created_at, updated_at)
    SELECT v.id, v.product_id, v.variant_id, v.market_id, v.currency, v.current_version, v.enrolling, v.frozen, v.created_at, v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.purchase_plans, r.fact) v
    WHERE r.section = 'purchase_plans'
    RETURNING 1
),
insert_purchase_plan_versions AS (
    INSERT INTO commerce.purchase_plan_versions(plan_id, version, weeks, discount_bps, shipping_method, terms, created_at, terms_translations)
    SELECT v.plan_id, v.version, v.weeks, v.discount_bps, v.shipping_method, v.terms, v.created_at, coalesce(v.terms_translations,'{}'::jsonb)
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.purchase_plan_versions, r.fact) v
    WHERE r.section = 'purchase_plan_versions'
    RETURNING 1
),
insert_purchase_contracts AS (
    INSERT INTO commerce.purchase_contracts(id, customer_id, plan_id, plan_version, quantity, address, timezone, anchor_date, local_time, weeks, next_due_at, status, version, block_reason, authorization_version, created_at, updated_at)
    SELECT v.id, v.customer_id, v.plan_id, v.plan_version, v.quantity, v.address, v.timezone, v.anchor_date, v.local_time, v.weeks, v.next_due_at, v.status, v.version, v.block_reason, v.authorization_version, v.created_at, v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.purchase_contracts, r.fact) v
    WHERE r.section = 'purchase_contracts'
    RETURNING 1
),
insert_recurring_authorizations AS (
    INSERT INTO commerce.recurring_authorizations(contract_id, version, terms, locale, unit_cap, shipping_cap, total_cap, accepted_at, revoked_at, displayed_terms)
    SELECT v.contract_id, v.version, v.terms, v.locale, v.unit_cap, v.shipping_cap, v.total_cap, v.accepted_at, v.revoked_at, v.displayed_terms
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.recurring_authorizations, r.fact) v
    WHERE r.section = 'recurring_authorizations'
    RETURNING 1
),
insert_purchase_cycles AS (
    INSERT INTO commerce.purchase_cycles(contract_id, cycle, due_at, contract_version, authorization_version, status, notice_quote, notice_at, notice_deadline, quote, order_id, checkout_id, block_reason, admitted_at, created_at, updated_at)
    SELECT v.contract_id, v.cycle, v.due_at, v.contract_version, v.authorization_version, v.status, v.notice_quote, v.notice_at, v.notice_deadline, v.quote, v.order_id, v.checkout_id, v.block_reason, v.admitted_at, v.created_at, v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.purchase_cycles, r.fact) v
    WHERE r.section = 'purchase_cycles'
    RETURNING 1
),
insert_support_origins AS (
    INSERT INTO commerce.support_origins(conversation_id,seq,product_id,variant_id,market,language) SELECT v.conversation_id,v.seq,v.product_id,v.variant_id,v.market,v.language
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.support_origins,r.fact) v
    WHERE r.section='support_origins' RETURNING 1
),
insert_support_records AS (
    INSERT INTO commerce.support_records(conversation_id,source_seq,revision,actor_kind,actor_id,client_key,digest,reason,outcome,tags,summary,owner,due_at,status,task,updated_at) SELECT v.conversation_id,v.source_seq,v.revision,v.actor_kind,v.actor_id,v.client_key,v.digest,v.reason,v.outcome,v.tags,v.summary,v.owner,v.due_at,v.status,v.task,v.updated_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.support_records,r.fact) v
    WHERE r.section='support_records' RETURNING 1
),
insert_support_daily AS (
    INSERT INTO commerce.support_daily(day,inquiries,replied,resolved,first_reply_seconds,handling_seconds) SELECT v.day,v.inquiries,v.replied,v.resolved,v.first_reply_seconds,v.handling_seconds
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.support_daily,r.fact) v
    WHERE r.section='support_daily' RETURNING 1
),
insert_support_capacity AS (
    UPDATE commerce.support_capacity SET (version,retention_days,retained_after,daily_upload_bytes)=(v.version,v.retention_days,v.retained_after,v.daily_upload_bytes)
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.support_capacity,r.fact) v
    WHERE r.section='support_capacity' RETURNING 1
),
insert_support_duty AS (
    UPDATE commerce.support_duty SET (version,paused)=(v.version,v.paused)
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.support_duty,r.fact) v
    WHERE r.section='support_duty' RETURNING 1
),
insert_support_conversations AS (
    INSERT INTO commerce.support_conversations(id,visitor_hash,version,mode,needs_reply,resolved,last_at)
    SELECT v.id,sha256(uuid_send(gen_random_uuid())),v.version,v.mode,v.needs_reply,v.resolved,v.last_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.support_conversations,r.fact) v
    WHERE r.section='support_conversations' RETURNING 1
),
insert_support_files AS (
    INSERT INTO commerce.support_files(id,mime,size_bytes,expires_at,sha256)
    SELECT v.id,v.mime,v.size_bytes,v.expires_at,v.sha256
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.support_files,r.fact) v
    WHERE r.section='support_files' RETURNING 1
),
insert_support_messages AS (
    INSERT INTO commerce.support_messages(conversation_id,seq,actor_kind,actor_id,action,body,file_id,client_key,digest,created_at,customer_id,order_id)
    SELECT v.conversation_id,v.seq,v.actor_kind,v.actor_id,v.action,v.body,v.file_id,v.client_key,v.digest,v.created_at,v.customer_id,v.order_id
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.support_messages,r.fact) v
    WHERE r.section='support_messages' RETURNING 1
),
insert_order_attachments AS (
    INSERT INTO commerce.order_attachments (id, order_id, line_id, line_title, revision, version, object_id, digest, bytes, filename, mime, name, visible, action, actor, created_at, request_id, fingerprint)
    SELECT v.id, v.order_id, v.line_id, v.line_title, v.revision, v.version, v.object_id, v.digest, v.bytes, v.filename, v.mime, v.name, v.visible, v.action, v.actor, v.created_at, v.request_id, v.fingerprint FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.order_attachments, r.fact) v
    WHERE r.section = 'order_attachments'
    RETURNING 1
),
insert_digital_files AS (
    INSERT INTO commerce.digital_files (id, name, bytes, digest, created_at)
    SELECT v.id, v.name, v.bytes, v.digest, v.created_at FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.digital_files, r.fact) v
    WHERE r.section = 'digital_files'
    RETURNING 1
),
insert_digital_product_offers AS (
    INSERT INTO commerce.digital_product_offers (product_id, override_files, max_downloads, lifetime_days, multiple, acknowledgement)
    SELECT v.product_id, v.override_files, v.max_downloads, v.lifetime_days, v.multiple, v.acknowledgement
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.digital_product_offers, r.fact) v
    WHERE r.section = 'digital_product_offers'
    RETURNING 1
),
insert_digital_item_offers AS (
    INSERT INTO commerce.digital_item_offers (sale_item_id, variant_id, override_files, max_downloads, lifetime_days, multiple, acknowledgement)
    SELECT v.sale_item_id, v.variant_id, v.override_files, v.max_downloads, v.lifetime_days, v.multiple, v.acknowledgement
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.digital_item_offers, r.fact) v
    WHERE r.section = 'digital_item_offers'
    RETURNING 1
),
insert_digital_product_files AS (
    INSERT INTO commerce.digital_product_files (product_id, position, file_id)
    SELECT v.product_id, v.position, v.file_id
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.digital_product_files, r.fact) v
    WHERE r.section = 'digital_product_files'
    RETURNING 1
),
insert_digital_item_files AS (
    INSERT INTO commerce.digital_item_files (sale_item_id, position, file_id)
    SELECT v.sale_item_id, v.position, v.file_id
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.digital_item_files, r.fact) v
    WHERE r.section = 'digital_item_files'
    RETURNING 1
),
insert_download_grants AS (
    INSERT INTO commerce.download_grants (id, line_id, file_id, max_downloads, lifetime_days, used, extended_until, revoked_at, accepted_text, revision)
    SELECT v.id, v.line_id, v.file_id, v.max_downloads, v.lifetime_days, v.used, v.extended_until, v.revoked_at, v.accepted_text, v.revision FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.download_grants, r.fact) v
    WHERE r.section = 'download_grants'
    RETURNING 1
),
insert_download_events AS (
    INSERT INTO commerce.download_events (id, grant_id, file_id, kind, occurred_at, ip, agent, transferred)
    SELECT v.id, v.grant_id, v.file_id, v.kind, v.occurred_at, v.ip, v.agent, v.transferred FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.download_events, r.fact) v
    WHERE r.section = 'download_events'
    RETURNING 1
),
insert_purchase_events AS (
    INSERT INTO commerce.purchase_events(id, contract_id, version, cycle, kind, actor, reason, created_at, published_at)
    SELECT v.id, v.contract_id, v.version, v.cycle, v.kind, v.actor, v.reason, v.created_at, v.published_at
    FROM records r CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.purchase_events, r.fact) v
    WHERE r.section = 'purchase_events'
    RETURNING 1
)
SELECT (
    (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.store_settings_id_seq'::regclass), 1) THEN setval('commerce.store_settings_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_store_settings)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.tax_rates_id_seq'::regclass), 1) THEN setval('commerce.tax_rates_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_tax_rates)
    + (SELECT count(*) FROM insert_product_media)
    + (SELECT (SELECT count(*) FROM insert_products) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.products_id_seq'::regclass), 1) THEN setval('commerce.products_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM (SELECT id FROM insert_products UNION ALL SELECT id FROM insert_product_variants) product_ids)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.product_options_id_seq'::regclass), 1) THEN setval('commerce.product_options_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_product_options)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.product_option_values_id_seq'::regclass), 1) THEN setval('commerce.product_option_values_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_product_option_values)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.product_variants_id_seq'::regclass), 1) THEN setval('commerce.product_variants_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_product_variants)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.product_brands_id_seq'::regclass), 1) THEN setval('commerce.product_brands_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_product_brands) + (SELECT count(*) FROM insert_variant_option_values)
    + (SELECT count(*) FROM insert_product_brand_links)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.product_tags_id_seq'::regclass), 1) THEN setval('commerce.product_tags_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_product_tags)
    + (SELECT count(*) FROM insert_product_tag_links)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.collections_id_seq'::regclass), 1) THEN setval('commerce.collections_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_collections)
    + (SELECT count(*) FROM insert_collection_products)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.content_entries_id_seq'::regclass), 1) THEN setval('commerce.content_entries_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_content_entries)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.menus_id_seq'::regclass), 1) THEN setval('commerce.menus_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_menus)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.media_files_id_seq'::regclass), 1) THEN setval('commerce.media_files_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_media_files)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.customers_id_seq'::regclass), 1) THEN setval('commerce.customers_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_customers)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.customer_addresses_id_seq'::regclass), 1) THEN setval('commerce.customer_addresses_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_customer_addresses)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.stock_movements_id_seq'::regclass), 1) THEN setval('commerce.stock_movements_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_stock_movements)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.stock_documents_id_seq'::regclass), 1) THEN setval('commerce.stock_documents_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_stock_documents)
    + (SELECT count(*) FROM insert_stock_document_lines)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.orders_id_seq'::regclass), 1) THEN setval('commerce.orders_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_orders)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.order_lines_id_seq'::regclass), 1) THEN setval('commerce.order_lines_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_order_lines)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.order_shipping_lines_id_seq'::regclass), 1) THEN setval('commerce.order_shipping_lines_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_order_shipping_lines)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.order_discounts_id_seq'::regclass), 1) THEN setval('commerce.order_discounts_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_order_discounts)
    + (SELECT count(*) FROM insert_stock_holds)
    + (SELECT count(*) FROM insert_order_fulfillment_plans)
    + (SELECT count(*) FROM insert_order_fulfillments)
    + (SELECT count(*) FROM insert_stock_restock_pending)
    + (SELECT count(*) FROM insert_order_fulfillment_lines)
    + (SELECT count(*) FROM insert_order_returns)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.order_refunds_id_seq'::regclass), 1) THEN setval('commerce.order_refunds_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_order_refunds)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.order_refund_allocations_id_seq'::regclass), 1) THEN setval('commerce.order_refund_allocations_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_order_refund_allocations)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.order_notes_id_seq'::regclass), 1) THEN setval('commerce.order_notes_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_order_notes)
    + (SELECT count(*) + CASE WHEN max(id) >= coalesce(pg_sequence_last_value('commerce.withdrawal_receipts_id_seq'::regclass), 1) THEN setval('commerce.withdrawal_receipts_id_seq'::regclass, max(id)) * 0 ELSE 0 END FROM insert_withdrawals)
    + (SELECT count(*) FROM insert_order_return_lines)
    + (SELECT count(*) FROM insert_purchase_plans)
    + (SELECT count(*) FROM insert_purchase_plan_versions)
    + (SELECT count(*) FROM insert_purchase_contracts)
    + (SELECT count(*) FROM insert_recurring_authorizations)
    + (SELECT count(*) FROM insert_purchase_cycles)
    + (SELECT count(*) FROM insert_support_origins)
    + (SELECT count(*) FROM insert_support_records)
    + (SELECT count(*) FROM insert_support_daily)
    + (SELECT count(*) FROM insert_support_capacity)
    + (SELECT count(*) FROM insert_support_duty)
    + (SELECT count(*) FROM insert_support_conversations)
    + (SELECT count(*) FROM insert_support_files)
    + (SELECT count(*) FROM insert_support_messages)
    + (SELECT count(*) FROM insert_order_attachments)
    + (SELECT count(*) FROM insert_digital_files)
    + (SELECT count(*) FROM insert_digital_product_offers)
    + (SELECT count(*) FROM insert_digital_item_offers)
    + (SELECT count(*) FROM insert_digital_product_files)
    + (SELECT count(*) FROM insert_digital_item_files)
    + (SELECT count(*) FROM insert_download_grants)
    + (SELECT count(*) FROM insert_download_events)
    + (SELECT count(*) FROM insert_purchase_events)
)::bigint;
