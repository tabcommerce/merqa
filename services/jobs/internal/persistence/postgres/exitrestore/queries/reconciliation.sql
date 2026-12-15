-- name: RestoreExitReconciliation :one
WITH restored AS (
INSERT INTO commerce.payment_reconciliation_findings(id,provider,mode,merchant,provider_txn_id,kind,ledger_ref,expected,actual,occurred_at,status,first_seen_at,last_seen_at,mail_pending)
SELECT (item->>'row_key')::bigint,f.provider,f.mode,f.merchant,f.provider_txn_id,f.kind,f.ledger_ref,f.expected,f.actual,f.occurred_at,f.status,f.first_seen_at,f.last_seen_at,false
FROM jsonb_array_elements(@entries::jsonb) item
CROSS JOIN LATERAL jsonb_populate_record(NULL::commerce.payment_reconciliation_findings,item->'fact') f
WHERE item->>'section'='findings' AND (item->>'row_key')::bigint > 0
RETURNING id
), advanced AS (
 SELECT setval('commerce.payment_reconciliation_findings_id_seq'::regclass,max(id)) FROM restored
 HAVING max(id)>=coalesce(pg_sequence_last_value('commerce.payment_reconciliation_findings_id_seq'::regclass),1)
)
SELECT (count(*) + (SELECT count(*)*0 FROM advanced))::bigint FROM restored;
