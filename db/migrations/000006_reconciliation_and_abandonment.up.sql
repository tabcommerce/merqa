ALTER TABLE commerce.payment_reconciliation_findings DROP CONSTRAINT payment_reconciliation_findings_kind_check,
 ADD CHECK (kind IN ('missing_in_ledger','missing_at_provider','amount','currency','status','duplicate_at_provider','run_failed'));

-- Every transition to failed, including an orphaned account, queues the
-- existing owner notification in the transaction that records the outcome.
CREATE FUNCTION commerce.report_failed_reconciliation() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog AS $$
BEGIN
 INSERT INTO commerce.payment_reconciliation_findings(provider,mode,merchant,provider_txn_id,kind,actual,occurred_at)
 VALUES(NEW.provider,NEW.mode,NEW.merchant,'run:'||gen_random_uuid(),'run_failed',jsonb_build_object('run_id',NEW.id,'reason',NEW.failure),NEW.finished_at);
 RETURN NEW;
END $$;
CREATE TRIGGER reconciliation_failure AFTER UPDATE OF status ON commerce.payment_reconciliation_runs
 FOR EACH ROW WHEN (OLD.status='running' AND NEW.status='failed') EXECUTE FUNCTION commerce.report_failed_reconciliation();

CREATE INDEX unattempted_order_deadline ON commerce.orders(created_at,id)
 WHERE checkout_id IS NOT NULL AND payment_method IN ('merqa_stripe','merqa_paypal')
 AND order_state='pending' AND funds_state='unpaid' AND stock_state='none';
