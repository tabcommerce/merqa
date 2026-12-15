-- name: WebhookSubscribed :one
SELECT EXISTS (SELECT FROM app_event_applications
    WHERE @topic::text = ANY(topics)) AS subscribed;

-- name: StockOwnerParents :many
SELECT id, product_id FROM commerce.product_variants WHERE id = ANY(@owners::bigint[]);

-- name: StoreIdentity :one
SELECT store_id FROM public.store_identity;
