-- name: RestoreMigratorReceipts :exec
INSERT INTO commerce.migrator_receipts(source_kind,source_id,target_type,target_id,content_digest,updated_at)
SELECT source_kind,source_id,target_type,target_id,decode(digest,'hex'),updated_at
FROM jsonb_to_recordset(@entries::jsonb) AS r(source_kind text,source_id text,target_type text,target_id bigint,digest text,updated_at timestamptz);
