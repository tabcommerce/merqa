-- name: PublishPurchasePlan :one
WITH eligible AS (
 SELECT p.id FROM commerce.products p LEFT JOIN commerce.product_variants v
 ON v.product_id=p.id AND v.id = @variant::bigint
 WHERE p.id = @product::bigint AND p.status='active' AND coalesce(p.online_store,true)
 AND NOT coalesce(p.virtual,false) AND NOT coalesce(p.downloadable,false)
 AND CASE WHEN @variant::bigint=0 THEN p.product_kind='simple' AND p.manage_stock AND p.regular_price>0
 ELSE v.status='publish' AND v.manage_stock AND NOT coalesce(v.virtual,false) AND v.regular_price>0 END
), added AS (
 INSERT INTO commerce.purchase_plans(id,product_id,variant_id,market_id,currency,enrolling,frozen)
 SELECT @id::uuid,eligible.id,nullif(@variant::bigint,0),@market::text,@currency::text,@enrolling::boolean,@frozen::boolean
 FROM eligible WHERE @expected::bigint=0
 RETURNING id,current_version
), revised AS (
 UPDATE commerce.purchase_plans p SET current_version=p.current_version+1,enrolling = @enrolling::boolean,frozen = @frozen::boolean,updated_at=now()
 WHERE p.id = @id::uuid AND p.current_version = @expected::bigint AND p.product_id = @product::bigint
 AND coalesce(p.variant_id,0) = @variant::bigint AND p.market_id = @market::text AND p.currency = @currency::text
 AND (NOT @enrolling::boolean OR @frozen::boolean OR EXISTS (SELECT FROM eligible))
 RETURNING p.id,p.current_version
)
INSERT INTO commerce.purchase_plan_versions(plan_id,version,weeks,discount_bps,shipping_method,terms,terms_translations)
SELECT active.id,active.current_version,@weeks::int,@discount::int,@shipping::text,@terms::text,@terms_translations::jsonb
FROM (SELECT * FROM added UNION ALL SELECT * FROM revised) active
RETURNING version;

-- name: PurchasePlans :many
SELECT p.id,p.product_id,coalesce(p.variant_id,0)::bigint AS variant,p.market_id,p.currency,p.current_version,
 p.enrolling,p.frozen,v.weeks,v.discount_bps,v.shipping_method,v.terms,v.terms_translations
FROM commerce.purchase_plans p JOIN commerce.purchase_plan_versions v ON v.plan_id=p.id AND v.version=p.current_version
ORDER BY p.updated_at DESC,p.id LIMIT 200;

-- name: PurchaseSettings :one
SELECT enrolling,notices,charging,extensions,quarantined FROM commerce.purchase_settings WHERE singleton;

-- name: ChangePurchaseSettings :execrows
UPDATE commerce.purchase_settings SET enrolling = @enrolling,notices = @notices,charging = @charging,extensions = @extensions,updated_at=now()
 WHERE singleton AND NOT quarantined AND enrolling = @old_enrolling::boolean AND charging = @old_charging::boolean;

-- name: LockPurchasePlanVersion :one
SELECT p.frozen,v.terms,v.terms_translations
FROM commerce.purchase_plans p JOIN commerce.purchase_plan_versions v ON (v.plan_id,v.version)=(p.id,p.current_version)
WHERE p.id=$1 AND p.current_version=$2 FOR UPDATE OF p;

-- name: InvalidatePurchaseCommands :exec
-- Serialize against admission and leave previously admitted orders alone.
WITH stopped AS (
 UPDATE commerce.purchase_contracts c SET block_reason='charging_stopped',version=c.version+1,updated_at=now()
 WHERE c.status='active' AND c.block_reason='' AND (@all_plans::boolean OR c.plan_id = @plan::uuid)
 AND (c.next_due_at<=clock_timestamp() OR EXISTS(SELECT FROM commerce.purchase_cycles x
 WHERE x.contract_id=c.id AND x.cycle>1 AND x.status='pending' AND x.admitted_at IS NULL))
 AND NOT EXISTS(SELECT FROM commerce.purchase_cycles x WHERE x.contract_id=c.id AND x.status IN ('admitted','processing','paid')
 AND (x.status<>'paid' OR x.due_at=c.next_due_at))
 RETURNING c.id,c.version
), invalidated AS (
 UPDATE commerce.purchase_cycles y SET status='blocked',block_reason='charging_stopped',updated_at=now(),next_check_at=NULL
 WHERE y.contract_id IN (SELECT id FROM stopped) AND y.cycle>1 AND y.status IN ('pending','notified','scheduled') AND y.admitted_at IS NULL
)
INSERT INTO commerce.purchase_events(contract_id,version,kind,actor,reason)
SELECT id,version,'attention','settings','charging_stopped' FROM stopped;

-- name: StopPurchaseContract :one
WITH stopped AS (
 UPDATE commerce.purchase_contracts c SET status = @state::text,version=c.version+1,updated_at=now(),next_due_at=NULL
 WHERE c.id = @id::uuid AND c.version = @expected::bigint AND
 (c.status='active' OR (@state::text='cancelled' AND c.status IN ('paused','pending')))
 RETURNING c.id,c.version
), invalidate AS (
 UPDATE commerce.purchase_cycles y SET status='skipped',block_reason = @state::text,next_check_at=NULL,updated_at=now()
 WHERE y.contract_id IN (SELECT id FROM stopped) AND y.admitted_at IS NULL AND y.status IN ('scheduled','notified','blocked','pending')
)
INSERT INTO commerce.purchase_events(contract_id,version,kind,actor,reason)
SELECT id,version,@state::text,@actor::text,@reason::text FROM stopped RETURNING id;

-- name: PurchaseContracts :many
SELECT c.id,c.plan_id,c.plan_version,c.quantity,c.weeks,c.next_due_at,c.status,c.version,c.block_reason,
 coalesce(y.cycle,0)::int AS cycle,coalesce(y.status,'')::text AS cycle_status,coalesce(y.order_id,0)::bigint AS order_id
FROM commerce.purchase_contracts c LEFT JOIN LATERAL (
 SELECT z.cycle,z.status,z.order_id FROM commerce.purchase_cycles z WHERE z.contract_id=c.id ORDER BY z.cycle DESC LIMIT 1
) y ON true
ORDER BY (c.block_reason<>'') DESC,c.updated_at DESC,c.id LIMIT 100 OFFSET @skip_rows::int;

-- name: ReadPurchaseContract :one
SELECT c.id,CASE WHEN c.status='active' AND (c.block_reason<>'' OR p.frozen) THEN 'attention' ELSE c.status END::text AS status,
 c.version,c.next_due_at,c.quantity,c.weeks,p.product_id,coalesce(p.variant_id,0)::bigint AS variant,
 ARRAY(SELECT order_id::bigint FROM commerce.purchase_cycles y WHERE y.contract_id=c.id AND y.order_id IS NOT NULL ORDER BY y.cycle)::bigint[] AS order_ids
FROM commerce.purchase_contracts c JOIN commerce.purchase_plans p ON c.plan_id=p.id
WHERE c.id = @id::uuid AND EXISTS(SELECT FROM commerce.purchase_settings WHERE extensions AND NOT quarantined);

-- name: PurchaseForecast :many
WITH demand AS (
 SELECT p.product_id,coalesce(p.variant_id,0)::bigint AS variant_id,coalesce(p.variant_id,p.product_id) AS owner_id,
 coalesce(sum(c.quantity) FILTER(WHERE c.next_due_at<=now()+interval '7 days'),0)::bigint AS seven,
 sum(c.quantity)::bigint AS four_weeks
 FROM commerce.purchase_contracts c JOIN commerce.purchase_plans p ON p.id=c.plan_id
 WHERE c.status='active' AND NOT p.frozen AND c.block_reason='' AND c.next_due_at BETWEEN now() AND now()+interval '28 days'
 AND NOT EXISTS(SELECT FROM commerce.purchase_cycles x WHERE x.contract_id=c.id AND x.due_at=c.next_due_at AND x.status IN ('skipped','failed','paid','blocked'))
 GROUP BY p.product_id,p.variant_id
)
SELECT d.product_id,d.variant_id,d.seven,d.four_weeks,coalesce(v.sku,p.sku,'')::text AS sku,
 greatest(0,coalesce((SELECT sum(b.quantity) FROM commerce.stock_balances b WHERE b.owner_id=d.owner_id),0)
 -coalesce((SELECT sum(h.quantity) FROM commerce.stock_holds h WHERE h.owner_id=d.owner_id AND h.expires_at>now()),0))::bigint AS available
FROM demand d JOIN commerce.products p ON p.id=d.product_id LEFT JOIN commerce.product_variants v ON v.id=d.variant_id
ORDER BY d.four_weeks DESC,d.product_id,d.variant_id LIMIT 1000;

-- name: PurchaseCohorts :many
-- Keep the promised dates even after a pause, skip or cancellation. A
-- later shipment cannot count in two windows, and a full refund reverses it.
WITH windows AS (
 SELECT c.id,p.product_id,coalesce(p.variant_id,0)::bigint AS variant_id,
 r.round,(y.quote->>r.field)::timestamptz AS due
 FROM commerce.purchase_contracts c JOIN commerce.purchase_plans p ON p.id=c.plan_id
 JOIN commerce.purchase_cycles y ON y.contract_id=c.id AND y.cycle=1
 CROSS JOIN (SELECT 1 AS round,'first_due_at'::text AS field UNION ALL SELECT 2,'second_due_at') AS r
 WHERE y.status='paid' AND y.quote->>r.field IS NOT NULL
 AND EXISTS(SELECT FROM commerce.purchase_events e WHERE e.contract_id=c.id AND e.kind='activated')
), observed AS (
 SELECT w.product_id,w.variant_id,w.round,w.due+interval '168 hours'<=now() AS mature,
 EXISTS(SELECT FROM commerce.purchase_cycles x JOIN commerce.orders o ON o.id=x.order_id
 WHERE x.contract_id=w.id AND x.cycle>1 AND x.status='paid' AND x.due_at>=w.due AND x.due_at<w.due+interval '168 hours'
 AND o.order_state='completed' AND o.completed_at<=w.due+interval '168 hours'
 AND o.funds_state IN ('paid','partially_refunded') AND coalesce(o.refunded_total,0)<o.total_amount) AS fulfilled
 FROM windows w
)
SELECT product_id::bigint,variant_id::bigint,round::int AS renewal,
 count(*) FILTER(WHERE mature)::bigint AS mature_count,count(*) FILTER(WHERE NOT mature)::bigint AS observing_count,
 count(*) FILTER(WHERE mature AND fulfilled)::bigint AS fulfilled_count
FROM observed GROUP BY product_id,variant_id,round ORDER BY product_id,variant_id,round;
