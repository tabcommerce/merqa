-- name: ExternalAppLaunchBinding :one
-- Read the login, membership, installation and OAuth grant in one snapshot.
-- Only launch can omit the app credential while the app refreshes its access.
SELECT a.client_id, a.metadata, a.revision AS installation_revision, a.family_hash,
       m.revision AS membership_revision, s.expires_at AS login_expires_at
FROM sessions s
JOIN memberships m ON m.user_id = s.user_id
CROSS JOIN public.store_identity i
JOIN external_apps a ON a.id = sqlc.arg(installation_id)::uuid
JOIN integration_tokens t ON t.id = a.token_id
WHERE s.token_hash = sqlc.arg(login_hash)::bytea AND s.expires_at > now()
  AND s.user_id = sqlc.arg(owner_id)::uuid AND i.store_id = sqlc.arg(store_id)::uuid
  AND m.role = 'owner' AND m.suspended_at IS NULL
  AND a.state = 'installed' AND a.credential_state = 'active'
  AND t.kind = 'app' AND t.revoked_at IS NULL AND t.deleted_at IS NULL
  AND (sqlc.arg(launch)::boolean OR (t.token_hash = sqlc.arg(access_hash)::bytea AND t.expires_at > now()))
  AND NOT EXISTS (SELECT FROM store_exit);
