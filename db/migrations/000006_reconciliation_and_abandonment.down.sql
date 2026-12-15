DROP INDEX commerce.unattempted_order_deadline;
DROP TRIGGER reconciliation_failure ON commerce.payment_reconciliation_runs;
DROP FUNCTION commerce.report_failed_reconciliation();
DELETE FROM commerce.payment_reconciliation_findings WHERE kind IN ('duplicate_at_provider','run_failed');
ALTER TABLE commerce.payment_reconciliation_findings DROP CONSTRAINT payment_reconciliation_findings_kind_check,
 ADD CHECK (kind IN ('missing_in_ledger','missing_at_provider','amount','currency','status'));
