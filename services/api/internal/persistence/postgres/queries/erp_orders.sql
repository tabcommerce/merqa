-- name: ERPOrderTotal :one
SELECT count(*) FROM commerce.orders
WHERE updated_at > @modified_after::timestamptz
  AND order_state IS DISTINCT FROM 'checkout-draft'
  AND (@status::text = '' OR order_state = @status);

-- name: ERPOrderPage :many
SELECT id, updated_at FROM commerce.orders
WHERE updated_at > @modified_after::timestamptz
  AND order_state IS DISTINCT FROM 'checkout-draft'
  AND (@status::text = '' OR order_state = @status)
  AND (updated_at,id) < (@cursor_time::timestamptz,@cursor_id::bigint)
ORDER BY updated_at DESC,id DESC
LIMIT @size::int OFFSET @start_at::int;

-- name: ERPFillTracking :execrows
UPDATE commerce.order_fulfillments
SET tracking_number = @number::text,
    tracking_company = coalesce(nullif(tracking_company,''),@carrier::text),
    tracking_url = coalesce(nullif(tracking_url,''),@link::text),
    updated_at = @at::timestamptz
WHERE order_id = @order_id AND id = @id AND status IS DISTINCT FROM 'reversed' AND coalesce(tracking_number,'') = '';

-- name: ERPWindowFence :many
-- statement_timestamp precedes enumeration. Include transactions without an
-- assigned xid: their first write can still use their earlier now().
SELECT statement_timestamp()::timestamptz AS observed,
       coalesce(a.xact_start - interval '1 microsecond',statement_timestamp())::timestamptz AS ceiling,
       CASE WHEN a.xact_start IS NULL THEN coalesce(l.virtualxid,'') ELSE '' END::text AS hidden
FROM (SELECT 1) anchor LEFT JOIN (
    pg_catalog.pg_locks l JOIN pg_catalog.pg_stat_activity a ON a.pid=l.pid
      AND a.datname=current_database() AND a.pid<>pg_backend_pid()
      -- Autovacuum (including autoanalyze) has no login. For a client,
      -- usesysid is the login, not necessarily its current SET ROLE.
      AND a.usesysid IS NOT NULL
      AND (
          NOT EXISTS (SELECT FROM pg_catalog.pg_roles u WHERE u.oid=a.usesysid)
          OR EXISTS (
              SELECT FROM pg_catalog.pg_roles r
              WHERE pg_has_role(a.usesysid,r.oid,'SET')
                AND (has_any_column_privilege(r.oid,'commerce.orders','INSERT,UPDATE')
                     OR has_table_privilege(r.oid,'commerce.orders','DELETE,TRUNCATE')
                     -- This SECURITY DEFINER function can attach guest orders.
                     OR has_function_privilege(r.oid,'commerce.register_storefront_customer(text)','EXECUTE'))
          )
      )
) ON l.locktype='virtualxid' AND l.granted AND l.mode='ExclusiveLock';

-- name: ERPWindowRecheck :many
-- The activity snapshot and the lock snapshot are not simultaneous.
-- A transaction starting between them may now have a visible start.
SELECT coalesce(a.xact_start - interval '1 microsecond',statement_timestamp())::timestamptz AS ceiling,
       (a.xact_start IS NULL)::boolean AS hidden
FROM pg_catalog.pg_locks l
LEFT JOIN pg_catalog.pg_stat_activity a ON a.pid=l.pid
WHERE l.locktype='virtualxid' AND l.granted AND l.mode='ExclusiveLock'
  AND l.virtualxid=ANY(@pending::text[]);

-- name: ERPIncrementalOrders :many
SELECT o.id, coalesce(o.number,o.id::text)::text AS number, coalesce(o.order_state,'')::text AS order_state,
       coalesce(o.currency,'')::text AS currency, coalesce(o.price_decimals,2)::int AS price_decimals,
       coalesce(o.total_amount,0)::text AS total_amount, coalesce(o.billing_address,'{}')::jsonb AS billing_address,
       o.created_at, o.updated_at,
       (SELECT coalesce(sum(l.quantity),0)::int FROM commerce.order_lines l WHERE l.order_id=o.id)::int AS item_count
FROM commerce.orders o
WHERE (o.updated_at,o.id) > (@since::timestamptz,@last_id::bigint)
  AND o.updated_at <= @ceiling::timestamptz
ORDER BY o.updated_at,o.id
LIMIT @page_size::int;

-- name: ERPPostedRefunds :many
-- A null child distinguishes an empty page from a missing order.
SELECT coalesce(o.currency,'')::text AS currency, coalesce(o.price_decimals,2)::int AS decimals,
       coalesce(r.id,0)::bigint AS refund_id, coalesce(r.amount,0)::text AS amount,
       coalesce((SELECT jsonb_agg(jsonb_build_object('line_id',coalesce(a.line_id,a.shipping_id),
          'shipping',a.shipping_id IS NOT NULL,'quantity',a.quantity,'net',a.net::text,'tax',a.tax::text)
          ORDER BY a.line_id,a.shipping_id) FROM commerce.order_refund_allocations a WHERE a.refund_id=r.id),'[]')::jsonb AS lines,
       coalesce(r.created_at,o.created_at)::timestamptz AS posted
FROM commerce.orders o
LEFT JOIN LATERAL (
    SELECT f.id,f.amount,f.created_at
    FROM commerce.order_refunds f WHERE f.order_id = o.id AND f.id > @last_id::bigint
    ORDER BY f.id LIMIT @page_size::int
) r ON true
WHERE o.id = @order_id::bigint AND o.order_state IS DISTINCT FROM 'checkout-draft'
ORDER BY r.id;
