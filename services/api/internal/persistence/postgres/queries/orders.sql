-- The store's own orders as the Admin and the public API read and change them. Amounts are computed in Go and
-- arrive as decimals; every write that changes what an order is bumps its version in the same statement or
-- transaction. Multi-row work is one set-based statement over a JSON document.

-- name: AdminOrders :many
-- One page of orders, newest first, with each order's payment and fulfilment state. An empty status lists
-- every order except the Admin's unfinished drafts; disputed keeps the orders a payment dispute holds.
-- The newest count_limit matching orders are found first: the page is cut from them and total counts them,
-- so neither grows with the orders behind them. Item counts and shipments are read for the page's orders
-- only, and for every candidate only when the fulfilment filter needs them. The plan depends on which
-- filters are set: the caller runs this unprepared so that it is planned for them.
-- Keep the page and its filter on the same per-line calculation as record.pending.
-- Inline it so unfiltered counts do not read lines, refunds, returns or shipments.
WITH shipping AS NOT MATERIALIZED (
    SELECT l.order_id, COALESCE(sum(l.quantity), 0)::int AS item_count,
           (CASE WHEN NOT bool_or(NOT l.virtual AND l.quantity>l.refunded_qty) THEN 'not_required'
                 WHEN NOT bool_or(l.shipped_qty>0) THEN 'unfulfilled'
                 WHEN bool_or(l.pending_qty>0) THEN 'partially_fulfilled'
                 ELSE 'fulfilled' END)::text AS fulfillment
    FROM commerce.order_line_shipping l
    GROUP BY l.order_id
), services AS NOT MATERIALIZED (
    SELECT DISTINCT ON (r.order_id) r.order_id, CASE r.status
        WHEN 'cancelled' THEN 'declined'
        WHEN 'authorized' THEN 'approved'
        WHEN 'partial' THEN 'approved'
        ELSE 'completed' END AS service
    FROM commerce.order_returns r
    ORDER BY r.order_id, (r.status IN ('authorized', 'partial')) DESC, r.created_at DESC, r.id DESC
), matched AS MATERIALIZED (
    SELECT o.id, o.created_at
    FROM commerce.orders o
    WHERE ((sqlc.arg(status)::text = '' AND o.order_state IS DISTINCT FROM 'checkout-draft') OR o.order_state = sqlc.arg(status)::text)
      AND (sqlc.arg(service_filter)::text = '' OR sqlc.arg(service_filter)::text =
           COALESCE((SELECT service FROM services WHERE order_id = o.id), 'none'))
      AND (sqlc.arg(archive_filter)::text IN ('', 'all')
           OR (sqlc.arg(archive_filter)::text = 'archived' AND o.archived)
           OR (sqlc.arg(archive_filter)::text = 'open' AND NOT o.archived AND o.order_state <> 'cancelled'))
      AND (sqlc.arg(tag)::text = '' OR sqlc.arg(tag)::text = ANY(o.tags))
      AND (sqlc.arg(customer_id)::bigint = 0 OR o.customer_id = sqlc.arg(customer_id)::bigint)
      AND ((sqlc.arg(company_id)::bigint = 0 AND sqlc.arg(company_location_id)::bigint = 0)
           OR (o.business_purchase ? 'location_id' AND o.business_purchase->>'location_id' IN (
               SELECT l.id::text FROM commerce.company_records l
               WHERE l.parent_id IS NOT NULL
                 AND (sqlc.arg(company_id)::bigint = 0 OR l.parent_id = sqlc.arg(company_id)::bigint)
                 AND (sqlc.arg(company_location_id)::bigint = 0 OR l.id = sqlc.arg(company_location_id)::bigint)
           )))
      AND (sqlc.narg(created_from)::timestamptz IS NULL OR o.created_at >= sqlc.narg(created_from)::timestamptz)
      AND (sqlc.narg(created_before)::timestamptz IS NULL OR o.created_at < sqlc.narg(created_before)::timestamptz)
      AND (NOT sqlc.arg(clear_holds)::boolean OR (coalesce(cardinality(o.fulfillment_holds),0)=0
           AND NOT EXISTS (SELECT FROM commerce.disputed_orders d WHERE d.order_id=o.id)))
      AND (NOT sqlc.arg(disputed)::boolean OR ('dispute' = ANY(o.fulfillment_holds) OR EXISTS (SELECT FROM commerce.disputed_orders d WHERE d.order_id=o.id)))
      AND (sqlc.arg(search)::text = '' OR o.number = sqlc.arg(search)::text OR o.id::text = sqlc.arg(search)::text
           OR lower(concat_ws(' ', o.billing_address->>'first_name', o.billing_address->>'last_name', o.billing_address->>'email',
                              o.billing_address->>'company')) LIKE sqlc.arg(search_pattern)::text)
      AND (sqlc.arg(payment)::text = '' OR sqlc.arg(payment)::text =
           (CASE WHEN o.order_state = 'failed' THEN 'failed'
                 WHEN o.funds_state IN ('paid', 'captured') THEN 'paid'
                 WHEN o.funds_state IN ('partially_refunded', 'refunded') THEN o.funds_state
                 WHEN o.funds_state = 'unpaid' AND o.business_purchase->>'deposit_received' = 'true' THEN 'partially_paid'
                 WHEN o.order_state = 'on-hold' THEN 'pending'
                 ELSE 'unpaid' END))
      AND (sqlc.arg(fulfillment)::text = '' OR sqlc.arg(fulfillment)::text =
           COALESCE((SELECT sh.fulfillment FROM shipping sh WHERE sh.order_id = o.id), 'not_required'))
    ORDER BY o.created_at DESC, o.id DESC
    LIMIT sqlc.arg(count_limit)::int
), page AS (
    SELECT m.id FROM matched m ORDER BY m.created_at DESC, m.id DESC
    -- If a company page has emptied since the previous request, keep one
    -- row to carry the total. The caller drops it when start_at >= total.
    LIMIT sqlc.arg(page_size)::int OFFSET CASE
      WHEN sqlc.arg(company_id)::bigint = 0 AND sqlc.arg(company_location_id)::bigint = 0 THEN sqlc.arg(start_at)::int
      ELSE least(sqlc.arg(start_at)::int, greatest(0, (SELECT count(*) FROM matched) - 1))
    END
)
SELECT o.id, o.archived, o.tags, COALESCE(o.number, o.id::text)::text AS number, COALESCE(o.order_state, '')::text AS order_state,
       COALESCE(o.funds_state, '')::text AS funds_state, COALESCE(o.source, '')::text AS source,
       COALESCE(o.currency, '')::text AS currency, COALESCE(o.price_decimals, 2)::int AS price_decimals,
       COALESCE(o.total_amount, 0)::text AS total_amount,
       COALESCE(o.billing_address, '{}'::jsonb)::jsonb AS billing_address,
       COALESCE(o.payment_method_title, '')::text AS payment_method_title,
       (CASE WHEN EXISTS (SELECT FROM commerce.disputed_orders d WHERE d.order_id=o.id)
             AND NOT ('dispute' = ANY(COALESCE(o.fulfillment_holds, '{}')))
             THEN array_append(o.fulfillment_holds, 'dispute')
             ELSE COALESCE(o.fulfillment_holds, '{}') END)::text[] AS fulfillment_holds,
       o.version, o.created_at, o.updated_at, COALESCE(sh.item_count, 0)::int AS item_count,
       (CASE WHEN o.order_state = 'failed' THEN 'failed'
             WHEN o.funds_state IN ('paid', 'captured') THEN 'paid'
             WHEN o.funds_state IN ('partially_refunded', 'refunded') THEN o.funds_state
             WHEN o.funds_state = 'unpaid' AND o.business_purchase->>'deposit_received' = 'true' THEN 'partially_paid'
             WHEN o.order_state = 'on-hold' THEN 'pending'
             ELSE 'unpaid' END)::text AS payment,
       COALESCE(sh.fulfillment, 'not_required')::text AS fulfillment,
       COALESCE((SELECT service FROM services WHERE order_id = o.id), 'none')::text AS service,
       (SELECT count(*) FROM matched) AS total
FROM page
JOIN commerce.orders o ON o.id = page.id
-- Keep the aggregate correlated to the page, even when the planner would
-- otherwise flatten this join and aggregate the whole order history.
LEFT JOIN LATERAL (SELECT item_count, fulfillment FROM shipping WHERE order_id = o.id LIMIT 1) sh ON true
ORDER BY o.created_at DESC, o.id DESC;

-- name: AdminDisputedOrders :many
-- The newest orders a payment dispute holds, and how many there are.
SELECT o.id, COALESCE(o.number, o.id::text)::text AS number, o.updated_at, count(*) OVER () AS total
FROM commerce.orders o
WHERE ('dispute' = ANY(o.fulfillment_holds) OR EXISTS (SELECT FROM commerce.disputed_orders d WHERE d.order_id=o.id)) AND o.order_state IS DISTINCT FROM 'checkout-draft'
ORDER BY o.created_at DESC, o.id DESC
LIMIT sqlc.arg(page_size)::int;

-- name: AdminOrdersByID :many
-- The named orders, for one detail read, a packing slip or a shipment preview.
SELECT o.id,o.business_purchase, o.archived, o.tags,
       coalesce((SELECT p.command_id::text FROM commerce.stock_restock_pending p
                 WHERE p.order_id=o.id ORDER BY p.command_id LIMIT 1),'')::text AS restock_pending,
       COALESCE(o.number, o.id::text)::text AS number, COALESCE(o.order_key, '')::text AS order_key, o.checkout_id,
       COALESCE(c.email,'')::text AS profile_email,
       COALESCE(o.customer_id, 0)::bigint AS customer_id, COALESCE(o.source, '')::text AS source,
       COALESCE(o.order_state, '')::text AS order_state, COALESCE(o.funds_state, '')::text AS funds_state,
       COALESCE(o.stock_state, '')::text AS stock_state, (CASE WHEN EXISTS (SELECT FROM commerce.disputed_orders d WHERE d.order_id=o.id)
             AND NOT ('dispute' = ANY(COALESCE(o.fulfillment_holds, '{}')))
             THEN array_append(o.fulfillment_holds, 'dispute')
             ELSE COALESCE(o.fulfillment_holds, '{}') END)::text[] AS fulfillment_holds,
       COALESCE(o.market_id, '')::text AS market_id, COALESCE(o.currency, '')::text AS currency,
       COALESCE(o.price_decimals, 2)::int AS price_decimals, COALESCE(o.prices_include_tax, false)::boolean AS prices_include_tax,
       COALESCE(o.payment_method, '')::text AS payment_method, COALESCE(o.payment_method_title, '')::text AS payment_method_title,
       COALESCE(o.provider_reference, '')::text AS provider_reference,
       COALESCE(o.billing_address, '{}'::jsonb)::jsonb AS billing_address, COALESCE(o.shipping_address, '{}'::jsonb)::jsonb AS shipping_address,
       COALESCE(o.pickup_point, 'null'::jsonb)::jsonb AS pickup_point,
       COALESCE(o.subtotal_amount, 0)::text AS subtotal_amount, COALESCE(o.discount_total, 0)::text AS discount_total,
       COALESCE(o.shipping_total, 0)::text AS shipping_total, COALESCE(o.shipping_tax, 0)::text AS shipping_tax,
       COALESCE(o.tax_total, 0)::text AS tax_total, COALESCE(o.total_amount, 0)::text AS total_amount,
       COALESCE(o.refunded_total, 0)::text AS refunded_total, COALESCE(o.location_needed, false)::boolean AS location_needed,
       COALESCE(o.customer_note, '')::text AS customer_note, o.version, o.paid_at, o.completed_at, o.cancelled_at, o.created_at, o.updated_at
FROM commerce.orders o
LEFT JOIN commerce.customers c ON c.id = o.customer_id
WHERE o.id = ANY(sqlc.arg(ids)::bigint[])
ORDER BY o.id;

-- name: AdminLockOrder :one
-- The order's row lock: every Admin write to one order runs behind it.
SELECT o.id FROM commerce.orders o WHERE o.id = sqlc.arg(id) FOR UPDATE;

-- name: OrderArtwork :one
SELECT (l.customization->sqlc.arg(idx)::int->>'value')::text AS filename,
       (l.customization->sqlc.arg(idx)::int->>'body')::text AS content
FROM commerce.order_lines l
WHERE l.order_id=sqlc.arg(order_id) AND l.id=sqlc.arg(line_id)
  AND l.customization->sqlc.arg(idx)::int->>'body' IS NOT NULL;

-- name: AdminOrderLines :many
SELECT coalesce((SELECT jsonb_agg(entry - 'body' ORDER BY n) FROM jsonb_array_elements(l.customization) WITH ORDINALITY f(entry,n)), '[]')::jsonb AS customization,
       l.order_id, l.id, COALESCE(l.product_id, 0)::bigint AS product_id, COALESCE(l.variant_id, 0)::bigint AS variant_id,
       COALESCE(l.owner_id, 0)::bigint AS owner_id, COALESCE(l.title, '')::text AS title, COALESCE(l.variant_title, '')::text AS variant_title,
       COALESCE(l.sku, '')::text AS sku, COALESCE(l.image_url, '')::text AS image_url, COALESCE(l.quantity, 0)::int AS quantity,
       COALESCE(l.virtual, false)::boolean AS virtual,
       COALESCE(l.subtotal_net, 0)::text AS subtotal_net, COALESCE(l.total_net, 0)::text AS total_net,
       COALESCE(l.total_tax, 0)::text AS total_tax, COALESCE(l.taxes_by_rate, '[]'::jsonb)::jsonb AS taxes_by_rate,
       COALESCE(u.pending_qty,0)::int AS pending_qty,
       COALESCE(u.shipped_refund_qty,0)::int AS shipped_refund_qty,
       u.pending_refund_qty::int AS pending_refund_qty,
       COALESCE(l.refunded_qty, 0)::int AS refunded_qty, COALESCE(l.refunded_net, 0)::text AS refunded_net,
       COALESCE(l.refunded_tax, 0)::text AS refunded_tax, COALESCE(l.deducted_qty, 0)::int AS deducted_qty,
       COALESCE((SELECT jsonb_object_agg(r.rate, r.tax::text) FROM (
           SELECT t.key AS rate, sum(t.value::numeric) AS tax
           FROM commerce.order_refund_allocations a CROSS JOIN LATERAL jsonb_each_text(a.taxes_by_rate) t
           WHERE a.line_id=l.id GROUP BY t.key
       ) r), '{}'::jsonb)::jsonb AS refunded_taxes_by_rate
FROM commerce.order_line_sales l
JOIN commerce.order_line_shipping u ON u.order_id=l.order_id AND u.line_id=l.id
WHERE l.order_id = ANY(sqlc.arg(order_ids)::bigint[])
ORDER BY l.order_id, l.id;

-- name: AdminOrderShippingLines :many
SELECT s.order_id, s.id, COALESCE(s.method_title, '')::text AS method_title, COALESCE(s.amount, 0)::text AS amount, COALESCE(s.tax, 0)::text AS tax,
       COALESCE(s.refunded_total, 0)::text AS refunded_total, COALESCE(s.refunded_tax, 0)::text AS refunded_tax,
       COALESCE(s.taxes_by_rate, '{}'::jsonb)::jsonb AS taxes_by_rate,
       COALESCE((SELECT jsonb_object_agg(r.rate, r.tax::text) FROM (
           SELECT t.key AS rate, sum(t.value::numeric) AS tax
           FROM commerce.order_refund_allocations a CROSS JOIN LATERAL jsonb_each_text(a.taxes_by_rate) t
           WHERE a.shipping_id=s.id GROUP BY t.key
       ) r), '{}'::jsonb)::jsonb AS refunded_taxes_by_rate
FROM commerce.order_shipping_sales s
WHERE s.order_id = ANY(sqlc.arg(order_ids)::bigint[])
ORDER BY s.order_id, s.id;

-- name: AdminOrderDiscounts :many
SELECT d.id, COALESCE(d.code, '')::text AS code, COALESCE(d.title, '')::text AS title, COALESCE(d.discount_amount, 0)::text AS discount_amount
FROM commerce.order_discounts d
WHERE d.order_id = sqlc.arg(order_id)
ORDER BY d.id;

-- name: AdminOrderRefunds :many
SELECT r.order_id, r.id, COALESCE(r.kind, '')::text AS kind, COALESCE(r.reason, '')::text AS reason, COALESCE(r.amount, 0)::text AS amount,
       (r.ledger_refund_id IS NOT NULL)::boolean AS ledgered, r.created_at
FROM commerce.order_refunds r
WHERE r.order_id = ANY(sqlc.arg(order_ids)::bigint[])
ORDER BY r.order_id, r.created_at, r.id LIMIT 5000;

-- name: AdminOrderNotes :many
-- The order's timeline, newest first; a note that records a sent email names its envelope, never its body.
SELECT n.id, coalesce(n.kind,'')::text AS kind, n.params, COALESCE(n.author_kind, '')::text AS author_kind, COALESCE(n.author_name, '')::text AS author_name,
       COALESCE(n.customer_visible, false)::boolean AS customer_visible, COALESCE(n.body, '')::text AS body,
       COALESCE(n.email_meta, 'null'::jsonb)::jsonb AS email_meta, n.created_at
FROM commerce.order_notes n
WHERE n.order_id = sqlc.arg(order_id)
ORDER BY n.created_at DESC, n.id DESC LIMIT 500;

-- name: AdminSavedOrderNote :one
-- The order lock serializes writers. A replay has no new id and must
-- resolve exactly one event, even if the note has left the timeline page.
SELECT n.id, n.created_at, coalesce(n.author_name,'')::text AS author_name,
       coalesce(n.body,'')::text AS body, coalesce(n.customer_visible,false)::boolean AS customer_visible
FROM commerce.order_notes n
WHERE n.order_id = @order_id AND n.author_kind = 'staff'
  AND n.id = CASE WHEN @note_id::bigint <> 0 THEN @note_id::bigint ELSE (
    SELECT e.id FROM commerce.order_notes e WHERE e.order_id = @order_id AND e.event_key = @event_key::text
  ) END;

-- name: AdminOrderNoteEmail :one
SELECT COALESCE(n.email_meta, 'null'::jsonb)::jsonb AS email_meta, COALESCE(n.email_html, '')::text AS email_html
FROM commerce.order_notes n
WHERE n.order_id = sqlc.arg(order_id) AND n.id = sqlc.arg(id);

-- name: AdminOrderFulfillments :many
SELECT f.order_id, f.id, f.location_id, COALESCE(f.status, '')::text AS status, COALESCE(f.tracking_company, '')::text AS tracking_company,
       COALESCE(f.tracking_number, '')::text AS tracking_number, COALESCE(f.tracking_url, '')::text AS tracking_url,
       commerce.shipment_items(f.id)::jsonb AS items, f.created_at
FROM commerce.order_fulfillments f
WHERE f.order_id = ANY(sqlc.arg(order_ids)::bigint[]) AND f.status IS DISTINCT FROM 'reversed'
ORDER BY f.order_id, f.created_at, f.id;

-- name: AdminOrderPlan :many
-- Where each line's units ship from, in plan order, with what is known of the location.
SELECT p.position, p.line_id, p.refund_unshipped, p.refund_shipped, COALESCE(p.owner_id, 0)::bigint AS owner_id, COALESCE(p.location_id, 0)::bigint AS location_id,
       COALESCE(p.quantity, 0)::int AS quantity, COALESCE(p.backorder, false)::boolean AS backorder,
       COALESCE(l.country_code, '')::text AS country_code,
       COALESCE(l.address_fields->>'state', '')::text AS state,
       COALESCE(l.address_fields->>'city', '')::text AS city,
       COALESCE(l.address_fields->>'postcode', '')::text AS postcode,
       COALESCE(l.address_fields->>'address', '')::text AS address,
       COALESCE(l.address_fields->>'phone', '')::text AS phone,
       CASE WHEN coalesce(p.location_id,0)=0 THEN 'Unassigned' ELSE coalesce(nullif(l.name,''),(SELECT name FROM stores WHERE singleton),'') END::text AS location_name
FROM commerce.order_fulfillment_plans p
LEFT JOIN commerce.stock_locations l ON l.location_id=p.location_id
WHERE p.order_id = sqlc.arg(order_id)
ORDER BY p.position;

-- name: AdminOrderReturnLines :many
-- Every line of the orders' returns; a return without lines still answers one row with line_id 0.
SELECT r.order_id, r.id, COALESCE(r.status, '')::text AS status, COALESCE(r.reason, '')::text AS reason,
       COALESCE(r.replacement_order_id, 0)::bigint AS replacement_order_id, r.created_at,
       COALESCE(l.line_id, 0)::bigint AS line_id, COALESCE(l.authorized_qty, 0)::int AS authorized_qty,
       l.fulfillment_id, COALESCE(l.received_qty, 0)::int AS received_qty, COALESCE(l.restocked_qty, 0)::int AS restocked_qty,
       COALESCE(l.damaged_qty, 0)::int AS damaged_qty
FROM commerce.order_returns r
LEFT JOIN commerce.order_return_lines l ON l.return_id = r.id
WHERE r.order_id = ANY(sqlc.arg(order_ids)::bigint[])
ORDER BY r.order_id, r.created_at, r.id, l.line_id LIMIT 5000;

-- name: AdminExchangeSource :many
-- Read the original order snapshot, not the current catalog or the new replacement items.
SELECT r.order_id, COALESCE(o.number, o.id::text)::text AS order_number, r.id AS return_id,
       COALESCE(l.title, '')::text AS title, COALESCE(l.variant_title, '')::text AS variant_title,
       rl.received_qty::int AS quantity
FROM commerce.order_returns r
JOIN commerce.orders o ON o.id = r.order_id
JOIN commerce.order_return_lines rl ON rl.return_id = r.id
JOIN commerce.order_lines l ON l.order_id = r.order_id AND l.id = rl.line_id
WHERE r.replacement_order_id = sqlc.arg(replacement_id)::bigint AND rl.received_qty > 0
ORDER BY l.id;

-- name: AdminReturnReceipts :many
SELECT COALESCE(response->'outcome'->>'return_id', '')::text AS return_id,
       COALESCE(response->'receipt', '{}'::jsonb)::jsonb AS receipt
FROM commerce.order_operation_receipts
WHERE order_id = $1 AND action = 'order.operation' AND response->>'action' = 'return-receive'
    AND response ? 'receipt'
ORDER BY created_at, intent_key;

-- name: AdminOrderReceipt :one
-- What an idempotent command answered the first time.
SELECT r.order_id, COALESCE(r.action, '')::text AS action, COALESCE(r.intent_digest, ''::bytea)::bytea AS intent_digest,
       COALESCE(r.status, '')::text AS status, COALESCE(r.response, 'null'::jsonb)::jsonb AS response
FROM commerce.order_operation_receipts r
WHERE r.intent_key = sqlc.arg(intent_key);

-- name: AdminInsertOrderReceipt :exec
INSERT INTO commerce.order_operation_receipts(order_id, intent_key, action, intent_digest, status, response)
VALUES (sqlc.arg(order_id), sqlc.arg(intent_key), sqlc.arg(action)::text, sqlc.arg(intent_digest)::bytea, sqlc.arg(status)::text,
        sqlc.arg(response)::jsonb);

-- name: AdminReviewOrderReceipt :execrows
UPDATE commerce.order_operation_receipts
SET status = 'reviewed', review_note = sqlc.arg(review_note)::text, updated_at = now()
WHERE order_id = sqlc.arg(order_id) AND intent_key = sqlc.arg(intent_key);

-- name: AdminAppShipmentReceipt :one
-- The receipt of the installation's shipment, by the fulfilment it made.
SELECT r.intent_key
FROM commerce.order_operation_receipts r
WHERE r.order_id = sqlc.arg(order_id) AND r.action = 'order.app_shipment'
  AND r.response->>'fulfillment_id' = sqlc.arg(fulfillment_id)::text AND r.response->>'installation_id' = sqlc.arg(installation_id)::text
LIMIT 1;

-- name: AdminSetOrderState :execrows
-- A status change: the caller has locked the order and decided the transition.
UPDATE commerce.orders
SET order_state = sqlc.arg(order_state)::text, stock_state = sqlc.arg(stock_state)::text,
    completed_at = CASE WHEN sqlc.arg(order_state)::text = 'completed' THEN COALESCE(completed_at, sqlc.arg(at)::timestamptz) ELSE completed_at END,
    cancelled_at = CASE WHEN sqlc.arg(order_state)::text = 'cancelled' THEN sqlc.arg(at)::timestamptz ELSE cancelled_at END,
    updated_at = sqlc.arg(at)::timestamptz, version = version + 1
WHERE id = sqlc.arg(id);

-- name: AdminSetOrderCustomerNote :execrows
UPDATE commerce.orders
SET customer_note = sqlc.arg(customer_note)::text, updated_at = sqlc.arg(at)::timestamptz, version = version + 1
WHERE id = sqlc.arg(id);

-- name: AdminTouchOrder :execrows
-- A change to the order's shipments: the order itself is as it was, but its version moves.
UPDATE commerce.orders SET updated_at = sqlc.arg(at)::timestamptz, version = version + 1
WHERE id = sqlc.arg(id);

-- name: AdminMarkOrderPaid :execrows
-- The merchant records a payment received outside a payment provider.
UPDATE commerce.orders
SET funds_state = 'paid', paid_at = COALESCE(paid_at, sqlc.arg(at)::timestamptz), order_state = sqlc.arg(order_state)::text,
    payment_method = CASE WHEN COALESCE(payment_method, '') = '' THEN 'manual' ELSE payment_method END,
    payment_method_title = CASE WHEN COALESCE(payment_method_title, '') = '' THEN 'Manual payment' ELSE payment_method_title END,
    updated_at = sqlc.arg(at)::timestamptz, version = version + 1
WHERE id = sqlc.arg(id) AND funds_state = 'unpaid';

-- name: AdminCompleteOrderConversion :many
-- The order's first paid transition completes the conversion context checkout left pending, once: the
-- returned keys are the UUIDs of the order.conversion events to publish in the same transaction.
UPDATE commerce.order_operation_receipts
SET status = 'completed', updated_at = now()
WHERE order_id = sqlc.arg(order_id) AND action = 'order.conversion' AND status = 'pending'
RETURNING intent_key;

-- name: AdminInsertOrderNote :one
-- One note; with an event key, the same event is recorded once and answers the note it made.
WITH made AS (
    INSERT INTO commerce.order_notes(order_id, author_kind, author_name, customer_visible, body, event_key,kind,params)
    SELECT sqlc.arg(order_id), sqlc.arg(author_kind)::text, sqlc.arg(author_name)::text, sqlc.arg(customer_visible)::boolean,
           sqlc.arg(body)::text, sqlc.narg(event_key)::text,nullif(@kind::text,''),@params::jsonb
    WHERE sqlc.narg(event_key)::text IS NULL OR NOT EXISTS (
        SELECT FROM commerce.order_notes e
        WHERE e.order_id = sqlc.arg(order_id) AND e.event_key = sqlc.narg(event_key)::text)
    RETURNING id
)
SELECT COALESCE((SELECT id FROM made), 0)::bigint AS id;

-- name: AdminInsertFulfillment :one
WITH saved AS (
    INSERT INTO commerce.order_fulfillments(order_id, location_id, status, tracking_company, tracking_number, tracking_url, notify_customer,
        created_at, updated_at)
    VALUES (sqlc.arg(order_id), sqlc.narg(location_id)::bigint, 'fulfilled', sqlc.arg(tracking_company)::text, sqlc.arg(tracking_number)::text,
        sqlc.arg(tracking_url)::text, sqlc.arg(notify_customer)::boolean, sqlc.arg(at)::timestamptz, sqlc.arg(at)::timestamptz)
    RETURNING id,order_id
), shipped AS (
    INSERT INTO commerce.order_fulfillment_lines(order_id, fulfillment_id, line_id, position, quantity)
    SELECT f.order_id,f.id,(item->>'line_id')::bigint,ord,(item->>'quantity')::int
    FROM saved f CROSS JOIN LATERAL jsonb_array_elements(sqlc.arg(items)::jsonb) WITH ORDINALITY AS a(item,ord)
)
SELECT id FROM saved;

-- name: AdminUpdateShipmentTracking :execrows
UPDATE commerce.order_fulfillments f
SET tracking_company = sqlc.arg(tracking_company)::text, tracking_number = sqlc.arg(tracking_number)::text,
    tracking_url = sqlc.arg(tracking_url)::text, notify_customer = sqlc.arg(notify_customer)::boolean,
    updated_at = sqlc.arg(at)::timestamptz
WHERE f.order_id = sqlc.arg(order_id) AND f.id = sqlc.arg(id) AND f.status IS DISTINCT FROM 'reversed';

-- name: AdminReverseFulfillment :execrows
-- The order lock also protects label purchase and return authorization.
-- Preserve all lines, locations and tracking facts for receipts and returns.
UPDATE commerce.order_fulfillments f SET status='reversed', updated_at=sqlc.arg(at)::timestamptz
WHERE f.order_id=sqlc.arg(order_id) AND f.id=sqlc.arg(id) AND f.status IS DISTINCT FROM 'reversed'
AND NOT EXISTS (SELECT FROM commerce.order_return_lines r WHERE (r.order_id,r.fulfillment_id)=(f.order_id,f.id))
AND NOT EXISTS (SELECT FROM commerce.order_fulfillment_lines l JOIN commerce.order_fulfillment_plans p
                ON (p.order_id,p.line_id)=(l.order_id,l.line_id)
                WHERE l.fulfillment_id=f.id AND p.location_id=f.location_id AND p.refund_shipped>0)
AND NOT EXISTS (SELECT FROM commerce.shipping_labels l WHERE (l.order_id,l.fulfillment_id)=(f.order_id,f.id)
                AND l.status IN ('requested','purchased','void_requested'));

-- name: AdminInsertOrderRefund :one
WITH refund AS (
 INSERT INTO commerce.order_refunds(order_id, kind, reason, amount, tax_amount, refund_shipping, restocked, created_at)
 VALUES (sqlc.arg(order_id)::bigint, sqlc.arg(kind)::text, sqlc.arg(reason)::text, (sqlc.arg(amount)::text)::numeric, (sqlc.arg(tax_amount)::text)::numeric,
    sqlc.arg(refund_shipping)::boolean, sqlc.arg(restocked)::boolean, sqlc.arg(at)::timestamptz)
 RETURNING id,order_id
), allocated AS (
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,shipping_id,quantity,net,tax,taxes_by_rate)
 SELECT r.order_id,r.id,a.line_id,a.shipping_id,a.quantity,a.net,a.tax,coalesce(a.taxes_by_rate,'{}')
 FROM refund r CROSS JOIN jsonb_to_recordset(sqlc.arg(allocations)::jsonb)
 a(line_id bigint,shipping_id bigint,quantity integer,net numeric,tax numeric,taxes_by_rate jsonb)
)
SELECT id FROM refund;

-- name: AdminSetOrderRefunded :execrows
UPDATE commerce.orders
SET refunded_total = (sqlc.arg(refunded_total)::text)::numeric, funds_state = sqlc.arg(funds_state)::text,
    updated_at = sqlc.arg(at)::timestamptz, version = version + 1
WHERE id = sqlc.arg(id);

-- name: AdminLockInventoryPolicy :one
-- Hold the store's setting through commit. Existing orders are locked first,
-- followed by this singleton and then the affected balances in owner/location order.
SELECT coalesce((SELECT s.inventory_locked FROM commerce.store_settings s
                 WHERE s.singleton FOR SHARE OF s),false)::boolean AS locked;

-- name: AdminDecrementStock :many
-- Conditional: a balance that no longer covers its units changes nothing and returns no row.
UPDATE commerce.stock_balances b
SET quantity = b.quantity - w.quantity
FROM jsonb_to_recordset(sqlc.arg(wanted)::jsonb) AS w(owner_id bigint, location_id bigint, quantity bigint)
WHERE b.owner_id = w.owner_id AND b.location_id = w.location_id
  AND w.quantity > 0 AND b.quantity >= w.quantity
RETURNING b.owner_id, b.location_id, (b.quantity + w.quantity)::bigint AS before_balance, b.quantity AS after_balance;

-- name: AdminLockRestockBalances :exec
-- A previously used warehouse may no longer fulfill online orders.
SELECT b.owner_id,b.location_id FROM commerce.stock_balances b
WHERE b.owner_id = ANY(sqlc.arg(owner_ids)::bigint[])
ORDER BY b.owner_id,b.location_id FOR UPDATE OF b;

-- name: AdminRestoreStock :many
-- Returns units to the balances they were taken from (a cancellation, a restocked refund, a replaced draft).
UPDATE commerce.stock_balances b
SET quantity = b.quantity + w.quantity
FROM jsonb_to_recordset(sqlc.arg(returned)::jsonb) AS w(owner_id bigint, location_id bigint, quantity bigint)
WHERE b.owner_id = w.owner_id AND b.location_id = w.location_id AND w.quantity > 0
RETURNING b.owner_id, b.location_id, (b.quantity - w.quantity)::bigint AS before_balance, b.quantity AS after_balance;

-- name: AdminOwnerStockTotals :many
SELECT b.owner_id, sum(b.quantity)::bigint AS total
FROM commerce.stock_balances b
WHERE b.owner_id = ANY(sqlc.arg(owner_ids)::bigint[])
GROUP BY b.owner_id ORDER BY b.owner_id;

-- name: AdminInsertStockMovements :exec
-- The ledger of every balance change.
INSERT INTO commerce.stock_movements(owner_id, location_id, before_balance, after_balance, owner_total, delta, reason, reference_kind, reference_id)
SELECT w.owner_id, w.location_id, w.before_balance, w.after_balance, w.owner_total, w.delta,
       sqlc.arg(reason)::text, 'order', sqlc.arg(reference_id)::text
FROM jsonb_to_recordset(sqlc.arg(movements)::jsonb) AS w(owner_id bigint, location_id bigint, before_balance int, after_balance int, owner_total int, delta int)
ORDER BY w.owner_id, w.location_id;

-- name: AdminReserveRefundStock :many
SELECT a.line_id::bigint AS line_id,r.owner_id::bigint AS owner_id,r.location_id::bigint AS location_id,r.units::integer AS units
FROM jsonb_to_recordset(sqlc.arg(lines)::jsonb) AS a(line_id bigint,quantity int)
CROSS JOIN LATERAL commerce.reserve_refund_stock(sqlc.arg(order_id)::bigint,a.line_id,a.quantity) r;

-- name: AdminReleaseDeducted :exec
-- Units a line no longer holds out of stock.
UPDATE commerce.order_lines l
SET deducted_qty = GREATEST(COALESCE(l.deducted_qty, 0) - r.quantity, 0)
FROM jsonb_to_recordset(sqlc.arg(lines)::jsonb) AS r(line_id bigint, quantity int)
WHERE l.order_id = sqlc.arg(order_id) AND l.id = r.line_id;

-- name: AdminOrderSettings :one
-- The store's name and the commerce settings an order is priced and printed with.
SELECT s.name, COALESCE(t.manage_stock_enabled,true)::boolean AS manage_stock_enabled, COALESCE(t.currency, 'USD')::text AS currency, COALESCE(t.price_decimals, 2)::int AS price_decimals,
       COALESCE(t.base_country, '')::text AS base_country, COALESCE(t.base_state, '')::text AS base_state,
       COALESCE(t.base_city, '')::text AS base_city, COALESCE(t.base_postcode, '')::text AS base_postcode,
       COALESCE(t.base_address, '')::text AS base_address, COALESCE(t.prices_include_tax, false)::boolean AS prices_include_tax,
       COALESCE(t.tax_based_on, 'shipping')::text AS tax_based_on, COALESCE(t.shipping_tax_class, 'inherit')::text AS shipping_tax_class,
       COALESCE(t.checkout_settings, '{}'::jsonb)::jsonb AS checkout_settings
FROM stores s LEFT JOIN commerce.store_settings t ON true
WHERE s.singleton;

-- name: AdminOrderTaxRates :many
-- The store's whole rate table: Go matches the address and class.
SELECT r.id, COALESCE(r.country_code, '')::text AS country_code, COALESCE(r.state_code, '')::text AS state_code,
       COALESCE(r.postcode_pattern, '')::text AS postcode_pattern, COALESCE(r.city_pattern, '')::text AS city_pattern,
       COALESCE(r.tax_class, '')::text AS tax_class, COALESCE(r.name, '')::text AS name, COALESCE(r.rate::text, '0')::text AS rate,
       COALESCE(r.priority, 1)::int AS priority, COALESCE(r.compound, false)::boolean AS compound, COALESCE(r.shipping, true)::boolean AS shipping
FROM commerce.tax_rates r
ORDER BY r.priority, r.position, r.id LIMIT 5001;

-- name: AdminOrderProducts :many
-- What a manual order needs of the items it names: the product, and the variant when one is named.
SELECT w.product_id::bigint AS wanted_product_id, w.variant_id::bigint AS wanted_variant_id, p.title, p.product_kind,
       (COALESCE(cardinality(delivery.files),0)>0
        AND NOT coalesce(delivery.multiple,false))::boolean AS single_download,
       (v.id IS NOT NULL)::boolean AS variant_found, COALESCE(v.title, '')::text AS variant_title,
       COALESCE(NULLIF(v.sku, ''), p.sku, '')::text AS sku,
       COALESCE(CASE WHEN v.id IS NULL THEN p.regular_price ELSE v.regular_price END::text, '')::text AS regular_price,
       COALESCE(CASE WHEN v.id IS NULL THEN p.sale_price ELSE v.sale_price END::text, '')::text AS sale_price,
       coalesce(si.owner_id,0)::bigint AS owner_id,
       coalesce(si.backorders,'no')::text AS backorders,
       COALESCE(CASE WHEN v.id IS NULL THEN p.virtual ELSE COALESCE(v.virtual, p.virtual) END, false)::boolean AS virtual,
       COALESCE(p.tax_status, 'taxable')::text AS tax_status, COALESCE(p.tax_class, '')::text AS tax_class,
       COALESCE(commerce.media_image(v.image_id)->>'src', commerce.product_cover_url(p.id), '')::text AS image_url
FROM jsonb_to_recordset(sqlc.arg(wanted)::jsonb) AS w(product_id bigint, variant_id bigint)
JOIN commerce.products p ON p.id = w.product_id
LEFT JOIN commerce.product_variants v ON v.product_id = p.id AND v.id = w.variant_id AND w.variant_id > 0
LEFT JOIN commerce.sale_inventory si ON si.product_id=p.id AND si.concrete_id=coalesce(v.id,p.id)
LEFT JOIN commerce.digital_delivery delivery ON delivery.product_id=p.id AND delivery.variant_id=coalesce(v.id,0)
WHERE p.status <> 'archived';

-- name: AdminOrderCustomer :one
SELECT c.id, COALESCE(c.email, '')::text AS email FROM commerce.customers c
WHERE c.id = sqlc.arg(id);

-- name: AdminInsertOrder :one
-- A manual order. The number shoppers and staff see is the order's own id, as for a checkout order.
INSERT INTO commerce.orders(business_purchase,order_key, customer_id, source, order_state, funds_state, stock_state, fulfillment_holds, market_id, locale,
    currency, price_decimals, shop_currency, shop_price_decimals, shop_total_minor, exchange_rate, prices_include_tax, payment_method, payment_method_title, provider_reference, billing_address,
    shipping_address, subtotal_amount, discount_total, discount_tax, shipping_total, shipping_tax, tax_total, total_amount, refunded_total,
    location_needed, customer_note, created_at, updated_at)
VALUES (@business_purchase::jsonb,sqlc.arg(order_key)::text, sqlc.narg(customer_id)::bigint, 'admin', sqlc.arg(order_state)::text, 'unpaid', sqlc.arg(stock_state)::text, '{}', '', '',
    sqlc.arg(currency)::text, sqlc.arg(price_decimals)::smallint, sqlc.arg(currency)::text, sqlc.arg(price_decimals)::smallint, sqlc.arg(shop_total_minor)::bigint, '1', sqlc.arg(prices_include_tax)::boolean, '', '', '', sqlc.arg(billing_address)::jsonb,
    sqlc.arg(shipping_address)::jsonb, (sqlc.arg(subtotal_amount)::text)::numeric, 0, 0, (sqlc.arg(shipping_total)::text)::numeric, (sqlc.arg(shipping_tax)::text)::numeric,
    (sqlc.arg(tax_total)::text)::numeric, (sqlc.arg(total_amount)::text)::numeric, 0, false, sqlc.arg(customer_note)::text, sqlc.arg(at)::timestamptz, sqlc.arg(at)::timestamptz)
RETURNING id;

-- name: AdminSetOrderNumber :exec
UPDATE commerce.orders SET number=id::text WHERE id=$1 AND source='admin' AND number IS NULL;

-- name: AdminUpdateDraftOrder :execrows
-- A draft is replaced whole while it is still the Admin's draft at the version the merchant saw.
UPDATE commerce.orders
SET business_purchase= @business_purchase::jsonb,customer_id = sqlc.narg(customer_id)::bigint, order_state = sqlc.arg(order_state)::text, stock_state = sqlc.arg(stock_state)::text,
    shop_currency = sqlc.arg(currency)::text, shop_price_decimals = sqlc.arg(price_decimals)::smallint, shop_total_minor = sqlc.arg(shop_total_minor)::bigint, exchange_rate = '1',
    currency = sqlc.arg(currency)::text, price_decimals = sqlc.arg(price_decimals)::smallint, prices_include_tax = sqlc.arg(prices_include_tax)::boolean,
    billing_address = sqlc.arg(billing_address)::jsonb, shipping_address = sqlc.arg(shipping_address)::jsonb,
    subtotal_amount = (sqlc.arg(subtotal_amount)::text)::numeric, shipping_total = (sqlc.arg(shipping_total)::text)::numeric,
    shipping_tax = (sqlc.arg(shipping_tax)::text)::numeric, tax_total = (sqlc.arg(tax_total)::text)::numeric, total_amount = (sqlc.arg(total_amount)::text)::numeric,
    customer_note = sqlc.arg(customer_note)::text, updated_at = sqlc.arg(at)::timestamptz, version = version + 1
WHERE id = sqlc.arg(id) AND order_state = 'checkout-draft' AND source = 'admin' AND version = sqlc.arg(expected_version)::bigint;

-- name: AdminDeleteOrderPlan :exec
DELETE FROM commerce.order_fulfillment_plans WHERE order_id = sqlc.arg(order_id);

-- name: AdminDeleteOrderLines :exec
DELETE FROM commerce.order_lines WHERE order_id = sqlc.arg(order_id);

-- name: AdminDeleteOrderShippingLines :exec
DELETE FROM commerce.order_shipping_lines WHERE order_id = sqlc.arg(order_id);

-- name: AdminInsertOrderLines :many
-- Lines are numbered in the order given, so the returned ids sorted ascending are the lines in order.
INSERT INTO commerce.order_lines(order_id, product_id, variant_id, owner_id, title, variant_title, sku, image_url, quantity, virtual,
    backorders, unit_price, subtotal_net, total_net, subtotal_tax, total_tax, taxes_by_rate, deducted_qty)
SELECT sqlc.arg(order_id), l.product_id, NULLIF(l.variant_id, 0), NULLIF(l.owner_id, 0), l.title, l.variant_title, l.sku, l.image_url,
       l.quantity, l.virtual, l.backorders, l.unit_price, l.subtotal_net, l.total_net, l.subtotal_tax, l.total_tax, l.taxes_by_rate, l.deducted_qty
FROM jsonb_to_recordset(sqlc.arg(lines)::jsonb) AS l(position int, product_id bigint, variant_id bigint, owner_id bigint, title text, variant_title text,
    sku text, image_url text, quantity int, virtual boolean, backorders text, unit_price numeric, subtotal_net numeric, total_net numeric,
    subtotal_tax numeric, total_tax numeric, taxes_by_rate jsonb, deducted_qty int)
ORDER BY l.position
RETURNING id;

-- name: AdminInsertOrderShippingLines :exec
INSERT INTO commerce.order_shipping_lines(order_id, rate_id, method_title, amount, tax, taxes_by_rate, shipments)
SELECT sqlc.arg(order_id), 'manual', l.method_title, l.amount, l.tax, COALESCE(l.taxes_by_rate, '{}'::jsonb), '[]'::jsonb
FROM jsonb_to_recordset(sqlc.arg(lines)::jsonb) AS l(position int, method_title text, amount numeric, tax numeric, taxes_by_rate jsonb)
ORDER BY l.position;

-- name: AdminInsertOrderPlan :exec
INSERT INTO commerce.order_fulfillment_plans(order_id, position, line_id, owner_id, location_id, quantity, backorder)
SELECT sqlc.arg(order_id), p.position, p.line_id, NULLIF(p.owner_id, 0), NULLIF(p.location_id, 0), p.quantity, p.backorder
FROM jsonb_to_recordset(sqlc.arg(plan)::jsonb) AS p(position int, line_id bigint, owner_id bigint, location_id bigint, quantity int, backorder boolean);

-- name: AdminOrderLineWeights :many
-- One unit's weight per named item: the variant's own, else its product's.
SELECT w.product_id::bigint AS product_id, w.variant_id::bigint AS variant_id, COALESCE(COALESCE(v.weight, p.weight)::text, '')::text AS weight
FROM jsonb_to_recordset(sqlc.arg(wanted)::jsonb) AS w(product_id bigint, variant_id bigint)
JOIN commerce.products p ON p.id = w.product_id
LEFT JOIN commerce.product_variants v ON v.product_id = p.id AND v.id = w.variant_id AND w.variant_id > 0;

-- name: AdminSetOrderAnnotations :exec
UPDATE commerce.orders SET archived = sqlc.arg(archived), tags = sqlc.arg(tags),
    updated_at = now(), version = version + 1 WHERE id = sqlc.arg(id);

-- name: AdminUpdateOrderContact :exec
UPDATE commerce.orders SET customer_id = sqlc.narg(customer_id)::bigint,
    billing_address = sqlc.arg(billing)::jsonb, shipping_address = sqlc.arg(shipping)::jsonb,
    updated_at = now(), version = version + 1 WHERE id = sqlc.arg(id);

-- name: AdminStartReturn :exec
INSERT INTO commerce.order_returns (id, order_id, reason, status) VALUES ($1,$2,sqlc.arg(reason)::text,'authorized');

-- name: AdminAddReturnLines :exec
INSERT INTO commerce.order_return_lines (order_id,return_id,fulfillment_id,line_id,authorized_qty)
SELECT r.order_id,r.id,l.fulfillment_id,l.id,l.quantity FROM commerce.order_returns r
CROSS JOIN jsonb_to_recordset(sqlc.arg(lines)::jsonb) l(id bigint,quantity int,fulfillment_id uuid)
WHERE r.id=sqlc.arg(return_id)::uuid;

-- name: AdminReceiveReturn :exec
UPDATE commerce.order_return_lines r SET received_qty = received_qty + l.quantity,
    restocked_qty = restocked_qty + l.restocked, damaged_qty = damaged_qty + l.damaged,
    other_qty=other_qty+l.quantity-l.restocked-l.damaged
FROM jsonb_to_recordset(sqlc.arg(lines)::jsonb) l(id bigint, quantity int, restocked int, damaged int)
WHERE r.return_id = sqlc.arg(return_id)::uuid AND r.line_id = l.id;

-- name: AdminSetReturnState :exec
UPDATE commerce.order_returns SET status = sqlc.arg(status)::text, updated_at = now()
WHERE id = sqlc.arg(id);

-- name: AdminLinkReplacement :exec
WITH linked AS (
    UPDATE commerce.order_returns SET replacement_order_id = sqlc.arg(replacement)::bigint, updated_at = now()
    WHERE id = sqlc.arg(return_id)::uuid
)
UPDATE commerce.orders SET replacement_for_return_id = sqlc.arg(return_id)::uuid WHERE id = sqlc.arg(replacement)::bigint;

-- name: AdminOrderRefundCapture :many
-- Prepare a refund only against the capture for this exact order and
-- payment. Never choose a receipt arbitrarily when the link is ambiguous.
SELECT c.original_lines
FROM commerce.payment_capture_history c
JOIN commerce.orders o ON o.id=c.woo_order_id AND o.checkout_id::text=c.checkout_id
    AND o.provider_reference=c.payment_reference AND o.currency=c.currency
    AND o.price_decimals=c.currency_scale
WHERE o.id=sqlc.arg(order_id)::bigint AND c.original_lines IS NOT NULL
LIMIT 2;

-- name: AdminOrderDisputePayments :many
-- A historical order number alone does not identify the original purchase.
-- Return up to two matches so an ambiguous link can be suppressed.
SELECT c.provider, c.mode, c.payment_reference,
       (NOT jsonb_path_exists(c.disputes, '$.* ? (@ != "cleared" && @ != "lost")'))::boolean AS lost
FROM commerce.payment_capture_history c
JOIN commerce.orders o ON o.id = c.woo_order_id AND o.checkout_id::text = c.checkout_id
     AND (o.provider_reference = c.payment_reference OR o.business_purchase->>'deposit_reference'=c.payment_reference)
WHERE o.id = sqlc.arg(order_id)::bigint AND jsonb_path_exists(c.disputes, '$.* ? (@ != "cleared")')
LIMIT 2;

-- name: AdminPendingRestock :many
-- The order lock serializes staff resolution with automatic reconciliation.
SELECT p.line_id,p.owner_id,p.location_id,p.quantity,
       EXISTS (SELECT FROM commerce.stock_balances b
               WHERE b.owner_id=p.owner_id AND b.location_id=p.location_id) AS balance_exists
FROM commerce.stock_restock_pending p
WHERE p.order_id=sqlc.arg(order_id) AND p.command_id=sqlc.arg(command_id)
ORDER BY p.line_id,p.owner_id,p.location_id;

-- name: AdminResolvePendingRestock :one
-- All counts must match the reviewed command. The caller rolls back any
-- mismatch, including partial balance changes made earlier in this transaction.
WITH pending AS MATERIALIZED (
    SELECT p.* FROM commerce.stock_restock_pending p
    WHERE p.order_id=sqlc.arg(order_id) AND p.command_id=sqlc.arg(command_id)
), released AS (
    UPDATE commerce.order_lines l SET deducted_qty=l.deducted_qty-a.qty
    FROM (SELECT p.line_id,p.owner_id,sum(p.quantity)::integer AS qty
          FROM pending p GROUP BY p.line_id,p.owner_id) a
    WHERE l.order_id=sqlc.arg(order_id) AND l.id=a.line_id AND l.deducted_qty>=a.qty
      AND (l.owner_id=a.owner_id OR (NOT sqlc.arg(post)::boolean AND l.owner_id IS NULL))
    RETURNING l.id
), resolved AS (
    UPDATE commerce.order_refunds r SET restocked=sqlc.arg(post)::boolean
    WHERE r.order_id=sqlc.arg(order_id) AND r.ledger_refund_id=sqlc.arg(command_id) AND NOT coalesce(r.restocked,false)
    RETURNING r.id
), consumed AS (
    DELETE FROM commerce.stock_restock_pending p WHERE p.id IN (SELECT x.id FROM pending x)
    RETURNING p.id
)
SELECT (SELECT count(*) FROM consumed) AS rows_consumed,
       (SELECT count(*) FROM released) AS lines_released,
       (SELECT count(*) FROM resolved) AS refunds_resolved;

-- name: AdminCompanyCashReturn :one
-- Only a previously recorded offline deposit can be returned as cash. All
-- provider money must already agree with projected and posted refunds.
SELECT EXISTS (
 SELECT FROM commerce.orders o JOIN commerce.payment_capture_history c
  ON c.woo_order_id=o.id AND c.checkout_id=o.checkout_id::text AND c.payment_reference=o.provider_reference
 WHERE o.id=sqlc.arg(order_id)::bigint AND o.payment_method='merqa_stripe' AND o.paid_at IS NOT NULL
 AND c.provider='stripe' AND c.quote_revision=2 AND c.currency=o.currency AND c.currency_scale=o.price_decimals
 AND o.business_purchase->>'deposit_received'='true' AND NOT (o.business_purchase ? 'deposit_reference')
 AND o.total_amount=(o.business_purchase->>'deposit_amount')::numeric+(o.business_purchase->>'balance_amount')::numeric
 AND c.captured_minor=(o.business_purchase->>'balance_amount')::numeric*power(10::numeric,o.price_decimals)
 AND c.captured_minor=(SELECT sum(p.amount_minor) FROM commerce.payment_refund_history p
  JOIN commerce.order_refunds r ON r.id=p.woo_refund_id AND r.order_id=o.id AND r.ledger_refund_id IS NOT NULL
  AND r.amount*power(10::numeric,o.price_decimals)=p.amount_minor WHERE p.receipt_id=c.id AND p.state='projected')
 AND o.refunded_total=(SELECT sum(r.amount) FROM commerce.order_refunds r WHERE r.order_id=o.id)
 AND NOT EXISTS(SELECT FROM commerce.payment_capture_history x WHERE x.woo_order_id=o.id AND x.id<>c.id)
)::boolean;
