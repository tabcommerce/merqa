-- name: PurchasePayment :one
SELECT y.contract_id,y.cycle,y.contract_version,y.authorization_version,y.intent,y.quote,y.due_at,
 y.order_id,y.status,y.block_reason,y.admitted_at,c.customer_id,p.product_id,p.variant_id,p.currency,c.quantity,
 c.version AS owner_version,c.status AS owner_status,c.block_reason AS owner_block,c.authorization_version AS current_authorization,
 COALESCE((SELECT previous.provider_ref FROM commerce.purchase_attempts previous
 WHERE previous.contract_id=y.contract_id AND previous.cycle=y.cycle AND previous.attempt=1 AND previous.status='declined'),'')::text AS declined_ref,
 COALESCE(b.customer_ref,'')::text AS customer_ref, COALESCE(b.method_ref,'')::text AS method_ref,
 COALESCE(b.source,'')::text AS source,COALESCE(b.merchant,'')::text AS merchant,
 COALESCE(b.mode,'')::text AS mode,COALESCE(b.connection_generation,0)::bigint AS generation
FROM commerce.purchase_cycles y
JOIN commerce.purchase_contracts c ON c.id=y.contract_id
JOIN commerce.purchase_plans p ON p.id=c.plan_id
LEFT JOIN commerce.recurring_bindings b ON (b.contract_id,b.authorization_version)=(y.contract_id,y.authorization_version)
WHERE y.checkout_id=sqlc.arg(checkout)::text;

-- name: PurchaseDispatches :many
SELECT y.contract_id,y.cycle,y.contract_version,y.authorization_version,y.intent,y.quote,y.due_at,
 y.order_id, y.checkout_id
FROM commerce.purchase_cycles y
WHERE y.cycle>1 AND y.status='pending' AND y.intent IS NOT NULL AND y.admitted_at IS NULL
 AND y.due_at<=now() AND y.due_at>=now()-interval '6 hours'
 AND (y.due_at,y.contract_id)>(sqlc.arg(after_due)::timestamptz,sqlc.arg(after_id)::uuid)
ORDER BY y.due_at,y.contract_id LIMIT 8;

-- name: SavePurchaseCustomer :execrows
INSERT INTO commerce.recurring_bindings(contract_id,authorization_version,source,merchant,mode,connection_generation,customer_ref)
VALUES ($1,$2,$3,$4,'test',$5,$6)
ON CONFLICT (contract_id,authorization_version) DO NOTHING;

-- name: SavePurchaseMethod :execrows
UPDATE commerce.recurring_bindings SET method_ref=sqlc.arg(method)::text,setup_ref=NULL,updated_at=now()
WHERE contract_id=$1 AND authorization_version=$2 AND customer_ref=$3
 AND (method_ref IS NULL OR sqlc.arg(retry)::boolean);

-- name: AdmitPurchase :execrows
-- Last write before the card confirmation. Never wait for the provider
-- inside this transaction. The same rows serialize stop, freeze and claim.
WITH ready AS MATERIALIZED (
 SELECT y.contract_id,y.cycle
 FROM commerce.purchase_cycles y
 JOIN commerce.purchase_contracts c ON c.id=y.contract_id
 JOIN commerce.purchase_plans p ON p.id=c.plan_id
 JOIN commerce.recurring_authorizations r ON (r.contract_id,r.version)=(y.contract_id,y.authorization_version)
 JOIN commerce.recurring_bindings b ON (b.contract_id,b.authorization_version)=(y.contract_id,y.authorization_version)
 JOIN commerce.checkout_attempts a ON a.checkout_id=y.checkout_id AND a.woo_order_id=y.order_id
 JOIN commerce.checkout_commands d ON (d.checkout_id,d.quote_revision,d.attempt_id)=(a.checkout_id,a.quote_revision,a.attempt_id)
 JOIN commerce.payment_grants g ON (g.provider,g.mode,g.generation,g.source,g.merchant)=
  (a.provider,a.mode,a.connection_generation,a.source,a.merchant)
 CROSS JOIN commerce.purchase_settings s
 WHERE y.contract_id=sqlc.arg(contract)::uuid AND y.cycle=sqlc.arg(cycle)::integer
 AND y.contract_version=sqlc.arg(version)::bigint AND y.authorization_version=sqlc.arg(auth)::bigint
 AND y.quote=sqlc.arg(quote)::jsonb AND y.intent IS NOT DISTINCT FROM sqlc.narg(intent)::jsonb
 AND c.authorization_version=y.authorization_version AND a.attempt_id=sqlc.arg(attempt)::bigint
 AND ((a.attempt_id=1 AND y.status='pending' AND y.admitted_at IS NULL
   AND c.version=y.contract_version AND c.block_reason=''
   AND (y.cycle=1 AND c.status='pending' OR y.cycle>1 AND c.status='active' AND b.method_ref=sqlc.arg(method)::text))
 OR (a.attempt_id=2 AND y.status='failed' AND y.admitted_at IS NOT NULL AND y.block_reason='payment_declined'
   AND c.status='paused' AND c.block_reason='payment_declined' AND c.version=sqlc.arg(owner_version)::bigint
   AND c.customer_id=sqlc.arg(owner)::bigint AND b.method_ref IS DISTINCT FROM sqlc.arg(method)::text
   AND EXISTS(SELECT FROM commerce.purchase_attempts prior
      JOIN commerce.checkout_attempts original ON original.provider_ref=prior.provider_ref
      JOIN commerce.checkout_commands charged ON (charged.checkout_id,charged.quote_revision,charged.attempt_id)=
      (original.checkout_id,original.quote_revision,original.attempt_id)
      WHERE prior.contract_id=y.contract_id AND prior.cycle=y.cycle AND prior.attempt=1 AND prior.status='declined'
      AND prior.provider_ref=sqlc.arg(declined_ref)::text AND charged.operation='charge' AND charged.admission_result='declined'
      AND (original.checkout_id,original.quote_revision,original.attempt_id,original.woo_order_id)=(a.checkout_id,a.quote_revision,1,a.woo_order_id)
      AND (original.source,original.provider,original.mode,original.merchant,original.connection_generation)=
          (a.source,a.provider,a.mode,a.merchant,a.connection_generation)
      AND (original.funds,original.stock,original.projection)=('failed','released','failed')
      AND original.inventory_identity=a.inventory_identity AND original.abandon_at=a.abandon_at
      AND original.frozen_quote - 'Fingerprint' - 'TenderDigest'=a.frozen_quote - 'Fingerprint' - 'TenderDigest'
      AND original.frozen_quote->>'TenderDigest'<>a.frozen_quote->>'TenderDigest'
      AND (original.frozen_quote->>'Expires')::timestamptz>clock_timestamp()
      FOR SHARE OF prior,original,charged NOWAIT)
   AND NOT EXISTS(SELECT FROM commerce.payment_captures settled WHERE settled.checkout_id=y.checkout_id)))
 AND NOT p.frozen AND NOT s.quarantined AND r.revoked_at IS NULL
 AND NOT EXISTS(SELECT FROM commerce.purchase_cycles prior JOIN commerce.payment_captures receipt
 ON receipt.checkout_id=prior.checkout_id WHERE prior.contract_id=c.id
 AND jsonb_path_exists(receipt.disputes,'$.* ? (@ != "cleared")'))
 AND (b.mode,b.connection_generation,b.source,b.merchant)=(a.mode,a.connection_generation,a.source,a.merchant)
 AND b.customer_ref=sqlc.arg(customer)::text
 AND (y.quote->>'unit')::bigint BETWEEN 1 AND r.unit_cap
 AND (y.quote->>'shipping')::bigint BETWEEN 0 AND r.shipping_cap
 AND (y.quote->>'total')::bigint BETWEEN 1 AND r.total_cap
 AND y.quote->>'currency'=p.currency
 AND a.provider='stripe' AND a.mode='test' AND a.stock='reserved' AND a.funds='unpaid' AND a.projection='pending'
 AND a.provider_ref=sqlc.arg(ref)::text AND a.abandon_at>clock_timestamp()
 AND (a.frozen_quote->>'Expires')::timestamptz>clock_timestamp()
 AND d.command_id=sqlc.arg(command)::uuid AND d.operation='charge' AND d.state='claimed'
 AND d.lease_id=sqlc.arg(lease)::uuid AND d.lease_until>clock_timestamp()
 AND g.checkout_selection='selected' AND g.sealed IS NOT NULL AND g.ended IS NULL AND NOT g.enrollment_pending
 AND ((y.cycle=1 AND s.enrolling AND p.enrolling)
 OR (y.cycle>1 AND s.charging AND c.next_due_at=y.due_at AND y.due_at=sqlc.arg(due)::timestamptz
 AND y.due_at<=clock_timestamp() AND y.due_at>=clock_timestamp()-interval '6 hours'
 AND y.notice_at<=y.due_at-interval '72 hours' AND NULLIF(y.notice_receipt,'') IS NOT NULL
 AND y.notice_quote->>'currency'=p.currency
 AND (y.quote->>'unit')::bigint<=(y.notice_quote->>'unit')::bigint
 AND (y.quote->>'shipping')::bigint<=(y.notice_quote->>'shipping')::bigint
 AND (y.quote->>'tax')::bigint<=(y.notice_quote->>'tax')::bigint
 AND (y.quote->>'total')::bigint<=(y.notice_quote->>'total')::bigint))
 FOR UPDATE OF c,y NOWAIT FOR SHARE OF p,s,g,b,a,d NOWAIT
), admitted AS (
 UPDATE commerce.purchase_cycles y SET admitted_at=coalesce(y.admitted_at,clock_timestamp()),status='admitted',block_reason='',updated_at=now(),next_check_at=now()+interval '15 minutes'
 FROM ready WHERE (y.contract_id,y.cycle)=(ready.contract_id,ready.cycle)
 RETURNING y.contract_id,y.cycle
), retried AS (
 UPDATE commerce.purchase_contracts c SET version=c.version+1,updated_at=now(),block_reason='retry_processing',
 status=CASE WHEN admitted.cycle=1 THEN 'pending' ELSE 'active' END
 FROM admitted WHERE c.id=admitted.contract_id AND sqlc.arg(attempt)::bigint=2
 RETURNING c.id,c.version,admitted.cycle
), audited AS (
 INSERT INTO commerce.purchase_events(contract_id,version,cycle,kind,actor)
 SELECT id,version,cycle,'payment_retried','customer' FROM retried
)
INSERT INTO commerce.purchase_attempts(contract_id,cycle,attempt,provider_ref,status,admitted_at)
SELECT contract_id,cycle,sqlc.arg(attempt)::bigint,sqlc.arg(ref)::text,'admitted',clock_timestamp() FROM admitted;

-- name: SetPurchaseOutcome :exec
WITH finished AS (
 UPDATE commerce.purchase_cycles AS y SET status=sqlc.arg(status)::text,block_reason=sqlc.arg(reason)::text,
 next_check_at=CASE WHEN sqlc.arg(status)::text='paid' THEN now()
 WHEN sqlc.arg(reason)::text='shortage' THEN y.due_at+interval '24 hours'
 WHEN sqlc.arg(reason)::text='authentication_required' THEN coalesce(y.admitted_at,y.created_at)+interval '7 days'
 WHEN sqlc.arg(status)::text='processing' THEN coalesce(y.admitted_at,y.created_at)+interval '15 minutes' END,updated_at=now()
 WHERE y.checkout_id=sqlc.arg(checkout)::text AND y.status IN ('pending','admitted','processing')
 AND (sqlc.arg(reason)::text<>'shortage' OR (y.cycle>1 AND y.status='pending' AND y.admitted_at IS NULL))
 AND NOT EXISTS(SELECT FROM commerce.purchase_attempts newer WHERE newer.contract_id=y.contract_id
 AND newer.cycle=y.cycle AND newer.attempt>sqlc.arg(attempt)::bigint)
 AND NOT (sqlc.arg(status)::text='processing' AND y.block_reason='authentication_expired')
 AND NOT (sqlc.arg(status)::text='processing' AND y.block_reason IN ('payment_delayed','manual_review')
 AND sqlc.arg(reason)::text IN ('payment_unknown','payment_processing','settlement_pending'))
 AND (y.status,y.block_reason) IS DISTINCT FROM (sqlc.arg(status)::text,sqlc.arg(reason)::text)
 RETURNING y.contract_id,y.cycle,y.authorization_version,y.status,y.block_reason
), outcome AS (
 UPDATE commerce.purchase_attempts AS a SET status=sqlc.arg(outcome)::text,updated_at=now()
 FROM finished y WHERE (a.contract_id,a.cycle)=(y.contract_id,y.cycle) AND a.attempt=sqlc.arg(attempt)::bigint
 AND y.block_reason<>'shortage'
), changed AS (
 UPDATE commerce.purchase_contracts AS c SET
 version=c.version+1,updated_at=now(),
 status=CASE WHEN c.status='cancelled' THEN c.status
 WHEN y.status='paid' AND y.cycle=1 AND c.status='pending' AND y.block_reason='' THEN 'active'
 WHEN y.status='failed' OR y.status='paid' AND y.block_reason<>'' THEN 'paused' ELSE c.status END,
 block_reason=CASE WHEN c.status='cancelled' OR c.block_reason='dispute' THEN c.block_reason ELSE y.block_reason END
 FROM finished y WHERE c.id=y.contract_id
 AND (y.status<>'processing' OR y.block_reason='authentication_required')
 RETURNING c.id,c.version,y.cycle,y.status,y.block_reason
)
INSERT INTO commerce.purchase_events(contract_id,version,cycle,kind,actor,reason)
SELECT id,version,cycle,CASE WHEN status<>'paid' OR block_reason<>'' THEN 'attention'
 WHEN cycle=1 THEN 'activated' ELSE 'renewed' END,'payments',block_reason FROM changed;

-- name: PurchaseCard :one
SELECT c.authorization_version,b.source,b.merchant,b.connection_generation,b.customer_ref
FROM commerce.purchase_contracts c JOIN commerce.recurring_bindings b
 ON (b.contract_id,b.authorization_version)=(c.id,c.authorization_version)
JOIN commerce.recurring_authorizations r ON (r.contract_id,r.version)=(b.contract_id,b.authorization_version)
JOIN commerce.payment_grants g ON (g.provider,g.mode,g.generation,g.source,g.merchant)=
 ('stripe',b.mode,b.connection_generation,b.source,b.merchant)
WHERE c.id=$1 AND c.customer_id=$2 AND c.version=$3 AND c.status IN ('paused','active')
 AND c.block_reason IN ('','card_unavailable','payment_declined','payment_cancelled','choose_new_date','authentication_required')
 AND b.mode='test' AND r.revoked_at IS NULL AND g.ended IS NULL AND g.sealed IS NOT NULL
 AND g.checkout_selection='selected' AND NOT g.enrollment_pending
 AND NOT EXISTS(SELECT FROM commerce.purchase_cycles y WHERE y.contract_id=c.id AND y.status IN ('pending','processing','admitted'));

-- name: LockPurchaseOwner :one
-- Acquire this before the final card replacement so a concurrent dispatch
-- cannot hide a new pending payment behind a stale statement snapshot.
SELECT id FROM commerce.purchase_contracts
WHERE id=$1 AND customer_id=$2 AND version=$3
FOR UPDATE NOWAIT;

-- name: ReplacePurchaseCard :execrows
WITH changed AS (
 UPDATE commerce.purchase_contracts AS c SET version=version+1,updated_at=now(),
 status=CASE WHEN c.block_reason<>'' OR c.next_due_at IS NULL OR c.next_due_at < now()+interval '96 hours' THEN 'paused' ELSE c.status END,
 block_reason=CASE WHEN c.block_reason<>'' OR c.next_due_at IS NULL OR c.next_due_at < now()+interval '96 hours' THEN 'choose_new_date' ELSE c.block_reason END
 WHERE c.id=$1 AND c.customer_id=$2 AND c.version=$3 AND c.status IN ('paused','active')
 AND c.block_reason IN ('','card_unavailable','payment_declined','payment_cancelled','choose_new_date','authentication_required')
 AND NOT EXISTS(SELECT FROM commerce.purchase_cycles y WHERE y.contract_id=c.id AND y.status IN ('pending','processing','admitted'))
 RETURNING c.id,c.authorization_version,c.version
), skipped AS (
 UPDATE commerce.purchase_cycles AS y SET status='skipped',block_reason='card_updated',updated_at=now(),next_check_at=NULL
 FROM changed c WHERE y.contract_id=c.id AND y.status IN ('scheduled','notified','blocked')
), audited AS (
 INSERT INTO commerce.purchase_events(contract_id,version,kind,actor)
 SELECT id,version,'card_updated','customer' FROM changed
)
UPDATE commerce.recurring_bindings AS b SET method_ref=sqlc.arg(method)::text,setup_ref=sqlc.arg(setup)::text,updated_at=now()
FROM changed c WHERE b.contract_id=c.id AND b.authorization_version=c.authorization_version AND b.customer_ref=sqlc.arg(customer)::text
 AND b.mode='test'
 AND EXISTS(SELECT FROM commerce.payment_grants g WHERE (g.provider,g.mode,g.generation,g.source,g.merchant)=
 ('stripe',b.mode,b.connection_generation,b.source,b.merchant) AND g.ended IS NULL AND g.sealed IS NOT NULL
 AND g.checkout_selection='selected' AND NOT g.enrollment_pending FOR SHARE NOWAIT)
 AND EXISTS(SELECT FROM commerce.recurring_authorizations a WHERE (a.contract_id,a.version)=(b.contract_id,b.authorization_version)
 AND a.revoked_at IS NULL);

-- name: ContinuePurchase :execrows
-- A browser continuation must remain on the admitted, still-live attempt.
WITH ready AS MATERIALIZED (
 SELECT y.contract_id,y.cycle
 FROM commerce.purchase_cycles y
 JOIN commerce.purchase_contracts c ON c.id=y.contract_id
 JOIN commerce.purchase_plans p ON p.id=c.plan_id
 JOIN commerce.recurring_authorizations r ON (r.contract_id,r.version)=(y.contract_id,y.authorization_version)
 JOIN commerce.checkout_attempts a ON (a.checkout_id,a.woo_order_id)=(y.checkout_id,y.order_id)
 JOIN commerce.checkout_commands d ON (d.checkout_id,d.quote_revision,d.attempt_id)=(a.checkout_id,a.quote_revision,a.attempt_id)
 JOIN commerce.payment_grants g ON (g.provider,g.mode,g.generation,g.source,g.merchant)=
 (a.provider,a.mode,a.connection_generation,a.source,a.merchant)
 CROSS JOIN commerce.purchase_settings s
 WHERE y.checkout_id=sqlc.arg(checkout)::text AND a.attempt_id=sqlc.arg(attempt)::bigint AND y.status='processing' AND y.admitted_at IS NOT NULL
 AND (c.status='active' AND y.cycle>1 AND s.charging OR c.status='pending' AND y.cycle=1 AND s.enrolling)
 AND c.authorization_version=y.authorization_version AND r.revoked_at IS NULL
 AND NOT p.frozen AND NOT s.quarantined
 AND a.provider='stripe' AND a.mode='test' AND a.stock='reserved' AND a.funds='requires_action' AND a.projection='pending'
 AND a.provider_ref=sqlc.arg(ref)::text AND (a.frozen_quote->>'Expires')::timestamptz>clock_timestamp()
 AND d.command_id=sqlc.arg(command)::uuid AND d.operation='reconfirm' AND d.state='claimed'
 AND d.lease_id=sqlc.arg(lease)::uuid AND d.lease_until>clock_timestamp()
 AND g.checkout_selection='selected' AND g.sealed IS NOT NULL AND g.ended IS NULL AND NOT g.enrollment_pending
 FOR UPDATE OF c,y NOWAIT FOR SHARE OF p,s,g,a,d NOWAIT
)
UPDATE commerce.purchase_attempts AS x SET updated_at=now() FROM ready
WHERE (x.contract_id,x.cycle)=(ready.contract_id,ready.cycle) AND x.attempt=sqlc.arg(attempt)::bigint AND x.provider_ref=sqlc.arg(ref)::text
 AND x.status='requires_action';

-- name: PurchaseGrant :one
SELECT source,merchant,generation FROM commerce.payment_grants
WHERE provider='stripe' AND mode='test' AND checkout_selection='selected'
 AND sealed IS NOT NULL AND ended IS NULL AND NOT enrollment_pending;

-- name: EscalatePurchasePayments :exec
-- Only raise an alert. Ownership of an uncertain command stays with the
-- original checkout and its read-only recovery path indefinitely.
WITH due AS (
 SELECT y.contract_id,y.cycle,coalesce(y.admitted_at,y.created_at) AS started
 FROM commerce.purchase_cycles y
 WHERE y.status IN ('processing','admitted') AND y.next_check_at<=now()
 ORDER BY y.next_check_at,y.contract_id LIMIT 32 FOR UPDATE SKIP LOCKED
), flagged AS (
 UPDATE commerce.purchase_cycles AS y
 SET block_reason=CASE WHEN y.block_reason='authentication_required' THEN 'authentication_expired' WHEN due.started<=now()-interval '24 hours' THEN 'manual_review' ELSE 'payment_delayed' END,
 next_check_at=CASE WHEN y.block_reason<>'authentication_required' AND due.started>now()-interval '24 hours' THEN due.started+interval '24 hours' END,updated_at=now()
 FROM due WHERE (y.contract_id,y.cycle)=(due.contract_id,due.cycle)
 RETURNING y.contract_id,y.cycle,y.block_reason
), alert AS (
 UPDATE commerce.purchase_contracts AS c
 SET block_reason=CASE WHEN c.status='cancelled' OR c.block_reason='dispute' THEN c.block_reason ELSE y.block_reason END,
 status=CASE WHEN y.block_reason='authentication_expired' AND c.status<>'cancelled' THEN 'paused' ELSE c.status END,
 version=c.version+1,updated_at=now()
 FROM flagged y WHERE c.id=y.contract_id
 RETURNING c.id,c.version,y.cycle,y.block_reason
)
INSERT INTO commerce.purchase_events(contract_id,version,cycle,kind,actor,reason)
SELECT id,version,cycle,'attention','payments',block_reason FROM alert;

-- name: NextPurchaseEscalation :one
SELECT min(next_check_at)::timestamptz FROM commerce.purchase_cycles
WHERE status IN ('processing','admitted') AND next_check_at IS NOT NULL;

-- name: OriginalDeclinedPurchase :one
-- The original debit, including its stock release and quote deadline.
SELECT a.frozen_quote,a.abandon_at
FROM commerce.checkout_attempts a JOIN commerce.checkout_commands d USING(checkout_id,quote_revision,attempt_id)
WHERE a.checkout_id=sqlc.arg(checkout)::text AND a.quote_revision=1 AND a.attempt_id=1
 AND a.provider='stripe' AND a.mode='test' AND a.provider_ref=sqlc.arg(reference)::text
 AND a.woo_order_id=sqlc.arg(purchase)::bigint AND a.inventory_identity=sqlc.arg(inventory)::jsonb
 AND a.funds='failed' AND a.stock='released' AND a.projection='failed'
 AND d.operation='charge' AND d.admission_result='declined' AND d.state='completed'
 AND a.abandon_at>clock_timestamp() AND (a.frozen_quote->>'Expires')::timestamptz>clock_timestamp()
 AND NOT EXISTS(SELECT FROM commerce.payment_captures c WHERE c.checkout_id=a.checkout_id);
