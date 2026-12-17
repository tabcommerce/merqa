package bootstrap

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var errPaymentRole = errors.New("payment database role has elevated or non-payment privileges, or does not match the session login")

func checkPaymentDatabaseRole(ctx context.Context, conn *pgx.Conn) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := conn.Exec(ctx, paymentCatalogSearchPath); err != nil {
		return errPaymentRole
	}
	var restricted bool
	if err := conn.QueryRow(ctx, paymentRoleRestricted, conn.Config().User).Scan(&restricted); err != nil || !restricted {
		return errPaymentRole
	}
	return nil
}

const paymentCatalogSearchPath = `SET search_path TO pg_catalog, pg_temp`

// Compare effective column grants (including PUBLIC) in both directions. Table
// grants also cover future columns, so even a table grant on a ledger is refused.
// Resolve names only in the catalog and the explicit ledger namespace.
const paymentRoleRestricted = `
WITH login AS (
  SELECT oid FROM pg_roles
  WHERE rolname = session_user AND rolcanlogin
    AND NOT (rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls)
), app_schemas AS (
  SELECT oid, nspowner FROM pg_namespace
  WHERE nspname !~ '^pg_' AND nspname <> 'information_schema'
), expected AS (
  SELECT to_regclass(rel)::oid AS rel, privilege, unnest(string_to_array(cols,',')) AS col
  FROM (VALUES
    ('commerce.purchase_settings','SELECT','singleton,enrolling,notices,charging,extensions,quarantined,updated_at'),
    ('commerce.purchase_settings','UPDATE','updated_at'),
    ('commerce.purchase_plans','SELECT','id,product_id,variant_id,market_id,currency,current_version,enrolling,frozen,created_at,updated_at'),
    ('commerce.purchase_plans','UPDATE','updated_at'),
    ('commerce.purchase_plan_versions','SELECT','plan_id,version,weeks,discount_bps,shipping_method,terms,created_at'),
    ('commerce.purchase_contracts','SELECT','id,customer_id,plan_id,plan_version,quantity,timezone,anchor_date,local_time,weeks,next_due_at,status,version,block_reason,authorization_version,created_at,updated_at'),
    ('commerce.purchase_contracts','UPDATE','status,version,block_reason,next_due_at,authorization_version,updated_at'),
    ('commerce.purchase_cycles','SELECT','contract_id,cycle,due_at,contract_version,authorization_version,status,notice_quote,notice_at,notice_receipt,notice_deadline,quote,intent,order_id,checkout_id,block_reason,lease_id,lease_until,admitted_at,next_check_at,created_at,updated_at'),
    ('commerce.purchase_cycles','UPDATE','status,block_reason,admitted_at,next_check_at,updated_at'),
    ('commerce.recurring_authorizations','SELECT','contract_id,version,terms,locale,unit_cap,shipping_cap,total_cap,accepted_at,revoked_at'),
    ('commerce.purchase_events','INSERT','id,contract_id,version,cycle,kind,actor,reason'),
    ('commerce.recurring_bindings','SELECT','contract_id,authorization_version,source,merchant,mode,connection_generation,customer_ref,method_ref,setup_ref,updated_at'),
    ('commerce.recurring_bindings','INSERT','contract_id,authorization_version,source,merchant,mode,connection_generation,customer_ref,method_ref,setup_ref,updated_at'),
    ('commerce.recurring_bindings','UPDATE','method_ref,setup_ref,updated_at'),
    ('commerce.purchase_attempts','SELECT','contract_id,cycle,attempt,provider_ref,status,admitted_at,updated_at'),
    ('commerce.purchase_attempts','INSERT','contract_id,cycle,attempt,provider_ref,status,admitted_at,updated_at'),
    ('commerce.purchase_attempts','UPDATE','status,provider_ref,admitted_at,updated_at'),
    ('commerce.payment_reconciliation_runs','SELECT','id,provider,mode,merchant,window_start,window_end,status,failure,started_at,finished_at'),
    ('commerce.payment_reconciliation_runs','INSERT','provider,mode,merchant,window_start,window_end,status'),
    ('commerce.payment_reconciliation_runs','UPDATE','status,failure,finished_at'),
    ('commerce.payment_reconciliation_findings','SELECT','id,provider,mode,merchant,provider_txn_id,kind,ledger_ref,expected,actual,occurred_at,status,first_seen_at,last_seen_at'),
    ('commerce.payment_reconciliation_findings','INSERT','provider,mode,merchant,provider_txn_id,kind,ledger_ref,expected,actual,occurred_at'),
    ('commerce.payment_reconciliation_findings','UPDATE','expected,actual,ledger_ref,occurred_at,status,last_seen_at'),
    ('public.store_identity','SELECT','store_id'),
    ('public.store_restore_state','SELECT','quarantined'),
    ('public.runtime_lease','SELECT','holder,fence'),
    ('commerce.checkout_attempts','SELECT','checkout_id,quote_revision,attempt_id,source,generation,frozen_quote,inventory_identity,consent_subject,consent_version,consent_purpose,consent_granted,cart_change_id,abandon_at,provider,mode,merchant,connection_generation,abandoned_at,provider_ref,woo_order_id,order_version,funds,stock,projection,eligibility,version,created_at,ledger_checkpoint'),
    ('commerce.checkout_attempts','INSERT','checkout_id,quote_revision,attempt_id,source,generation,frozen_quote,inventory_identity,consent_subject,consent_version,consent_purpose,consent_granted,cart_change_id,abandon_at,provider,mode,merchant,connection_generation'),
    ('commerce.checkout_attempts','UPDATE','provider_ref,woo_order_id,order_version,funds,stock,projection,eligibility,version,abandoned_at,ledger_checkpoint'),
    ('commerce.checkout_commands','SELECT','checkout_id,quote_revision,attempt_id,command_id,operation,semantic_digest,expected_version,actor,actor_id,reason,expected_holds,expected_order_version,original_receipt,state,lease_id,lease_until,provider_receipt,woo_receipt,created_at,completed_at,native_permit_hash,admission_request,admission_source,admission_mode,admission_at,admission_result,admission_result_at,source_cool_until,store_attack_until'),
    ('commerce.checkout_commands','INSERT','checkout_id,quote_revision,attempt_id,command_id,operation,semantic_digest,expected_version,actor,actor_id,reason,expected_holds,expected_order_version,original_receipt'),
    ('commerce.checkout_commands','UPDATE','state,lease_id,lease_until,provider_receipt,woo_receipt,completed_at,native_permit_hash,native_claimed,admission_request,admission_source,admission_mode,admission_at,admission_result,admission_result_at,source_cool_until,store_attack_until'),
    ('commerce.payment_grants','SELECT','provider,mode,generation,source,merchant,sealed,enrollment_pending,renewal_claimed_until,ended,checkout_selection'),
    ('commerce.payment_grants','INSERT','provider,mode,generation,source,merchant,enrollment_pending'),
    ('commerce.payment_grants','UPDATE','sealed,enrollment_pending,renewal_claimed_until,ended,checkout_selection,checkout_publishable_key'),
    ('commerce.payment_captures','SELECT','id,currency,captured_minor,original_lines,provider,source,checkout_id,quote_revision,attempt_id,mode,merchant,connection_generation,payment_reference,provider_order,woo_order_id,disputes,dispute_revision,dispute_observation_seq,order_version,woo_hold_reasons,window_epoch,dispute_sweep_due_at,recorded_at'),
    ('commerce.payment_captures','INSERT','id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,provider_order,currency,captured_minor,woo_order_id,order_version,currency_scale,original_lines'),
    ('commerce.payment_captures','UPDATE','disputes,dispute_revision,dispute_observation_seq,dispute_sweep_due_at,order_version,woo_hold_reasons,window_epoch,window_revision,window_method,refund_closed_at,dispute_closed_at'),
    ('commerce.checkout_policy_witnesses','SELECT','checkout_id,quote_revision,attempt_id,current_policy'),
    ('commerce.orders','SELECT','id,version'),
    ('commerce.payment_drain_status','SELECT','epoch'),
    ('commerce.payment_refunds','SELECT','command_id,receipt_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference,woo_refund_id,dispatch_started,expected_version,resend_after,created_at'),
    ('commerce.payment_refunds','INSERT','command_id,receipt_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference,expected_version'),
    ('commerce.payment_refunds','UPDATE','state,refund_reference,woo_refund_id,dispatch_started,expected_version,resend_after'),
    ('commerce.payment_outbox','SELECT','event_id,topic,business_key,digest,state,due_at,job_id,wake_hash,recheck_resolved,hold_receipt,hold_required,hold_version'),
    ('commerce.payment_outbox','UPDATE','wake_hash,recheck_resolved,hold_version'),
    ('commerce.payment_outbox','INSERT','event_id,topic,business_key,body,hold_receipt,hold_required')
  ) AS grants(rel,privilege,cols)
), actual AS (
  SELECT c.oid AS rel, p.privilege, a.attname::text AS col
  FROM pg_class c JOIN app_schemas s ON s.oid=c.relnamespace
  JOIN pg_attribute a ON a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped
  CROSS JOIN (VALUES ('SELECT'),('INSERT'),('UPDATE'),('REFERENCES')) p(privilege)
  WHERE c.relkind IN ('r','p','v','m','f') AND has_any_column_privilege(c.oid,p.privilege)
    AND has_column_privilege(c.oid,a.attnum,p.privilege)
)
SELECT session_user::text = $1 AND current_user = session_user AND EXISTS (
  SELECT FROM login
  WHERE has_schema_privilege(to_regnamespace('commerce'),'USAGE')
    AND NOT EXISTS (SELECT * FROM expected EXCEPT SELECT * FROM actual)
    AND NOT EXISTS (SELECT * FROM actual EXCEPT SELECT * FROM expected)
    AND NOT EXISTS (SELECT FROM pg_auth_members WHERE member = login.oid)
    AND NOT EXISTS (SELECT FROM pg_database WHERE datname = current_database() AND datdba = login.oid)
    AND NOT has_database_privilege(current_database(), 'CREATE')
    AND NOT EXISTS (
      SELECT FROM app_schemas s WHERE s.nspowner = login.oid OR has_schema_privilege(s.oid, 'CREATE')
    )
    AND NOT EXISTS (
      SELECT FROM pg_class c JOIN app_schemas s ON s.oid = c.relnamespace
      WHERE c.relowner = login.oid OR CASE
        WHEN c.relkind = 'S' THEN has_sequence_privilege(c.oid, 'USAGE, SELECT, UPDATE')
        WHEN c.relkind IN ('r', 'p', 'v', 'm', 'f') THEN
          has_table_privilege(c.oid, 'SELECT, INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER, MAINTAIN')
          OR has_any_column_privilege(c.oid, 'SELECT WITH GRANT OPTION, INSERT WITH GRANT OPTION, UPDATE WITH GRANT OPTION, REFERENCES WITH GRANT OPTION')
        ELSE false END
    )
    AND NOT EXISTS (
      SELECT FROM pg_proc p JOIN app_schemas s ON s.oid = p.pronamespace
      WHERE p.proowner = login.oid OR (p.prosecdef AND p.prorettype NOT IN ('trigger'::regtype, 'event_trigger'::regtype)
        AND has_schema_privilege(s.oid, 'USAGE') AND has_function_privilege(p.oid, 'EXECUTE'))
    )
)`

// ProbePaymentRole performs the payment process' startup role check for offline maintenance.
func ProbePaymentRole(ctx context.Context, dsn, role, identity string) error {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || role == "" || cfg.User != role {
		return errPaymentRole
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return errPaymentRole
	}
	defer conn.Close(ctx)
	if err := checkPaymentDatabaseRole(ctx, conn); err != nil {
		return err
	}
	id, err := sqlc.New(conn).ArchivePaymentIdentity(ctx)
	want, parseErr := uuid.Parse(identity)
	if err != nil || parseErr != nil || id != want {
		return errPaymentRole
	}
	return nil
}
