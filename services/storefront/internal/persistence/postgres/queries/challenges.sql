-- name: ConsumeStorefrontChallenge :one
WITH expired AS (
 SELECT nonce FROM storefront_challenge_nonces
 WHERE expires_at < clock_timestamp() - interval '5 minutes'
 ORDER BY expires_at LIMIT 16 FOR UPDATE SKIP LOCKED
), pruned AS (
 DELETE FROM storefront_challenge_nonces n USING expired e WHERE n.nonce = e.nonce
)
INSERT INTO storefront_challenge_nonces (nonce, expires_at)
SELECT sqlc.arg(nonce)::uuid, sqlc.arg(expires_at)::timestamptz
WHERE sqlc.arg(expires_at)::timestamptz > clock_timestamp()
ON CONFLICT (nonce) DO NOTHING RETURNING nonce;
