-- name: PurgeAppFields :one
SELECT commerce.purge_app_fields()::integer AS progress;
