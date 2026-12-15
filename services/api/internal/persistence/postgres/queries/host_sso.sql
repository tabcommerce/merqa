-- Merqa Host sign-in (packages/contracts/host-sso.md).

-- name: GetHostSSOTrust :one
-- The control plane's public key and this store's identity. No row: the instance trusts no
-- control plane and the route answers 404.
SELECT k.public_key, i.store_id FROM host_sso_keys k CROSS JOIN public.store_identity i WHERE k.singleton;

-- name: PutHostSSOKey :execrows
-- Zero rows: the key is already this one.
INSERT INTO host_sso_keys (public_key) VALUES ($1)
ON CONFLICT (singleton) DO UPDATE SET public_key = EXCLUDED.public_key, updated_at = now()
WHERE host_sso_keys.public_key <> EXCLUDED.public_key;

-- name: DeleteHostSSOKey :execrows
DELETE FROM host_sso_keys WHERE singleton;

-- name: UseHostSSOTicket :execrows
-- Zero rows: the ticket was already presented. A concurrent presenter waits on the primary key
-- for the first one's transaction, so one of them inserts.
INSERT INTO host_sso_tickets (jti, expires_at) VALUES ($1, $2) ON CONFLICT (jti) DO NOTHING;

-- name: HostSSOAccount :one
-- The account a ticket names and whether it may enter: it is the active owner, or the store has
-- no owner yet and this account is about to claim it.
SELECT u.id, (u.email_verified_at IS NOT NULL)::bool AS verified,
 (EXISTS (SELECT 1 FROM memberships m WHERE m.user_id = u.id AND m.role = 'owner' AND m.suspended_at IS NULL))::bool AS owner,
 (NOT EXISTS (SELECT 1 FROM memberships m WHERE m.role = 'owner'))::bool AS unclaimed
FROM users u WHERE u.email = $1;

-- name: HostOwnerEmail :one
-- The owner's email, '' while the store has none.
SELECT COALESCE((SELECT u.email FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.role = 'owner' LIMIT 1), '')::text;

-- name: CreateHostAccount :execrows
-- The merchant's account as the control plane names it: no password (the empty hash matches
-- none) and an address the control plane already verified. Zero rows: the account exists.
INSERT INTO users (email, name, password_hash, email_verified_at) VALUES ($1, $2, '', now())
ON CONFLICT (email) DO NOTHING;
