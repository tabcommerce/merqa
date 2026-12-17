-- name: ScheduleRenewals :exec
-- The contract row serializes allocation, including after a skipped cycle.
WITH ready AS (
 SELECT c.id,c.next_due_at,c.version,c.authorization_version
 FROM commerce.purchase_contracts c JOIN commerce.purchase_plans p ON p.id=c.plan_id
 CROSS JOIN commerce.purchase_settings s
 WHERE c.status='active' AND c.block_reason='' AND NOT p.frozen AND s.notices AND NOT s.quarantined
 AND c.next_due_at<=now()+interval '96 hours'
 AND NOT EXISTS(SELECT FROM commerce.purchase_cycles y WHERE y.contract_id=c.id
 AND (y.status IN ('scheduled','notified','blocked','pending','admitted','processing') OR (y.status='paid' AND y.next_check_at IS NOT NULL)))
 ORDER BY c.next_due_at,c.id LIMIT 32 FOR UPDATE OF c SKIP LOCKED
)
INSERT INTO commerce.purchase_cycles(contract_id,cycle,contract_version,authorization_version,due_at,notice_deadline,status,next_check_at)
SELECT r.id,(SELECT coalesce(max(x.cycle),1)+1 FROM commerce.purchase_cycles x WHERE x.contract_id=r.id),
 r.version,r.authorization_version,r.next_due_at,r.next_due_at-interval '72 hours','scheduled',now() FROM ready r
ON CONFLICT DO NOTHING;

-- name: ClaimRenewal :one
SELECT sqlc.embed(c),sqlc.embed(y),sqlc.embed(a),s.charging,s.notices,p.frozen,
 coalesce((SELECT title FROM commerce.products WHERE id=p.product_id),'')::text AS item,
 concat_ws(', ',nullif(c.address->>'city',''),nullif(c.address->>'country',''))::text AS destination,
 coalesce(k.email,'')::text AS recipient, coalesce((SELECT host FROM domains WHERE is_primary),'')::text AS host,
 now()::timestamptz AS db_now,coalesce((SELECT x.block_reason='shortage' FROM commerce.purchase_cycles x
 WHERE x.contract_id=c.id AND x.cycle<y.cycle ORDER BY x.cycle DESC LIMIT 1),false)::boolean AS prior_shortage
FROM commerce.purchase_cycles y
JOIN commerce.purchase_contracts c ON c.id=y.contract_id
JOIN commerce.purchase_plans p ON p.id=c.plan_id
JOIN commerce.recurring_authorizations a ON (a.contract_id,a.version)=(c.id,c.authorization_version)
LEFT JOIN commerce.customers k ON k.id=c.customer_id
CROSS JOIN commerce.purchase_settings s
WHERE NOT s.quarantined AND y.next_check_at<=now()
 AND (y.status IN ('scheduled','notified','paid') OR (y.status='blocked' AND y.block_reason IN ('shortage','stock_available'))
 OR (y.status='pending' AND y.admitted_at IS NULL))
ORDER BY y.next_check_at,y.contract_id LIMIT 1 FOR UPDATE OF c,y SKIP LOCKED FOR SHARE OF p,s SKIP LOCKED;

-- name: LeaseRenewalNotice :exec
UPDATE commerce.purchase_cycles SET notice_quote = @quote::jsonb, lease_id = @lease::uuid,
 lease_until=now()+interval '5 minutes',next_check_at=now()+interval '5 minutes',updated_at=now()
WHERE contract_id = @contract::uuid AND cycle = @seq::int;

-- name: ConfirmRenewalNotice :execrows
UPDATE commerce.purchase_cycles y SET status='notified',notice_at=clock_timestamp(),notice_receipt = @receipt::text,
 next_check_at=y.due_at,lease_id=NULL,lease_until=NULL,updated_at=now()
FROM commerce.purchase_contracts c,commerce.purchase_settings s,commerce.purchase_plans p,commerce.customers k
WHERE y.contract_id=c.id AND y.cycle = @seq::int AND c.id = @contract::uuid AND y.lease_id = @lease::uuid
 AND c.status='active' AND c.version=y.contract_version AND c.authorization_version=y.authorization_version
 AND c.block_reason='' AND y.status='scheduled' AND clock_timestamp()<=y.notice_deadline AND y.lease_until>clock_timestamp()
 AND s.notices AND NOT s.quarantined AND p.id=c.plan_id AND NOT p.frozen AND k.id=c.customer_id AND k.email = @recipient::text;

-- name: RenewalPayment :exec
UPDATE commerce.purchase_cycles SET status='pending',quote = @quote::jsonb,intent = @intent::jsonb,
 order_id = @purchase::bigint,checkout_id = @checkout::text,next_check_at=due_at+interval '6 hours',updated_at=now()
 WHERE contract_id = @contract::uuid AND cycle = @seq::int;

-- name: ResolveRenewal :exec
WITH changed AS (
 UPDATE commerce.purchase_cycles y SET status = @state::text,block_reason = @reason::text,next_check_at=sqlc.narg(recheck)::timestamptz,
 lease_id=NULL,lease_until=NULL,updated_at=now()
 WHERE y.contract_id = @contract::uuid AND y.cycle = @seq::int
 RETURNING y.contract_id,y.cycle
), advanced AS (
 UPDATE commerce.purchase_contracts c SET version=c.version+1,updated_at=now(),status = @contract_state::text,
 block_reason = @block::text,next_due_at=sqlc.narg(next_due)::timestamptz
 FROM changed y WHERE c.id=y.contract_id RETURNING c.id,c.version,y.cycle
)
INSERT INTO commerce.purchase_events(contract_id,version,cycle,kind,actor,reason)
SELECT id,version,cycle,@kind::text,'worker',@reason::text FROM advanced WHERE @kind::text<>'';

-- name: RetireRenewalCheck :exec
UPDATE commerce.purchase_cycles SET next_check_at=NULL WHERE contract_id=$1 AND cycle=$2;

-- name: RejectRenewalNotice :exec
WITH failed AS (
 UPDATE commerce.purchase_cycles y SET status='blocked',block_reason='notice_failed',next_check_at=NULL,lease_id=NULL,lease_until=NULL,updated_at=now()
 WHERE y.contract_id = @contract::uuid AND y.cycle = @seq::int AND y.lease_id = @lease::uuid AND y.status='scheduled'
 RETURNING y.contract_id,y.contract_version,y.cycle
), stopped AS (
 UPDATE commerce.purchase_contracts c SET version=c.version+1,block_reason='notice_failed',updated_at=now()
 FROM failed y WHERE c.id=y.contract_id AND c.version=y.contract_version AND c.status='active' RETURNING c.id,c.version,y.cycle
)
INSERT INTO commerce.purchase_events(contract_id,version,cycle,kind,actor,reason)
SELECT id,version,cycle,'attention','worker','notice_failed' FROM stopped;

-- name: LeasePurchaseUpdate :one
WITH next_mail AS (
 SELECT e.id FROM commerce.purchase_events e CROSS JOIN commerce.purchase_settings s
 WHERE e.mail_done_at IS NULL AND coalesce(e.mail_lease_until,e.created_at)<=now() AND s.notices AND NOT s.quarantined
 ORDER BY e.created_at,e.id LIMIT 1 FOR UPDATE OF e SKIP LOCKED
)
UPDATE commerce.purchase_events e SET mail_lease_until=now()+interval '5 minutes'
FROM commerce.purchase_contracts c LEFT JOIN commerce.customers k ON k.id=c.customer_id
WHERE e.id IN (SELECT id FROM next_mail) AND c.id=e.contract_id
RETURNING e.id,e.kind,e.reason,e.version,c.version AS current_version,coalesce(k.email,'')::text AS recipient,
 coalesce((SELECT host FROM domains WHERE is_primary),'')::text AS host;

-- name: FinishPurchaseUpdate :exec
UPDATE commerce.purchase_events SET mail_done_at=now(),mail_lease_until=NULL WHERE id=$1;

-- name: AdvancePaidRenewal :exec
-- Settlement already advanced the contract version and recorded the event.
WITH settled AS (
 UPDATE commerce.purchase_cycles SET next_check_at=NULL
 WHERE contract_id = @contract::uuid AND cycle = @seq::int AND status='paid'
 RETURNING contract_id,due_at
)
UPDATE commerce.purchase_contracts c SET next_due_at = @next_due::timestamptz,updated_at=now()
FROM settled y WHERE c.id=y.contract_id AND c.status='active' AND c.next_due_at=y.due_at;
