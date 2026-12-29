-- name: LockCheckoutAdmission :exec
-- A separate statement makes the next read see the preceding admission's commit.
SELECT pg_advisory_xact_lock(hashtextextended((SELECT store_id FROM public.store_identity)::text, 93871));

-- name: CheckoutAdmissionWindow :one
SELECT count(*) FILTER(WHERE c.admission_source=sqlc.arg(source)::bytea AND (c.operation='prepare')=sqlc.arg(preparing)::boolean AND c.admission_at>statement_timestamp()-interval '1 minute')::int AS recent,
 coalesce(ceil(extract(epoch FROM max(c.source_cool_until) FILTER(WHERE c.admission_source=sqlc.arg(source)::bytea AND c.source_cool_until>statement_timestamp())-statement_timestamp())),0)::int AS cool_seconds,
 coalesce(ceil(extract(epoch FROM min(c.admission_at) FILTER(WHERE c.admission_source=sqlc.arg(source)::bytea AND (c.operation='prepare')=sqlc.arg(preparing)::boolean AND c.admission_at>statement_timestamp()-interval '1 minute')+interval '1 minute'-statement_timestamp())),0)::int AS rate_seconds,
 coalesce(bool_or(c.store_attack_until>statement_timestamp()),false)::boolean AS attack,
 count(*) FILTER(WHERE c.operation='charge' AND c.admission_at BETWEEN statement_timestamp()-interval '10 minutes' AND statement_timestamp()-interval '2 minutes')::int AS online,
 count(*) FILTER(WHERE c.operation='charge' AND c.admission_at BETWEEN statement_timestamp()-interval '10 minutes' AND statement_timestamp()-interval '2 minutes' AND c.admission_result IS DISTINCT FROM 'paid')::int AS unpaid
FROM commerce.checkout_commands c WHERE c.admission_mode=sqlc.arg(mode) AND
(c.admission_at>statement_timestamp()-interval '10 minutes' OR c.source_cool_until>statement_timestamp() OR c.store_attack_until>statement_timestamp());

-- name: MarkCheckoutAdmission :execrows
UPDATE commerce.checkout_commands SET admission_request=sqlc.arg(request)::uuid,admission_source=sqlc.arg(source)::bytea,admission_mode=sqlc.arg(mode),
 admission_at=statement_timestamp(),
 state=CASE WHEN operation='payment_admission' THEN 'completed' ELSE state END,
 completed_at=CASE WHEN operation='payment_admission' THEN statement_timestamp() ELSE completed_at END,
 store_attack_until=CASE WHEN sqlc.arg(low_conversion)::boolean THEN statement_timestamp()+interval '30 minutes' ELSE store_attack_until END
WHERE command_id=sqlc.arg(command_id) AND admission_request IS NULL AND clock_timestamp()<sqlc.arg(expires)::timestamptz
 AND ((operation IN ('charge','capture','reconfirm') AND state='claimed' AND lease_until>clock_timestamp()) OR (operation IN ('prepare','payment_admission') AND state='pending' AND admission_source IS NULL));

-- name: CheckoutAdmissionOutcome :execrows
-- Attribute each terminal original payment once, including a later webhook/recheck
-- observation of a command whose initial response was lost.
UPDATE commerce.checkout_commands command SET admission_result=sqlc.arg(result), admission_result_at=statement_timestamp()
WHERE command.checkout_id=sqlc.arg(checkout_id) AND command.quote_revision=sqlc.arg(quote_revision)
 AND command.attempt_id=sqlc.arg(attempt_id) AND command.operation='charge' AND command.admission_result IS NULL
 AND (admission_source IS NOT NULL OR EXISTS(
  -- Worker charges have no browser source. Persist only the confirmed
  -- outcome on the original admitted renewal for the native retry fence.
  SELECT FROM commerce.purchase_cycles y
  JOIN commerce.purchase_attempts x ON (x.contract_id,x.cycle)=(y.contract_id,y.cycle)
  JOIN commerce.checkout_attempts a ON a.checkout_id=y.checkout_id AND a.provider_ref=x.provider_ref
  WHERE y.checkout_id=sqlc.arg(checkout_id) AND y.cycle>1 AND y.admitted_at IS NOT NULL
   AND x.attempt=1 AND x.attempt=sqlc.arg(attempt_id) AND a.attempt_id=x.attempt
   AND a.quote_revision=sqlc.arg(quote_revision) AND x.admitted_at IS NOT NULL));

-- name: UpdateCheckoutDeclineWindows :exec
WITH original AS (
 SELECT c.admission_source,c.admission_mode FROM commerce.checkout_commands c
 WHERE c.checkout_id=sqlc.arg(checkout_id) AND c.quote_revision=sqlc.arg(quote_revision) AND c.attempt_id=sqlc.arg(attempt_id)
 AND c.operation='charge' AND c.admission_result='declined'
), recent AS (
 SELECT count(*) FILTER(WHERE c.admission_result='declined' AND c.admission_source=o.admission_source AND c.admission_result_at>statement_timestamp()-interval '1 hour') AS by_source,
 count(*) FILTER(WHERE c.admission_result='declined' AND c.admission_result_at>statement_timestamp()-interval '10 minutes') AS declines,
 count(*) FILTER(WHERE c.admission_result_at>statement_timestamp()-interval '10 minutes') AS known,
 max(c.source_cool_until) FILTER(WHERE c.admission_source=o.admission_source) AS last_cool,
 max(c.store_attack_until) AS last_attack
 FROM commerce.checkout_commands c JOIN original o ON o.admission_mode=c.admission_mode
 WHERE (c.admission_result_at>statement_timestamp()-interval '1 hour' OR c.source_cool_until>statement_timestamp()-interval '1 day' OR c.store_attack_until>statement_timestamp()-interval '2 hours')
)
UPDATE commerce.checkout_commands c SET
 source_cool_until=CASE WHEN r.by_source>=5 THEN statement_timestamp()+CASE WHEN r.last_cool>statement_timestamp()-interval '1 day' THEN interval '1 hour' ELSE interval '10 minutes' END END,
 store_attack_until=CASE WHEN r.declines>=15 AND r.declines*10>=r.known*7 THEN greatest(r.last_attack,statement_timestamp()+CASE WHEN r.last_attack<=statement_timestamp() AND r.last_attack>statement_timestamp()-interval '2 hours' THEN interval '2 hours' ELSE interval '30 minutes' END) ELSE c.store_attack_until END
FROM recent r WHERE c.checkout_id=sqlc.arg(checkout_id) AND c.quote_revision=sqlc.arg(quote_revision)
 AND c.attempt_id=sqlc.arg(attempt_id) AND c.operation='charge';

-- name: LatchCheckoutConversionAttack :execrows
-- The triggering purchase may have been denied and rolled back. Retain the
-- attack deadline on an existing contributing charge without taking its lease.
WITH anchor AS (
 SELECT c.command_id FROM commerce.checkout_commands c
 WHERE c.admission_mode=sqlc.arg(mode) AND c.operation='charge'
 AND c.admission_at BETWEEN sqlc.arg(detected)::timestamptz-interval '10 minutes' AND sqlc.arg(detected)::timestamptz-interval '2 minutes'
 ORDER BY c.admission_at LIMIT 1 FOR NO KEY UPDATE SKIP LOCKED
)
UPDATE commerce.checkout_commands c SET store_attack_until=greatest(c.store_attack_until,sqlc.arg(detected)::timestamptz+interval '30 minutes')
FROM anchor a WHERE c.command_id=a.command_id;

-- name: JournalCheckoutAdmissionRetry :execrows
-- A proven-unsent financial command keeps its provider idempotency key. A
-- fresh claim still consumes a separate admission slot and signed request.
INSERT INTO commerce.checkout_commands(checkout_id,quote_revision,attempt_id,command_id,semantic_digest,operation,expected_version,actor)
SELECT c.checkout_id,c.quote_revision,c.attempt_id,sqlc.arg(request)::uuid,
 sha256(uuid_send(c.command_id)||uuid_send(sqlc.arg(request)::uuid)),'payment_admission',c.expected_version,'payments'
FROM commerce.checkout_commands c WHERE c.command_id=sqlc.arg(command_id)
 AND c.operation IN ('charge','capture','reconfirm') AND c.state='claimed' AND c.lease_until>clock_timestamp() AND c.admission_request IS NOT NULL
ON CONFLICT DO NOTHING;

-- name: LockCheckoutSelectedGrant :one
-- The selection cannot be disabled or revoked between this check and the
-- financial admission commit. Servicing reads never acquire this permit.
SELECT true::boolean AS selected
FROM commerce.checkout_attempts a
JOIN commerce.payment_grants g ON (g.provider,g.mode,g.generation,g.source,g.merchant)=
    (a.provider,a.mode,a.connection_generation,a.source,a.merchant)
WHERE a.checkout_id=$1 AND a.quote_revision=$2 AND a.attempt_id=$3
  AND g.checkout_selection='selected' AND g.sealed IS NOT NULL AND g.ended IS NULL AND NOT g.enrollment_pending
FOR SHARE OF g;

-- name: LockCheckoutPolicyFields :exec
-- Same lock as the translation writer, including set/clear of an absent field.
SELECT pg_advisory_xact_lock_shared(hashtextextended(CAST((SELECT store_id FROM public.store_identity) AS text),1967));

-- name: CheckoutPolicyCurrent :one
SELECT (w.current_policy AND NOT EXISTS (
 SELECT FROM commerce.checkout_attempts a JOIN commerce.payment_captures c ON c.checkout_id=a.checkout_id
 WHERE a.checkout_id=w.checkout_id AND a.quote_revision=w.quote_revision AND a.attempt_id=w.attempt_id
 AND a.frozen_quote#>>'{Quote,payment_part}'='balance'
 AND (jsonb_path_exists(c.disputes,'$.* ? (@ != "cleared")')
      OR EXISTS(SELECT FROM commerce.payment_refunds r WHERE r.receipt_id=c.id AND r.state<>'failed'))
))::boolean AS current_policy FROM commerce.checkout_policy_witnesses w
WHERE w.checkout_id=$1 AND w.quote_revision=$2 AND w.attempt_id=$3;
