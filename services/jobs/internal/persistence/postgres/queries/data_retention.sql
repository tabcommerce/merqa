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
