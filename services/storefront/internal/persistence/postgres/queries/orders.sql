-- Native orders. The order, its lines, charges, fulfilment plan, stock ledger and first event are written by
-- one transaction (see cart.sql for the stock statements); amounts arrive from Go already computed. Ids come
-- from each table's identity column.

-- name: OrderByCheckout :one
-- The order a cart session already became: a repeated submit answers it instead of ordering twice.
SELECT o.id, COALESCE(NULLIF(o.number, ''), o.id::text)::text AS number, COALESCE(o.order_key, '')::text AS order_key, COALESCE(o.order_state, '')::text AS order_state
FROM commerce.orders o WHERE o.checkout_id = sqlc.arg(checkout_id)::uuid
ORDER BY o.id DESC LIMIT 1;

-- name: InsertOrder :one
INSERT INTO commerce.orders(business_purchase,order_key, checkout_marketing_until, checkout_id, customer_id, source, order_state, funds_state, stock_state,
    fulfillment_holds, market_id, locale, currency, price_decimals, shop_currency, shop_price_decimals, shop_total_minor, exchange_rate, prices_include_tax, payment_method, payment_method_title,
    provider_reference, billing_address, shipping_address, pickup_point, subtotal_amount, discount_total, discount_tax, shipping_total,
    shipping_tax, tax_total, total_amount, refunded_total, location_needed, customer_note, paid_at)
VALUES (@business_purchase::jsonb,sqlc.arg(order_key), sqlc.narg(checkout_marketing_until)::timestamptz, sqlc.arg(checkout_id)::uuid, sqlc.narg(customer_id)::bigint, 'storefront',
    sqlc.arg(order_state), sqlc.arg(funds_state), sqlc.arg(stock_state), '{}', sqlc.arg(market_id), sqlc.arg(locale), sqlc.arg(currency),
    sqlc.arg(price_decimals)::smallint, sqlc.arg(shop_currency)::text, sqlc.arg(shop_price_decimals)::smallint, sqlc.arg(shop_total_minor)::bigint, sqlc.arg(exchange_rate), sqlc.arg(prices_include_tax)::boolean, sqlc.arg(payment_method), sqlc.arg(payment_method_title),
    '', sqlc.arg(billing_address)::jsonb, sqlc.arg(shipping_address)::jsonb, sqlc.narg(pickup_point)::jsonb,
    sqlc.arg(subtotal_amount)::numeric, sqlc.arg(discount_total)::numeric, sqlc.arg(discount_tax)::numeric, sqlc.arg(shipping_total)::numeric,
    sqlc.arg(shipping_tax)::numeric, sqlc.arg(tax_total)::numeric, sqlc.arg(total_amount)::numeric, 0, sqlc.arg(location_needed)::boolean,
    sqlc.arg(customer_note), sqlc.narg(paid_at)::timestamptz)
RETURNING id;

-- name: SetOrderNumber :exec
-- The order number shoppers see is the order's own id.
UPDATE commerce.orders SET number = id::text WHERE id = sqlc.arg(id);

-- name: InsertOrderLines :many
-- Lines are numbered in cart order, so the returned ids sorted ascending are the cart's lines in order.
INSERT INTO commerce.order_lines(order_id, product_id, variant_id, owner_id, title, variant_title, sku, image_url, quantity, virtual,
    backorders, unit_price, subtotal_net, total_net, subtotal_tax, total_tax, taxes_by_rate, deducted_qty, customization)
SELECT sqlc.arg(order_id), l.product_id, NULLIF(l.variant_id, 0), NULLIF(l.owner_id, 0), l.title, l.variant_title, l.sku, l.image_url,
       l.quantity, l.virtual, l.backorders, l.unit_price, l.subtotal_net, l.total_net, l.subtotal_tax, l.total_tax, l.taxes_by_rate, l.deducted_qty, l.customization
FROM jsonb_to_recordset(sqlc.arg(lines)::jsonb) AS l(position int, product_id bigint, variant_id bigint, owner_id bigint, title text, variant_title text,
    sku text, image_url text, quantity int, virtual boolean, backorders text, unit_price numeric, subtotal_net numeric, total_net numeric,
    subtotal_tax numeric, total_tax numeric, taxes_by_rate jsonb, deducted_qty int, customization jsonb)
ORDER BY l.position
RETURNING id;

-- name: InsertOrderShippingLines :exec
INSERT INTO commerce.order_shipping_lines(order_id, rate_id, method_title, amount, tax, taxes_by_rate, shipments)
SELECT sqlc.arg(order_id), l.rate_id, l.method_title, l.amount, l.tax, l.taxes_by_rate, l.shipments
FROM jsonb_to_recordset(sqlc.arg(lines)::jsonb) AS l(rate_id text, method_title text, amount numeric, tax numeric, taxes_by_rate jsonb, shipments jsonb);

-- name: InsertOrderDiscounts :exec
INSERT INTO commerce.order_discounts(order_id, rule_id, code, title, discount_amount, discount_tax)
SELECT sqlc.arg(order_id), d.rule_id, d.code, d.title, d.discount_amount, d.discount_tax
FROM jsonb_to_recordset(sqlc.arg(discounts)::jsonb) AS d(position int, rule_id uuid, code text, title text, discount_amount numeric, discount_tax numeric)
ORDER BY d.position;

-- name: InsertOrderFulfillmentPlan :exec
INSERT INTO commerce.order_fulfillment_plans(order_id, position, line_id, owner_id, location_id, quantity, backorder)
SELECT sqlc.arg(order_id), p.position, p.line_id, NULLIF(p.owner_id, 0), NULLIF(p.location_id, 0), p.quantity, p.backorder
FROM jsonb_to_recordset(sqlc.arg(plan)::jsonb) AS p(position int, line_id bigint, owner_id bigint, location_id bigint, quantity int, backorder boolean);

-- name: InsertOrderEvent :exec
-- An order's event log: one note per event key, so a replayed event is recorded once.
INSERT INTO commerce.order_notes(order_id, author_kind, author_name, customer_visible, body, event_key,kind,params)
SELECT sqlc.arg(order_id), 'system', 'Storefront', sqlc.arg(customer_visible)::boolean, sqlc.arg(body)::text, sqlc.arg(event_key)::text,@kind::text,@params::jsonb
WHERE NOT EXISTS (SELECT FROM commerce.order_notes e WHERE e.order_id = sqlc.arg(order_id) AND e.event_key = sqlc.arg(event_key)::text);

-- name: InsertOrderConversion :exec
-- The private context of a consenting purchase, keyed by the UUID of the event that announces it
-- (jobs README "Native Meta Purchase delivery"): 'completed' once that event is published, 'pending' until the order is paid.
INSERT INTO commerce.order_operation_receipts(order_id, intent_key, action, status, response)
VALUES (sqlc.arg(order_id), sqlc.arg(intent_key), 'order.conversion', sqlc.arg(status)::text, sqlc.arg(response)::jsonb);

-- name: NativeOrder :one
-- One order by id, or by its key alone when the id is zero; the caller checks the key, email or customer.
SELECT o.id, coalesce(o.source,'')::text AS source, o.business_purchase, coalesce('dispute'=ANY(o.fulfillment_holds),false)::boolean AS disputed,
       CASE WHEN o.business_purchase ? 'deposit_amount' THEN
         commerce.company_card_part(o.id) IS NOT NULL AND commerce.checkout_public_tenders() @> '[{"provider":"stripe"}]'::jsonb
         ELSE false END::boolean AS company_card_eligible,
       CASE WHEN o.checkout_id IS NOT NULL AND o.funds_state='unpaid' AND o.payment_method IN ('merqa_stripe','merqa_paypal')
         THEN coalesce(commerce.checkout_session_payment(o.checkout_id,'')#>>'{original,funds}' IN ('processing','requires_action','captured')
              AND commerce.checkout_session_payment(o.checkout_id,'')#>>'{original,projection}' IS DISTINCT FROM 'deposit_received',false)
         ELSE false END::boolean AS confirming, COALESCE(NULLIF(o.number, ''), o.id::text)::text AS number, COALESCE(o.order_key, '')::text AS order_key, o.checkout_id,
       o.guest_checkout, COALESCE(o.customer_id, 0)::bigint AS customer_id, COALESCE(o.order_state, '')::text AS order_state,
       COALESCE(o.funds_state, '')::text AS funds_state, COALESCE(o.stock_state, '')::text AS stock_state,
       COALESCE(o.market_id, '')::text AS market_id, COALESCE(o.locale, '')::text AS locale, COALESCE(o.currency, '')::text AS currency,
       COALESCE(o.price_decimals, 2)::int AS price_decimals, COALESCE(o.prices_include_tax, false)::boolean AS prices_include_tax,
       COALESCE(o.payment_method, '')::text AS payment_method, COALESCE(o.payment_method_title, '')::text AS payment_method_title,
       COALESCE(o.provider_reference, '')::text AS provider_reference,
       COALESCE(o.billing_address, '{}'::jsonb)::jsonb AS billing_address, COALESCE(o.shipping_address, '{}'::jsonb)::jsonb AS shipping_address,
       o.pickup_point, COALESCE(o.subtotal_amount, 0)::text AS subtotal_amount, COALESCE(o.discount_total, 0)::text AS discount_total,
       COALESCE(o.discount_tax, 0)::text AS discount_tax, COALESCE(o.shipping_total, 0)::text AS shipping_total,
       COALESCE(o.shipping_tax, 0)::text AS shipping_tax, COALESCE(o.tax_total, 0)::text AS tax_total,
       COALESCE(o.total_amount, 0)::text AS total_amount, COALESCE(o.refunded_total, 0)::text AS refunded_total,
       COALESCE(o.customer_note, '')::text AS customer_note, o.version, o.paid_at, o.cancelled_at, o.created_at
FROM commerce.orders o
WHERE ((sqlc.arg(id)::bigint > 0 AND o.id = sqlc.arg(id)::bigint) OR (sqlc.arg(id)::bigint = 0 AND sqlc.arg(order_key)::text <> '' AND o.order_key = sqlc.arg(order_key)::text))
ORDER BY o.id LIMIT 1;

-- name: NativeOrderLines :many
-- Buyer summaries never read the original artwork payload.
SELECT COALESCE((SELECT jsonb_agg(jsonb_build_object('key', field->>'key', 'label', field->>'label', 'value', field->>'value') ORDER BY position)
                 FROM jsonb_array_elements(l.customization) WITH ORDINALITY AS fields(field, position)), '[]'::jsonb)::jsonb AS customization,
       coalesce((SELECT d.acknowledgement FROM commerce.digital_delivery d WHERE d.product_id=l.product_id AND d.variant_id=coalesce(l.variant_id,0)),'')::text AS notice,
       coalesce(l.virtual,false)::boolean AS virtual,EXISTS(SELECT FROM commerce.download_grants g WHERE g.line_id=l.id) AS digital,l.order_id, l.id, COALESCE(l.product_id, 0)::bigint AS product_id, COALESCE(l.variant_id, 0)::bigint AS variant_id,
       COALESCE(l.owner_id, 0)::bigint AS owner_id, COALESCE(l.title, '')::text AS title, COALESCE(l.variant_title, '')::text AS variant_title,
       COALESCE(l.sku, '')::text AS sku, COALESCE(l.image_url, '')::text AS image_url, COALESCE(l.quantity, 0)::int AS quantity,
       COALESCE(l.subtotal_net, 0)::text AS subtotal_net, COALESCE(l.total_net, 0)::text AS total_net,
       COALESCE(l.subtotal_tax, 0)::text AS subtotal_tax, COALESCE(l.total_tax, 0)::text AS total_tax,
       COALESCE(l.refunded_qty, 0)::int AS refunded_qty, COALESCE(l.deducted_qty, 0)::int AS deducted_qty
FROM commerce.order_line_sales l
WHERE l.order_id = ANY(sqlc.arg(order_ids)::bigint[])
ORDER BY l.order_id, l.id;

-- name: NativeOrderShippingLines :many
SELECT s.order_id, s.id, COALESCE(s.rate_id, '')::text AS rate_id, COALESCE(s.method_title, '')::text AS method_title,
       COALESCE(s.amount, 0)::text AS amount, COALESCE(s.tax, 0)::text AS tax
FROM commerce.order_shipping_lines s
WHERE s.order_id = sqlc.arg(order_id)
ORDER BY s.id;

-- name: NativeOrderDiscounts :many
SELECT d.id, COALESCE(d.code, '')::text AS code, COALESCE(d.title, '')::text AS title,
       COALESCE(d.discount_amount, 0)::text AS discount_amount, COALESCE(d.discount_tax, 0)::text AS discount_tax
FROM commerce.order_discounts d
WHERE d.order_id = sqlc.arg(order_id)
ORDER BY d.id;

-- name: NativeOrderEvents :many
SELECT n.id, COALESCE(n.body, '')::text AS body, COALESCE(n.event_key, '')::text AS event_key, COALESCE(n.kind, '')::text AS kind,
       COALESCE(n.params, '{}'::jsonb)::jsonb AS params, COALESCE(n.author_kind, '')::text AS author_kind, n.created_at
FROM commerce.order_notes n
WHERE n.order_id = sqlc.arg(order_id) AND COALESCE(n.customer_visible, false)
ORDER BY n.created_at, n.id LIMIT 100;

-- name: NativeOrderFulfillments :many
SELECT f.id, COALESCE(f.status, '')::text AS status, COALESCE(f.tracking_company, '')::text AS tracking_company,
       COALESCE(f.tracking_number, '')::text AS tracking_number, COALESCE(f.tracking_url, '')::text AS tracking_url,
       commerce.shipment_items(f.id)::jsonb AS items, f.created_at
FROM commerce.order_fulfillments f
WHERE f.order_id = sqlc.arg(order_id) AND f.status IS DISTINCT FROM 'reversed'
ORDER BY f.created_at, f.id LIMIT 100;

-- name: NativeOrderRefunds :many
SELECT r.id, COALESCE(r.amount, 0)::text AS amount, COALESCE(r.reason, '')::text AS reason, coalesce((SELECT jsonb_agg(jsonb_build_object('line_id',a.line_id,'quantity',a.quantity) ORDER BY a.line_id)
 FROM commerce.order_refund_allocations a WHERE a.refund_id=r.id AND a.line_id IS NOT NULL AND a.quantity>0),'[]')::jsonb AS lines, r.created_at
FROM commerce.order_refunds r
WHERE r.order_id = sqlc.arg(order_id)
ORDER BY r.created_at, r.id LIMIT 100;

-- name: OrderFulfillmentPlan :many
SELECT p.position, p.line_id, COALESCE(p.owner_id, 0)::bigint AS owner_id, COALESCE(p.location_id, 0)::bigint AS location_id,
       COALESCE(p.quantity, 0)::int AS quantity, COALESCE(p.backorder, false)::boolean AS backorder
FROM commerce.order_fulfillment_plans p
WHERE p.order_id = sqlc.arg(order_id)
ORDER BY p.position;

-- name: LockOrder :one
SELECT o.id, COALESCE(o.order_state, '')::text AS order_state, COALESCE(o.funds_state, '')::text AS funds_state,
       COALESCE(o.stock_state, '')::text AS stock_state, COALESCE(o.customer_id, 0)::bigint AS customer_id, o.version
FROM commerce.orders o WHERE o.id = sqlc.arg(id)
FOR UPDATE;

-- name: CancelOrder :execrows
-- Only an order that is still unpaid and not yet fulfilled can be cancelled from the storefront.
UPDATE commerce.orders
SET order_state = 'cancelled', stock_state = sqlc.arg(stock_state)::text, cancelled_at = sqlc.arg(at)::timestamptz, updated_at = sqlc.arg(at)::timestamptz, version = version + 1
WHERE id = sqlc.arg(id) AND order_state IN ('pending', 'on-hold', 'processing') AND funds_state = 'unpaid'
  AND business_purchase->>'deposit_received' IS DISTINCT FROM 'true'
  AND NOT (business_purchase ? 'deposit_amount' AND payment_method='merqa_stripe');

-- name: ReleaseOrderLines :exec
UPDATE commerce.order_lines SET deducted_qty = 0
WHERE order_id = sqlc.arg(order_id);

-- name: StartCompanyCardPayment :one
UPDATE commerce.orders o SET checkout_id=coalesce(o.checkout_id,gen_random_uuid()),
 payment_method='merqa_stripe',payment_method_title= @title::text,updated_at=now(),version=o.version+1
WHERE o.id= @order_id AND o.version= @expected_version AND commerce.company_card_part(o.id)= @payment_part::text
  AND coalesce(o.payment_method,'') IN ('','manual','company_terms')
RETURNING o.checkout_id::uuid AS checkout;

-- name: StartOrderCardPayment :one
-- A manual order has no cart. Give it a single stable checkout identity
-- under the same order lock that excludes offline payment and cancellation.
UPDATE commerce.orders o SET checkout_id=coalesce(checkout_id,gen_random_uuid()),
 payment_method='merqa_stripe',payment_method_title= @title::text,
 updated_at=now(),version=version+1
WHERE o.id= @order_id AND o.version= @expected_version AND o.source='admin'
 AND o.order_state='pending' AND o.funds_state='unpaid' AND o.paid_at IS NULL
 AND o.cancelled_at IS NULL AND o.total_amount>0 AND coalesce(o.payment_method,'')=''
 AND coalesce(o.provider_reference,'')='' AND coalesce(cardinality(o.fulfillment_holds),0)=0
 AND NOT (o.business_purchase ? 'deposit_amount')
 AND NOT EXISTS (SELECT FROM commerce.purchase_cycles pc WHERE pc.order_id=o.id)
RETURNING o.checkout_id::uuid AS checkout;

-- name: SetOrderPaymentMethod :execrows
-- Paying an unpaid order again with another offline method.
UPDATE commerce.orders
SET payment_method = sqlc.arg(payment_method), payment_method_title = sqlc.arg(payment_method_title), order_state = sqlc.arg(order_state),
    updated_at = sqlc.arg(at)::timestamptz, version = version + 1
WHERE id = sqlc.arg(id) AND funds_state = 'unpaid' AND order_state IN ('pending', 'on-hold', 'failed')
  AND coalesce(payment_method,'') NOT IN ('merqa_stripe','merqa_paypal')
  AND NOT (business_purchase ? 'deposit_amount')
  AND NOT EXISTS (SELECT FROM commerce.purchase_cycles pc WHERE pc.order_id=commerce.orders.id);

-- name: AccountOrders :many
-- Location admins may see colleagues' orders, but never their payment links.
SELECT o.id,o.business_purchase,coalesce('dispute'=ANY(o.fulfillment_holds),false)::boolean AS disputed,
       CASE WHEN o.business_purchase ? 'deposit_amount' THEN
         commerce.company_card_part(o.id) IS NOT NULL AND commerce.checkout_public_tenders() @> '[{"provider":"stripe"}]'::jsonb
         ELSE false END::boolean AS company_card_eligible,
       CASE WHEN o.checkout_id IS NOT NULL AND o.funds_state='unpaid' AND o.payment_method IN ('merqa_stripe','merqa_paypal')
         THEN coalesce(commerce.checkout_session_payment(o.checkout_id,'')#>>'{original,funds}' IN ('processing','requires_action','captured')
              AND commerce.checkout_session_payment(o.checkout_id,'')#>>'{original,projection}' IS DISTINCT FROM 'deposit_received',false)
         ELSE false END::boolean AS confirming, (o.paid_at IS NOT NULL)::boolean AS settled,
       (o.business_purchase ? 'deposit_amount')::boolean AS has_deposit,
       coalesce(o.customer_id=sqlc.arg(customer_id)::bigint,false)::boolean AS owned, COALESCE(NULLIF(o.number, ''), o.id::text)::text AS number, COALESCE(o.order_key, '')::text AS order_key, COALESCE(o.order_state, '')::text AS order_state,
       COALESCE(o.funds_state, '')::text AS funds_state, COALESCE(o.currency, '')::text AS currency, COALESCE(o.price_decimals, 2)::int AS price_decimals,
       COALESCE(o.total_amount, 0)::text AS total_amount, o.created_at,
       (SELECT COALESCE(sum(l.quantity), 0) FROM commerce.order_lines l WHERE l.order_id = o.id)::int AS item_count,
       EXISTS (SELECT FROM commerce.order_fulfillments f WHERE f.order_id = o.id AND f.status IS DISTINCT FROM 'reversed')::boolean AS shipped,
       count(*) OVER () AS total
FROM commerce.orders o
WHERE o.customer_id = sqlc.arg(customer_id)::bigint OR EXISTS(
 SELECT FROM commerce.company_records l WHERE o.business_purchase->>'location_id'=l.id::text
 AND l.purchasing->'buyers'->>CAST(sqlc.arg(customer_id)::bigint AS text)='admin')
ORDER BY o.created_at DESC, o.id DESC
LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(start_at)::int;

-- name: CustomerHasOrder :one
-- Whether this customer or email already placed an order that still stands (first-order promotions).
SELECT EXISTS (
    SELECT FROM commerce.orders o
    WHERE o.order_state <> 'cancelled'
      AND ((sqlc.arg(customer_id)::bigint > 0 AND o.customer_id = sqlc.arg(customer_id)::bigint)
        OR (sqlc.arg(email)::text <> '' AND lower(o.billing_address->>'email') = lower(sqlc.arg(email)::text)))
)::boolean AS ordered;

-- name: VerifiedPurchaseQuantities :many
-- Units of each product on this email's paid or completed orders (the review composer's purchase check).
SELECT l.product_id, sum(l.quantity)::bigint AS quantity
FROM commerce.orders o JOIN commerce.order_lines l ON l.order_id = o.id
WHERE o.id = ANY(sqlc.arg(order_ids)::bigint[])
  AND lower(o.billing_address->>'email') = ANY(sqlc.arg(emails)::text[]) AND o.order_state IN ('processing', 'completed')
  AND l.product_id IS NOT NULL
GROUP BY l.product_id ORDER BY l.product_id;

-- name: StorePaymentMethods :one
-- The payment methods the store settles itself: Settings › Payments ("<method>.<field>" values, written by
-- Admin), then the retired gateway scan, which only seeded stores still carry.
SELECT COALESCE((SELECT t.checkout_settings -> 'payments' FROM commerce.store_settings t), '{}'::jsonb)::jsonb AS settings,
       (SELECT sample_payment FROM stores) AS sample_payment,
       COALESCE((SELECT g.gateways FROM store_gateways g), '[]'::jsonb)::jsonb AS gateways;

-- name: OrderConfirmationSent :one
SELECT EXISTS(SELECT FROM notification_deliveries WHERE order_id=$1 AND template='customer_processing_order' AND accepted_at IS NOT NULL AND NOT test);

-- name: BuyerLocations :many
SELECT l.id,c.name AS company,l.name AS location,l.purchasing,l.revision,l.billing_address FROM commerce.company_records l
 JOIN commerce.company_records c ON c.id=l.parent_id
 WHERE l.purchasing->'buyers'->>sqlc.arg(buyer)::text IN ('ordering','admin') ORDER BY c.name,l.name,l.id;

-- name: CanReviewCompanyOrder :one
SELECT EXISTS(SELECT FROM commerce.company_records l JOIN commerce.orders o ON o.business_purchase->>'location_id'=l.id::text
 WHERE o.id= @order_id AND l.purchasing->'buyers'->>sqlc.arg(buyer)::text='admin')::boolean;

-- name: CheckPurchaseLocation :one
SELECT commerce.check_purchase_location((sqlc.arg(location_id)::text)::bigint,sqlc.arg(buyer)::bigint,(sqlc.arg(expected)::text)::bigint)::boolean AS authorized;
