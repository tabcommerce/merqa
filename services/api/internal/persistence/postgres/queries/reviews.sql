-- name: CreateReviewSettings :exec
INSERT INTO review_settings(admin_key,storefront_key) VALUES($1,$2) ON CONFLICT DO NOTHING;

-- name: GetReviewSettings :one
SELECT * FROM review_settings;

-- name: UpdateReviewSettings :one
UPDATE review_settings SET enabled=$1,delay_days=$2,reminder_days=$4,version=version+1,
 enabled_at=CASE WHEN $1 AND NOT enabled THEN now() ELSE enabled_at END
WHERE version=$3 RETURNING *;

-- name: ListReviewDeliveries :many
SELECT operation_id,state,updated_at,order_id,customer FROM review_deliveries WHERE state IN ('failed','unknown') ORDER BY updated_at DESC LIMIT 100;

-- name: AcknowledgeReviewDelivery :execrows
UPDATE review_deliveries SET state='acknowledged',updated_at=now() WHERE operation_id=$1 AND state IN ('failed','unknown');

-- name: ReviewDeliveryReceipts :many
SELECT operation_id,state,updated_at FROM review_deliveries WHERE operation_id=ANY(sqlc.arg(operation_ids)::text[]);

-- name: ClaimReviewInvitationMail :one
-- The claim Jobs makes for an automatic invitation (its ClaimInvitationMail), for the one operation a merchant
-- sends by hand: unknown until the provider answered, so a send that dies midway is never repeated, or
-- suppressed when the buyer unsubscribed from this purchase's review emails. An operation that already has a
-- final receipt, or that another send holds, claims nothing.
INSERT INTO review_deliveries(operation_id,state,order_id,customer)
SELECT sqlc.arg(operation_id)::text,CASE WHEN EXISTS(
 SELECT FROM oneclick_unsubscribes u WHERE u.kind='reviews'
 AND u.token_hash=sqlc.arg(unsubscribe_hash)::bytea AND u.state IN ('pending','failed','done')
) THEN 'suppressed' ELSE 'unknown' END,sqlc.arg(order_id)::bigint,sqlc.arg(customer)::text
ON CONFLICT(operation_id) DO UPDATE SET state=excluded.state WHERE review_deliveries.state='retry'
RETURNING state;

-- name: FinishReviewInvitationMail :exec
-- The provider's answer for a claimed operation; retry leaves it to the next send, which continues it.
UPDATE review_deliveries SET state=sqlc.arg(state),updated_at=CASE WHEN sqlc.arg(state)::text='retry' THEN updated_at ELSE now() END
WHERE operation_id=sqlc.arg(operation_id) AND state='unknown';

-- name: ReviewInvitationOptOuts :many
-- Which of these purchases' unsubscribe tokens a buyer has used (notifications.md "One-click unsubscribe").
SELECT u.token_hash FROM oneclick_unsubscribes u
WHERE u.kind='reviews' AND u.token_hash=ANY(sqlc.arg(token_hashes)::bytea[])
  AND u.state IN ('pending','failed','done');

-- name: ReviewInvitationHost :one
SELECT COALESCE((SELECT host FROM domains WHERE is_primary),'')::text AS host,
 edge_paused,billing_paused FROM stores WHERE singleton;
