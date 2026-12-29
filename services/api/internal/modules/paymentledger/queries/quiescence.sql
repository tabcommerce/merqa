-- name: NextResolutionDeadline :one
SELECT due_at::timestamptz FROM (SELECT min(CASE WHEN state='claimed' THEN lease_until ELSE now()+interval '5 seconds' END)
   AS due_at FROM commerce.checkout_commands WHERE operation IN ('replenish','approve_discrepancy') AND state IN ('pending','uncertain','claimed')) earliest WHERE due_at IS NOT NULL;

-- name: NextCheckoutServiceDeadline :one
SELECT due_at::timestamptz FROM (SELECT min(CASE WHEN funds='unpaid' AND version=1 THEN greatest(created_at+interval '15 minutes',now()+interval '5 seconds') ELSE now()+interval '5 seconds' END)
   AS due_at FROM commerce.checkout_attempts WHERE funds IN ('unpaid','processing','requires_action') OR
   (funds='captured' AND projection NOT IN ('paid','deposit_received','mismatch') AND stock<>'stock_shortfall') OR
   (funds IN ('failed','cancelled') AND stock NOT IN ('none','released'))) earliest WHERE due_at IS NOT NULL;

-- name: NextDisputeDeadline :one
SELECT due_at::timestamptz FROM (SELECT min(c.dispute_sweep_due_at)
     AS due_at FROM commerce.payment_captures c JOIN commerce.payment_grants g ON (g.provider,g.mode,g.generation,g.source,g.merchant)=(c.provider,c.mode,c.connection_generation,c.source,c.merchant)
     WHERE c.provider=sqlc.arg(provider)::text AND g.sealed IS NOT NULL) earliest WHERE due_at IS NOT NULL;
