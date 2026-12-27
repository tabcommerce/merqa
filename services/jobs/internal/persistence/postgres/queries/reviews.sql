-- name: GetReviewSettings :one
SELECT * FROM review_settings;

-- name: ReviewDeliveryStates :many
SELECT operation_id,state FROM review_deliveries WHERE operation_id=ANY(sqlc.arg(operation_ids)::text[]);

-- name: ReviewStoreHost :one
SELECT COALESCE((SELECT host FROM domains WHERE is_primary),'')::text AS host,
 edge_paused,billing_paused FROM stores WHERE singleton;

-- name: SetReviewScanPage :exec
UPDATE review_settings SET scan_page=$1;

-- name: ExpireReviewRetries :exec
-- Stop automatic recovery after seven days without an authoritative result.
UPDATE review_deliveries SET state='unknown',updated_at=sqlc.arg(now_at)::timestamptz
WHERE state='retry' AND updated_at<sqlc.arg(now_at)::timestamptz-interval '7 days';

-- name: ReviewDeliveryReceipts :many
SELECT operation_id,state,updated_at FROM review_deliveries WHERE operation_id=ANY(sqlc.arg(operation_ids)::text[]);

-- name: NativeInvitationOrders :many
WITH candidates AS (
 SELECT o.id,coalesce(o.number,'') AS number,coalesce(o.customer_id,0)::bigint AS customer,
 lower(trim(o.billing_address->>'email')) AS email,coalesce(o.billing_address->>'first_name','') AS name,
 extract(epoch FROM o.completed_at)::bigint AS completed,
 encode(sha256(convert_to(o.id::text || chr(10) || lower(trim(o.billing_address->>'email')) || chr(10) || o.order_key,'UTF8')),'hex') AS binding
 FROM commerce.orders o WHERE o.completed_at BETWEEN to_timestamp(sqlc.arg(after_time)::bigint) AND to_timestamp(sqlc.arg(before_time)::bigint)
 AND coalesce(o.order_key,'')<>'' AND coalesce(trim(o.billing_address->>'email'),'')<>'' AND o.cancelled_at IS NULL
 ORDER BY o.completed_at,o.id LIMIT 50 OFFSET sqlc.arg(skip_rows)::bigint
)
SELECT c.id,c.number::text AS number,c.customer,c.email::text AS email,c.name::text AS name,c.completed,c.binding::text AS binding,
 coalesce((SELECT jsonb_agg(jsonb_build_object('product_id',p.id,'name',l.title,'quantity',greatest(0,l.quantity-coalesce(l.refunded_qty,0)),
 'published',p.status='active' AND p.online_store,'reviews_allowed',true,'review',(SELECT jsonb_build_object('id',r.id)
 FROM commerce.review_records r WHERE r.source_id=(SELECT store_id FROM public.store_identity) AND r.product_id=p.id AND r.parent_id IS NULL
 AND r.purchase_binding IN (c.binding,'order:' || c.id::text) AND r.draft_expires_at IS NULL LIMIT 1)) ORDER BY l.id)
 FROM commerce.order_line_sales l JOIN commerce.products p ON p.id=l.product_id
 WHERE l.order_id=c.id),'[]')::jsonb AS items
FROM candidates c ORDER BY c.completed,c.id;

-- name: ClaimInvitationMail :many
INSERT INTO review_deliveries(operation_id,state,order_id,customer)
SELECT v.operation,CASE WHEN EXISTS(
 SELECT FROM oneclick_unsubscribes u WHERE u.kind='reviews'
 AND u.token_hash = decode(v.hash,'hex') AND u.state IN ('pending','failed','done')
) THEN 'suppressed' ELSE 'unknown' END,v.order_id,v.customer
FROM (SELECT unnest(@operations::text[]) AS operation,unnest(@hashes::text[]) AS hash,unnest(@order_ids::bigint[]) AS order_id,unnest(@customers::text[]) AS customer) v
ON CONFLICT(operation_id) DO UPDATE SET state=excluded.state WHERE review_deliveries.state='retry'
RETURNING operation_id,state;

-- name: FinishInvitationMail :exec
UPDATE review_deliveries r SET state=v.state,updated_at=CASE WHEN v.state='retry' THEN r.updated_at ELSE now() END
FROM (SELECT unnest(@operations::text[]) AS operation,unnest(@states::text[]) AS state) v
WHERE r.operation_id=v.operation AND r.state='unknown';
