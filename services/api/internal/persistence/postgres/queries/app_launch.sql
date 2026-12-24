-- name: ExternalAppLaunchBinding :one
-- Resolve either the authenticated Admin cookie digest or the signed,
-- installation-specific session identifier, never a browser supplied user ID.
SELECT a.client_id, a.metadata, a.revision AS installation_revision, a.scopes,
       s.token_hash AS login_hash, sha256(s.token_hash || uuid_send(a.id))::bytea AS sid,
       s.expires_at AS login_expires_at,
       coalesce(m.role,tm.role)::text AS member_role,
       coalesce(m.revision,tm.revision)::bigint AS member_revision,
       coalesce(r.revision,0)::bigint AS role_revision,
       coalesce(r.permissions,'{}')::text[] AS permissions
FROM sessions s CROSS JOIN public.store_identity i
JOIN external_apps a ON a.id = sqlc.arg(installation_id)::uuid
JOIN integration_tokens t ON t.id = a.token_id
LEFT JOIN memberships m ON m.user_id=s.user_id
LEFT JOIN team_members tm ON tm.user_id=s.user_id
LEFT JOIN team_roles r ON r.id=tm.role_id
WHERE s.expires_at > now()
  AND s.user_id = sqlc.arg(user_id)::uuid AND i.store_id = sqlc.arg(store_id)::uuid
  AND ((m.role='owner' AND m.suspended_at IS NULL)
       OR (m.user_id IS NULL AND tm.role='custom' AND tm.suspended_at IS NULL
           AND 'external_apps.use'=ANY(r.permissions)))
  AND a.state = 'installed' AND a.credential_state = 'active'
  AND t.kind = 'app' AND t.revoked_at IS NULL AND t.deleted_at IS NULL
  AND ((sqlc.arg(launch)::boolean AND s.token_hash=sqlc.arg(login_hash)::bytea)
       OR (NOT sqlc.arg(launch)::boolean AND sha256(s.token_hash || uuid_send(a.id))=sqlc.arg(sid)::bytea
           AND t.token_hash=sqlc.arg(access_hash)::bytea AND t.expires_at>now()))
  AND EXISTS (SELECT FROM memberships WHERE role='owner' AND suspended_at IS NULL)
  AND NOT EXISTS (SELECT FROM store_exit);

-- name: SaveOnlineGrant :execrows
INSERT INTO external_app_online_access(token_hash,assertion_id,login_hash,installation_id,
 installation_revision,member_role,member_revision,role_revision,expires_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
ON CONFLICT DO NOTHING;

-- name: DeleteExpiredOnlineGrants :exec
DELETE FROM external_app_online_access WHERE token_hash IN (
 SELECT token_hash FROM external_app_online_access WHERE expires_at<=now()-interval '2 minutes' ORDER BY expires_at LIMIT 128
);

-- name: RevokeOnlineGrant :exec
UPDATE external_app_online_access g SET expires_at=least(g.expires_at,now()) FROM external_apps a
WHERE g.token_hash=$1 AND a.id=g.installation_id AND a.client_id=$2;

-- name: LiveOnlineGrant :one
SELECT sqlc.embed(t),s.user_id,least(g.expires_at,s.expires_at)::timestamptz AS expires_at,
       g.member_role,coalesce(r.permissions,'{}')::text[] AS permissions
FROM external_app_online_access g
JOIN sessions s ON s.token_hash=g.login_hash
JOIN external_apps a ON a.id=g.installation_id AND a.revision=g.installation_revision
JOIN integration_tokens t ON t.id=a.token_id AND t.kind='app'
LEFT JOIN memberships m ON m.user_id=s.user_id
LEFT JOIN team_members tm ON tm.user_id=s.user_id
LEFT JOIN team_roles r ON r.id=tm.role_id
WHERE g.token_hash=$1 AND g.expires_at>now() AND s.expires_at>now()
 AND a.state='installed' AND a.credential_state='active'
 AND ((g.member_role='owner' AND m.role='owner' AND m.suspended_at IS NULL AND g.member_revision=m.revision)
   OR (g.member_role='custom' AND m.user_id IS NULL AND tm.role='custom' AND tm.suspended_at IS NULL
       AND tm.revision=g.member_revision AND r.revision=g.role_revision AND 'external_apps.use'=ANY(r.permissions)))
 AND NOT EXISTS(SELECT FROM store_exit);

-- name: ActiveAppEntries :many
SELECT a.id,a.name,a.revision,a.client_id,a.metadata,a.scopes
FROM external_apps a JOIN integration_tokens t ON t.id=a.token_id
WHERE a.state='installed' AND a.credential_state='active'
  AND t.kind='app' AND t.revoked_at IS NULL AND t.deleted_at IS NULL
  AND EXISTS (SELECT FROM memberships WHERE role='owner' AND suspended_at IS NULL)
  AND NOT EXISTS (SELECT FROM store_exit)
ORDER BY a.name,a.id;
