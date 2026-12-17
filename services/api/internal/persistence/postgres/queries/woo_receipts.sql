-- name: LockImportSessionPage :one
SELECT id FROM migrator_runs WHERE id = @run_id AND revision = @expected_revision AND state='connected' FOR UPDATE;

-- name: FindImportedObject :one
SELECT target_id,content_digest FROM commerce.migrator_receipts WHERE source_kind = @source_kind AND source_id = @source_key AND target_type = @target_type;

-- name: SaveImportedObject :exec
INSERT INTO commerce.migrator_receipts(run_id,source_kind,source_id,target_type,target_id,content_digest)
VALUES (@run_id::uuid,@source_kind,@source_key,@target_type,@target_id,@digest)
ON CONFLICT(source_kind,source_id,target_type) DO UPDATE SET run_id=excluded.run_id,target_id=excluded.target_id,
 content_digest=excluded.content_digest,updated_at=now();

-- name: ImportedTargetClaimed :one
-- Whether a source record already became this target. Asked only when an import meets a customer
-- holding the address it is about to write, so it reads the receipts without an index of its own.
SELECT EXISTS (SELECT FROM commerce.migrator_receipts WHERE source_kind IN ('woo','shopify') AND target_type = @target_type AND target_id = @target_id)::boolean;

-- name: SuppressImportPagePurge :exec
SELECT set_config('merqa.cdn_enqueued','yes',true);

-- name: EnableImportCompletionPurge :exec
SELECT set_config('merqa.cdn_enqueued','',true);

-- name: ImportedRunProducts :one
-- The products a run wrote, directly or through one of their variants.
SELECT coalesce(array_agg(DISTINCT w.product_id), '{}')::bigint[] AS products FROM (
    SELECT r.target_id AS product_id FROM commerce.migrator_receipts r
    WHERE r.run_id = @run_id::uuid AND r.source_kind IN ('woo','shopify') AND r.target_type='products'
    UNION ALL
    SELECT v.product_id FROM commerce.migrator_receipts r JOIN commerce.product_variants v ON v.id=r.target_id
    WHERE r.run_id = @run_id::uuid AND r.source_kind IN ('woo','shopify') AND r.target_type='variations') w;
