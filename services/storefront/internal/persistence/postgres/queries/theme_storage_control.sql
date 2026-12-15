-- name: ThemeStorageControl :one
SELECT phase,epoch FROM theme_storage_control WHERE singleton;
