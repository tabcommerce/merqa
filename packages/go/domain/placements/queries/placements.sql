-- name: CheckOwner :one
SELECT user_id FROM memberships
WHERE user_id=$1 AND role='owner' AND suspended_at IS NULL
  AND NOT EXISTS(SELECT FROM store_exit) FOR SHARE;

-- name: CheckTheme :one
SELECT id FROM themes WHERE id=$1 FOR KEY SHARE;

-- name: ListInstallations :many
SELECT id,client_id,release FROM active_app_extensions
WHERE @all_apps::boolean OR id=ANY(@ids::uuid[]) ORDER BY id;

-- name: ReadState :one
SELECT revision,draft,published,previous,request_key,request_digest
FROM external_app_placements WHERE slot=$1 FOR UPDATE;

-- name: SaveState :execrows
INSERT INTO external_app_placements (slot,theme_id,revision,draft,published,previous,request_key,request_digest)
VALUES (@slot,nullif(@slot::text,'checkout')::uuid,1,@draft,@published,@previous,@request_key,@request_digest)
ON CONFLICT (slot) DO UPDATE SET
    revision=external_app_placements.revision+1,
    draft=excluded.draft,published=excluded.published,previous=excluded.previous,
    request_key=excluded.request_key,request_digest=excluded.request_digest
WHERE external_app_placements.revision = @expected_revision::bigint;

-- name: AuditChange :exec
INSERT INTO audit_events (user_id,action,resource_type,resource_id,changes,outcome)
VALUES (@actor::uuid,@action,'app_placements',@slot,jsonb_build_object('revision',@revision::bigint),'succeeded');
