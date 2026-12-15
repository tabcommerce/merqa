-- name: SetEdgePaused :exec
UPDATE stores SET edge_paused=$1 WHERE singleton;

-- name: GetStorePassword :one
SELECT password_enabled, password, password_message, encode(sha256(password_token), 'hex')::text AS version
FROM stores WHERE singleton;

-- name: StorePasswordBillingObservation :one
-- Recheck after taking the store write lock so a racing billing sweep invalidates an older authorization.
SELECT COALESCE((SELECT checked_at FROM billing_lifecycle), 'epoch'::timestamptz)::timestamptz
FROM stores WHERE singleton;

-- name: LockStorePassword :one
SELECT password_enabled, password, password_message, encode(sha256(password_token), 'hex')::text AS version
FROM stores WHERE singleton FOR UPDATE;

-- name: SaveStorePassword :one
UPDATE stores SET password_enabled = sqlc.arg(enabled), password = sqlc.arg(password), password_message = sqlc.arg(message),
 password_token = CASE WHEN sqlc.arg(rotate)::boolean THEN sqlc.arg(token)::bytea ELSE password_token END
WHERE singleton
RETURNING password_enabled, password, password_message, encode(sha256(password_token), 'hex')::text AS version;

-- name: BumpEdgeCacheGeneration :exec
-- Purges every cached page of the store (edge.md "Purge"): Jobs delivers the new generation.
UPDATE edge_cache_state SET generation = generation + 1, retry_at = now(), attempts = 0;

-- name: GetStore :one
SELECT s.*, i.store_id AS id FROM stores s CROSS JOIN public.store_identity i WHERE s.singleton;

-- name: RenameStore :one
UPDATE stores SET name = $1 WHERE singleton RETURNING *;

-- name: CreateMembership :exec
INSERT INTO memberships (user_id, role) VALUES ($1, $2);

-- name: RemoveOtherOwners :exec
-- A store has exactly one owner (billing.md): handing it to a user removes the others.
DELETE FROM memberships WHERE role = 'owner' AND user_id <> $1;

-- name: ListUserStores :many
-- Every store the user can open (not suspended there), with its primary domain.
SELECT (SELECT store_id FROM public.store_identity) AS id, s.name, s.created_at, m.role,
 EXISTS (SELECT FROM commerce.store_settings t WHERE t.checkout_settings #>> '{onboarding,completed_at}' IS NOT NULL) AS setup_completed,
 COALESCE((SELECT d.host FROM domains d WHERE d.is_primary), '')::text AS primary_host,
 COALESCE((SELECT d.kind = 'platform' FROM domains d WHERE d.is_primary), false)::boolean AS primary_platform
FROM memberships m
JOIN stores s ON s.singleton
WHERE m.user_id = $1 AND m.suspended_at IS NULL
ORDER BY s.name, s.created_at;

-- name: ClaimPlatformDomain :one
-- The first free platform host of the candidates, in order, for a new store. No row when a
-- concurrent creation took that host first (it waits for the other's commit); the caller retries.
INSERT INTO domains (host, kind)
SELECT c.host, 'platform'
FROM unnest(@hosts::text[]) WITH ORDINALITY AS c(host, ord)
WHERE NOT EXISTS (SELECT 1 FROM domains d WHERE d.host = c.host)
ORDER BY c.ord
LIMIT 1
ON CONFLICT (host) DO NOTHING
RETURNING host;

-- name: ListDomains :many
SELECT * FROM domains  ORDER BY kind, host;

-- name: TakenHosts :many
SELECT host FROM domains WHERE host = ANY(sqlc.arg(hosts)::text[]);

-- name: ForgetMarketDirectory :exec
-- A store connected to another site: the directory its former site answered is not this site's.
UPDATE store_runtime SET directory = NULL, directory_revision = 0;

-- name: LockStoreCreation :exec
SELECT pg_advisory_xact_lock(1464819714);

-- name: CountStores :one
SELECT count(*) FROM stores;

-- name: CountOwnedStores :one
SELECT count(*) FROM memberships WHERE user_id = $1 AND role = 'owner';

-- name: SetMarketDomains :exec
-- The custom domains saved markets are served on; they keep serving instead of redirecting to the
-- primary domain (custom-domains.md "Primary domain").
UPDATE domains SET serves_market = (host = ANY(sqlc.arg(hosts)::text[]))
WHERE kind = 'custom' AND serves_market IS DISTINCT FROM (host = ANY(sqlc.arg(hosts)::text[]));

-- name: InstanceID :one
SELECT store_id FROM public.store_identity;

-- name: CountOwners :one
SELECT count(*) FROM memberships WHERE role='owner';

-- name: ReleaseSetupDomain :exec
DELETE FROM domains WHERE host=$1 AND kind='platform';

-- name: ReleaseSetupOwner :exec
DELETE FROM memberships WHERE user_id=$1 AND role='owner';

-- name: RestoreSetupName :execrows
UPDATE stores SET name = @previous_name WHERE singleton AND name = @claimed_name;

-- name: AddCustomDomain :execrows
-- A hostname the storefront also answers on (custom-domains.md "Domains of a store"). It redirects
-- to the primary domain until it is made primary or a market is served on it.
INSERT INTO domains (host, kind) VALUES ($1, 'custom') ON CONFLICT (host) DO NOTHING;

-- name: RemoveCustomDomain :execrows
DELETE FROM domains WHERE host = $1 AND kind = 'custom';

-- name: MarketReferencesDomain :one
-- Older market saves committed the document before updating domains.serves_market.
SELECT EXISTS (
  SELECT FROM store_markets m, jsonb_array_elements(m.markets) entry
  WHERE entry->>'domain' = @host::text
) AS used;

-- name: ReconcileMarketDomainFlags :exec
-- Caller holds LockSetup. Repair an older save from the current committed document.
WITH claimed AS (
  SELECT ARRAY(SELECT entry->>'domain' FROM jsonb_array_elements(m.markets) entry
               WHERE entry->>'domain' <> '') AS hosts
  FROM store_markets m
)
UPDATE domains d SET serves_market = (d.host = ANY(c.hosts))
FROM claimed c WHERE d.kind='custom' AND NOT d.is_primary
AND d.serves_market IS DISTINCT FROM (d.host = ANY(c.hosts));
