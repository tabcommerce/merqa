-- Dedicated payments login only: DB_ROLES=payments=pw_payments. No API, Jobs,
-- Storefront, mirror, provider-relay or shared sealing-key access is needed.
GRANT USAGE ON SCHEMA commerce TO :"role";
GRANT SELECT(provider,mode,generation,source,merchant,sealed,enrollment_pending,renewal_claimed_until,ended,checkout_selection),
      INSERT(provider,mode,generation,source,merchant,enrollment_pending),
      UPDATE(sealed,enrollment_pending,renewal_claimed_until,ended,checkout_selection,checkout_publishable_key) ON commerce.payment_grants TO :"role";
GRANT SELECT(id,currency,captured_minor,original_lines,provider,source,checkout_id,quote_revision,attempt_id,mode,merchant,connection_generation,payment_reference,provider_order,woo_order_id,disputes,dispute_revision,dispute_observation_seq,order_version,woo_hold_reasons,window_epoch,dispute_sweep_due_at),
      INSERT(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,provider_order,currency,captured_minor,woo_order_id,order_version,currency_scale,original_lines),
      UPDATE(disputes,dispute_revision,dispute_observation_seq,dispute_sweep_due_at,order_version,woo_hold_reasons,window_epoch,window_revision,window_method,refund_closed_at,dispute_closed_at) ON commerce.payment_captures TO :"role";
GRANT SELECT(epoch) ON commerce.payment_drain_status TO :"role";
GRANT SELECT(command_id,receipt_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference,woo_refund_id,dispatch_started,expected_version,resend_after),
      INSERT(command_id,receipt_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference,expected_version),
      UPDATE(state,refund_reference,woo_refund_id,dispatch_started,expected_version,resend_after) ON commerce.payment_refunds TO :"role";
GRANT INSERT(event_id,topic,business_key,body,hold_receipt,hold_required), SELECT(event_id,topic,business_key,digest,state,due_at,job_id,wake_hash,recheck_resolved,hold_receipt,hold_required,hold_version),
      UPDATE(wake_hash,recheck_resolved,hold_version) ON commerce.payment_outbox TO :"role";
GRANT SELECT(checkout_id,quote_revision,attempt_id,source,generation,frozen_quote,inventory_identity,consent_subject,consent_version,consent_purpose,consent_granted,cart_change_id,abandon_at,provider,mode,merchant,connection_generation,abandoned_at,provider_ref,woo_order_id,order_version,funds,stock,projection,eligibility,version,created_at,ledger_checkpoint),
    INSERT(checkout_id,quote_revision,attempt_id,source,generation,frozen_quote,inventory_identity,consent_subject,consent_version,consent_purpose,consent_granted,cart_change_id,abandon_at,provider,mode,merchant,connection_generation),
    UPDATE(provider_ref,woo_order_id,order_version,funds,stock,projection,eligibility,version,abandoned_at,ledger_checkpoint)
    ON commerce.checkout_attempts TO :"role";
GRANT SELECT(checkout_id,quote_revision,attempt_id,command_id,operation,semantic_digest,expected_version,actor,actor_id,reason,expected_holds,expected_order_version,original_receipt,state,lease_id,lease_until,provider_receipt,woo_receipt,created_at,completed_at,native_permit_hash,admission_request,admission_source,admission_mode,admission_at,admission_result,admission_result_at,source_cool_until,store_attack_until),
    INSERT(checkout_id,quote_revision,attempt_id,command_id,operation,semantic_digest,expected_version,actor,actor_id,reason,expected_holds,expected_order_version,original_receipt),
    UPDATE(state,lease_id,lease_until,provider_receipt,woo_receipt,completed_at,native_permit_hash,native_claimed,admission_request,admission_source,admission_mode,admission_at,admission_result,admission_result_at,source_cool_until,store_attack_until)
    ON commerce.checkout_commands TO :"role";
GRANT SELECT(checkout_id,quote_revision,attempt_id,current_policy) ON commerce.checkout_policy_witnesses TO :"role";
-- A refund or hold is written against the native order's current version; nothing else of the order is readable here.
GRANT SELECT(id,version) ON commerce.orders TO :"role";

GRANT SELECT(store_id) ON :"schema".store_identity TO :"role";

GRANT SELECT(holder,fence) ON :"schema".runtime_lease TO :"role";
GRANT SELECT(id,provider,mode,merchant,window_start,window_end,status,failure,started_at,finished_at) ON commerce.payment_reconciliation_runs TO :"role";
GRANT INSERT(provider,mode,merchant,window_start,window_end,status) ON commerce.payment_reconciliation_runs TO :"role";
GRANT UPDATE(status,failure,finished_at) ON commerce.payment_reconciliation_runs TO :"role";
GRANT SELECT(id,provider,mode,merchant,provider_txn_id,kind,ledger_ref,expected,actual,occurred_at,status,first_seen_at,last_seen_at) ON commerce.payment_reconciliation_findings TO :"role";
GRANT INSERT(provider,mode,merchant,provider_txn_id,kind,ledger_ref,expected,actual,occurred_at) ON commerce.payment_reconciliation_findings TO :"role";
GRANT UPDATE(expected,actual,ledger_ref,occurred_at,status,last_seen_at) ON commerce.payment_reconciliation_findings TO :"role";
GRANT SELECT(recorded_at) ON commerce.payment_captures TO :"role";
GRANT SELECT(created_at) ON commerce.payment_refunds TO :"role";
GRANT SELECT(quarantined) ON :"schema".store_restore_state TO :"role";
