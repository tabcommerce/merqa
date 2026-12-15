-- name: ExitMigratorReceipts :many
SELECT source_kind,source_id,target_type,target_id,encode(content_digest,'hex')::text AS digest,updated_at
FROM commerce.migrator_receipts
WHERE (source_kind,source_id,target_type) > (@after_kind::text,@after_source::text,@after_type::text)
ORDER BY source_kind,source_id,target_type LIMIT 256;
