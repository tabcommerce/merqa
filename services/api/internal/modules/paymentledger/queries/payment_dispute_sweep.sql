-- name: ClaimDisputeSweep :one
-- Move the next receipt's due time before any provider I/O. A crash, empty
-- list or timeout cannot hog the head or permanently remove it from rotation.
UPDATE commerce.payment_captures c SET dispute_sweep_due_at=statement_timestamp()+interval '5 minutes'
FROM (
    SELECT x.id FROM commerce.payment_captures x
    WHERE x.provider=sqlc.arg(provider)::text
      AND x.dispute_sweep_due_at<=statement_timestamp()
      AND EXISTS (SELECT FROM commerce.payment_grants g WHERE g.provider=x.provider
          AND g.mode=x.mode AND g.generation=x.connection_generation AND g.source=x.source AND g.merchant=x.merchant
          AND g.sealed IS NOT NULL)
    ORDER BY x.dispute_sweep_due_at,x.id LIMIT 1 FOR UPDATE OF x SKIP LOCKED
) pick
WHERE c.id=pick.id
RETURNING (SELECT store_id FROM public.store_identity)::uuid AS identity,c.id,c.dispute_revision,c.dispute_observation_seq,c.provider,c.mode,c.source,c.merchant,c.connection_generation,
          c.checkout_id,c.quote_revision,c.attempt_id,c.currency,c.captured_minor,c.payment_reference,
          coalesce(c.provider_order,'')::text AS provider_order;
