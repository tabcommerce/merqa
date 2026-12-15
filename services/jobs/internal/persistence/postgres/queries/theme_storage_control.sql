-- name: ThemeStorageControl :one
SELECT phase,epoch FROM theme_storage_control WHERE singleton;

-- name: FreezeThemeStorage :one
UPDATE theme_storage_control
SET phase='frozen_'||phase,epoch=epoch+1
WHERE singleton AND phase IN ('legacy','primary')
RETURNING phase,epoch;

-- name: ResumeThemeStorage :one
UPDATE theme_storage_control
SET phase=substring(phase FROM 8),epoch=epoch+1
WHERE singleton AND phase IN ('frozen_legacy','frozen_primary') AND epoch=$1
RETURNING phase,epoch;

-- name: PromoteThemeStorage :one
UPDATE theme_storage_control
SET phase='primary',epoch=epoch+1
WHERE singleton AND phase='frozen_legacy' AND epoch=$1
AND NOT EXISTS (
 SELECT 1 FROM theme_body_references r
 WHERE NOT EXISTS(SELECT 1 FROM theme_content_objects o WHERE o.sha256=r.sha256 AND o.kind='objects' AND o.verified AND NOT o.retiring)
)
RETURNING phase,epoch;

-- name: LockFrozenPrimaryEpoch :one
SELECT epoch FROM theme_storage_control WHERE singleton AND phase='frozen_primary' AND epoch=$1 FOR SHARE;

-- name: EnableLegacyThemeRestore :exec
SELECT set_config('merqa.legacy_theme_restore','on',true);

-- name: ReturnThemeStorageToLegacy :one
UPDATE theme_storage_control SET phase='legacy',epoch=epoch+1
WHERE singleton AND phase='frozen_primary' AND epoch=$1
RETURNING phase,epoch;
