-- name: ListReconciliationFindings :many
SELECT id,provider,mode,merchant,provider_txn_id,kind,status,occurred_at,expected,actual FROM commerce.payment_reconciliation_findings
WHERE id>sqlc.arg(after_id)::bigint ORDER BY id LIMIT 100;

-- name: AcknowledgeReconciliation :execrows
UPDATE commerce.payment_reconciliation_findings SET status='acknowledged' WHERE id=$1 AND status IN ('open','acknowledged');

-- name: RequestReconciliation :exec
SELECT commerce.request_payment_reconciliation();
