-- name: AvailablePurchasePlans :many
SELECT sqlc.embed(p), sqlc.embed(v)
FROM commerce.purchase_plans p
JOIN commerce.purchase_plan_versions v ON (v.plan_id,v.version)=(p.id,p.current_version)
CROSS JOIN commerce.purchase_settings s
WHERE p.market_id=$1 AND p.product_id=$2 AND p.enrolling AND NOT p.frozen AND s.enrolling AND NOT s.quarantined
ORDER BY v.weeks, p.id;

-- name: EnrollmentPlan :one
SELECT sqlc.embed(p), sqlc.embed(v), now()::timestamptz AS db_now
FROM commerce.purchase_plans p
JOIN commerce.purchase_plan_versions v ON (v.plan_id,v.version)=(p.id,p.current_version)
CROSS JOIN commerce.purchase_settings s
WHERE p.id=$1 AND p.enrolling AND NOT p.frozen AND s.enrolling AND NOT s.quarantined FOR SHARE OF p,s;

-- name: PurchaseContext :one
SELECT sqlc.embed(c), sqlc.embed(p), sqlc.embed(v), sqlc.embed(a),
       i.store_id, coalesce(k.email,'')::text AS email, now()::timestamptz AS db_now,
       EXISTS(SELECT FROM commerce.purchase_cycles x JOIN commerce.orders o ON o.id=x.order_id
              WHERE x.contract_id=c.id AND x.cycle=1 AND o.payment_method='merqa_test') AS sample_order,
       EXISTS(SELECT FROM commerce.purchase_cycles initial WHERE initial.contract_id=c.id AND initial.cycle=1 AND initial.status='paid') AS first_paid
FROM commerce.purchase_contracts c
JOIN commerce.purchase_plans p ON p.id=c.plan_id
JOIN commerce.purchase_plan_versions v ON (v.plan_id,v.version)=(c.plan_id,c.plan_version)
JOIN commerce.recurring_authorizations a ON (a.contract_id,a.version)=(c.id,c.authorization_version)
LEFT JOIN commerce.customers k ON k.id=c.customer_id
CROSS JOIN store_identity i
WHERE c.id=$1;

-- name: CustomerPurchaseContracts :many
SELECT sqlc.embed(c), p.product_id, coalesce(p.variant_id,0)::bigint AS variant_id,
       coalesce(item.title,'')::text AS product_title,
       coalesce(variant.title,'')::text AS variant_title,
       EXISTS(SELECT FROM commerce.purchase_cycles x JOIN commerce.orders o ON o.id=x.order_id
              WHERE x.contract_id=c.id AND x.cycle=1 AND o.payment_method='merqa_test') AS sample_order,
       EXISTS(SELECT FROM commerce.purchase_cycles init WHERE init.contract_id=c.id AND init.cycle=1 AND init.status='paid') AS first_paid,
       coalesce((SELECT (n.notice_quote->>'total')::bigint FROM commerce.purchase_cycles n
          WHERE n.contract_id=c.id AND n.authorization_version=c.authorization_version AND n.notice_at IS NOT NULL
          AND NOT EXISTS(SELECT FROM commerce.purchase_cycles paid WHERE paid.contract_id=c.id AND paid.status='paid' AND paid.cycle>=n.cycle)
          ORDER BY n.cycle DESC LIMIT 1),-1)::bigint AS notice_total,
       coalesce(CASE WHEN last_cycle.status IN ('pending','admitted','processing')
         AND (last_cycle.admitted_at IS NOT NULL OR c.status<>'cancelled') THEN last_order.number END,'')::text AS payment_order,
       coalesce(CASE WHEN c.status='paused' AND c.block_reason='payment_declined'
         AND last_cycle.status='failed' AND last_cycle.block_reason='payment_declined'
         AND last_cycle.admitted_at IS NOT NULL AND last_cycle.authorization_version=c.authorization_version
         AND last_order.order_state='failed' AND last_order.funds_state='unpaid' AND last_order.paid_at IS NULL
         AND last_order.shipping_address=c.address AND NOT settings.quarantined
         AND ((last_cycle.cycle=1 AND settings.enrolling) OR (last_cycle.cycle>1 AND settings.charging))
         THEN last_order.number END,'')::text AS retry_order,
       coalesce(last_cycle.checkout_id,'')::text AS last_checkout,
       coalesce((last_cycle.quote->>'total')::bigint,0)::bigint AS last_total,
       p.currency, a.unit_cap, a.shipping_cap, a.total_cap, coalesce(a.displayed_terms,a.terms)::text AS terms, a.accepted_at,
       EXISTS(SELECT FROM commerce.purchase_cycles z WHERE z.contract_id=c.id AND z.admitted_at IS NOT NULL AND z.status IN ('admitted','processing')) AS processing,
       ARRAY(SELECT o.number FROM commerce.purchase_cycles y JOIN commerce.orders o ON o.id=y.order_id
             WHERE y.contract_id=c.id AND o.customer_id=c.customer_id AND o.number IS NOT NULL ORDER BY y.cycle DESC)::text[] AS orders
FROM commerce.purchase_contracts c
JOIN commerce.purchase_plans p ON p.id=c.plan_id
JOIN commerce.recurring_authorizations a ON (a.contract_id,a.version)=(c.id,c.authorization_version)
LEFT JOIN commerce.products item ON item.id=p.product_id
LEFT JOIN commerce.product_variants variant ON variant.id=p.variant_id AND variant.product_id=item.id AND variant.status='publish'
CROSS JOIN commerce.purchase_settings settings
LEFT JOIN commerce.purchase_cycles last_cycle ON last_cycle.contract_id=c.id
 AND last_cycle.cycle=(SELECT max(x.cycle) FROM commerce.purchase_cycles x WHERE x.contract_id=c.id)
LEFT JOIN commerce.orders last_order ON last_order.id=last_cycle.order_id
 AND last_order.customer_id=c.customer_id AND last_order.checkout_id::text=last_cycle.checkout_id
WHERE c.customer_id=$1 ORDER BY c.created_at DESC,c.id;

-- name: LockPurchaseEnrollment :exec
SELECT pg_advisory_xact_lock(hashtextextended('purchase-enrollment:' || sqlc.arg(id)::uuid::text,0));

-- name: ExistingPurchaseEnrollment :one
SELECT x.checkout_id::text AS checkout, coalesce(x.quote->>'request_digest','')::text AS request_digest,
       coalesce(x.quote->>'payment_generation','')::text AS payment_generation,
       (c.status='pending' AND c.version=1 AND x.status='pending' AND x.admitted_at IS NULL
        AND x.created_at > now() - interval '15 minutes' AND settings.enrolling AND NOT settings.quarantined)::boolean AS can_submit
FROM commerce.purchase_contracts c JOIN commerce.purchase_cycles x ON x.contract_id=c.id AND x.cycle=1
CROSS JOIN commerce.purchase_settings settings
WHERE c.id=$1 AND c.customer_id=$2;

-- name: EnrollPurchase :exec
INSERT INTO commerce.purchase_contracts
(id,customer_id,plan_id,plan_version,quantity,address,timezone,anchor_date,local_time,weeks,next_due_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'09:00',$9,$10);

-- name: AuthorizePurchase :exec
INSERT INTO commerce.recurring_authorizations
(contract_id,version,terms,locale,unit_cap,shipping_cap,total_cap,displayed_terms)
VALUES (@contract_id,@version,@terms,@locale,@unit_cap,@shipping_cap,@total_cap,@displayed_terms::text);

-- name: InitialPurchaseCycle :exec
INSERT INTO commerce.purchase_cycles
(contract_id,cycle,due_at,contract_version,authorization_version,status,quote,order_id,checkout_id)
VALUES ($1,1,now(),1,1,'pending',$2,$3,$4);

-- name: LockCustomerPurchase :one
SELECT c.id FROM commerce.purchase_contracts c
WHERE c.id=$1 AND c.customer_id=$2 AND c.version=$3 AND c.status<>'cancelled'
FOR UPDATE;

-- name: PurchaseInFlight :one
SELECT EXISTS(SELECT FROM commerce.purchase_cycles
WHERE contract_id=$1 AND status IN ('pending','admitted','processing')) AS in_flight;

-- name: UpdateCustomerPurchase :exec
UPDATE commerce.purchase_contracts
SET status=$2,version=version+1,anchor_date=$3,weeks=$4,address=$5,next_due_at=$6,block_reason=$7,authorization_version=$8,updated_at=now()
WHERE id=$1;

-- name: RevokePurchase :exec
UPDATE commerce.recurring_authorizations SET revoked_at=now()
WHERE contract_id=$1 AND revoked_at IS NULL;

-- name: InvalidatePurchaseCycles :exec
UPDATE commerce.purchase_cycles SET status='skipped',block_reason=$2,updated_at=now()
WHERE contract_id=$1 AND status IN ('scheduled','notified','blocked','pending') AND admitted_at IS NULL;

-- name: CustomerPurchaseEvent :exec
INSERT INTO commerce.purchase_events(contract_id,version,kind,actor)
VALUES ($1,$2,$3,'customer');

-- name: ReauthorizePurchase :one
SELECT commerce.reauthorize_purchase(sqlc.arg(contract_id)::uuid,sqlc.arg(authorization_version)::bigint)::boolean;

-- name: CustomerPurchasePayment :one
SELECT x.checkout_id::uuid AS checkout FROM commerce.purchase_cycles x
JOIN commerce.purchase_contracts c ON c.id=x.contract_id
JOIN commerce.orders o ON o.id=x.order_id AND o.customer_id=c.customer_id AND o.checkout_id::text=x.checkout_id
WHERE c.id=$1 AND c.customer_id=$2 AND o.number=sqlc.arg(order_number)::text
AND NOT EXISTS (SELECT FROM commerce.orders other WHERE other.customer_id=c.customer_id AND other.number=o.number AND other.id<>o.id)
AND x.checkout_id IS NOT NULL AND x.status IN ('pending','admitted','processing','paid')
AND (x.admitted_at IS NOT NULL OR c.status<>'cancelled');


-- name: IsPurchaseOrder :one
SELECT EXISTS(SELECT FROM commerce.purchase_cycles WHERE order_id=sqlc.arg(order_id)::bigint);

-- name: CanReplacePurchaseCard :one
SELECT EXISTS (
 SELECT FROM commerce.purchase_contracts c
 JOIN commerce.recurring_authorizations a ON (a.contract_id,a.version)=(c.id,c.authorization_version)
 WHERE c.id=$1 AND c.customer_id=$2 AND c.version=$3 AND c.status IN ('active','paused')
 AND a.revoked_at IS NULL
 AND EXISTS (SELECT FROM commerce.purchase_cycles first_cycle JOIN commerce.orders o ON o.id=first_cycle.order_id
             WHERE first_cycle.contract_id=c.id AND first_cycle.cycle=1 AND first_cycle.status='paid' AND o.payment_method='merqa_stripe')
 AND NOT EXISTS (SELECT FROM commerce.purchase_cycles x WHERE x.contract_id=c.id AND x.status IN ('pending','admitted','processing'))
);

-- name: LastPurchaseNotice :one
-- Pausing invalidates a cycle but must not erase its price protection.
SELECT coalesce(x.notice_quote,'{}'::jsonb)::jsonb AS notice_quote FROM commerce.purchase_cycles x
WHERE x.contract_id=$1 AND x.authorization_version=$2 AND x.notice_at IS NOT NULL
  AND x.cycle > COALESCE((SELECT max(p.cycle) FROM commerce.purchase_cycles p
                          WHERE p.contract_id=x.contract_id AND p.status='paid'),0)
ORDER BY x.cycle DESC LIMIT 1;

-- name: DeclinedPurchaseOrder :one
-- The customer must still own the latest cycle and its exact, unpaid order.
-- Payments independently fences the second attempt and verifies termination.
SELECT x.checkout_id::uuid AS checkout,x.cycle,x.quote
FROM commerce.purchase_contracts c
JOIN commerce.purchase_cycles x ON x.contract_id=c.id AND x.authorization_version=c.authorization_version
JOIN commerce.orders o ON o.id=x.order_id AND o.checkout_id::text=x.checkout_id AND o.customer_id=c.customer_id
CROSS JOIN commerce.purchase_settings settings
WHERE c.id=$1 AND c.customer_id=$2 AND c.version=$3 AND o.number=sqlc.arg(order_number)::text
 AND c.status='paused' AND c.block_reason='payment_declined'
 AND x.status='failed' AND x.block_reason='payment_declined' AND x.admitted_at IS NOT NULL
 AND o.order_state='failed' AND o.funds_state='unpaid' AND o.paid_at IS NULL
 AND o.payment_method='merqa_stripe' AND o.shipping_address=c.address AND x.quote IS NOT NULL
 AND NOT settings.quarantined AND ((x.cycle=1 AND settings.enrolling) OR (x.cycle>1 AND settings.charging))
 AND NOT EXISTS (SELECT FROM commerce.purchase_cycles later WHERE later.contract_id=c.id AND later.cycle>x.cycle)
 AND NOT EXISTS (SELECT FROM commerce.orders other WHERE other.customer_id=c.customer_id AND other.number=o.number AND other.id<>o.id)
FOR UPDATE OF x;

-- name: ActivateSamplePurchase :execrows
-- Only an initial order already settled by the built-in test gateway can
-- activate a sample contract. Never simulate a provider confirmation.
WITH paid AS (
 UPDATE commerce.purchase_cycles x SET status='paid', updated_at=now()
 FROM commerce.orders o
 WHERE x.contract_id=$1 AND x.cycle=1 AND x.status='pending' AND x.order_id=o.id
   AND o.checkout_id::text=x.checkout_id AND o.payment_method='merqa_test'
   AND o.funds_state='paid' AND o.paid_at IS NOT NULL AND (SELECT sample_payment FROM stores)
 RETURNING x.contract_id
)
UPDATE commerce.purchase_contracts c SET status='active',version=version+1,updated_at=now()
FROM paid WHERE c.id=paid.contract_id AND c.status='pending';
