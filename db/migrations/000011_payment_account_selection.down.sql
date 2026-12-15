-- PostgreSQL cannot remove a view column in place. Keep the existing API
-- readers when restoring the previous projection.
ALTER VIEW commerce.payment_grant_status RENAME TO payment_grant_status_with_selection;
CREATE VIEW commerce.payment_grant_status WITH (security_barrier=true) AS
SELECT provider, mode, generation, source, merchant,
       CASE WHEN enrollment_pending THEN 'unavailable' ELSE coalesce(ended, 'active') END AS state
FROM commerce.payment_grants;

DO $$
DECLARE reader record;
BEGIN
  FOR reader IN
    SELECT grantee, is_grantable
    FROM information_schema.table_privileges
    WHERE table_schema = 'commerce' AND table_name = 'payment_grant_status_with_selection'
      AND privilege_type = 'SELECT' AND grantee <> current_user
  LOOP
    EXECUTE format('GRANT SELECT ON commerce.payment_grant_status TO %s %s',
      CASE WHEN reader.grantee = 'PUBLIC' THEN 'PUBLIC' ELSE quote_ident(reader.grantee) END,
      CASE WHEN reader.is_grantable = 'YES' THEN 'WITH GRANT OPTION' ELSE '' END);
  END LOOP;
END $$;
DROP VIEW commerce.payment_grant_status_with_selection;
