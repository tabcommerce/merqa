-- name: ActiveGrant :one
SELECT t.expires_at, t.revision, t.kind, a.metadata
FROM public.integration_tokens t
LEFT JOIN public.external_apps a ON t.kind='app' AND a.token_id=t.id
WHERE t.id = $1 AND t.revoked_at IS NULL AND t.deleted_at IS NULL AND t.expires_at > now()
  AND 'support.read' = ANY(t.scopes)
  AND NOT EXISTS (SELECT FROM public.store_exit)
  AND EXISTS (SELECT FROM public.memberships m WHERE m.role='owner' AND m.suspended_at IS NULL
              AND (t.kind='app' OR m.user_id=t.user_id))
  AND (t.kind='owner' OR (a.state='installed' AND a.credential_state='active' AND 'support.read'=ANY(a.scopes)));
