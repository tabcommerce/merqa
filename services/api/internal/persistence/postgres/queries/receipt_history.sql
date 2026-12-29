-- name: ListReceiptCaptures :many
SELECT c.id, c.source, c.checkout_id, c.provider, c.mode, c.currency, c.currency_scale, c.captured_minor, c.recorded_at, c.woo_order_id
FROM commerce.payment_capture_history c
WHERE (@woo_order_id::bigint = 0 OR c.woo_order_id = @woo_order_id::bigint)
  AND (@after_id::text = '' OR c.id > nullif(@after_id::text, '')::uuid)
ORDER BY c.id LIMIT @page_size::integer;

-- name: GetReceiptCapture :one
SELECT c.id, c.source, c.checkout_id, c.provider, c.mode, c.payment_reference, c.provider_order,
       c.currency, c.currency_scale, c.captured_minor, c.recorded_at, c.woo_order_id,
       (SELECT jsonb_object_agg(a.key, a.value ||
           CASE WHEN l.id IS NOT NULL THEN jsonb_build_object('name', coalesce(l.title,''), 'kind', 'product')
                WHEN s.id IS NOT NULL THEN jsonb_build_object('name', coalesce(s.method_title,''), 'kind', 'shipping')
                ELSE '{}'::jsonb END)
        FROM jsonb_each(c.original_lines) a
        LEFT JOIN commerce.orders o ON o.id=c.woo_order_id AND o.checkout_id::text=c.checkout_id
        LEFT JOIN commerce.order_lines l ON l.order_id=o.id AND l.id::text=a.key
        LEFT JOIN commerce.order_shipping_lines s ON s.order_id=o.id AND ('shipping:'||s.id::text)=a.key)::jsonb AS original_lines, c.disputes,
       totals.refunded, totals.unprojected, totals.pending,
       coalesce(g.state, 'unavailable')::text AS original_grant
FROM commerce.payment_capture_history c
LEFT JOIN commerce.payment_grant_status g
  ON (g.provider, g.mode, g.generation, g.source, g.merchant) = (c.provider, c.mode, c.connection_generation, c.source, c.merchant)
CROSS JOIN LATERAL (
    SELECT coalesce(sum(r.amount_minor) FILTER (WHERE r.state IN ('confirmed','projected')), 0)::bigint AS refunded,
           coalesce(sum(r.amount_minor) FILTER (WHERE r.state = 'confirmed'), 0)::bigint AS unprojected,
           coalesce(sum(r.amount_minor) FILTER (WHERE r.state = 'pending'), 0)::bigint AS pending
    FROM commerce.payment_refund_history r
    WHERE r.receipt_id = c.id
) totals
WHERE c.id = @receipt_id::uuid;

-- name: ListReceiptRefunds :many
SELECT r.id, r.actor_id, r.amount_minor, r.lines, r.kind, r.state, r.refund_reference, r.woo_refund_id, r.created_at,
       coalesce(rv.review_state,'')::text AS review_state
FROM commerce.payment_refund_history r LEFT JOIN commerce.refund_review rv ON rv.id=r.id
WHERE r.receipt_id = @receipt_id::uuid AND r.id > @after_id::text
ORDER BY r.id LIMIT @page_size::integer;

-- name: GetReceiptComparison :one
-- The capture beside the store's own order it paid for: the order is matched as Jobs projects refunds onto
-- it (checkout and payment reference), and its amounts are read in the capture's minor units.
SELECT c.checkout_id, c.woo_order_id, c.captured_minor, c.currency,
       (o.id IS NOT NULL)::boolean AS order_found,
       coalesce(o.checkout_id::text = c.checkout_id AND (o.provider_reference IS NOT DISTINCT FROM c.payment_reference
         OR o.business_purchase->>'deposit_reference'=c.payment_reference), false)::boolean AS same_purchase,
       coalesce(o.currency = c.currency, false)::boolean AS same_currency,
       coalesce(o.version, 0)::bigint AS order_version,
       coalesce(o.fulfillment_holds, '{}')::text[] AS holds,
       -- exact is false when an amount is not a whole number of minor units, or would not fit.
       (m.received = trunc(m.received) AND m.refunded = trunc(m.refunded) AND abs(m.received) < 1e17 AND abs(m.refunded) < 1e17)::boolean AS exact,
       CASE WHEN abs(m.received) < 1e17 THEN trunc(m.received) ELSE 0 END::bigint AS received_minor,
       CASE WHEN abs(m.refunded) < 1e17 THEN trunc(m.refunded) ELSE 0 END::bigint AS refunded_minor,
       totals.projected, totals.in_flight
FROM commerce.payment_capture_history c
LEFT JOIN commerce.orders o ON o.id = c.woo_order_id
CROSS JOIN LATERAL (
    SELECT CASE WHEN o.business_purchase ? 'deposit_amount' THEN
              CASE WHEN (o.business_purchase->>'deposit_amount')::numeric+(o.business_purchase->>'balance_amount')::numeric=o.total_amount
                      AND c.currency_scale=o.price_decimals AND o.business_purchase->>'deposit_received'='true'
                   THEN CASE WHEN o.business_purchase->>'deposit_reference'=c.payment_reference
                             THEN (o.business_purchase->>'deposit_amount')::numeric
                             WHEN o.paid_at IS NOT NULL THEN (o.business_purchase->>'balance_amount')::numeric ELSE 0 END
                   ELSE 0 END
                ELSE coalesce(o.total_amount,0) END * power(10::numeric, coalesce(o.price_decimals, 0)) AS received,
           CASE WHEN o.business_purchase ? 'deposit_amount' THEN
              (SELECT CASE WHEN coalesce(sum(f.amount),0)=coalesce(o.refunded_total,0)
                THEN coalesce(sum(f.amount) FILTER (WHERE EXISTS(
                 SELECT FROM commerce.payment_refund_history pr WHERE pr.receipt_id=c.id AND pr.woo_refund_id=f.id)),0)
                ELSE -1 END FROM commerce.order_refunds f WHERE f.order_id=o.id)
                ELSE coalesce(o.refunded_total,0) END * power(10::numeric, coalesce(o.price_decimals, 0)) AS refunded
) m
CROSS JOIN LATERAL (
    SELECT coalesce(sum(r.amount_minor) FILTER (WHERE r.state='projected'),0)::bigint AS projected,
           coalesce(bool_or(r.state IN ('pending','confirmed')),false)::boolean AS in_flight
    FROM commerce.payment_refund_history r WHERE r.receipt_id=c.id
) totals
WHERE c.id = @receipt_id::uuid;

-- name: ReadCheckoutReviewContext :one
SELECT attempt_version,order_version,woo_hold_reasons,stock,projection FROM commerce.checkout_review_context
WHERE receipt_id = @receipt_id::uuid AND projection<>'deposit_received';

-- name: ListPaymentAccounts :many
SELECT provider, mode, generation::text AS generation, source, merchant AS account, state::text AS state, checkout_selection
FROM commerce.payment_grant_status
WHERE provider IN ('stripe','paypal') AND state <> 'unavailable'
ORDER BY provider, mode, generation;
