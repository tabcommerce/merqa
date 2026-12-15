-- name: EnableMerchantMedia :exec
WITH local_stores AS (
    SELECT s.singleton FROM stores s
    WHERE NOT EXISTS (SELECT 1 FROM merchant_media_retention r)
), usage AS (
    INSERT INTO merchant_media_usage (singleton) SELECT singleton FROM local_stores ON CONFLICT (singleton) DO NOTHING
)
INSERT INTO merchant_media_retention (state, entitled, observed_at)
SELECT 'active', true, sqlc.arg(now_at)::timestamptz FROM local_stores
ON CONFLICT (singleton) DO NOTHING;
