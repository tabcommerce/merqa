-- name: ClaimReconciliationMail :one
UPDATE commerce.payment_reconciliation_findings SET mail_pending=false
WHERE id=(SELECT id FROM commerce.payment_reconciliation_findings WHERE mail_pending ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING id,provider,kind;

-- name: ReconciliationMailOwner :one
SELECT u.email FROM memberships m JOIN users u ON u.id=m.user_id WHERE m.role='owner' AND m.suspended_at IS NULL ORDER BY m.created_at,m.user_id LIMIT 1;

-- name: ExitReconciliationPage :many
SELECT to_jsonb(f.id)::jsonb AS row_key,(to_jsonb(f)-'mail_pending'-'id')::jsonb AS fact
FROM commerce.payment_reconciliation_findings f WHERE id>coalesce((@after_key::jsonb)::bigint,0) ORDER BY id LIMIT 256;
