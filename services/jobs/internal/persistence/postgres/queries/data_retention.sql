-- name: PruneEventReceipts :execrows
WITH expired AS MATERIALIZED (
    SELECT r.event_id FROM event_receipts r
    WHERE r.received_at < sqlc.arg(cutoff)
    ORDER BY r.received_at LIMIT sqlc.arg(max_rows)
)
DELETE FROM event_receipts d USING expired e
WHERE (d.event_id) = (e.event_id);

-- name: PruneEventConsumptions :execrows
WITH expired AS MATERIALIZED (
    SELECT r.event_id, r.consumer FROM event_consumptions r
    WHERE r.consumed_at < sqlc.arg(cutoff)
    ORDER BY r.consumed_at LIMIT sqlc.arg(max_rows)
)
DELETE FROM event_consumptions d USING expired e
WHERE (d.event_id, d.consumer) = (e.event_id, e.consumer);

-- Lock delivery candidates so a concurrent state change cannot invalidate the selection.
-- name: PruneNotificationDeliveries :execrows
WITH expired AS MATERIALIZED (
    SELECT r.event_id FROM notification_deliveries r
    WHERE r.created_at < sqlc.arg(cutoff) AND r.state IN ('accepted', 'failed', 'unknown', 'skipped')
    ORDER BY r.created_at LIMIT sqlc.arg(max_rows) FOR UPDATE SKIP LOCKED
)
DELETE FROM notification_deliveries d USING expired e
WHERE (d.event_id) = (e.event_id);

-- name: PruneReviewDeliveries :execrows
WITH expired AS MATERIALIZED (
    SELECT r.operation_id FROM review_deliveries r
    WHERE r.state IN ('accepted', 'failed', 'unknown', 'acknowledged', 'suppressed') AND r.updated_at < sqlc.arg(cutoff)
    ORDER BY r.state, r.updated_at LIMIT sqlc.arg(max_rows) FOR UPDATE SKIP LOCKED
)
DELETE FROM review_deliveries d USING expired e
WHERE (d.operation_id) = (e.operation_id);

-- name: LockDigitalCatalog :exec
-- Same lock as the product writer. The following statement sees offers
-- committed while we were waiting, including those that attach staged files.
SELECT pg_advisory_xact_lock(hashtextextended('catalog:'||(SELECT store_id FROM public.store_identity)::uuid::text,0));

-- name: PruneStagedFiles :many
-- Bound a sweep to four files. Preserve every sold version and history row.
UPDATE commerce.digital_files f SET storage_state='deleting' WHERE f.id IN (
 SELECT d.id FROM commerce.digital_files d
 WHERE d.created_at < now()-interval '7 days'
 AND NOT EXISTS(SELECT FROM commerce.digital_product_files p WHERE p.file_id=d.id)
 AND NOT EXISTS(SELECT FROM commerce.digital_item_files i WHERE i.file_id=d.id)
 AND NOT EXISTS(SELECT FROM commerce.download_grants g WHERE g.file_id=d.id)
 AND NOT EXISTS(SELECT FROM commerce.download_events e WHERE e.file_id=d.id)
 ORDER BY d.created_at LIMIT 4
) RETURNING f.id,f.digest;

-- name: ForgetDigitalFiles :exec
DELETE FROM commerce.digital_files WHERE id=ANY($1::uuid[]) AND storage_state='deleting';

-- name: ReleaseLostDownloads :execrows
-- Finish normally returns the slot on a short write. Also recover a process
-- that disappeared while holding it, without undoing a later manual reset.
WITH lost AS (
 UPDATE commerce.download_events e SET kind='failed'
 WHERE e.kind='started' AND e.occurred_at<now()-interval '1 hour'
 RETURNING e.grant_id,e.occurred_at
), released AS (
 SELECT l.grant_id, count(*)::integer AS n FROM lost l
 WHERE NOT EXISTS(SELECT FROM commerce.download_events r
  WHERE r.grant_id=l.grant_id AND r.kind='reset' AND r.occurred_at>=l.occurred_at)
 GROUP BY l.grant_id
)
UPDATE commerce.download_grants g SET used=greatest(0,g.used-r.n)
FROM released r WHERE g.id=r.grant_id;
