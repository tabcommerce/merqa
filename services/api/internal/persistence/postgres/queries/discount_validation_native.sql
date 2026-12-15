-- name: DiscountCatalogReferences :one
-- What a discount rule's references name in the store's own catalog: which of the named collections exist
-- (whatever their membership or storefront visibility), and whether the gift can be given, which takes a
-- simple product or one specific variant.
SELECT COALESCE((SELECT array_agg(c.id ORDER BY c.id) FROM commerce.collections c
                 WHERE c.id = ANY(sqlc.arg(collection_ids)::bigint[])),
                '{}'::bigint[])::bigint[] AS collection_ids,
       (EXISTS (SELECT FROM commerce.products p
                WHERE p.id = sqlc.arg(gift_id)::bigint AND p.product_kind = 'simple')
        OR EXISTS (SELECT FROM commerce.product_variants v
                   WHERE v.id = sqlc.arg(gift_id)::bigint))::boolean AS valid_gift;
