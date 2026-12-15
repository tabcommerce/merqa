
-- name: PublishNativeOrders :exec
SELECT commerce.publish_native_order(@topic::text,orders.id,gen_random_uuid(),statement_timestamp(),@publication::text)
FROM (SELECT DISTINCT unnest(@ids::bigint[]) AS id ORDER BY id) orders;
