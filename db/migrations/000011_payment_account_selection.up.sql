-- Owner-facing account management uses the existing credential-free projection.
CREATE OR REPLACE VIEW commerce.payment_grant_status WITH (security_barrier=true) AS
SELECT provider, mode, generation, source, merchant,
       CASE WHEN enrollment_pending THEN 'unavailable' ELSE coalesce(ended, 'active') END AS state,
       checkout_selection
FROM commerce.payment_grants;
