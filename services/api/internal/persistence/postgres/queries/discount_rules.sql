-- name: GetDiscountRule :one
SELECT sqlc.embed(d), coalesce((SELECT code FROM commerce.discount_codes c WHERE c.discount_id=d.id ORDER BY c.id LIMIT 1),'')::text AS code FROM commerce.discounts d WHERE d.id=$1;

-- name: ListDiscountRules :many
SELECT sqlc.embed(d), coalesce((SELECT code FROM commerce.discount_codes c WHERE c.discount_id=d.id ORDER BY c.id LIMIT 1),'')::text AS code, count(*) OVER() AS total FROM commerce.discounts d
WHERE (sqlc.arg(state)::text='' OR CASE WHEN d.status <> 'active' THEN 'draft' WHEN d.ends_at < date_trunc('second',now()) THEN 'expired'
    WHEN d.starts_at > now() THEN 'scheduled' ELSE 'active' END=sqlc.arg(state))
 AND (strpos(lower(d.title),lower(sqlc.arg(search)::text))>0 OR EXISTS (SELECT 1 FROM commerce.discount_codes c WHERE c.discount_id=d.id AND strpos(c.normalized_code,lower(sqlc.arg(search)))>0))
ORDER BY d.id DESC LIMIT sqlc.arg(page_size) OFFSET sqlc.arg(skipped);

-- name: DiscountShopShipFrom :one
SELECT coalesce((SELECT l.country_code FROM commerce.stock_locations l WHERE l.active AND l.fulfills_online ORDER BY l.rank LIMIT 1),'')::text AS country;
