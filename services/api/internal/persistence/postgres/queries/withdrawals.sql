-- name: CountOpenWithdrawals :one
SELECT count(*)::integer FROM commerce.withdrawal_receipts WHERE NOT matched AND handled_at IS NULL;

-- name: UnmatchedWithdrawals :many
SELECT coalesce(o.id,0)::bigint AS linked_order_id, coalesce(o.number,o.id::text,'')::text AS order_number,
 r.id,r.statement,r.received_at,r.handled_at,coalesce(r.handled_by::text,'')::text AS handler,coalesce(CASE WHEN EXISTS (SELECT FROM memberships m WHERE m.user_id=u.id AND m.suspended_at IS NULL) OR EXISTS (SELECT FROM team_members m WHERE m.user_id=u.id AND m.suspended_at IS NULL) THEN u.name END,'')::text AS handler_name
FROM commerce.withdrawal_receipts r LEFT JOIN commerce.orders o ON o.id=r.order_id LEFT JOIN users u ON u.id=r.handled_by
WHERE NOT r.matched AND (r.handled_at IS NOT NULL)= @handled::boolean
ORDER BY r.id DESC LIMIT @page_size::integer OFFSET @page_offset::integer;

-- name: HandleWithdrawal :one
UPDATE commerce.withdrawal_receipts r SET handled_at=coalesce(r.handled_at,now()),handled_by=coalesce(r.handled_by,@actor::uuid),
 order_id=coalesce(r.order_id,nullif(@order_id::bigint,0))
WHERE r.id= @receipt::bigint AND NOT r.matched
AND (@order_id::bigint=0 OR EXISTS (SELECT FROM commerce.orders o WHERE o.id= @order_id AND o.order_state IS DISTINCT FROM 'checkout-draft'))
AND (r.order_id IS NULL OR @order_id=0 OR r.order_id= @order_id)
RETURNING handled_at,handled_by::text AS handler, coalesce(r.order_id,0)::bigint AS linked_order_id,
 coalesce((SELECT coalesce(o.number,o.id::text) FROM commerce.orders o WHERE o.id=r.order_id),'')::text AS order_number;

-- name: OrderWithdrawals :many
SELECT statement,received_at FROM commerce.withdrawal_receipts WHERE order_id=$1 ORDER BY id DESC;
