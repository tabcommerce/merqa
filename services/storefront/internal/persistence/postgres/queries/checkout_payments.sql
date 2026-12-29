-- name: CheckoutPublicTenders :one
-- The payment providers the merchant selected for checkout, with what a page needs to load each.
SELECT commerce.checkout_public_tenders()::jsonb AS tenders;

-- name: CheckoutSessionPayment :one
-- The provider grant a new payment of this cart's order would use, and the cart's latest payment attempt.
SELECT commerce.checkout_session_payment(sqlc.arg(checkout_id)::uuid, sqlc.arg(provider)::text)::jsonb AS payment;

-- name: CheckoutPayable :one
-- The cart's order as a payment provider is asked to charge it: its lines and delivery charges in order.
SELECT o.id, COALESCE(NULLIF(o.number, ''), o.id::text)::text AS number, COALESCE(o.order_key, '')::text AS order_key, COALESCE(o.order_state, '')::text AS order_state,
       (o.business_purchase ? 'deposit_amount')::boolean AS has_deposit, o.business_purchase,
       CASE WHEN o.business_purchase ? 'deposit_amount' THEN coalesce(commerce.company_card_part(o.id),'') ELSE '' END::text AS payment_part,
       COALESCE(o.funds_state, '')::text AS funds_state, COALESCE(o.payment_method, '')::text AS payment_method, COALESCE(o.currency, '')::text AS currency,
       COALESCE(o.price_decimals, 2)::int AS price_decimals, COALESCE(o.total_amount, 0)::text AS total_amount,
       COALESCE(o.billing_address, '{}'::jsonb)::jsonb AS billing_address, statement_timestamp()::timestamptz AS read_at,
       COALESCE((SELECT jsonb_agg(jsonb_build_object('product_id', COALESCE(l.product_id, 0), 'variant_id', COALESCE(l.variant_id, 0), 'quantity', l.quantity,
               'total', l.total_net::text, 'taxes', COALESCE(l.taxes_by_rate, '[]'::jsonb)) ORDER BY l.id)
           FROM commerce.order_lines l WHERE l.order_id = o.id), '[]'::jsonb)::jsonb AS lines,
       COALESCE((SELECT jsonb_agg(jsonb_build_object('rate_id', COALESCE(s.rate_id, ''), 'total', s.amount::text, 'taxes', COALESCE(s.taxes_by_rate, '{}'::jsonb)) ORDER BY s.id)
           FROM commerce.order_shipping_lines s WHERE s.order_id = o.id), '[]'::jsonb)::jsonb AS shipping
FROM commerce.orders o
WHERE o.checkout_id = sqlc.arg(checkout_id)::uuid
ORDER BY o.id DESC LIMIT 1;

-- name: RenewCartCheckout :one
-- A cart that already became an order and was filled again is a new purchase with a checkout of its own.
UPDATE commerce.checkout_cart_commits SET checkout_id = gen_random_uuid()
WHERE source_id = sqlc.arg(source_id) AND session_hash = sqlc.arg(session_hash)
RETURNING checkout_id;
