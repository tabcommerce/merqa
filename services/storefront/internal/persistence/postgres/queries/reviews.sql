-- name: ReviewCapabilityKey :one
SELECT storefront_key FROM review_settings;

-- name: ReviewablePurchases :many
-- A buyer's completed orders with the units of each product on them and the review already written for
-- each: the signed-in customer's own orders, or the one order a review link names.
SELECT o.id, COALESCE(o.number, o.id::text)::text AS number, COALESCE(o.order_key, '')::text AS order_key,
       lower(COALESCE(o.billing_address->>'email', ''))::text AS email,
       trim(COALESCE(o.billing_address->>'first_name', '') || ' ' || COALESCE(o.billing_address->>'last_name', ''))::text AS name,
       COALESCE((SELECT jsonb_agg(jsonb_build_object('product_id', i.product_id, 'name', i.title, 'image', i.image_url, 'quantity', i.quantity,
                    'published', i.published, 'review_id', i.review_id, 'rating', i.rating, 'body', i.body, 'status', i.status, 'version', i.version) ORDER BY i.product_id)
                 FROM (SELECT l.product_id, min(l.title) AS title, min(COALESCE(l.image_url, '')) AS image_url, sum(l.quantity) AS quantity,
                              EXISTS (SELECT FROM commerce.products p WHERE p.id = l.product_id AND p.status = 'active' AND COALESCE(p.online_store, true)) AS published,
                              r.id AS review_id, r.rating, r.body, r.status, r.version
                       FROM commerce.order_lines l
                       LEFT JOIN commerce.review_records r ON r.source_id = (SELECT i.store_id FROM store_identity i) AND r.product_id = l.product_id
                            AND r.purchase_binding = 'order:' || o.id::text
                            AND r.parent_id IS NULL AND r.draft_expires_at IS NULL
                       WHERE l.order_id = o.id AND l.product_id IS NOT NULL
                       GROUP BY l.product_id, r.id, r.rating, r.body, r.status, r.version) i), '[]'::jsonb)::jsonb AS items
FROM commerce.orders o
WHERE o.order_state = 'completed'
  AND ((sqlc.arg(customer_id)::bigint > 0 AND o.customer_id = sqlc.arg(customer_id)::bigint) OR o.id = sqlc.arg(order_id)::bigint)
ORDER BY o.id DESC LIMIT 50;

-- name: SaveBuyerReview :one
-- One review per product of a purchase: writing it again replaces the text and sends it back to moderation.
INSERT INTO commerce.review_records(source_id, product_id, purchase_binding, rating, body, author, author_email, verified, status)
VALUES (sqlc.arg(source_id), sqlc.arg(product_id), sqlc.arg(purchase_binding)::text, sqlc.arg(rating)::smallint, sqlc.arg(body),
        sqlc.arg(author), sqlc.arg(author_email), true, 'unapproved')
ON CONFLICT (source_id, product_id, purchase_binding) DO UPDATE
SET rating = EXCLUDED.rating, body = EXCLUDED.body, status = 'unapproved', version = commerce.review_records.version + 1, draft_expires_at = NULL
RETURNING id, version, status, created_at;
