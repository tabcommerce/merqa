-- name: ReviewInvitationOrders :one
-- product-reviews.md "Invitation status": the store's completed orders since window_start, newest first, or
-- the one order named (whatever its state), each with the products its buyer can review. The binding is the
-- one Jobs sends invitations under (its NativeInvitationOrders), so a send by hand and the automatic one are
-- the same operation. A product counts as reviewed once the buyer's review of it for this order exists: the
-- Storefront saves it under 'order:<id>', a review written through an emailed link under the binding.
WITH wanted AS MATERIALIZED (
    SELECT o.id, o.completed_at FROM commerce.orders o
    WHERE CASE WHEN sqlc.arg(order_id)::bigint > 0 THEN o.id = sqlc.arg(order_id)::bigint
               ELSE o.order_state = 'completed' AND o.completed_at >= sqlc.arg(window_start)::timestamptz END
), page AS (
    SELECT o.id, COALESCE(o.number, '') AS number, COALESCE(o.customer_id, 0) AS customer_id,
           COALESCE(o.order_state, '') AS status, COALESCE(extract(epoch FROM o.completed_at)::bigint, 0) AS completed_at,
           lower(trim(COALESCE(o.billing_address->>'email', ''))) AS email, COALESCE(o.order_key, '') AS order_key,
           trim(COALESCE(o.billing_address->>'first_name', '')) AS first_name,
           trim(COALESCE(o.billing_address->>'last_name', '')) AS last_name
    FROM (SELECT w.id FROM wanted w ORDER BY w.completed_at DESC NULLS LAST, w.id DESC
          LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(skip_rows)::int) k
    JOIN commerce.orders o ON o.id = k.id
), bound AS (
    SELECT p.*, encode(sha256(convert_to(p.id::text || chr(10) || p.email || chr(10) || p.order_key, 'UTF8')), 'hex') AS binding
    FROM page p
)
SELECT (SELECT count(*) FROM wanted)::bigint AS total,
       COALESCE((SELECT jsonb_agg(jsonb_build_object(
           'order_id', b.id, 'number', b.number, 'customer_id', b.customer_id, 'email', b.email,
           'name', CASE WHEN b.first_name <> '' AND b.last_name <> ''
                        THEN b.first_name || ' ' || upper(left(b.last_name, 1)) || '.' ELSE b.first_name END,
           'status', b.status, 'completed_at', b.completed_at, 'binding', b.binding,
           'invitable', b.email <> '' AND b.order_key <> '',
           'items', COALESCE((SELECT jsonb_agg(to_jsonb(i) ORDER BY i.product_id) FROM (
               SELECT l.product_id, COALESCE(min(l.title), '') AS name, COALESCE(min(l.image_url), '') AS image,
                      true AS reviews_allowed,
                      bool_and(g.status = 'active' AND COALESCE(g.online_store, true)) AS published,
                      sum(greatest(0, COALESCE(l.quantity, 0) - COALESCE(l.refunded_qty, 0)))::int AS quantity,
                      (SELECT jsonb_build_object('id', r.id, 'product_id', r.product_id) FROM commerce.review_records r
                       WHERE r.source_id = sqlc.arg(source_id)
                         AND r.product_id = l.product_id AND r.parent_id IS NULL AND r.draft_expires_at IS NULL
                         AND r.purchase_binding IN ('order:' || b.id::text, b.binding)
                       ORDER BY r.id LIMIT 1) AS review
               FROM commerce.order_line_sales l
               JOIN commerce.products g ON g.id = l.product_id
               WHERE l.order_id = b.id
               GROUP BY l.product_id) i), '[]'::jsonb))
           ORDER BY b.completed_at DESC, b.id DESC) FROM bound b), '[]'::jsonb)::jsonb AS items;
