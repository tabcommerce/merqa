-- name: ReconciliationDue :one
-- Read at most six runs per account: the sixth consecutive failure reaches the daily cap.
-- A running row has no finish time and is immediately resumable.
SELECT g.provider,g.mode,g.merchant,g.source,g.generation,d.due_at,(d.due_at<=now())::boolean AS ready
FROM commerce.payment_grants g
CROSS JOIN LATERAL (
 SELECT coalesce(max(recent.finished_at) FILTER (WHERE pos=1) +
 CASE WHEN bool_or(recent.status='failed' AND pos=1)
 THEN interval '1 hour' * least(24, power(2,coalesce(min(pos) FILTER (WHERE status<>'failed'),count(*)+1)-2))
 ELSE interval '1 day' END,'epoch'::timestamptz)::timestamptz AS due_at
 FROM (SELECT r.status,r.finished_at,row_number() OVER (ORDER BY r.id DESC) AS pos
 FROM commerce.payment_reconciliation_runs r WHERE (r.provider,r.mode,r.merchant)=(g.provider,g.mode,g.merchant)
 ORDER BY r.id DESC LIMIT 6) recent
) d
WHERE g.provider IN ('stripe','paypal') AND g.ended IS NULL AND g.sealed IS NOT NULL
ORDER BY d.due_at,g.provider,g.mode,g.merchant,g.generation DESC LIMIT 1;

-- name: StartReconciliation :one
INSERT INTO commerce.payment_reconciliation_runs(provider,mode,merchant,window_start,window_end,status)
VALUES (sqlc.arg(provider),sqlc.arg(mode),sqlc.arg(merchant),sqlc.arg(window_start),sqlc.arg(window_end),'running')
ON CONFLICT(provider,mode,merchant) WHERE status='running' DO UPDATE SET status='running'
RETURNING id,window_start,window_end;

-- name: FinalizeReconciliation :execrows
UPDATE commerce.payment_reconciliation_runs SET status=sqlc.arg(status), failure=NULLIF(sqlc.arg(failure)::text,''),finished_at=now()
WHERE id=sqlc.arg(id) AND status='running';

-- name: ReconcileLedger :many
SELECT facts.txn::text,facts.amount::bigint,facts.currency::text,facts.status::text,facts.at::timestamptz
FROM (
 SELECT payment_reference AS txn,captured_minor AS amount,c.currency,'completed' AS status,recorded_at AS at
 FROM commerce.payment_captures c WHERE (c.provider,c.mode,c.merchant)=(sqlc.arg(provider),sqlc.arg(mode),sqlc.arg(merchant))
 UNION ALL
 SELECT r.refund_reference,r.amount_minor,c.currency,CASE r.state WHEN 'confirmed' THEN 'completed' WHEN 'projected' THEN 'completed' ELSE r.state END,r.created_at
 FROM commerce.payment_refunds r JOIN commerce.payment_captures c ON c.id=r.receipt_id
 WHERE (c.provider,c.mode,c.merchant)=(sqlc.arg(provider),sqlc.arg(mode),sqlc.arg(merchant)) AND r.refund_reference IS NOT NULL
 UNION ALL
 SELECT d.key,c.captured_minor,c.currency,d.value,c.recorded_at
 FROM commerce.payment_captures c CROSS JOIN LATERAL jsonb_each_text(c.disputes) d
 WHERE (c.provider,c.mode,c.merchant)=(sqlc.arg(provider),sqlc.arg(mode),sqlc.arg(merchant))
) facts WHERE facts.txn=ANY(sqlc.arg(statement_ids)::text[]) OR facts.at>=sqlc.arg(window_start)::timestamptz AND facts.at<sqlc.arg(window_end)::timestamptz;

-- name: SaveReconciliationFindings :one
WITH input AS (
 SELECT value->>'txn' AS txn,value->>'kind' AS kind,value->'expected' AS expected,value->'actual' AS actual,(value->>'occurred')::timestamptz AS occurred FROM jsonb_array_elements(sqlc.arg(findings)::jsonb)
), saved AS (
 INSERT INTO commerce.payment_reconciliation_findings AS f(provider,mode,merchant,provider_txn_id,kind,ledger_ref,expected,actual,occurred_at)
 SELECT sqlc.arg(provider),sqlc.arg(mode),sqlc.arg(merchant),txn,kind,expected->>'ID',expected,actual,occurred FROM input
 ON CONFLICT(provider,mode,merchant,provider_txn_id,kind) DO UPDATE SET
 expected=excluded.expected, actual=excluded.actual,ledger_ref=excluded.ledger_ref,occurred_at=excluded.occurred_at,last_seen_at=now(),
 status=CASE WHEN f.status='auto_closed' THEN 'open' ELSE f.status END
 RETURNING f.provider_txn_id,f.kind
), closed AS (
 UPDATE commerce.payment_reconciliation_findings f SET status='auto_closed'
 WHERE (f.provider,f.mode,f.merchant)=(sqlc.arg(provider),sqlc.arg(mode),sqlc.arg(merchant)) AND f.status<>'auto_closed'
 AND (f.kind='run_failed' OR occurred_at>=sqlc.arg(window_start)::timestamptz AND occurred_at<sqlc.arg(window_end)::timestamptz)
 AND NOT EXISTS(SELECT FROM input WHERE input.txn=f.provider_txn_id AND (input.kind=f.kind OR input.kind='duplicate_at_provider'))
)
SELECT count(*)::bigint FROM saved WHERE NOT EXISTS(SELECT FROM commerce.payment_reconciliation_findings prior WHERE (prior.provider,prior.mode,prior.merchant,prior.provider_txn_id,prior.kind)=(sqlc.arg(provider),sqlc.arg(mode),sqlc.arg(merchant),saved.provider_txn_id,saved.kind));

-- name: FailOrphanReconciliation :one
-- Reuse the inspection round trip. Both aggregate scans are skipped when metrics are off.
WITH orphan AS (
 UPDATE commerce.payment_reconciliation_runs r SET status='failed',finished_at=now(),failure='account_unavailable'
 WHERE status='running' AND NOT EXISTS (SELECT FROM commerce.payment_grants g WHERE
 (g.provider,g.mode,g.merchant)=(r.provider,r.mode,r.merchant) AND g.sealed IS NOT NULL AND g.ended IS NULL)
)
SELECT count(*)::bigint AS pending, coalesce(min(created_at),'epoch'::timestamptz)::timestamptz AS oldest,
 (SELECT count(id) FROM commerce.payment_reconciliation_findings WHERE sqlc.arg(observe)::boolean)::bigint AS findings
FROM commerce.checkout_attempts WHERE sqlc.arg(observe)::boolean AND funds IN ('unpaid','processing','requires_action');
