BEGIN;
SET LOCAL check_function_bodies = false;
CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;
CREATE EXTENSION IF NOT EXISTS btree_gin WITH SCHEMA public;
CREATE SCHEMA commerce;

SET LOCAL search_path TO commerce, public;

CREATE TABLE public.runtime_lease (
    slot text PRIMARY KEY CHECK (slot IN ('web','worker')),
    holder text NOT NULL,
    fence bigint NOT NULL CHECK (fence >= 0),
    expires_at timestamptz NOT NULL
);

-- A restricted migration login uses the pre-provisioned role via SET ROLE.
-- Superuser bootstrap creates the role only when absent. Existing principals
-- are never promoted by a store migration.
DO $bootstrap$
BEGIN
    IF to_regrole('merqa_runtime_fencer') IS NULL THEN
        IF NOT (SELECT rolsuper FROM pg_roles WHERE rolname=current_user) THEN
            RAISE insufficient_privilege USING MESSAGE='runtime fencing requires the provisioned merqa_runtime_fencer role';
        END IF;
        BEGIN
            CREATE ROLE merqa_runtime_fencer NOLOGIN NOSUPERUSER;
            GRANT pg_read_all_stats, pg_signal_backend TO merqa_runtime_fencer;
        EXCEPTION WHEN duplicate_object OR unique_violation THEN
            NULL; -- Another store can bootstrap the same cluster concurrently.
        END;
    END IF;
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname='merqa_runtime_fencer'
        AND NOT rolcanlogin AND NOT rolsuper
        AND pg_has_role(oid,'pg_read_all_stats','USAGE') AND pg_has_role(oid,'pg_signal_backend','USAGE')) THEN
        RAISE insufficient_privilege USING MESSAGE='runtime fencing requires NOLOGIN merqa_runtime_fencer with inherited pg_read_all_stats and pg_signal_backend';
    END IF;
END $bootstrap$;
GRANT USAGE ON SCHEMA public TO merqa_runtime_fencer;
GRANT SELECT(slot,holder,fence), UPDATE(fence) ON public.runtime_lease TO merqa_runtime_fencer;

-- Core logins may reap only stale, tagged sessions of this database and slot.
-- The combined server's core pool is tagged with both slots.
CREATE FUNCTION public.retire_runtime_sessions(wanted_slot text, current_holder text, epoch bigint)
RETURNS void LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE stale record;
BEGIN
    IF current_user <> 'merqa_runtime_fencer'
        OR NOT pg_has_role(current_user,'pg_read_all_stats','USAGE')
        OR NOT pg_has_role(current_user,'pg_signal_backend','USAGE')
        OR NOT has_function_privilege(current_user,'pg_catalog.pg_terminate_backend(integer,bigint)','EXECUTE') THEN
        RAISE insufficient_privilege USING MESSAGE='runtime fencing requires visibility and termination privileges for merqa_runtime_fencer';
    END IF;
    PERFORM 1 FROM public.runtime_lease WHERE slot=wanted_slot AND holder=current_holder AND fence=epoch FOR SHARE;
    IF NOT FOUND THEN RAISE EXCEPTION 'runtime lease lost'; END IF;
    FOR stale IN SELECT a.pid FROM pg_catalog.pg_stat_activity a
        WHERE a.datid=(SELECT oid FROM pg_catalog.pg_database WHERE datname=current_database())
        AND a.backend_type='client backend' AND a.pid<>pg_backend_pid()
        AND a.application_name ~ '^merqa:(web:[0-9]{1,19}(,worker:[0-9]{1,19})?|worker:[0-9]{1,19})$'
        AND EXISTS (SELECT FROM regexp_matches(a.application_name, '(?:^merqa:|,)(web|worker):([0-9]{1,19})(?=,|$)', 'g') m
                    WHERE m[1]=wanted_slot AND m[2]::numeric<epoch)
    LOOP
        IF NOT pg_catalog.pg_terminate_backend(stale.pid,5000) THEN
            PERFORM pg_catalog.pg_stat_clear_snapshot();
            IF EXISTS (SELECT FROM pg_catalog.pg_stat_activity WHERE pid=stale.pid) THEN
                RAISE EXCEPTION 'stale runtime session still present';
            END IF;
        END IF;
    END LOOP;
END $$;
REVOKE ALL ON FUNCTION public.retire_runtime_sessions(text,text,bigint) FROM PUBLIC;
-- ALTER OWNER requires the recipient to have CREATE in this schema. Keep
-- that grant local to installation and let the migration login apply service ACLs.
GRANT CREATE ON SCHEMA public TO merqa_runtime_fencer;
ALTER FUNCTION public.retire_runtime_sessions(text,text,bigint) OWNER TO merqa_runtime_fencer;
REVOKE CREATE ON SCHEMA public FROM merqa_runtime_fencer;
DO $acl$
DECLARE migrator name := current_user;
BEGIN
    SET LOCAL ROLE merqa_runtime_fencer;
    EXECUTE format('GRANT EXECUTE ON FUNCTION public.retire_runtime_sessions(text,text,bigint) TO %I WITH GRANT OPTION', migrator);
    EXECUTE format('SET LOCAL ROLE %I', migrator);
END $acl$;

CREATE TABLE public.store_identity (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    store_id uuid NOT NULL,
    rekey_from uuid,
    rekey_to uuid,
    rekey_storage text,
    CHECK (num_nonnulls(rekey_from, rekey_to, rekey_storage) IN (0, 3)),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE FUNCTION admit_checkout_locations() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
BEGIN
    EXECUTE format('UPDATE %I.checkout_attempts SET location_phase=''held'' WHERE (checkout_id,quote_revision,attempt_id)=($1,$2,$3)',TG_TABLE_SCHEMA) USING NEW.checkout_id,NEW.quote_revision,NEW.attempt_id;
    RETURN NULL;
END $_$;

CREATE FUNCTION announce_cart_recovery() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE base name := 'public'; eligible boolean; resource bigint;
BEGIN
    EXECUTE format('SELECT EXISTS(SELECT FROM %I.checkout_recovery_suppressions WHERE source_id=$1 AND id=$2)',TG_TABLE_SCHEMA)
        INTO eligible USING NEW.source_id,NEW.recovery_id;
    EXECUTE format('UPDATE %1$I.recovery_generations SET state=CASE WHEN $3 THEN ''converted'' ELSE ''abandoned'' END,version=version+1,token_hash=NULL,token_until=NULL WHERE source_id=$1 AND id=$2 AND state IN (''active'',''abandoned'') AND expires_at>statement_timestamp() RETURNING %1$I.recovery_resource_id(id)',TG_TABLE_SCHEMA)
        INTO resource USING NEW.source_id,NEW.recovery_id,eligible;
    IF resource IS NULL OR eligible OR NEW.source_id IS DISTINCT FROM (SELECT store_id FROM public.store_identity) THEN RETURN NULL; END IF;
    EXECUTE format('SELECT EXISTS(SELECT FROM public.app_event_applications WHERE ''checkout.abandoned''=ANY(topics))
        AND EXISTS(SELECT FROM %I.checkout_recovery_entries
        WHERE source_id=$1 AND id=$2 AND state=''abandoned'' AND order_id IS NULL)',TG_TABLE_SCHEMA)
        INTO eligible USING NEW.source_id,NEW.recovery_id;
    IF eligible THEN
        EXECUTE format('INSERT INTO %I.watermill_platform_events(uuid,payload,metadata,transaction_id) VALUES($1,$2,''{}'',pg_current_xact_id())',base)
            USING NEW.announced_change::text,jsonb_build_object('id',NEW.announced_change,'version',1,'type','checkout.abandoned','store_id',(SELECT store_id FROM public.store_identity),'origin','platform','time',NEW.announced_at,'resource',jsonb_build_object('kind','checkout','id',resource::text));
    END IF;
    RETURN NULL;
END $_$;

CREATE FUNCTION apply_checkout_location_debit() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE line record; affected bigint;
BEGIN
    FOR line IN EXECUTE format('SELECT * FROM %I.checkout_named_lines($1) ORDER BY owner_id,location_id',TG_TABLE_SCHEMA) USING NEW.inventory_identity LOOP
        EXECUTE format('UPDATE %I.stock_owners SET version=gen_random_uuid() WHERE owner_id=$1',TG_TABLE_SCHEMA) USING line.owner_id;
        EXECUTE format('UPDATE %I.stock_balances SET quantity=quantity+$3 WHERE owner_id=$1 AND location_id=$2 AND quantity+$3>=0',TG_TABLE_SCHEMA) USING line.owner_id,line.location_id,CASE WHEN NEW.location_phase='released' THEN line.quantity ELSE -line.quantity END;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>1 THEN RAISE EXCEPTION 'named allocation changed during native settlement'; END IF;
    END LOOP;
    RETURN NULL;
END $_$;

CREATE FUNCTION assign_metaobject_cursor_revision() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    IF TG_OP = 'INSERT' OR (OLD.id,OLD.type,OLD.storefront_access) IS DISTINCT FROM
                          (NEW.id,NEW.type,NEW.storefront_access) THEN
        NEW.cursor_revision := gen_random_uuid();
    END IF;
    RETURN NEW;
END $$;

CREATE FUNCTION assign_metaobject_reference_revision() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    IF TG_OP = 'INSERT' OR (OLD.id,OLD.definition_id,OLD.key,OLD.public,OLD.is_list,OLD.value_type)
        IS DISTINCT FROM (NEW.id,NEW.definition_id,NEW.key,NEW.public,NEW.is_list,NEW.value_type) THEN
        NEW.reference_revision := CASE WHEN NEW.public AND NOT NEW.is_list
            AND NEW.value_type IN ('metaobject_reference','mixed_reference') THEN gen_random_uuid() END;
    END IF;
    RETURN NEW;
END $$;


CREATE FUNCTION bind_native_checkout() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE o record; a record; fresh boolean;
BEGIN
    -- The native order is the only thing a payment attempt can be for. It was
    -- placed by the Storefront in its own transaction before this intent.
    IF NEW.checkout_id !~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN
        RAISE EXCEPTION 'checkout has no payable native order' USING ERRCODE='check_violation';
    END IF;
    -- A repeated intent for an attempt that exists changes nothing: the insert
    -- conflicts and the caller compares it with the original.
    EXECUTE format('SELECT EXISTS(SELECT FROM %I.checkout_attempts WHERE (checkout_id,quote_revision,attempt_id)=($1,$2,$3))',TG_TABLE_SCHEMA)
        INTO fresh USING NEW.checkout_id,NEW.quote_revision,NEW.attempt_id;
    IF fresh THEN RETURN NEW; END IF;
    EXECUTE format('SELECT id,order_state,funds_state FROM %I.orders WHERE checkout_id=$1::uuid ORDER BY id DESC LIMIT 1 FOR SHARE',TG_TABLE_SCHEMA)
        INTO o USING NEW.checkout_id;
    IF o.id IS NULL OR o.funds_state IS DISTINCT FROM 'unpaid' OR o.order_state NOT IN ('pending','failed') THEN
        RAISE EXCEPTION 'checkout has no payable native order' USING ERRCODE='check_violation';
    END IF;
    NEW.origin_installation := (SELECT store_id FROM public.store_identity);
    NEW.woo_order_id := o.id;
    NEW.order_version := NULL;
    EXECUTE format('SELECT * FROM %I.checkout_attempts WHERE checkout_id=$1 ORDER BY attempt_id DESC LIMIT 1 FOR NO KEY UPDATE',TG_TABLE_SCHEMA)
        INTO a USING NEW.checkout_id;
    IF a.checkout_id IS NULL THEN
        IF NEW.attempt_id<>1 THEN RAISE EXCEPTION 'expected initial checkout attempt' USING ERRCODE='check_violation'; END IF;
        RETURN NEW;
    END IF;
    IF a.woo_site IS NOT NULL OR a.woo_order_id IS DISTINCT FROM o.id OR a.order_version IS NULL OR NEW.attempt_id<>a.attempt_id+1
        OR (a.funds,a.stock,a.projection)<>('failed','released','failed') THEN
        RAISE EXCEPTION 'prior payment is not available for retry' USING ERRCODE='check_violation';
    END IF;
    EXECUTE format('SELECT EXISTS(SELECT FROM %1$I.checkout_commands WHERE (checkout_id,quote_revision,attempt_id)=($1,$2,$3)
        AND operation=''charge'' AND admission_result=''declined'') AND NOT EXISTS(SELECT FROM %1$I.checkout_attempts WHERE checkout_id=$1 AND provider=$4 AND frozen_quote->>''TenderDigest''=$5)',TG_TABLE_SCHEMA)
        INTO fresh USING NEW.checkout_id,a.quote_revision,a.attempt_id,NEW.provider,NEW.frozen_quote->>'TenderDigest';
    IF NOT fresh THEN RAISE EXCEPTION 'retry requires a confirmed decline and a fresh tender' USING ERRCODE='check_violation'; END IF;
    NEW.order_version := a.order_version;
    RETURN NEW;
END $_$;

CREATE FUNCTION check_capture_window_evidence() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE
    winding boolean;
BEGIN
    IF NEW.window_epoch IS NULL THEN
        RETURN NEW;
    END IF;
    EXECUTE format('SELECT EXISTS (SELECT FROM %I.payment_drain_status s WHERE s.epoch=$1)',TG_TABLE_SCHEMA)
        INTO winding USING NEW.window_epoch;
    IF NOT winding OR NEW.window_revision IS DISTINCT FROM NEW.dispute_revision
        OR NEW.refund_closed_at>statement_timestamp() OR NEW.dispute_closed_at>statement_timestamp() THEN
        RAISE EXCEPTION 'capture window evidence must be a past observation of the current winding epoch' USING ERRCODE='check_violation';
    END IF;
    RETURN NEW;
END;
$_$;

CREATE FUNCTION check_committed_checkout() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE c record; a record; active boolean;
BEGIN
 IF TG_TABLE_NAME='checkout_attempts' THEN
  EXECUTE format('SELECT EXISTS(SELECT FROM %I.checkout_attempts WHERE (checkout_id,quote_revision,attempt_id)=($1,$2,$3))',TG_TABLE_SCHEMA)
     INTO active USING NEW.checkout_id,NEW.quote_revision,NEW.attempt_id;
  IF active THEN RETURN NEW; END IF;
  EXECUTE format('SELECT * FROM %I.checkout_cart_commits WHERE checkout_id::text=$1 FOR UPDATE',TG_TABLE_SCHEMA)
     INTO c USING NEW.checkout_id;
  IF c.checkout_id IS NOT NULL AND (NEW.origin_installation IS DISTINCT FROM c.source_id OR NEW.generation<>c.generation OR
      NEW.quote_revision<>c.revision OR NEW.cart_change_id<>c.change_id OR c.quote_expires<=statement_timestamp() OR
      (c.consent_version>0 AND (NEW.consent_subject IS DISTINCT FROM c.checkout_id OR NEW.consent_version IS DISTINCT FROM c.consent_version OR
       NEW.consent_purpose IS DISTINCT FROM 'order_marketing' OR NEW.consent_granted IS DISTINCT FROM (c.marketing AND c.consent_expires>statement_timestamp()))) OR
      (c.consent_version=0 AND NEW.consent_subject IS NOT NULL)) THEN RAISE EXCEPTION 'committed checkout revision changed'; END IF;
  IF c.checkout_id IS NOT NULL THEN
   EXECUTE format('SELECT * FROM %I.checkout_attempts WHERE checkout_id=$1 ORDER BY attempt_id DESC LIMIT 1',TG_TABLE_SCHEMA)
     INTO a USING NEW.checkout_id;
   IF a.checkout_id IS NULL THEN
    IF NEW.attempt_id<>1 THEN RAISE EXCEPTION 'expected initial checkout attempt'; END IF;
   ELSE
    IF (a.origin_installation,a.woo_site,a.woo_signer,a.cart_change_id) IS DISTINCT FROM
        (c.source_id,NEW.woo_site,NEW.woo_signer,NEW.cart_change_id) OR a.quote_revision > NEW.quote_revision
      OR a.woo_order_id IS NULL OR a.order_version IS NULL OR NEW.attempt_id<>a.attempt_id+1
      OR (a.funds,a.stock,a.projection)<>('failed','released','failed') THEN
      RAISE EXCEPTION 'prior payment is not available for retry';
    END IF;
    EXECUTE format('SELECT EXISTS(SELECT FROM %I.checkout_commands WHERE (checkout_id,quote_revision,attempt_id)=($1,$2,$3)
       AND operation=''charge'' AND admission_result=''declined'') AND NOT EXISTS(SELECT FROM %I.checkout_attempts WHERE checkout_id=$1 AND provider=$4 AND frozen_quote->>''TenderDigest''=$5)',TG_TABLE_SCHEMA,TG_TABLE_SCHEMA)
      INTO active USING NEW.checkout_id,a.quote_revision,a.attempt_id,NEW.provider,NEW.frozen_quote->>'TenderDigest';
    IF NOT active THEN RAISE EXCEPTION 'retry requires a confirmed decline and a fresh tender'; END IF;
    NEW.woo_order_id := a.woo_order_id;
    NEW.order_version := a.order_version;
   END IF;
  END IF;
 ELSE
  EXECUTE format('SELECT EXISTS(SELECT FROM %I.checkout_attempts WHERE origin_installation=$1 AND checkout_id=$2 AND quote_revision=$3 AND NOT (funds IN (''cancelled'',''failed'') AND stock IN (''none'',''released'')))',TG_TABLE_SCHEMA)
      INTO active USING OLD.source_id,OLD.checkout_id::text,OLD.revision;
  IF active THEN RAISE EXCEPTION 'checkout has an original payment attempt'; END IF;
 END IF;
 RETURN NEW;
END $_$;

CREATE FUNCTION check_public_metaobject_page_limit(p_limit integer) RETURNS integer
    LANGUAGE plpgsql IMMUTABLE STRICT
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
        BEGIN
            IF p_limit NOT BETWEEN 1 AND 51 THEN
                RAISE EXCEPTION 'invalid public metaobject window size' USING ERRCODE = '22023';
            END IF;
            RETURN p_limit;
        END
        $$;


SET default_tablespace = '';

SET default_table_access_method = heap;

CREATE TABLE checkout_cart_commits (
    source_id uuid NOT NULL,
    checkout_id uuid DEFAULT gen_random_uuid() NOT NULL,
    session_hash bytea NOT NULL,
    revision bigint NOT NULL,
    generation bigint NOT NULL,
    change_id uuid DEFAULT gen_random_uuid() NOT NULL,
    prepare_id uuid DEFAULT gen_random_uuid() NOT NULL,
    selection jsonb NOT NULL,
    quote_digest bytea NOT NULL,
    quote jsonb NOT NULL,
    quote_expires timestamp with time zone NOT NULL,
    changed_at timestamp with time zone DEFAULT statement_timestamp() NOT NULL,
    abandon_at timestamp with time zone NOT NULL,
    preference_at timestamp with time zone,
    consent_version bigint DEFAULT 0 NOT NULL,
    marketing boolean DEFAULT false NOT NULL,
    consent_expires timestamp with time zone,
    recovery_id uuid,
    announced_change uuid,
    announced_consent bigint,
    announced_at timestamp with time zone,
    CONSTRAINT checkout_cart_commits_check CHECK (((NOT marketing) OR ((consent_version > 0) AND (preference_at IS NOT NULL) AND (consent_expires > preference_at)))),
    CONSTRAINT checkout_cart_commits_consent_version_check CHECK ((consent_version >= 0)),
    CONSTRAINT checkout_cart_commits_generation_check CHECK ((generation > 0)),
    CONSTRAINT checkout_cart_commits_quote_check CHECK ((jsonb_typeof(quote) = 'object'::text)),
    CONSTRAINT checkout_cart_commits_quote_digest_check CHECK ((octet_length(quote_digest) = 32)),
    CONSTRAINT checkout_cart_commits_revision_check CHECK ((revision > 0)),
    CONSTRAINT checkout_cart_commits_selection_check CHECK ((jsonb_typeof(selection) = 'object'::text)),
    CONSTRAINT checkout_cart_commits_session_hash_check CHECK ((octet_length(session_hash) = 32))
);

SET LOCAL search_path TO public, commerce;

CREATE TABLE store_exit (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    phase text DEFAULT 'pending'::text NOT NULL,
    requested_at timestamp with time zone DEFAULT now() NOT NULL,
    completed_at timestamp with time zone,
    last_error text DEFAULT ''::text NOT NULL,
    CONSTRAINT store_exit_check CHECK (((phase = 'disconnected'::text) = (completed_at IS NOT NULL))),
    CONSTRAINT store_exit_phase_check CHECK ((phase = ANY (ARRAY['pending'::text, 'disconnected'::text])))
);


SET LOCAL search_path TO commerce, public;

CREATE TABLE checkout_attempts (
    checkout_id text NOT NULL,
    quote_revision bigint NOT NULL,
    attempt_id bigint NOT NULL,
    source text NOT NULL,
    generation bigint NOT NULL,
    woo_site text,
    woo_signer bytea,
    frozen_quote jsonb NOT NULL,
    inventory_identity jsonb NOT NULL,
    consent_subject uuid,
    consent_version bigint,
    consent_purpose text,
    consent_granted boolean,
    cart_change_id uuid NOT NULL,
    abandon_at timestamp with time zone NOT NULL,
    abandoned_at timestamp with time zone,
    provider text NOT NULL,
    mode text NOT NULL,
    merchant text NOT NULL,
    connection_generation bigint NOT NULL,
    provider_ref text,
    woo_order_id bigint,
    order_version bigint,
    funds text DEFAULT 'unpaid'::text NOT NULL,
    stock text DEFAULT 'none'::text NOT NULL,
    projection text DEFAULT 'absent'::text NOT NULL,
    eligibility text DEFAULT 'shipping_blocked'::text NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    ledger_checkpoint jsonb,
    location_phase text DEFAULT 'none'::text NOT NULL,
    origin_installation uuid,
    native_completed_at timestamp with time zone,
    completion_due timestamp with time zone DEFAULT now() NOT NULL,
    completion_claim uuid,
    CONSTRAINT checkout_attempts_attempt_id_check CHECK ((attempt_id > 0)),
    CONSTRAINT checkout_attempts_check CHECK ((num_nonnulls(consent_subject, consent_version, consent_purpose, consent_granted) = ANY (ARRAY[0, 4]))),
    CONSTRAINT checkout_attempts_checkout_id_check CHECK ((checkout_id ~ '^[A-Za-z0-9_.:-]{1,128}$'::text)),
    CONSTRAINT checkout_attempts_connection_generation_check CHECK ((connection_generation > 0)),
    CONSTRAINT checkout_attempts_consent_purpose_check CHECK ((consent_purpose <> ''::text)),
    CONSTRAINT checkout_attempts_consent_version_check CHECK ((consent_version > 0)),
    CONSTRAINT checkout_attempts_eligibility_check CHECK ((eligibility = ANY (ARRAY['shipping_blocked'::text, 'eligible'::text]))),
    CONSTRAINT checkout_attempts_frozen_quote_check CHECK ((jsonb_typeof(frozen_quote) = 'object'::text)),
    CONSTRAINT checkout_attempts_funds_check CHECK ((funds = ANY (ARRAY['unpaid'::text, 'requires_action'::text, 'processing'::text, 'captured'::text, 'failed'::text, 'cancelled'::text, 'partially_refunded'::text, 'refunded'::text]))),
    CONSTRAINT checkout_attempts_generation_check CHECK ((generation > 0)),
    CONSTRAINT checkout_attempts_inventory_identity_check CHECK ((jsonb_typeof(inventory_identity) = 'object'::text)),
    CONSTRAINT checkout_attempts_ledger_checkpoint_check CHECK ((jsonb_typeof(ledger_checkpoint) = 'object'::text)),
    CONSTRAINT checkout_attempts_location_phase_check CHECK ((location_phase = ANY (ARRAY['none'::text, 'held'::text, 'deducted'::text, 'released'::text]))),
    CONSTRAINT checkout_attempts_merchant_check CHECK ((merchant <> ''::text)),
    CONSTRAINT checkout_attempts_mode_check CHECK ((mode = ANY (ARRAY['live'::text, 'test'::text]))),
    CONSTRAINT checkout_attempts_projection_check CHECK ((projection = ANY (ARRAY['absent'::text, 'checkout-draft'::text, 'pending'::text, 'on-hold'::text, 'paid'::text, 'failed'::text, 'cancelled'::text, 'mismatch'::text]))),
    CONSTRAINT checkout_attempts_provider_check CHECK ((provider = ANY (ARRAY['stripe'::text, 'mollie'::text, 'paypal'::text, 'bacs'::text, 'cod'::text, 'cheque'::text, 'test'::text]))),
    CONSTRAINT checkout_attempts_provider_ref_check CHECK ((provider_ref <> ''::text)),
    CONSTRAINT checkout_attempts_quote_revision_check CHECK ((quote_revision > 0)),
    CONSTRAINT checkout_attempts_source_check CHECK ((source <> ''::text)),
    CONSTRAINT checkout_attempts_stock_check CHECK ((stock = ANY (ARRAY['none'::text, 'reserved'::text, 'deducted'::text, 'released'::text, 'stock_shortfall'::text]))),
    CONSTRAINT checkout_attempts_version_check CHECK ((version > 0)),
    CONSTRAINT checkout_attempts_woo_order_id_check CHECK ((woo_order_id > 0)),
    CONSTRAINT checkout_attempts_woo_signer_check CHECK ((octet_length(woo_signer) = 32)),
    CONSTRAINT checkout_attempts_woo_site_check CHECK ((woo_site <> ''::text)),
    CONSTRAINT checkout_attempts_order_version_check CHECK ((order_version > 0)),
    CONSTRAINT checkout_attempts_woo_identity CHECK (((woo_site IS NULL) = (woo_signer IS NULL)))
);

CREATE TABLE checkout_commands (
    checkout_id text NOT NULL,
    quote_revision bigint NOT NULL,
    attempt_id bigint NOT NULL,
    command_id uuid NOT NULL,
    operation text NOT NULL,
    semantic_digest bytea NOT NULL,
    expected_version bigint NOT NULL,
    actor text NOT NULL,
    actor_id uuid,
    reason text,
    expected_holds text[],
    expected_order_version bigint,
    original_receipt uuid,
    state text DEFAULT 'pending'::text NOT NULL,
    lease_id uuid,
    lease_until timestamp with time zone,
    provider_receipt jsonb,
    woo_receipt jsonb,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    completed_at timestamp with time zone,
    native_permit_hash bytea,
    native_claimed boolean DEFAULT false NOT NULL,
    admission_request uuid,
    admission_source bytea,
    admission_mode text,
    admission_at timestamp with time zone,
    admission_result text,
    admission_result_at timestamp with time zone,
    source_cool_until timestamp with time zone,
    store_attack_until timestamp with time zone,
    CONSTRAINT checkout_admission_identity CHECK ((num_nonnulls(admission_source, admission_mode, admission_at) = ANY (ARRAY[0, 3]))),
    CONSTRAINT checkout_admission_result CHECK (((admission_result IS NULL) = (admission_result_at IS NULL))),
    CONSTRAINT checkout_commands_actor_check CHECK ((actor <> ''::text)),
    CONSTRAINT checkout_commands_admission_mode_check CHECK ((admission_mode = ANY (ARRAY['test'::text, 'live'::text]))),
    CONSTRAINT checkout_commands_admission_result_check CHECK ((admission_result = ANY (ARRAY['paid'::text, 'declined'::text]))),
    CONSTRAINT checkout_commands_admission_source_check CHECK ((octet_length(admission_source) = 32)),
    CONSTRAINT checkout_commands_check CHECK (((operation <> ALL (ARRAY['replenish'::text, 'approve_discrepancy'::text])) OR (num_nonnulls(actor_id, reason, expected_holds, expected_order_version, original_receipt) = 5))),
    CONSTRAINT checkout_commands_check1 CHECK ((((lease_id IS NULL) = (lease_until IS NULL)) AND ((state = 'claimed'::text) = (lease_id IS NOT NULL)))),
    CONSTRAINT checkout_commands_check2 CHECK (((state = ANY (ARRAY['completed'::text, 'refused'::text])) = (completed_at IS NOT NULL))),
    CONSTRAINT checkout_commands_check3 CHECK (((native_permit_hash IS NULL) OR (state = 'claimed'::text))),
    CONSTRAINT checkout_commands_check4 CHECK (((NOT native_claimed) OR (native_permit_hash IS NOT NULL))),
    CONSTRAINT checkout_commands_expected_holds_check CHECK ((array_position(expected_holds, NULL::text) IS NULL)),
    CONSTRAINT checkout_commands_expected_version_check CHECK ((expected_version > 0)),
    CONSTRAINT checkout_commands_expected_order_version_check CHECK ((expected_order_version > 0)),
    CONSTRAINT checkout_commands_native_permit_hash_check CHECK ((octet_length(native_permit_hash) = 32)),
    CONSTRAINT checkout_commands_operation_check CHECK ((operation = ANY (ARRAY['prepare'::text, 'charge'::text, 'settle_accepted'::text, 'settle_failed'::text, 'settle_paid'::text, 'renew'::text, 'cancel'::text, 'release'::text, 'capture'::text, 'replenish'::text, 'approve_discrepancy'::text, 'provider_state'::text, 'woo_state'::text, 'reconfirm'::text, 'payment_admission'::text]))),
    CONSTRAINT checkout_commands_provider_receipt_check CHECK ((jsonb_typeof(provider_receipt) = 'object'::text)),
    CONSTRAINT checkout_commands_reason_check CHECK ((btrim(reason) <> ''::text)),
    CONSTRAINT checkout_commands_semantic_digest_check CHECK ((octet_length(semantic_digest) = 32)),
    CONSTRAINT checkout_commands_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'claimed'::text, 'uncertain'::text, 'completed'::text, 'refused'::text]))),
    CONSTRAINT checkout_commands_woo_receipt_check CHECK ((jsonb_typeof(woo_receipt) = 'object'::text))
);

CREATE TABLE payment_captures (
    id uuid NOT NULL,
    source text NOT NULL,
    checkout_id text NOT NULL,
    quote_revision bigint NOT NULL,
    attempt_id bigint NOT NULL,
    provider text NOT NULL,
    mode text NOT NULL,
    merchant text NOT NULL,
    connection_generation bigint NOT NULL,
    payment_reference text NOT NULL,
    currency text NOT NULL,
    captured_minor bigint NOT NULL,
    original_lines jsonb,
    recorded_at timestamp with time zone DEFAULT now() NOT NULL,
    provider_order text,
    woo_order_id bigint,
    disputes jsonb DEFAULT '{}'::jsonb NOT NULL,
    dispute_revision bigint DEFAULT 0 NOT NULL,
    woo_site text,
    woo_signer bytea,
    order_version bigint,
    currency_scale smallint,
    window_epoch bigint,
    window_revision bigint,
    window_method text,
    refund_closed_at timestamp with time zone,
    dispute_closed_at timestamp with time zone,
    dispute_sweep_due_at timestamp with time zone DEFAULT now() NOT NULL,
    dispute_observation_seq bigint DEFAULT 0 NOT NULL,
    woo_hold_reasons text[],
    CONSTRAINT payment_captures_attempt_id_check CHECK ((attempt_id > 0)),
    CONSTRAINT payment_captures_captured_minor_check CHECK ((captured_minor > 0)),
    CONSTRAINT payment_captures_check CHECK (((provider = 'paypal'::text) = (provider_order IS NOT NULL))),
    CONSTRAINT payment_captures_check1 CHECK (((provider_order <> ''::text) AND (provider_order <> payment_reference))),
    CONSTRAINT payment_captures_check2 CHECK (((original_lines IS NULL) OR (woo_order_id IS NOT NULL))),
    CONSTRAINT payment_captures_check3 CHECK (((order_version IS NULL) = (currency_scale IS NULL))),
    CONSTRAINT payment_captures_check4 CHECK (((order_version IS NULL) OR (woo_order_id IS NOT NULL))),
    CONSTRAINT payment_captures_check5 CHECK ((num_nonnulls(window_epoch, window_revision, window_method, refund_closed_at, dispute_closed_at) = ANY (ARRAY[0, 5]))),
    CONSTRAINT payment_captures_check6 CHECK (((window_method IS NULL) OR ((((provider = 'stripe'::text) AND (window_method = 'card'::text)) OR ((provider = 'mollie'::text) AND (window_method = 'ideal'::text))) OR ((provider = 'paypal'::text) AND (window_method = 'paypal'::text))))),
    CONSTRAINT payment_captures_checkout_id_check CHECK ((checkout_id <> ''::text)),
    CONSTRAINT payment_captures_connection_generation_check CHECK ((connection_generation > 0)),
    CONSTRAINT payment_captures_currency_check CHECK ((currency ~ '^[A-Z]{3}$'::text)),
    CONSTRAINT payment_captures_currency_scale_check CHECK (((currency_scale >= 0) AND (currency_scale <= 8))),
    CONSTRAINT payment_captures_dispute_observation_seq_check CHECK ((dispute_observation_seq >= 0)),
    CONSTRAINT payment_captures_dispute_revision_check CHECK ((dispute_revision >= 0)),
    CONSTRAINT payment_captures_disputes_check CHECK ((jsonb_typeof(disputes) = 'object'::text)),
    CONSTRAINT payment_captures_merchant_check CHECK ((merchant <> ''::text)),
    CONSTRAINT payment_captures_mode_check CHECK ((mode = ANY (ARRAY['test'::text, 'live'::text]))),
    CONSTRAINT payment_captures_original_lines_check CHECK ((jsonb_typeof(original_lines) = 'object'::text)),
    CONSTRAINT payment_captures_payment_reference_check CHECK ((payment_reference <> ''::text)),
    CONSTRAINT payment_captures_provider_check CHECK ((provider = ANY (ARRAY['stripe'::text, 'mollie'::text, 'paypal'::text, 'test'::text, 'bacs'::text, 'cod'::text, 'cheque'::text]))),
    CONSTRAINT payment_captures_quote_revision_check CHECK ((quote_revision > 0)),
    CONSTRAINT payment_captures_source_check CHECK ((source <> ''::text)),
    CONSTRAINT payment_captures_window_epoch_check CHECK ((window_epoch > 0)),
    CONSTRAINT payment_captures_window_revision_check CHECK ((window_revision >= 0)),
    CONSTRAINT payment_captures_woo_order_id_check CHECK ((woo_order_id > 0)),
    CONSTRAINT payment_captures_woo_signer_check CHECK ((octet_length(woo_signer) = 32)),
    CONSTRAINT payment_captures_woo_site_check CHECK ((woo_site ~ '^https?://'::text)),
    CONSTRAINT payment_captures_order_version_check CHECK ((order_version > 0)),
    CONSTRAINT payment_captures_woo_identity CHECK (((woo_site IS NULL) = (woo_signer IS NULL)))
);

CREATE TABLE payment_refunds (
    command_id uuid NOT NULL,
    receipt_id uuid NOT NULL,
    actor_id uuid NOT NULL,
    intent_digest bytea NOT NULL,
    amount_minor bigint NOT NULL,
    prior_refunded bigint NOT NULL,
    lines jsonb NOT NULL,
    kind text NOT NULL,
    state text NOT NULL,
    refund_reference text,
    woo_refund_id bigint,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    dispatch_started boolean DEFAULT false NOT NULL,
    expected_version bigint,
    resend_after timestamp with time zone,
    CONSTRAINT deferred_refund_was_sent CHECK (((resend_after IS NULL) OR ((kind = 'online'::text) AND dispatch_started))),
    CONSTRAINT payment_refunds_amount_minor_check CHECK ((amount_minor > 0)),
    CONSTRAINT payment_refunds_check CHECK (((kind <> 'external'::text) OR (state = ANY (ARRAY['confirmed'::text, 'projected'::text])))),
    CONSTRAINT payment_refunds_check1 CHECK (((kind = 'external'::text) OR (state <> ALL (ARRAY['confirmed'::text, 'projected'::text])) OR (refund_reference IS NOT NULL))),
    CONSTRAINT payment_refunds_check2 CHECK (((woo_refund_id IS NOT NULL) = (state = 'projected'::text))),
    CONSTRAINT payment_refunds_check3 CHECK (((NOT dispatch_started) OR (kind = 'online'::text))),
    CONSTRAINT payment_refunds_expected_version_check CHECK (((expected_version > 0) AND (expected_version < '9223372036854775807'::bigint))),
    CONSTRAINT payment_refunds_intent_digest_check CHECK ((octet_length(intent_digest) = 32)),
    CONSTRAINT payment_refunds_kind_check CHECK ((kind = ANY (ARRAY['online'::text, 'external'::text]))),
    CONSTRAINT payment_refunds_lines_check CHECK ((jsonb_typeof(lines) = 'object'::text)),
    CONSTRAINT payment_refunds_prior_refunded_check CHECK ((prior_refunded >= 0)),
    CONSTRAINT payment_refunds_refund_reference_check CHECK ((refund_reference <> ''::text)),
    CONSTRAINT payment_refunds_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'confirmed'::text, 'projected'::text, 'failed'::text]))),
    CONSTRAINT payment_refunds_woo_refund_id_check CHECK ((woo_refund_id > 0)),
    CONSTRAINT pending_refund_has_no_native_version CHECK (((state <> 'pending'::text) OR (expected_version IS NULL)))
);

CREATE FUNCTION checkout_fulfillment_source(uuid) RETURNS jsonb
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    BEGIN ATOMIC
 SELECT jsonb_build_object('Store', (SELECT store_id FROM public.store_identity), 'Checkout', a.checkout_id, 'Revision', a.quote_revision, 'Attempt', a.attempt_id, 'Order', a.woo_order_id, 'Version', c.order_version, 'Currency', c.currency, 'Captured', c.captured_minor, 'Scale', c.currency_scale, 'Payment', c.payment_reference, 'Refunds', COALESCE(r.ids, '[]'::jsonb), 'Projected', COALESCE(r.projected, (0)::numeric), 'receipt', c.id, 'prepare', j.command_id, 'recorded_at', date_trunc('second'::text, c.recorded_at)) AS jsonb_build_object
    FROM (((checkout_attempts a
      JOIN payment_captures c ON (((c.checkout_id = a.checkout_id) AND (c.quote_revision = a.quote_revision) AND (c.attempt_id = a.attempt_id) AND (c.woo_order_id = a.woo_order_id) AND (c.payment_reference = a.provider_ref))))
      JOIN checkout_commands j ON ((((j.checkout_id = a.checkout_id) AND (j.quote_revision = a.quote_revision) AND (j.attempt_id = a.attempt_id)) AND (j.operation = 'prepare'::text) AND (j.state = 'completed'::text))))
      LEFT JOIN LATERAL ( SELECT sum(f.amount_minor) AS projected,
             jsonb_agg(f.woo_refund_id ORDER BY f.woo_refund_id) AS ids
            FROM payment_refunds f
           WHERE ((f.receipt_id = c.id) AND (f.state = 'projected'::text))) r ON (true))
   WHERE ((a.completion_claim = $1) AND (a.completion_due > statement_timestamp()) AND (a.native_completed_at IS NULL) AND (a.eligibility = 'eligible'::text) AND (a.stock = 'deducted'::text) AND (a.projection = 'paid'::text) AND (a.funds = ANY (ARRAY['captured'::text, 'partially_refunded'::text])) AND (NOT jsonb_path_exists(c.disputes, '$.*?(@ != "cleared")'::jsonpath)) AND (c.woo_hold_reasons = '{}'::text[]) AND ((c.captured_minor)::numeric > COALESCE(r.projected, (0)::numeric)) AND (NOT (EXISTS ( SELECT
            FROM payment_refunds f
           WHERE ((f.receipt_id = c.id) AND (f.state = ANY (ARRAY['pending'::text, 'confirmed'::text])))))) AND (NOT (EXISTS ( SELECT
            FROM store_exit e
           WHERE ((e.phase <> 'connected'::text))))));
END;

CREATE FUNCTION checkout_location_transition() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE line record; available bigint; found_named boolean:=false; admitting boolean:=OLD.location_phase='none' AND NEW.location_phase='held';
BEGIN
    IF OLD.location_phase='deducted' AND NEW.stock='released' THEN NEW.location_phase:='released'; RETURN NEW; END IF;
    IF OLD.location_phase='held' AND NEW.funds='cancelled' AND NEW.stock='none' AND NEW.projection='absent' THEN
        NEW.location_phase:='released'; RETURN NEW;
    END IF;
    IF NOT admitting AND (OLD.location_phase<>'held' OR NEW.stock IS NOT DISTINCT FROM OLD.stock) THEN RETURN NEW; END IF;
    IF NOT admitting AND NEW.stock='released' THEN NEW.location_phase:='released'; RETURN NEW; END IF;
    IF NOT admitting AND NEW.stock<>'deducted' THEN RETURN NEW; END IF;
    FOR line IN EXECUTE format('SELECT * FROM %I.checkout_named_lines($1) ORDER BY owner_id,location_id',TG_TABLE_SCHEMA) USING NEW.inventory_identity LOOP
        found_named:=true;
        IF line.quantity<=0 OR line.owner_id<=0 THEN RAISE EXCEPTION 'invalid named allocation'; END IF;
        IF admitting THEN
            EXECUTE format($q$SELECT b.quantity FROM %1$I.stock_owners o JOIN %1$I.stock_balances b USING(owner_id)
                JOIN %1$I.stock_locations l USING(location_id)
                WHERE o.owner_id=$1 AND b.location_id=$2 AND l.active AND l.fulfills_online
                  AND o.version=$3 AND NOT o.location_unverified AND NOT EXISTS (SELECT FROM %1$I.stock_commands c
                    WHERE (c.owner_id)=(o.owner_id) AND c.state IN ('partial_or_unknown','recount'))
                FOR UPDATE OF o,b FOR SHARE OF l$q$,TG_TABLE_SCHEMA)
                INTO available USING line.owner_id,line.location_id,(NEW.inventory_identity->'OwnerVersions'->>line.owner_id::text)::uuid;
            IF available IS NULL THEN RAISE EXCEPTION 'named inventory version unavailable'; END IF;
            EXECUTE format($q$SELECT $3-coalesce(sum(n.quantity),0) FROM %1$I.checkout_attempts a
                CROSS JOIN LATERAL %1$I.checkout_named_lines(a.inventory_identity) n
                WHERE a.location_phase='held' AND (n.owner_id,n.location_id)=($1,$2)$q$,TG_TABLE_SCHEMA)
                INTO available USING line.owner_id,line.location_id,available;
            IF available<line.quantity THEN RAISE EXCEPTION 'named allocation unavailable'; END IF;
        END IF;
    END LOOP;
    NEW.location_phase:=CASE WHEN NOT found_named THEN 'none' WHEN admitting THEN 'held' ELSE 'deducted' END;
    RETURN NEW;
END $_$;

CREATE FUNCTION checkout_named_lines(identity jsonb) RETURNS TABLE(owner_id bigint, location_id bigint, quantity bigint)
    LANGUAGE sql IMMUTABLE STRICT
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
    SELECT (line->>'OwnerID')::bigint, (ship->>'LocationID')::bigint, sum((line->>'Quantity')::bigint)::bigint
    FROM jsonb_array_elements(identity->'Shipments') ship CROSS JOIN LATERAL jsonb_array_elements(ship->'Lines') line
    WHERE (ship->>'LocationID')::bigint>0 GROUP BY 1,2 ORDER BY 1,2
$$;

CREATE FUNCTION checkout_policy_pins(origin uuid, page bigint, market text, language text, observations jsonb) RETURNS jsonb
    LANGUAGE sql IMMUTABLE
    SET search_path TO 'pg_catalog', 'pg_temp'
    BEGIN ATOMIC
 WITH fields AS (
          SELECT f.name,
             f.n,
             p.priority,
             p.market_id,
             p.locale,
             t.value,
             t.revision
            FROM ((( VALUES ('title'::text,1), ('slug'::text,2), ('content'::text,3)) f(name, n)
              CROSS JOIN ( VALUES (1,checkout_policy_pins.market,checkout_policy_pins.language), (2,''::text,checkout_policy_pins.language), (3,checkout_policy_pins.market,''::text)) p(priority, market_id, locale))
              LEFT JOIN jsonb_to_recordset(checkout_policy_pins.observations) t(market_id text, locale text, field text, value text, revision uuid) ON (((t.market_id = p.market_id) AND (t.locale = p.locale) AND (t.field = f.name))))
         ), selected AS (
          SELECT DISTINCT ON (fields.name) fields.name,
             fields.value
            FROM fields
           WHERE (fields.value <> ''::text)
           ORDER BY fields.name, fields.priority
         )
  SELECT jsonb_build_object('revisions', ( SELECT jsonb_agg(COALESCE((fields.revision)::text, ('absent:'::text || encode(sha256(convert_to((jsonb_build_array((SELECT store_id FROM public.store_identity), checkout_policy_pins.origin, checkout_policy_pins.page, fields.market_id, fields.locale, fields.name))::text, 'UTF8'::name)), 'hex'::text))) ORDER BY fields.n, fields.priority) AS jsonb_agg
            FROM fields), 'title', ( SELECT selected.value
            FROM selected
           WHERE (selected.name = 'title'::text)), 'slug', ( SELECT selected.value
            FROM selected
           WHERE (selected.name = 'slug'::text)), 'digest', ( SELECT encode(sha256(convert_to(replace(selected.value, (chr(13) || chr(10)), chr(10)), 'UTF8'::name)), 'hex'::text) AS encode
            FROM selected
           WHERE (selected.name = 'content'::text))) AS jsonb_build_object;
END;

CREATE TABLE translation_fields (
    source_id uuid NOT NULL,
    object_type text NOT NULL,
    object_id bigint NOT NULL,
    market_id text NOT NULL,
    locale text NOT NULL,
    field text NOT NULL,
    value text NOT NULL,
    source_digest text NOT NULL,
    revision uuid NOT NULL,
    CONSTRAINT translation_fields_check CHECK (((market_id <> ''::text) OR (locale <> ''::text))),
    CONSTRAINT translation_fields_check1 CHECK (
CASE object_type
    WHEN 'product'::text THEN (field = ANY (ARRAY['title'::text, 'description'::text, 'short_description'::text, 'slug'::text, 'seo_title'::text, 'seo_description'::text]))
    WHEN 'product_variant' THEN field IN ('title','description')
    WHEN 'merqa_collection'::text THEN (field = ANY (ARRAY['title'::text, 'description'::text, 'slug'::text]))
    WHEN 'page'::text THEN (field = ANY (ARRAY['title'::text, 'content'::text, 'slug'::text]))
    WHEN 'post'::text THEN (field = ANY (ARRAY['title'::text, 'content'::text, 'excerpt'::text, 'slug'::text]))
    WHEN 'menu_item'::text THEN (field = 'title'::text)
    WHEN 'attribute_term'::text THEN (field = 'title'::text)
    WHEN 'image'::text THEN (field = 'alt'::text)
    ELSE false
END),
    CONSTRAINT translation_fields_check2 CHECK (((field <> 'slug'::text) OR ((octet_length(value) <= 200) AND (NOT ((object_type = 'merqa_collection'::text) AND (value = 'all'::text)))))),
    CONSTRAINT translation_fields_locale_check CHECK (((locale = ''::text) OR (locale ~ '^[a-z]{2,3}(_[A-Z]{2})?$'::text))),
    CONSTRAINT translation_fields_market_id_check CHECK (((market_id = ''::text) OR (market_id ~ '^[a-zA-Z0-9_-]{1,64}$'::text))),
    CONSTRAINT translation_fields_object_id_check CHECK ((object_id > 0)),
    CONSTRAINT translation_fields_revision_check CHECK ((revision <> '00000000-0000-0000-0000-000000000000'::uuid)),
    CONSTRAINT translation_fields_source_digest_check CHECK ((source_digest ~ '^[a-f0-9]{64}$'::text)),
    CONSTRAINT translation_fields_source_id_check CHECK ((source_id <> '00000000-0000-0000-0000-000000000000'::uuid)),
    CONSTRAINT translation_fields_value_check CHECK ((octet_length(value) <= 200000))
);

CREATE FUNCTION checkout_policy_fields(origin uuid, page bigint, market text, language text) RETURNS jsonb
    LANGUAGE sql STABLE
    SET search_path TO 'pg_catalog', 'pg_temp'
    BEGIN ATOMIC
 SELECT checkout_policy_pins(origin, page, market, language, ( SELECT COALESCE(jsonb_agg(jsonb_build_object('market_id', t.market_id, 'locale', t.locale, 'field', t.field, 'value', t.value, 'revision', t.revision)), '[]'::jsonb) AS "coalesce"
            FROM translation_fields t
           WHERE ((t.source_id = checkout_policy_fields.origin) AND (t.object_id = checkout_policy_fields.page) AND (t.object_type = 'page'::text) AND (t.market_id = ANY (ARRAY[''::text, checkout_policy_fields.market])) AND (t.locale = ANY (ARRAY[''::text, checkout_policy_fields.language]))))) AS checkout_policy_pins;
END;

CREATE TABLE payment_grants (
    provider text NOT NULL,
    mode text NOT NULL,
    generation bigint NOT NULL,
    source text NOT NULL,
    merchant text NOT NULL,
    sealed bytea,
    enrollment_pending boolean DEFAULT false NOT NULL,
    renewal_claimed_until timestamp with time zone,
    ended text,
    checkout_selection text DEFAULT 'unselected'::text NOT NULL,
    checkout_publishable_key text DEFAULT ''::text NOT NULL,
    CONSTRAINT checkout_selected_grant_ready CHECK (((checkout_selection <> 'selected'::text) OR ((sealed IS NOT NULL) AND (ended IS NULL) AND (NOT enrollment_pending)))),
    CONSTRAINT payment_grants_check CHECK (((checkout_publishable_key = ''::text) OR ((provider = 'stripe'::text) AND (checkout_publishable_key ~ (('^pk_'::text || mode) || '_[A-Za-z0-9]{1,240}$'::text))))),
    CONSTRAINT payment_grants_checkout_selection_check CHECK ((checkout_selection = ANY (ARRAY['unselected'::text, 'selected'::text, 'disabled'::text]))),
    CONSTRAINT payment_grants_ended_check CHECK ((ended = ANY (ARRAY['owner_revoked'::text, 'provider_refused'::text]))),
    CONSTRAINT payment_grants_ended_state_check CHECK (((ended IS NOT NULL) = ((sealed IS NULL) AND (NOT enrollment_pending)))),
    CONSTRAINT payment_grants_enrollment_pending_check CHECK (((NOT enrollment_pending) OR (sealed IS NULL))),
    CONSTRAINT payment_grants_generation_check CHECK ((generation > 0)),
    CONSTRAINT payment_grants_merchant_check CHECK ((merchant <> ''::text)),
    CONSTRAINT payment_grants_mode_check CHECK ((mode = ANY (ARRAY['test'::text, 'live'::text]))),
    CONSTRAINT payment_grants_provider_check CHECK ((provider = ANY (ARRAY['stripe'::text, 'mollie'::text, 'paypal'::text]))),
    CONSTRAINT payment_grants_renewal_claim_check CHECK (((renewal_claimed_until IS NULL) OR (sealed IS NOT NULL))),
    CONSTRAINT payment_grants_sealed_check CHECK (((octet_length(sealed) >= 1) AND (octet_length(sealed) <= 16384))),
    CONSTRAINT payment_grants_source_check CHECK ((source <> ''::text))
);

CREATE FUNCTION checkout_public_tenders() RETURNS jsonb
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    BEGIN ATOMIC
 SELECT COALESCE(jsonb_agg(jsonb_build_object('provider', g.provider, 'generation', (g.generation)::text, 'account',
         CASE
             WHEN (g.provider = 'stripe'::text) THEN g.merchant
             ELSE NULL::text
         END, 'key', NULLIF(g.checkout_publishable_key, ''::text)) ORDER BY g.provider), '[]'::jsonb) AS "coalesce"
    FROM payment_grants g
   WHERE ((g.checkout_selection = 'selected'::text) AND (g.sealed IS NOT NULL) AND (g.ended IS NULL) AND (NOT g.enrollment_pending) AND ((g.provider <> 'stripe'::text) OR (g.checkout_publishable_key <> ''::text)) AND (g.source = encode(sha256(convert_to(('native:'::text || ((SELECT store_id FROM public.store_identity))::text), 'UTF8'::name)), 'hex'::text)) AND (NOT (EXISTS ( SELECT
            FROM store_exit e
           WHERE ((e.phase <> 'connected'::text))))));
END;


CREATE FUNCTION checkout_session_payment(uuid, text) RETURNS jsonb
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    BEGIN ATOMIC
 SELECT jsonb_build_object('grant', ( SELECT jsonb_build_object('source', g.source, 'provider', g.provider, 'mode', g.mode, 'merchant', g.merchant, 'connection_generation', g.generation) AS jsonb_build_object
           FROM payment_grants g
          WHERE ((g.provider = $2) AND (g.checkout_selection = 'selected'::text) AND (g.sealed IS NOT NULL) AND (g.ended IS NULL) AND (NOT g.enrollment_pending) AND (g.source = encode(sha256(convert_to(('native:'::text || ((SELECT store_id FROM public.store_identity))::text), 'UTF8'::name)), 'hex'::text)) AND (NOT (EXISTS ( SELECT
                   FROM store_exit e
                  WHERE ((e.phase <> 'connected'::text))))))), 'original', ( SELECT jsonb_build_object('source', a.source, 'provider', a.provider, 'mode', a.mode, 'merchant', a.merchant, 'connection_generation', a.connection_generation, 'generation', a.generation, 'quote', a.frozen_quote, 'inventory', a.inventory_identity, 'attempt', a.attempt_id, 'revision', a.quote_revision, 'change', a.cart_change_id, 'abandon_at', a.abandon_at, 'prepare', ( SELECT j.command_id
                   FROM checkout_commands j
                  WHERE ((j.checkout_id = a.checkout_id) AND (j.quote_revision = a.quote_revision) AND (j.attempt_id = a.attempt_id) AND (j.operation = 'prepare'::text))), 'order', a.woo_order_id, 'funds', a.funds, 'stock', a.stock, 'projection', a.projection, 'retryable', ((a.funds = 'failed'::text) AND (a.stock = 'released'::text) AND (a.projection = 'failed'::text) AND (a.order_version IS NOT NULL) AND (EXISTS ( SELECT
                   FROM checkout_commands d
                  WHERE ((d.checkout_id = a.checkout_id) AND (d.quote_revision = a.quote_revision) AND (d.attempt_id = a.attempt_id) AND (d.operation = 'charge'::text) AND (d.admission_result = 'declined'::text)))))) AS jsonb_build_object
           FROM checkout_attempts a
          WHERE ((a.checkout_id = ($1)::text) AND (a.woo_site IS NULL))
          ORDER BY a.attempt_id DESC
         LIMIT 1)) AS jsonb_build_object;
END;

CREATE FUNCTION recovery_resource_id(uuid) RETURNS bigint
    LANGUAGE sql IMMUTABLE STRICT
    SET search_path TO 'pg_catalog', 'pg_temp'
    BEGIN ATOMIC
 SELECT (1 + ((('x'::text || substr(replace(($1)::text, '-'::text, ''::text), 1, 15)))::bit(60))::bigint);
END;

CREATE TABLE recovery_generations (
    source_id uuid NOT NULL,
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    session_hash bytea,
    email text NOT NULL,
    lines jsonb NOT NULL,
    state text NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone NOT NULL,
    mutated_at timestamp with time zone NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    token_hash bytea,
    token_until timestamp with time zone,
    attempt_id uuid,
    lease_until timestamp with time zone,
    CONSTRAINT recovery_generations_check CHECK ((mutated_at >= created_at)),
    CONSTRAINT recovery_generations_check1 CHECK ((expires_at > created_at)),
    CONSTRAINT recovery_generations_check2 CHECK ((token_until <= expires_at)),
    CONSTRAINT recovery_generations_check3 CHECK ((lease_until <= expires_at)),
    CONSTRAINT recovery_generations_check4 CHECK (((token_hash IS NULL) = (token_until IS NULL))),
    CONSTRAINT recovery_generations_check5 CHECK (((token_hash IS NULL) OR ((session_hash IS NOT NULL) AND (state = 'abandoned'::text)))),
    CONSTRAINT recovery_generations_check6 CHECK ((((session_hash IS NOT NULL) AND (state = ANY (ARRAY['restoring'::text, 'interrupted'::text]))) = (attempt_id IS NOT NULL))),
    CONSTRAINT recovery_generations_check7 CHECK ((((session_hash IS NOT NULL) AND (state = 'restoring'::text)) = (lease_until IS NOT NULL))),
    CONSTRAINT recovery_generations_lines_check CHECK ((jsonb_typeof(lines) = 'array'::text)),
    CONSTRAINT recovery_generations_session_hash_check CHECK ((octet_length(session_hash) = 32)),
    CONSTRAINT recovery_generations_state_check CHECK ((state = ANY (ARRAY['active'::text, 'abandoned'::text, 'restoring'::text, 'interrupted'::text, 'expired'::text, 'dismissed'::text, 'converted'::text, 'restored'::text]))),
    CONSTRAINT recovery_generations_token_hash_check CHECK ((octet_length(token_hash) = 32)),
    CONSTRAINT recovery_generations_version_check CHECK ((version > 0))
);

CREATE VIEW checkout_recovery_suppressions WITH (security_barrier='true') AS
 SELECT source_id,
    id
   FROM recovery_generations g
  WHERE (EXISTS ( SELECT
           FROM (checkout_attempts a
             JOIN checkout_commands c USING (checkout_id, quote_revision, attempt_id))
          WHERE ((a.origin_installation = g.source_id) AND (a.woo_order_id IS NOT NULL) AND (lower(btrim((a.frozen_quote #>> '{Quote,billing_address,email}'::text[]))) = g.email) AND ((a.projection = ANY (ARRAY['pending'::text, 'on-hold'::text, 'paid'::text])) OR (a.funds = ANY (ARRAY['captured'::text, 'partially_refunded'::text, 'refunded'::text]))) AND (c.operation = 'prepare'::text) AND (c.state = 'completed'::text) AND (c.completed_at >= g.created_at))));

CREATE TABLE orders (
    checkout_marketing_until timestamptz,
    id bigint NOT NULL,
    number text,
    order_key text,
    checkout_id uuid,
    customer_id bigint,
    source text,
    order_state text,
    funds_state text,
    stock_state text,
    fulfillment_holds text[],
    market_id text,
    locale text,
    currency text,
    price_decimals smallint,
    exchange_rate text,
    prices_include_tax boolean,
    payment_method text,
    payment_method_title text,
    provider_reference text,
    billing_address jsonb,
    shipping_address jsonb,
    pickup_point jsonb,
    subtotal_amount numeric(20,6),
    discount_total numeric(20,6),
    discount_tax numeric(20,6),
    shipping_total numeric(20,6),
    shipping_tax numeric(20,6),
    tax_total numeric(20,6),
    total_amount numeric(20,6),
    refunded_total numeric(20,6),
    location_needed boolean,
    customer_note text,
    replacement_for_return_id uuid,
    version bigint DEFAULT 1 NOT NULL,
    paid_at timestamp with time zone,
    completed_at timestamp with time zone,
    cancelled_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT orders_version_check CHECK ((version > 0))
);

CREATE VIEW checkout_recovery_entries WITH (security_barrier='true') AS
SELECT g.source_id, g.id, recovery_resource_id(g.id) AS resource_id, g.email, g.lines,
       CASE WHEN g.expires_at <= statement_timestamp() THEN 'expired'
            WHEN o.id IS NOT NULL AND g.state IN ('active','abandoned') THEN 'converted'
            ELSE g.state END AS state,
       g.version, g.created_at, g.mutated_at, g.expires_at, g.token_until, g.lease_until,
       c.quote->>'currency' AS currency, c.quote->>'total' AS total, c.quote->>'decimals' AS scale,
       (c.marketing AND c.consent_expires > statement_timestamp()) AS confirmed, o.id AS order_id
FROM recovery_generations g
LEFT JOIN checkout_cart_commits c ON c.source_id=g.source_id AND c.recovery_id=g.id
LEFT JOIN LATERAL (
    SELECT placed.id FROM orders placed
    WHERE lower(btrim(placed.billing_address->>'email')) = g.email
      AND placed.created_at >= g.created_at AND placed.order_state NOT IN ('cancelled','failed')
    ORDER BY placed.created_at, placed.id LIMIT 1
) o ON true
WHERE g.source_id = (SELECT store_id FROM public.store_identity) AND g.session_hash IS NOT NULL
  AND NOT EXISTS (SELECT FROM store_exit x WHERE x.phase <> 'connected');


CREATE TABLE custom_field_definitions (
    id bigint NOT NULL,
    definition_id bigint NOT NULL,
    key text NOT NULL,
    name text NOT NULL,
    value_type text NOT NULL,
    public boolean DEFAULT false NOT NULL,
    required boolean DEFAULT false NOT NULL,
    is_list boolean DEFAULT false NOT NULL,
    filterable boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    reference_revision uuid,
    CONSTRAINT custom_field_definitions_id_check CHECK ((id > 0)),
    CONSTRAINT custom_field_definitions_key_check CHECK (((key ~ '^[a-z][a-z0-9_]{0,63}$'::text) AND (key <> 'system'::text))),
    CONSTRAINT custom_field_definitions_name_check CHECK (((length(name) >= 1) AND (length(name) <= 160)))
);

ALTER TABLE custom_field_definitions ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME custom_field_definitions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE native_field_definitions (
    id bigint DEFAULT nextval('custom_field_definitions_id_seq'::regclass) NOT NULL,
    owner_type text NOT NULL,
    namespace text NOT NULL,
    key text NOT NULL,
    name text NOT NULL,
    value_type text NOT NULL,
    is_list boolean NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    public_read boolean DEFAULT false NOT NULL,
    revision bigint DEFAULT 1 NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT native_field_definitions_check CHECK (((NOT is_list) OR value_type LIKE '%\_reference' OR (owner_type='product' AND value_type='single_line_text_field'))),
    CONSTRAINT native_field_definitions_customer_check CHECK ((((NOT public_read) OR (owner_type = 'customer'::text)) AND ((owner_type <> 'customer'::text) OR ((value_type = 'single_line_text_field'::text) AND (NOT is_list))))),
    CONSTRAINT native_field_definitions_key_check CHECK ((key ~ '^[a-z][a-z0-9_]{0,63}$'::text)),
    CONSTRAINT native_field_definitions_name_check CHECK (((length(name) >= 1) AND (length(name) <= 160))),
    CONSTRAINT native_field_definitions_namespace_check CHECK ((namespace ~ '^[a-z][a-z0-9_]{0,63}$'::text)),
    CONSTRAINT native_field_definitions_owner_type_check CHECK ((owner_type = ANY (ARRAY['shop'::text, 'page'::text, 'article'::text, 'product'::text, 'variant'::text, 'customer'::text]))),
    CONSTRAINT native_field_definitions_revision_check CHECK ((revision > 0)),
    CONSTRAINT native_field_definitions_value_type_check CHECK ((owner_type='product' AND value_type IN ('date','boolean','number_decimal','number_integer')) OR (value_type = ANY (ARRAY['single_line_text_field'::text, 'page_reference'::text, 'article_reference'::text, 'product_reference'::text, 'variant_reference'::text])))
);

CREATE TABLE native_metafield_documents (
    id bigint NOT NULL,
    source_id uuid NOT NULL,
    owner_type text NOT NULL,
    owner_id bigint NOT NULL,
    revision bigint DEFAULT 1 NOT NULL,
    values_json jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT native_metafield_documents_check CHECK ((((owner_type = 'shop'::text) AND (owner_id = 0)) OR ((owner_type <> 'shop'::text) AND (owner_id > 0)))),
    CONSTRAINT native_metafield_documents_id_check CHECK ((id > 0)),
    CONSTRAINT native_metafield_documents_owner_type_check CHECK ((owner_type = ANY (ARRAY['shop'::text, 'page'::text, 'article'::text, 'product'::text, 'variant'::text, 'customer'::text]))),
    CONSTRAINT native_metafield_documents_revision_check CHECK ((revision > 0)),
    CONSTRAINT native_metafield_documents_source_id_check CHECK ((source_id <> '00000000-0000-0000-0000-000000000000'::uuid)),
    CONSTRAINT native_metafield_documents_values_json_check CHECK ((jsonb_typeof(values_json) = 'object'::text))
);

SET LOCAL search_path TO public, commerce;

CREATE TABLE customer_account_sessions (
    source_id uuid NOT NULL,
    customer_id bigint NOT NULL,
    session_hash bytea NOT NULL,
    address_hash bytea NOT NULL,
    expires_at timestamp with time zone NOT NULL
);


CREATE TABLE stores (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    name text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    edge_paused boolean DEFAULT false NOT NULL,
    billing_paused boolean DEFAULT false NOT NULL,
    suspended_at timestamp with time zone,
    suspended_reason text DEFAULT ''::text NOT NULL,
    password_enabled boolean DEFAULT true NOT NULL,
    password text DEFAULT substr(encode(uuid_send(gen_random_uuid()), 'hex'::text), 1, 10) NOT NULL,
    password_message text DEFAULT ''::text NOT NULL,
    password_token bytea DEFAULT (uuid_send(gen_random_uuid()) || uuid_send(gen_random_uuid())) NOT NULL,
    origin_budget_multiplier smallint DEFAULT 1 NOT NULL,
    CONSTRAINT stores_name_check CHECK (((char_length(name) >= 1) AND (char_length(name) <= 100))),
    CONSTRAINT stores_origin_budget_multiplier_check CHECK (((origin_budget_multiplier >= 1) AND (origin_budget_multiplier <= 16))),
    CONSTRAINT stores_password_check CHECK (((char_length(password) >= 1) AND (char_length(password) <= 100))),
    CONSTRAINT stores_password_message_check CHECK ((char_length(password_message) <= 500)),
    CONSTRAINT stores_password_token_check CHECK ((octet_length(password_token) = 32))
);

SET LOCAL search_path TO commerce, public;


CREATE TABLE custom_data_commands (
    operation text NOT NULL,
    idempotency_key text NOT NULL,
    request_digest bytea NOT NULL,
    result_id bigint DEFAULT 0 NOT NULL,
    result_revision bigint DEFAULT 0 NOT NULL,
    expires_at timestamp with time zone DEFAULT (now() + '7 days'::interval) NOT NULL,
    result_json jsonb,
    CONSTRAINT custom_data_commands_idempotency_key_check CHECK ((idempotency_key ~ '^[A-Za-z0-9_.:-]{1,100}$'::text)),
    CONSTRAINT custom_data_commands_request_digest_check CHECK ((octet_length(request_digest) = 32))
);

CREATE FUNCTION erase_customer_custom_data(uuid, bigint) RETURNS jsonb
    LANGUAGE sql STRICT SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    BEGIN ATOMIC
 SELECT pg_advisory_xact_lock(hashtextextended(('custom-data:'::text || ((SELECT store_id FROM public.store_identity))::text), (0)::bigint)) AS pg_advisory_xact_lock;
 WITH erased AS (
          DELETE FROM native_metafield_documents
           WHERE ((native_metafield_documents.source_id = $1) AND (native_metafield_documents.owner_type = 'customer'::text) AND (native_metafield_documents.owner_id = $2))
           RETURNING native_metafield_documents.id,
             native_metafield_documents.values_json
         ), expired AS (
          DELETE FROM custom_data_commands c
            USING erased e
           WHERE ((c.operation = 'metafields.patch'::text) AND (c.result_id = e.id) AND (c.expires_at <= now()))
         ), retained AS (
          UPDATE custom_data_commands c SET result_id = 0, result_revision = 0, result_json = NULL::jsonb, request_digest = decode(repeat('00'::text, 32), 'hex'::text)
            FROM erased e
           WHERE ((c.operation = 'metafields.patch'::text) AND (c.result_id = e.id) AND (c.expires_at > now()))
         )
  SELECT erased.values_json
    FROM erased;
END;

CREATE FUNCTION fence_checkout_grant_selection() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    IF OLD.checkout_selection='disabled' AND NEW.checkout_selection<>'disabled' THEN
        RAISE EXCEPTION 'checkout generation already disabled';
    END IF;
    IF NEW.ended IS NOT NULL THEN NEW.checkout_selection := 'disabled'; END IF;
    IF OLD.checkout_selection='selected' AND NEW.checkout_selection='unselected' THEN
        RAISE EXCEPTION 'disabling a checkout generation requires a tombstone';
    END IF;
    RETURN NEW;
END $$;

CREATE FUNCTION fence_payment_drain_write() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    IF TG_OP='DELETE' THEN
        PERFORM pg_advisory_xact_lock_shared(hashtextextended((SELECT store_id FROM public.store_identity)::text,210));
        RETURN OLD;
    END IF;
    PERFORM pg_advisory_xact_lock_shared(hashtextextended((SELECT store_id FROM public.store_identity)::text,210));
    RETURN NEW;
END;
$$;

CREATE FUNCTION guard_checkout_location_balance() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE held bigint; available bigint:=CASE WHEN TG_OP='DELETE' THEN 0 ELSE NEW.quantity END;
BEGIN
    EXECUTE format($q$SELECT coalesce(sum(n.quantity),0) FROM %1$I.checkout_attempts a
        CROSS JOIN LATERAL %1$I.checkout_named_lines(a.inventory_identity) n
        WHERE a.location_phase='held' AND n.owner_id=$1 AND n.location_id=$2$q$,TG_TABLE_SCHEMA)
        INTO held USING OLD.owner_id,OLD.location_id;
    IF held>available THEN RAISE EXCEPTION 'named stock belongs to an active checkout'; END IF;
    RETURN CASE WHEN TG_OP='DELETE' THEN OLD ELSE NEW END;
END $_$;

CREATE FUNCTION plain_snippet(value text, max_bytes integer) RETURNS text
    LANGUAGE plpgsql IMMUTABLE
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
DECLARE
    snippet text := regexp_replace(coalesce(value, ''), '<[^>]+>', ' ', 'g');
    lo integer := 0;
    hi integer;
    mid integer;
BEGIN
    snippet := replace(replace(replace(replace(replace(replace(snippet,
        '&lt;', '<'), '&gt;', '>'), '&quot;', '"'), '&#39;', ''''), '&nbsp;', ' '), '&amp;', '&');
    snippet := btrim(regexp_replace(snippet, '[[:space:] ]+', ' ', 'g'));
    IF octet_length(snippet) <= max_bytes THEN
        RETURN snippet;
    END IF;

    -- Find the longest prefix that fits without bisecting a UTF-8 character.
    hi := least(length(snippet), max_bytes);
    WHILE lo < hi LOOP
        mid := (lo + hi + 1) / 2;
        IF octet_length(left(snippet, mid)) <= max_bytes THEN
            lo := mid;
        ELSE
            hi := mid - 1;
        END IF;
    END LOOP;
    RETURN rtrim(left(snippet, lo));
END $$;

CREATE FUNCTION product_search_vector(title text, sku text, excerpt text, description text) RETURNS tsvector
    LANGUAGE sql IMMUTABLE STRICT
    SET search_path TO 'pg_catalog', 'pg_temp'
    RETURN (((setweight(to_tsvector('simple'::regconfig, title), 'A'::"char") || setweight(to_tsvector('simple'::regconfig, sku), 'A'::"char")) || setweight(to_tsvector('simple'::regconfig, excerpt), 'B'::"char")) || setweight(to_tsvector('simple'::regconfig, description), 'C'::"char"));

CREATE FUNCTION project_cart_recovery() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE lines jsonb:=NEW.quote->'Lines'; email text:=lower(btrim(NEW.selection#>>'{Billing,email}')); g record;
BEGIN
    IF NEW.source_id=(SELECT store_id FROM public.store_identity) THEN
        email:=lower(btrim(NEW.selection#>>'{billing,email}'));
        lines:=nullif(NEW.selection->'lines','null'::jsonb);
    END IF;
    IF TG_OP='UPDATE' AND NEW.change_id=OLD.change_id THEN RETURN NEW; END IF;
    EXECUTE format('SELECT id,state,expires_at FROM %I.recovery_generations WHERE source_id=$1 AND session_hash=$2 AND state IN (''active'',''abandoned'',''restoring'',''interrupted'') FOR UPDATE',TG_TABLE_SCHEMA)
        INTO g USING NEW.source_id,NEW.session_hash;
    IF g.id IS NOT NULL AND g.state IN ('restoring','interrupted') THEN RAISE EXCEPTION 'restoration outcome pending'; END IF;
    IF g.id IS NOT NULL AND (g.expires_at<=NEW.changed_at OR coalesce(email,'')='' OR coalesce(jsonb_array_length(lines),0)=0) THEN
        EXECUTE format('UPDATE %I.recovery_generations SET state=$3,version=version+1,token_hash=NULL,token_until=NULL WHERE source_id=$1 AND id=$2',TG_TABLE_SCHEMA) USING NEW.source_id,g.id,CASE WHEN g.expires_at<=NEW.changed_at THEN 'expired' ELSE 'dismissed' END;
        g.id:=NULL;
    END IF;
    NEW.recovery_id:=NULL;
    IF coalesce(email,'')='' OR coalesce(jsonb_array_length(lines),0)=0 THEN NULL;
    ELSIF g.id IS NULL THEN
        EXECUTE format('INSERT INTO %I.recovery_generations(source_id,session_hash,email,lines,state,created_at,mutated_at,expires_at) VALUES($1,$2,$3,$4,''active'',$5,$5,$5+interval ''30 days'') RETURNING id',TG_TABLE_SCHEMA)
            INTO NEW.recovery_id USING NEW.source_id,NEW.session_hash,email,lines,NEW.changed_at;
    ELSE
        EXECUTE format('UPDATE %I.recovery_generations SET email=$3,lines=$4,mutated_at=$5,state=''active'',version=version+1,token_hash=NULL,token_until=NULL WHERE source_id=$1 AND id=$2',TG_TABLE_SCHEMA) USING NEW.source_id,g.id,email,lines,NEW.changed_at;
        NEW.recovery_id:=g.id;
    END IF;
    EXECUTE format('UPDATE %I.checkout_cart_commits SET recovery_id=$3 WHERE source_id=$1 AND checkout_id=$2 AND recovery_id IS DISTINCT FROM $3',TG_TABLE_SCHEMA) USING NEW.source_id,NEW.checkout_id,NEW.recovery_id;
    RETURN NULL;
END $_$;

CREATE TABLE metaobject_definitions (
    id bigint NOT NULL,
    type text NOT NULL,
    name text NOT NULL,
    storefront_access text DEFAULT 'none'::text NOT NULL,
    revision bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    cursor_revision uuid NOT NULL,
    CONSTRAINT metaobject_definitions_id_check CHECK ((id > 0)),
    CONSTRAINT metaobject_definitions_name_check CHECK (((length(name) >= 1) AND (length(name) <= 160))),
    CONSTRAINT metaobject_definitions_revision_check CHECK ((revision > 0)),
    CONSTRAINT metaobject_definitions_storefront_access_check CHECK ((storefront_access = ANY (ARRAY['none'::text, 'public_read'::text]))),
    CONSTRAINT metaobject_definitions_type_check CHECK ((type ~ '^[a-z][a-z0-9_]{0,63}$'::text))
);

CREATE TABLE metaobject_entries (
    id bigint NOT NULL,
    definition_id bigint NOT NULL,
    handle text NOT NULL,
    status text DEFAULT 'draft'::text NOT NULL,
    values_json jsonb DEFAULT '{}'::jsonb NOT NULL,
    revision bigint DEFAULT 1 NOT NULL,
    deleted_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT metaobject_entries_check CHECK (((deleted_at IS NULL) OR ((status = 'draft'::text) AND (values_json = '{}'::jsonb)))),
    CONSTRAINT metaobject_entries_handle_check CHECK ((handle ~ '^[a-z0-9][a-z0-9_-]{0,99}$'::text)),
    CONSTRAINT metaobject_entries_id_check CHECK ((id > 0)),
    CONSTRAINT metaobject_entries_revision_check CHECK ((revision > 0)),
    CONSTRAINT metaobject_entries_status_check CHECK ((status = ANY (ARRAY['draft'::text, 'active'::text]))),
    CONSTRAINT metaobject_entries_values_json_check CHECK ((jsonb_typeof(values_json) = 'object'::text))
);

CREATE FUNCTION public_metaobject_count(p_type text, p_prefix text) RETURNS bigint
    LANGUAGE sql STABLE STRICT SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    SET plan_cache_mode TO 'force_custom_plan'
    BEGIN ATOMIC
 SELECT count(*) AS count
    FROM metaobject_entries e
   WHERE ((e.status = 'active'::text) AND (e.definition_id = ( SELECT d.id
            FROM metaobject_definitions d
           WHERE ((d.type = public_metaobject_count.p_type) AND (d.storefront_access = 'public_read'::text)))) AND ((public_metaobject_count.p_prefix = ''::text) OR (((e.handle COLLATE "C") >= public_metaobject_count.p_prefix) AND ((e.handle COLLATE "C") < (public_metaobject_count.p_prefix || chr(127))))));
END;

CREATE VIEW public_metaobjects WITH (security_barrier='true') AS
 SELECT e.id,
    d.type,
    e.handle,
    COALESCE(( SELECT jsonb_object_agg(f.key, (e.values_json -> f.key)) AS jsonb_object_agg
           FROM custom_field_definitions f
          WHERE ((f.definition_id = e.definition_id) AND f.public AND (f.value_type = 'single_line_text_field'::text) AND (jsonb_typeof((e.values_json -> f.key)) = 'string'::text))), '{}'::jsonb) AS fields
   FROM (metaobject_entries e
     JOIN metaobject_definitions d ON (((d.id = e.definition_id))))
  WHERE ((d.storefront_access = 'public_read'::text) AND (e.status = 'active'::text));

CREATE FUNCTION public_metaobject_page(p_type text, p_prefix text, p_after_id bigint, p_by_handle boolean, p_reverse boolean, p_after_handle text, p_limit integer) RETURNS TABLE(id bigint, handle text, fields jsonb, ordinal bigint)
    LANGUAGE sql STABLE STRICT SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    SET plan_cache_mode TO 'force_custom_plan'
    BEGIN ATOMIC
 WITH definition AS MATERIALIZED (
          SELECT d.id
            FROM metaobject_definitions d
           WHERE ((d.type = public_metaobject_page.p_type) AND (d.storefront_access = 'public_read'::text))
         )
  SELECT p.id,
     p.handle,
     p.fields,
     k."position"
    FROM (unnest(
         CASE
             WHEN (public_metaobject_page.p_by_handle AND public_metaobject_page.p_reverse) THEN ARRAY( SELECT e.id
                FROM metaobject_entries e
               WHERE ((e.definition_id = ( SELECT d.id
                        FROM definition d)) AND (e.status = 'active'::text) AND ((public_metaobject_page.p_after_id = 0) OR (ROW(e.handle, e.id) < ROW(public_metaobject_page.p_after_handle, public_metaobject_page.p_after_id))) AND ((public_metaobject_page.p_prefix = ''::text) OR (((e.handle COLLATE "C") >= public_metaobject_page.p_prefix) AND ((e.handle COLLATE "C") < (public_metaobject_page.p_prefix || chr(127))))))
               ORDER BY e.handle DESC, e.id DESC
              LIMIT check_public_metaobject_page_limit(public_metaobject_page.p_limit))
             WHEN public_metaobject_page.p_by_handle THEN ARRAY( SELECT e.id
                FROM metaobject_entries e
               WHERE ((e.definition_id = ( SELECT d.id
                        FROM definition d)) AND (e.status = 'active'::text) AND ((public_metaobject_page.p_after_id = 0) OR (ROW(e.handle, e.id) > ROW(public_metaobject_page.p_after_handle, public_metaobject_page.p_after_id))) AND ((public_metaobject_page.p_prefix = ''::text) OR (((e.handle COLLATE "C") >= public_metaobject_page.p_prefix) AND ((e.handle COLLATE "C") < (public_metaobject_page.p_prefix || chr(127))))))
               ORDER BY e.handle, e.id
              LIMIT check_public_metaobject_page_limit(public_metaobject_page.p_limit))
             WHEN public_metaobject_page.p_reverse THEN ARRAY( SELECT e.id
                FROM metaobject_entries e
               WHERE ((e.definition_id = ( SELECT d.id
                        FROM definition d)) AND (e.status = 'active'::text) AND ((public_metaobject_page.p_after_id = 0) OR (e.id < public_metaobject_page.p_after_id)) AND ((public_metaobject_page.p_prefix = ''::text) OR (((e.handle COLLATE "C") >= public_metaobject_page.p_prefix) AND ((e.handle COLLATE "C") < (public_metaobject_page.p_prefix || chr(127))))))
               ORDER BY e.id DESC
              LIMIT check_public_metaobject_page_limit(public_metaobject_page.p_limit))
             ELSE ARRAY( SELECT e.id
                FROM metaobject_entries e
               WHERE ((e.definition_id = ( SELECT d.id
                        FROM definition d)) AND (e.status = 'active'::text) AND ((public_metaobject_page.p_after_id = 0) OR (e.id > public_metaobject_page.p_after_id)) AND ((public_metaobject_page.p_prefix = ''::text) OR (((e.handle COLLATE "C") >= public_metaobject_page.p_prefix) AND ((e.handle COLLATE "C") < (public_metaobject_page.p_prefix || chr(127))))))
               ORDER BY e.id
              LIMIT check_public_metaobject_page_limit(public_metaobject_page.p_limit))
         END) WITH ORDINALITY k(entry_id, "position")
      CROSS JOIN LATERAL ( SELECT v.id,
             v.handle,
             v.fields
            FROM public_metaobjects v
           WHERE ((v.type = public_metaobject_page.p_type) AND (v.id = k.entry_id))
          OFFSET 0) p);
END;

CREATE TABLE custom_reference_targets (
    field_id bigint NOT NULL,
    target_definition_id bigint NOT NULL
);

CREATE VIEW public_metaobject_types WITH (security_barrier='true') AS
 SELECT type,
    revision,
    cursor_revision
   FROM metaobject_definitions
  WHERE (storefront_access = 'public_read'::text);

CREATE FUNCTION public_metaobject_reference_stamps(p_type text, p_keys text[]) RETURNS TABLE(stamp text, mixed_keys text[])
    LANGUAGE sql STABLE STRICT SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    BEGIN ATOMIC
 SELECT encode(sha256(convert_to((COALESCE(jsonb_agg(jsonb_build_array(f.key, f.reference_revision, targets.stamps) ORDER BY (f.key COLLATE "C")), '[]'::jsonb))::text, 'UTF8'::name)), 'hex'::text) AS encode,
     COALESCE(array_agg(f.key) FILTER (WHERE (f.value_type = 'mixed_reference'::text)), '{}'::text[]) AS "coalesce"
    FROM ((metaobject_definitions d
      JOIN custom_field_definitions f ON (((f.definition_id = d.id))))
      CROSS JOIN LATERAL ( SELECT COALESCE(jsonb_agg(jsonb_build_array(v.type, v.cursor_revision) ORDER BY (v.type COLLATE "C")), '[]'::jsonb) AS stamps
            FROM ((custom_reference_targets a
              JOIN metaobject_definitions t ON (((t.id = a.target_definition_id))))
              JOIN public_metaobject_types v ON (((v.type = t.type))))
           WHERE ((a.field_id = f.id))) targets)
   WHERE ((d.type = public_metaobject_reference_stamps.p_type) AND (d.storefront_access = 'public_read'::text) AND (f.key = ANY (public_metaobject_reference_stamps.p_keys)) AND f.public AND (NOT f.is_list) AND (f.value_type = ANY (ARRAY['metaobject_reference'::text, 'mixed_reference'::text])));
END;

CREATE TABLE custom_reference_edges (
    definition_id bigint NOT NULL,
    entry_id bigint NOT NULL,
    field_id bigint NOT NULL,
    "position" integer NOT NULL,
    target_definition_id bigint NOT NULL,
    target_id bigint NOT NULL,
    CONSTRAINT custom_reference_edges_position_check CHECK ((("position" >= 0) AND ("position" <= 99)))
);

CREATE VIEW public_metaobject_edges WITH (security_barrier='true') AS
 SELECT d.type,
    x.entry_id,
    f.key,
    array_agg(t.id ORDER BY x."position") AS targets
   FROM (((((custom_reference_edges x
     JOIN metaobject_entries e ON (((e.id = x.entry_id) AND (e.status = 'active'::text))))
     JOIN metaobject_definitions d ON (((d.id = e.definition_id) AND (d.storefront_access = 'public_read'::text))))
     JOIN custom_field_definitions f ON (((f.id = x.field_id) AND (f.definition_id = e.definition_id) AND f.public)))
     JOIN metaobject_entries t ON (((t.id = x.target_id) AND (t.status = 'active'::text))))
     JOIN metaobject_definitions td ON (((td.id = t.definition_id) AND (td.storefront_access = 'public_read'::text))))
  WHERE ((f.value_type = ANY (ARRAY['metaobject_reference'::text, 'mixed_reference'::text])) AND (
        CASE
            WHEN f.is_list THEN ((e.values_json -> f.key) -> x."position")
            ELSE (e.values_json -> f.key)
        END = jsonb_build_object('kind', 'metaobject', 'id', (t.id)::text)))
  GROUP BY d.type, x.entry_id, f.key;

CREATE FUNCTION public_metaobject_single_references(p_type text, p_entries bigint[], p_keys text[]) RETURNS TABLE(entry_id bigint, key text, value_type text, target_id bigint, target_type text, target_handle text, target_fields jsonb)
    LANGUAGE sql STABLE STRICT SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    SET plan_cache_mode TO 'force_custom_plan'
    BEGIN ATOMIC
 WITH selected_fields AS MATERIALIZED (
          SELECT f_1.key,
             f_1.value_type
            FROM (metaobject_definitions d
              JOIN custom_field_definitions f_1 ON (((f_1.definition_id = d.id))))
           WHERE ((d.type = public_metaobject_single_references.p_type) AND (d.storefront_access = 'public_read'::text) AND (f_1.key = ANY (public_metaobject_single_references.p_keys)) AND f_1.public AND (NOT f_1.is_list) AND (f_1.value_type = ANY (ARRAY['metaobject_reference'::text, 'mixed_reference'::text])))
         )
  SELECT k.id,
     f.key,
     f.value_type,
     t.id,
     t.type,
     t.handle,
     t.fields
    FROM (((( SELECT DISTINCT ids.id
            FROM unnest(public_metaobject_single_references.p_entries) ids(id)) k
      CROSS JOIN selected_fields f)
      CROSS JOIN LATERAL ( SELECT e_1.targets[1] AS id
            FROM public_metaobject_edges e_1
           WHERE ((e_1.type = public_metaobject_single_references.p_type) AND (e_1.entry_id = k.id) AND (e_1.key = f.key) AND (cardinality(e_1.targets) = 1))
          OFFSET 0) e)
      CROSS JOIN LATERAL ( SELECT v.id,
             v.type,
             v.handle,
             v.fields
            FROM public_metaobjects v
           WHERE ((v.id = e.id))
          OFFSET 0) t);
END;

CREATE FUNCTION publish_checkout_abandonment() RETURNS boolean
    LANGUAGE sql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    BEGIN ATOMIC
 WITH due AS (
          SELECT c.source_id,
             c.checkout_id
            FROM checkout_cart_commits c
           WHERE ((c.recovery_id IS NOT NULL) AND (c.announced_change IS DISTINCT FROM c.change_id) AND (c.abandon_at <= statement_timestamp()))
           ORDER BY c.abandon_at, c.checkout_id
          LIMIT 50
          FOR UPDATE OF c SKIP LOCKED
         ), advanced AS (
          UPDATE checkout_cart_commits c SET announced_change = c.change_id, announced_consent = c.consent_version, announced_at = c.abandon_at
            FROM due d
           WHERE ((c.source_id = d.source_id) AND (c.checkout_id = d.checkout_id))
           RETURNING 1
         )
  SELECT (EXISTS ( SELECT
            FROM advanced)) AS "exists";
END;

CREATE FUNCTION publish_payment_receipt() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE
    base text := 'public';
    kind text;
    fact jsonb;
    resource jsonb;
BEGIN
    EXECUTE format('SELECT topic, convert_from(body,''UTF8'')::jsonb FROM %I.payment_outbox
                    WHERE event_id=$2 AND digest=$3 AND state=''done''',TG_TABLE_SCHEMA)
        INTO STRICT kind,fact USING (SELECT store_id FROM public.store_identity),NEW.event_id,NEW.digest;
    IF kind='payment.recheck' THEN RETURN NULL; END IF;
    resource := jsonb_build_object('kind','order','id',fact#>>'{resource,id}');
    IF kind='order.refunded' AND (fact->'resource') ? 'refund_id' THEN
        resource := resource || jsonb_build_object('refund_id',fact#>>'{resource,refund_id}');
    END IF;
    IF fact IS DISTINCT FROM jsonb_build_object('version',1,'store_id',(SELECT store_id FROM public.store_identity),'id',NEW.event_id,
            'origin','platform','time',fact->>'time','type',kind,'resource',resource)
        OR COALESCE(resource->>'id','') !~ '^[1-9][0-9]{0,18}$'
        OR (resource ? 'refund_id' AND COALESCE(resource->>'refund_id','') !~ '^[1-9][0-9]{0,18}$')
        OR COALESCE(fact->>'time','') !~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}([.][0-9]{1,9})?(Z|[+-][0-9]{2}:[0-9]{2})$'
    THEN RAISE EXCEPTION 'invalid ledger event envelope'; END IF;
    IF kind IN ('order.created','order.paid','order.fulfilled') THEN
        PERFORM commerce.publish_native_order(kind,(resource->>'id')::bigint,NEW.event_id,(fact->>'time')::timestamptz,'ledger');
        RETURN NULL;
    END IF;
    EXECUTE format('INSERT INTO %I.watermill_platform_events(uuid,payload,metadata,transaction_id)
                    VALUES($1,$2,''{}'',pg_current_xact_id())',base)
        USING NEW.event_id::text,fact;
    RETURN NULL;
END;
$_$;

CREATE TABLE payment_outbox (
    event_id uuid NOT NULL,
    topic text NOT NULL,
    business_key text NOT NULL,
    body bytea NOT NULL,
    digest text GENERATED ALWAYS AS (encode(sha256(body), 'hex'::text)) STORED NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    state text DEFAULT 'ready'::text NOT NULL,
    due_at timestamp with time zone DEFAULT now() NOT NULL,
    last_turn timestamp with time zone,
    job_id bigint,
    wake_hash bytea,
    recheck_resolved boolean DEFAULT false NOT NULL,
    hold_receipt uuid,
    hold_required boolean,
    hold_version bigint,
    recheck_attempts smallint DEFAULT 0 NOT NULL,
    CONSTRAINT payment_outbox_body_check CHECK (((octet_length(body) >= 1) AND (octet_length(body) <= 16384))),
    CONSTRAINT payment_outbox_business_key_check CHECK (((length(business_key) >= 1) AND (length(business_key) <= 256))),
    CONSTRAINT payment_outbox_check CHECK (((state <> ALL (ARRAY['queued'::text, 'working'::text])) OR (job_id IS NOT NULL))),
    CONSTRAINT payment_outbox_check1 CHECK (((topic = 'payment.recheck'::text) OR ((wake_hash IS NULL) AND (NOT recheck_resolved)))),
    CONSTRAINT payment_outbox_check2 CHECK (((topic <> 'payment.recheck'::text) OR (state <> 'done'::text) OR recheck_resolved)),
    CONSTRAINT payment_outbox_check3 CHECK (((hold_receipt IS NULL) = (hold_required IS NULL))),
    CONSTRAINT payment_outbox_check4 CHECK (((hold_receipt IS NULL) OR (topic = 'payment.recheck'::text))),
    CONSTRAINT payment_outbox_check5 CHECK (((hold_version IS NULL) OR (hold_receipt IS NOT NULL))),
    CONSTRAINT payment_outbox_check6 CHECK (((topic = 'payment.recheck'::text) OR (recheck_attempts = 0))),
    CONSTRAINT payment_outbox_hold_version_check CHECK (((hold_version > 0) AND (hold_version < '9223372036854775807'::bigint))),
    CONSTRAINT payment_outbox_job_id_check CHECK ((job_id > 0)),
    CONSTRAINT payment_outbox_recheck_attempts_check CHECK ((recheck_attempts >= 0)),
    CONSTRAINT payment_outbox_state_check CHECK ((state = ANY (ARRAY['ready'::text, 'queued'::text, 'working'::text, 'done'::text, 'quarantined'::text]))),
    CONSTRAINT payment_outbox_topic_check CHECK ((topic = ANY (ARRAY['payment.recheck'::text, 'order.created'::text, 'order.paid'::text, 'order.cancelled'::text, 'order.fulfilled'::text, 'order.refunded'::text]))),
    CONSTRAINT payment_outbox_wake_hash_check CHECK ((octet_length(wake_hash) = 32))
);

CREATE FUNCTION refresh_translation_search_text(target_source uuid, target_product bigint, target_market text, target_locale text) RETURNS void
    LANGUAGE plpgsql
    AS $$
DECLARE
    title text;
    excerpt text;
    description text;
BEGIN
    -- A product's fields can be edited in different transactions. Serialize
    -- their projection and take a fresh snapshot after acquiring the lock.
    PERFORM pg_advisory_xact_lock(hashtextextended(
        jsonb_build_array('translation_search_texts', target_source, target_product, target_market, target_locale)::text, 0));
    SELECT plain_snippet(max(value) FILTER (WHERE field = 'title'), 1024),
        plain_snippet(max(value) FILTER (WHERE field = 'short_description'), 1024),
        plain_snippet(max(value) FILTER (WHERE field = 'description'), 1024)
    INTO title, excerpt, description
    FROM translation_fields
    WHERE (source_id, object_id, market_id, locale) = (target_source, target_product, target_market, target_locale)
      AND object_type = 'product' AND field IN ('title', 'short_description', 'description')
    HAVING count(*) > 0;

    IF NOT FOUND THEN
        DELETE FROM translation_search_texts
        WHERE (source_id, product_id, market_id, locale) = (target_source, target_product, target_market, target_locale);
        RETURN;
    END IF;

    INSERT INTO translation_search_texts (source_id, product_id, market_id, locale, title, short_description,
        description, title_lower, body_lower, search_tsv)
    VALUES (target_source, target_product, target_market, target_locale, title, excerpt, description,
        lower(title), lower(concat_ws(' ', nullif(excerpt, ''), nullif(description, ''))),
        product_search_vector(title, '', excerpt, description))
    ON CONFLICT (source_id, product_id, market_id, locale) DO UPDATE SET
        title = EXCLUDED.title, short_description = EXCLUDED.short_description, description = EXCLUDED.description,
        title_lower = EXCLUDED.title_lower, body_lower = EXCLUDED.body_lower, search_tsv = EXCLUDED.search_tsv;
END $$;

CREATE FUNCTION sync_translation_search_text() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    PERFORM set_config('search_path', format('pg_catalog,%I,pg_temp', TG_TABLE_SCHEMA), true);

    IF TG_OP <> 'DELETE' AND NEW.object_type = 'product' AND NEW.field IN ('title', 'short_description', 'description') THEN
        PERFORM refresh_translation_search_text(NEW.source_id, NEW.object_id, NEW.market_id, NEW.locale);
        IF TG_OP = 'INSERT' OR
            (OLD.source_id, OLD.object_type, OLD.object_id, OLD.market_id, OLD.locale) =
            (NEW.source_id, NEW.object_type, NEW.object_id, NEW.market_id, NEW.locale) THEN
            RETURN NEW;
        END IF;
    END IF;
    IF TG_OP <> 'INSERT' AND OLD.object_type = 'product' AND OLD.field IN ('title', 'short_description', 'description') THEN
        PERFORM refresh_translation_search_text(OLD.source_id, OLD.object_id, OLD.market_id, OLD.locale);
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END $$;

CREATE FUNCTION touch_metaobject_cursor_revision() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE changed text;
BEGIN
    -- Match public_metaobjects: active entries, public single-line text fields,
    -- and only string values. Private/draft edits must not invalidate a cursor.
    -- The names old_rows/new_rows are the statement's transition relations.
    IF TG_OP IN ('INSERT','DELETE') THEN
        changed := format('SELECT definition_id FROM %I WHERE %s',
            CASE TG_OP WHEN 'INSERT' THEN 'new_rows' ELSE 'old_rows' END,
            CASE TG_TABLE_NAME WHEN 'metaobject_entries' THEN 'status = ''active'''
                ELSE 'public AND value_type = ''single_line_text_field''' END);
    ELSIF TG_TABLE_NAME = 'custom_field_definitions' THEN
        changed := $sql$
            SELECT coalesce(o.definition_id,n.definition_id)
            FROM (SELECT * FROM old_rows WHERE public AND value_type='single_line_text_field') o
            FULL JOIN (SELECT * FROM new_rows WHERE public AND value_type='single_line_text_field') n
                USING (definition_id,key)
            WHERE o.definition_id IS NULL OR n.definition_id IS NULL
        $sql$;
    ELSE
        changed := format($sql$
            SELECT target.definition_id
            FROM (SELECT * FROM old_rows WHERE status='active') o
            FULL JOIN (SELECT * FROM new_rows WHERE status='active') n USING (id)
            CROSS JOIN LATERAL (VALUES (o.definition_id),(n.definition_id)) target(definition_id)
            WHERE o.id IS NULL OR n.id IS NULL
               OR (o.definition_id,o.handle) IS DISTINCT FROM (n.definition_id,n.handle)
               OR (o.values_json IS DISTINCT FROM n.values_json AND EXISTS (
                   SELECT FROM %I.custom_field_definitions f
                   WHERE (f.definition_id) = (o.definition_id)
                     AND f.public AND f.value_type='single_line_text_field'
                     AND (jsonb_typeof(o.values_json -> f.key)='string' OR jsonb_typeof(n.values_json -> f.key)='string')
                     AND (o.values_json -> f.key) IS DISTINCT FROM (n.values_json -> f.key)
               ))
        $sql$,TG_TABLE_SCHEMA);
    END IF;

    -- The semijoin updates each public type once, regardless of batch size.
    -- Resolve the trusted trigger relation's schema at invocation (slots rename it).
    EXECUTE format($sql$
        UPDATE %I.metaobject_definitions d SET cursor_revision = gen_random_uuid()
        WHERE d.storefront_access='public_read' AND (d.id) IN (%s)
    $sql$,TG_TABLE_SCHEMA,changed);
    RETURN NULL;
END $_$;

CREATE FUNCTION touch_metaobject_reference_revision() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE changes text;
        affected text;
BEGIN
    IF TG_TABLE_NAME = 'metaobject_entries' THEN
        -- SaveEntry updates the document before rebuilding its edges. Compare
        -- both documents against the existing edge to catch a removed public
        -- value even when its replacement is hidden or absent.
        affected := format($sql$
            WITH changed_fields AS MATERIALIZED (
                SELECT o.id AS entry_id,f.id AS field_id,
                       CASE WHEN o.status='active' THEN o.values_json -> f.key END AS old_ref,
                       CASE WHEN n.status='active' THEN n.values_json -> f.key END AS new_ref
                FROM old_rows o JOIN new_rows n USING (id,definition_id)
                JOIN %1$I.custom_field_definitions f ON (f.definition_id)=(o.definition_id)
                WHERE f.reference_revision IS NOT NULL
                  AND (o.status,o.values_json -> f.key) IS DISTINCT FROM (n.status,n.values_json -> f.key)
                  AND (o.status='active' OR n.status='active')
            )
            SELECT c.field_id
            FROM changed_fields c
            CROSS JOIN LATERAL (
                SELECT e.target_id FROM %1$I.custom_reference_edges e
                WHERE (e.entry_id,e.field_id)=(c.entry_id,c.field_id)
                OFFSET 0
            ) x
            WHERE ((c.old_ref=jsonb_build_object('kind','metaobject','id',x.target_id::text)) IS TRUE)
                  IS DISTINCT FROM ((c.new_ref=jsonb_build_object('kind','metaobject','id',x.target_id::text)) IS TRUE)
              AND EXISTS (
                  SELECT FROM %1$I.public_metaobjects t WHERE (t.id)=(x.target_id)
                  OFFSET 0
              )
        $sql$,TG_TABLE_SCHEMA);
    ELSE
        -- Compare the statement's indexed edge/allowlist rows, not a catalog
        -- scan. UPDATE ignores identical rows; INSERT/DELETE see only one side.
        changes := CASE TG_OP WHEN 'INSERT' THEN 'TABLE new_rows' WHEN 'DELETE' THEN 'TABLE old_rows'
            ELSE '(TABLE old_rows EXCEPT TABLE new_rows) UNION ALL (TABLE new_rows EXCEPT TABLE old_rows)' END;
        IF TG_TABLE_NAME = 'custom_reference_edges' THEN
            affected := format($sql$
                SELECT x.field_id
                FROM (%2$s) x
                JOIN %1$I.custom_field_definitions f ON (f.id)=(x.field_id)
                JOIN %1$I.metaobject_entries e ON (e.id)=(x.entry_id) AND e.status='active'
                JOIN %1$I.public_metaobjects t ON (t.id)=(x.target_id)
                WHERE f.reference_revision IS NOT NULL
                  AND e.values_json -> f.key=jsonb_build_object('kind','metaobject','id',t.id::text)
            $sql$,TG_TABLE_SCHEMA,changes);
        ELSE
            affected := format($sql$
                SELECT x.field_id
                FROM (%2$s) x
                JOIN %1$I.metaobject_definitions t ON (t.id)=(x.target_definition_id)
                WHERE t.storefront_access='public_read'
            $sql$,TG_TABLE_SCHEMA,changes);
        END IF;
    END IF;

    -- Resolve the schema from the trusted trigger relation (pgtest slots rename
    -- it). Batch changes touch each affected field once, only on public roots.
    EXECUTE format($sql$
        UPDATE %1$I.custom_field_definitions f SET reference_revision=gen_random_uuid()
        FROM (SELECT DISTINCT field_id FROM (%2$s) affected) x,
             %1$I.metaobject_definitions d
        WHERE (f.id)=(x.field_id) AND f.reference_revision IS NOT NULL
          AND (d.id)=(f.definition_id) AND d.storefront_access='public_read'
    $sql$,TG_TABLE_SCHEMA,affected);
    RETURN NULL;
END $_$;

CREATE FUNCTION wake_payment_dispute_hold() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE
    event uuid := gen_random_uuid();
    required boolean := EXISTS (SELECT FROM jsonb_each_text(NEW.disputes) d WHERE d.value IS DISTINCT FROM 'cleared');
BEGIN
    IF required IS DISTINCT FROM EXISTS (SELECT FROM jsonb_each_text(OLD.disputes) d WHERE d.value IS DISTINCT FROM 'cleared') THEN
        EXECUTE format('INSERT INTO %I.payment_outbox(event_id,business_key,topic,body,hold_receipt,hold_required) VALUES($1,$2,''payment.recheck'',$3,$4,$5)',TG_TABLE_SCHEMA) USING event,'hold:'||NEW.id::text||':'||NEW.dispute_revision::text,
            convert_to(jsonb_build_object('version',1,'id',event,'store_id',(SELECT store_id FROM public.store_identity),'type','payment.recheck','time',now(),
                'origin','platform','resource',jsonb_build_object('kind','checkout','id',NEW.checkout_id))::text,'UTF8'),NEW.id,required;
    END IF;
    RETURN NULL;
END;
$_$;



SET LOCAL search_path TO public, commerce;

CREATE FUNCTION clear_stale_preview_overlay_reference() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF NEW.overlay_object_sequence IS DISTINCT FROM NEW.sequence THEN
  NEW.overlay_object_id := NULL;
  NEW.overlay_object_sequence := NULL;
 END IF;
 RETURN NEW;
END;
$$;

CREATE FUNCTION domain_primary_default() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF NEW.kind = 'platform' AND NOT EXISTS (SELECT 1 FROM domains WHERE is_primary) THEN
  NEW.is_primary := true;
 END IF;
 RETURN NEW;
END $$;

CREATE FUNCTION edge_backlog_started() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.pending_since := now();
    RETURN NEW;
END $$;

CREATE FUNCTION edge_pause_changed() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 UPDATE edge_cache_state SET generation=generation+1,retry_at=now(),attempts=0 WHERE singleton;
 RETURN NULL;
END $$;

CREATE FUNCTION edge_store_created() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN INSERT INTO edge_cache_state DEFAULT VALUES; RETURN NEW; END $$;

CREATE FUNCTION edge_theme_changed() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF TG_OP='INSERT' THEN
  IF NEW.role<>'main' THEN RETURN NULL; END IF;
 ELSIF TG_OP='UPDATE' THEN
  IF NOT ((NEW.role='main' AND (OLD.role<>NEW.role OR OLD.version<>NEW.version)) OR (OLD.role='main' AND NEW.role<>OLD.role)) THEN RETURN NULL; END IF;
 ELSE
  IF OLD.role<>'main' THEN RETURN NULL; END IF;
 END IF;
 UPDATE edge_cache_state SET
  theme_generation=CASE WHEN TG_OP='UPDATE' AND OLD.role='main' AND NEW.role='main'
      AND (generation=purged_generation OR generation=theme_generation) THEN generation+1 ELSE theme_generation END,
  generation=generation+1,retry_at=LEAST(retry_at,now()+interval '3 seconds'),attempts=0 WHERE singleton;
 RETURN NULL;
END $$;

CREATE FUNCTION enforce_theme_content_generation() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE current_phase text;
BEGIN
 SELECT phase INTO current_phase FROM theme_storage_control WHERE singleton FOR SHARE;
 IF current_phase IN ('frozen_legacy','frozen_primary') THEN
  RAISE EXCEPTION 'theme storage writes are frozen' USING ERRCODE='55000';
 END IF;
 IF current_phase='primary' THEN
  IF TG_TABLE_NAME='theme_upload_files' THEN
   IF NOT NEW.ready THEN RETURN NEW; END IF;
  END IF;
  IF NOT EXISTS(SELECT 1 FROM theme_content_objects o WHERE o.kind='objects' AND o.verified AND NOT o.retiring
                 AND o.sha256=NEW.sha256 AND o.size=NEW.size) THEN
   RAISE EXCEPTION 'theme reference lacks verified object content' USING ERRCODE='55000';
  END IF;
 END IF;
 RETURN NEW;
END;
$$;

CREATE FUNCTION enqueue_old_feed_object() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF OLD.file_hash <> '' AND (TG_OP = 'DELETE' OR
        (coalesce(OLD.object_id,OLD.id), OLD.file_hash) IS DISTINCT FROM
        (coalesce(NEW.object_id,NEW.id), NEW.file_hash)) THEN
        INSERT INTO product_feed_reclaims(object_id,file_hash)
        VALUES (coalesce(OLD.object_id,OLD.id),OLD.file_hash)
        ON CONFLICT (object_id,file_hash) DO UPDATE SET ticket=gen_random_uuid();
    END IF;
    RETURN NULL;
END;
$$;

CREATE FUNCTION fence_legacy_theme_overlay() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE current_phase text;
BEGIN
 SELECT phase INTO current_phase FROM theme_storage_control WHERE singleton FOR SHARE;
 IF current_phase='frozen_primary' AND COALESCE(current_setting('merqa.legacy_theme_restore',true),'')='on' THEN
  RETURN NEW;
 END IF;
 IF current_phase IN ('frozen_legacy','frozen_primary') OR (current_phase='primary' AND NEW.overlay<>'{}'::jsonb) THEN
  RAISE EXCEPTION 'theme preview inline writes are fenced' USING ERRCODE='55000';
 END IF;
 RETURN NEW;
END;
$$;

CREATE FUNCTION fence_legacy_theme_writes() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE current_phase text;
BEGIN
 SELECT phase INTO current_phase FROM theme_storage_control WHERE singleton FOR SHARE;
 IF current_phase<>'legacy' AND NOT (current_phase='frozen_primary' AND COALESCE(current_setting('merqa.legacy_theme_restore',true),'')='on') THEN
  RAISE EXCEPTION 'legacy theme storage is fenced' USING ERRCODE='55000';
 END IF;
 RETURN NULL;
END;
$$;

CREATE FUNCTION guard_theme_revision_files() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE revision_xid xid8;
BEGIN
 IF TG_OP='INSERT' THEN
  SELECT created_xid INTO revision_xid FROM theme_revisions WHERE id=NEW.revision_id;
  IF revision_xid IS DISTINCT FROM pg_current_xact_id() THEN
   RAISE EXCEPTION 'a revision manifest is sealed after creation' USING ERRCODE='23514';
  END IF;
  RETURN NEW;
 END IF;
 IF EXISTS(SELECT 1 FROM theme_revisions WHERE id=OLD.revision_id) THEN
  RAISE EXCEPTION 'delete whole revisions, not individual files' USING ERRCODE='23514';
 END IF;
 RETURN OLD;
END;
$$;

CREATE FUNCTION inplace_origin_changed() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 UPDATE domains SET kind=kind WHERE host=COALESCE(NEW.host,OLD.host);
 UPDATE edge_cache_state SET generation=generation+1,retry_at=now(),attempts=0 WHERE singleton;
 RETURN COALESCE(NEW,OLD);
END;
$$;

CREATE FUNCTION meta_funnel_enqueue(eid text, visitor_key text, rank integer, wire jsonb, deadline timestamp with time zone DEFAULT NULL::timestamp with time zone) RETURNS boolean
    LANGUAGE plpgsql
    AS $$
DECLARE victim text;
BEGIN
 PERFORM pg_advisory_xact_lock(hashtextextended('meta_funnel',145));
 IF NOT EXISTS(SELECT 1 FROM meta_funnel_intake WHERE (ARRAY['PageView','ViewContent','AddToCart','InitiateCheckout'])[rank]=ANY(events))
 OR deadline<=now()
 OR EXISTS(SELECT 1 FROM meta_funnel_receipts WHERE event_id=eid AND seen_at>now()-interval '30 minutes')
 OR EXISTS(SELECT 1 FROM meta_funnel_events WHERE event_id=eid) THEN RETURN false; END IF;
 IF (SELECT count(*) FROM meta_funnel_events)>=2048 THEN
   SELECT event_id INTO victim FROM meta_funnel_events WHERE priority<rank AND lease IS NULL
   ORDER BY priority,created_at LIMIT 1;
   IF victim IS NULL THEN RETURN false; END IF;
   DELETE FROM meta_funnel_events WHERE event_id=victim;
 END IF;
 INSERT INTO meta_funnel_events(event_id,visitor,priority,payload,expires_at) VALUES(eid,visitor_key,rank,wire,least(deadline,now()+interval '24 hours'));
 RETURN true;
END $$;

CREATE FUNCTION meta_funnel_finish(claim uuid, accepted boolean) RETURNS void
    LANGUAGE plpgsql
    AS $$
DECLARE n integer;
BEGIN
 PERFORM pg_advisory_xact_lock(hashtextextended('meta_funnel',145));
 IF NOT accepted THEN DELETE FROM meta_funnel_events WHERE lease=claim; RETURN; END IF;
 WITH done AS (DELETE FROM meta_funnel_events WHERE lease=claim RETURNING event_id)
 INSERT INTO meta_funnel_receipts(event_id) SELECT event_id FROM done ON CONFLICT DO NOTHING;
 GET DIAGNOSTICS n = ROW_COUNT;
 IF n>0 THEN
  INSERT INTO meta_funnel_daily(day,sent) VALUES((now() AT TIME ZONE 'UTC')::date,n)
   ON CONFLICT(day) DO UPDATE SET sent=meta_funnel_daily.sent+excluded.sent;
  DELETE FROM meta_funnel_receipts WHERE event_id IN
   (SELECT r.event_id FROM meta_funnel_receipts r ORDER BY r.seen_at DESC,r.event_id OFFSET 2048);
 END IF;
END $$;

CREATE FUNCTION meta_funnel_settings_changed() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 PERFORM pg_advisory_xact_lock(hashtextextended('meta_funnel',145));
 DELETE FROM meta_funnel_events WHERE
 (NOT NEW.enabled OR NEW.state='needs_token' OR NEW.pixel_id<>OLD.pixel_id OR
  (NEW.funnel_events IS NOT NULL AND NOT ((ARRAY['PageView','ViewContent','AddToCart','InitiateCheckout'])[priority]=ANY(NEW.funnel_events))));
 RETURN NEW;
END $$;

CREATE FUNCTION regional_config_changed() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE target uuid; watched text[]; before jsonb; after jsonb;
BEGIN
 IF TG_TABLE_NAME='stores' THEN
  -- Compared here, not in a column list or WHEN clause: those would make the trigger depend on the
  -- columns and block older migrations' rollbacks.
  IF NEW.edge_paused IS NOT DISTINCT FROM OLD.edge_paused AND NEW.billing_paused IS NOT DISTINCT FROM OLD.billing_paused
   AND NEW.suspended_at IS NOT DISTINCT FROM OLD.suspended_at AND NEW.password_enabled IS NOT DISTINCT FROM OLD.password_enabled
   AND NEW.password IS NOT DISTINCT FROM OLD.password AND NEW.password_message IS NOT DISTINCT FROM OLD.password_message
   AND NEW.password_token IS NOT DISTINCT FROM OLD.password_token THEN RETURN NULL; END IF;
  target=(SELECT store_id FROM public.store_identity);
 ELSIF TG_TABLE_NAME='themes' THEN
  -- Only the live theme is published; drafts and unpublished themes change nothing (as edge_theme_changed).
  IF TG_OP='INSERT' THEN
   IF NEW.role<>'main' THEN RETURN NULL; END IF;
  ELSIF TG_OP='UPDATE' THEN
   IF NOT ((NEW.role='main' AND (OLD.role<>NEW.role OR OLD.version<>NEW.version)) OR (OLD.role='main' AND NEW.role<>OLD.role)) THEN RETURN NULL; END IF;
  ELSE
   IF OLD.role<>'main' THEN RETURN NULL; END IF;
  END IF;
  target=(SELECT store_id FROM public.store_identity);
 ELSE
  IF TG_OP='UPDATE' THEN
   -- The columns the regional manifest reads (jobs runtime.sql PendingRuntimePublications).
   watched=CASE TG_TABLE_NAME
    WHEN 'domains' THEN ARRAY['host','kind','is_primary','serves_market']
    WHEN 'inplace_origins' THEN ARRAY['host','source_url','origin_ip','media_base','state','renewal','original_dns','connection_updated_at']
    WHEN 'review_settings' THEN ARRAY['storefront_key']
    WHEN 'font_families' THEN ARRAY['scope','handle','name','fallback']
    WHEN 'font_faces' THEN ARRAY['family_id','style','weight','subset','unicode_range','format','sha256']
   END;
   IF watched IS NOT NULL THEN
    before=to_jsonb(OLD); after=to_jsonb(NEW);
    IF NOT EXISTS(SELECT 1 FROM unnest(watched) c WHERE before->c IS DISTINCT FROM after->c) THEN
     RETURN NULL;
    END IF;
   END IF;
  END IF;
  IF TG_TABLE_NAME='font_faces' THEN
   -- A platform family (store_id IS NULL) belongs to the shared catalogue, not to any store's manifest.
   SELECT (SELECT store_id FROM public.store_identity) INTO target FROM font_families WHERE scope='store' AND id=COALESCE(NEW.family_id,OLD.family_id);
  ELSE
   IF TG_TABLE_NAME <> 'font_families' OR coalesce(to_jsonb(NEW)->>'scope',to_jsonb(OLD)->>'scope')='store' THEN target=(SELECT store_id FROM public.store_identity); END IF;
  END IF;
 END IF;
 IF target IS NOT NULL THEN
  IF TG_TABLE_NAME='themes' AND TG_OP='UPDATE' THEN
   IF OLD.role='main' AND NEW.role='main' THEN
    UPDATE regional_assignments SET revision=nextval('regional_config_revision_seq'),strict_revision=-1 WHERE singleton;
    RETURN NULL;
   END IF;
  END IF;
  UPDATE regional_assignments SET revision=nextval('regional_config_revision_seq') WHERE singleton;
 END IF;
 RETURN NULL;
END $$;

CREATE FUNCTION regional_revision_fence() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF TG_OP='INSERT' THEN
  NEW.strict_revision=NEW.revision;
 ELSIF NEW.desired_node_id IS DISTINCT FROM OLD.desired_node_id THEN
  IF NEW.revision=OLD.revision THEN NEW.revision=nextval('regional_config_revision_seq'); END IF;
  NEW.strict_revision=NEW.revision;
 ELSIF NEW.strict_revision=-1 THEN
  NEW.strict_revision=OLD.strict_revision;
 ELSIF NEW.revision<>OLD.revision THEN
  NEW.strict_revision=NEW.revision;
 END IF;
 RETURN NEW;
END $$;

CREATE FUNCTION reject_theme_revision_mutation() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 RAISE EXCEPTION 'theme revisions are immutable' USING ERRCODE='23514';
END;
$$;

CREATE FUNCTION reset_theme_gc_candidate() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 DELETE FROM theme_gc_candidates WHERE sha256=NEW.sha256;
 RETURN NEW;
END;
$$;

CREATE FUNCTION store_directory_changed() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF NEW.directory IS NOT DISTINCT FROM OLD.directory THEN RETURN NULL; END IF;
 UPDATE edge_cache_state SET generation=generation+1,retry_at=now(),attempts=0 WHERE singleton;
 UPDATE regional_assignments SET revision=nextval('regional_config_revision_seq') WHERE singleton;
 RETURN NULL;
END $$;

CREATE FUNCTION store_pickup_provider_changed() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog'
    AS $$
BEGIN
  PERFORM set_config('search_path', format('%I, pg_catalog', TG_TABLE_SCHEMA), true);
  IF TG_OP = 'DELETE' THEN
    UPDATE store_runtime SET revision = revision + 1, changed_at = now(), due_at = now(), failures = 0
    WHERE singleton;
    RETURN NULL;
  END IF;
  IF TG_OP = 'UPDATE' AND NEW.provider = OLD.provider AND NEW.provider_name = OLD.provider_name
     AND NEW.carriers = OLD.carriers AND NEW.installation_id = OLD.installation_id THEN
    RETURN NULL;
  END IF;
  INSERT INTO store_runtime (revision) VALUES (1)
  ON CONFLICT (singleton) DO UPDATE
    SET revision = store_runtime.revision + 1, changed_at = now(), due_at = now(), failures = 0;
  RETURN NULL;
END;
$$;


CREATE FUNCTION theme_file_rows_written() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE current_phase text;
BEGIN
 IF NOT EXISTS(SELECT 1 FROM written_rows) THEN RETURN NULL; END IF;
 -- Nested, not joined with AND: PL/pgSQL plans a condition whole, and theme_files rows have no
 -- revision_id. Each table the trigger is on gets its own compiled copy of the function.
 IF TG_TABLE_NAME='theme_revision_files' THEN
  IF EXISTS(SELECT 1 FROM written_rows n LEFT JOIN theme_revisions r ON r.id=n.revision_id
             WHERE r.created_xid IS DISTINCT FROM pg_current_xact_id()) THEN
   RAISE EXCEPTION 'a revision manifest is sealed after creation' USING ERRCODE='23514';
  END IF;
 END IF;
 SELECT phase INTO current_phase FROM theme_storage_control WHERE singleton FOR SHARE;
 IF current_phase IN ('frozen_legacy','frozen_primary') THEN
  RAISE EXCEPTION 'theme storage writes are frozen' USING ERRCODE='55000';
 END IF;
 IF current_phase='primary' AND EXISTS(
   SELECT 1 FROM written_rows n WHERE NOT EXISTS(
    SELECT 1 FROM theme_content_objects o WHERE o.kind='objects' AND o.verified AND NOT o.retiring
     AND o.sha256=n.sha256 AND o.size=n.size)) THEN
  RAISE EXCEPTION 'theme reference lacks verified object content' USING ERRCODE='55000';
 END IF;
 DELETE FROM theme_gc_candidates WHERE sha256 IN (SELECT DISTINCT sha256 FROM written_rows);
 RETURN NULL;
END;
$$;

SET LOCAL search_path TO commerce, public;


CREATE TABLE analytics_session_buckets (
    bucket_start timestamp with time zone NOT NULL,
    channel text NOT NULL,
    sessions bigint NOT NULL,
    cart_sessions bigint NOT NULL,
    checkout_sessions bigint NOT NULL,
    CONSTRAINT analytics_session_buckets_bucket_start_check CHECK ((bucket_start = date_bin('00:15:00'::interval, bucket_start, '2000-01-01 01:00:00+01'::timestamp with time zone))),
    CONSTRAINT analytics_session_buckets_cart_sessions_check CHECK ((cart_sessions >= 0)),
    CONSTRAINT analytics_session_buckets_channel_check CHECK ((channel = ANY (ARRAY['direct'::text, 'organic_search'::text, 'social'::text, 'email'::text, 'paid'::text, 'referral'::text, 'paid_search'::text, 'paid_social'::text, 'paid_other'::text, 'organic_social'::text]))),
    CONSTRAINT analytics_session_buckets_checkout_sessions_check CHECK ((checkout_sessions >= 0)),
    CONSTRAINT analytics_session_buckets_sessions_check CHECK ((sessions >= 0))
);

CREATE TABLE catalog_prices (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    catalog_id text NOT NULL,
    concrete_id bigint NOT NULL,
    price text,
    compare_at_price text,
    quantity_prices jsonb DEFAULT '[]'::jsonb NOT NULL,
    CONSTRAINT catalog_prices_catalog_id_check CHECK ((catalog_id ~ '^[a-z][a-z0-9-]{0,47}$'::text)),
    CONSTRAINT catalog_prices_check CHECK (((price IS NOT NULL) OR (compare_at_price IS NOT NULL) OR (quantity_prices <> '[]'::jsonb))),
    CONSTRAINT catalog_prices_compare_at_price_check CHECK ((compare_at_price ~ '^[0-9]{1,12}(\.[0-9]{1,4})?$'::text)),
    CONSTRAINT catalog_prices_concrete_id_check CHECK ((concrete_id > 0)),
    CONSTRAINT catalog_prices_price_check CHECK ((price ~ '^[0-9]{1,12}(\.[0-9]{1,4})?$'::text)),
    CONSTRAINT catalog_prices_quantity_prices_check CHECK (((jsonb_typeof(quantity_prices) = 'array'::text) AND (jsonb_array_length(quantity_prices) <= 20)))
);

CREATE TABLE catalog_settings (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    version uuid DEFAULT gen_random_uuid() NOT NULL,
    catalogs jsonb DEFAULT '[]'::jsonb NOT NULL,
    CONSTRAINT catalog_settings_catalogs_check CHECK (((jsonb_typeof(catalogs) = 'array'::text) AND (jsonb_array_length(catalogs) <= 100)))
);

CREATE TABLE payment_outbox_receipts (
    event_id uuid NOT NULL,
    consumer text NOT NULL,
    digest text NOT NULL,
    recorded_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT payment_outbox_receipts_consumer_check CHECK ((consumer = 'payment_outbox'::text)),
    CONSTRAINT payment_outbox_receipts_digest_check CHECK ((digest ~ '^[0-9a-f]{64}$'::text))
);

CREATE VIEW checkout_marketing_facts WITH (security_barrier='true') AS
 SELECT event_id,
    topic,
    occurred_at,
    resource_id,
    refund_id
   FROM ( SELECT o.event_id,
            o.topic,
            ((o.envelope ->> 'time'::text))::timestamp with time zone AS occurred_at,
            (o.envelope #>> '{resource,id}'::text[]) AS resource_id,
            COALESCE((o.envelope #>> '{resource,refund_id}'::text[]), ''::text) AS refund_id
           FROM (( SELECT o_1.event_id,
                    o_1.topic,
                    (convert_from(o_1.body, 'UTF8'::name))::jsonb AS envelope,
                    a.origin_installation,
                    a.checkout_id,
                    a.consent_subject,
                    a.consent_version
                   FROM (((payment_outbox o_1
                     JOIN payment_outbox_receipts rec ON (((rec.event_id = o_1.event_id) AND (rec.digest = o_1.digest))))
                     JOIN checkout_commands j ON (((o_1.business_key = ('checkout:'::text || (j.command_id)::text)))))
                     JOIN checkout_attempts a ON (((a.checkout_id = j.checkout_id) AND (a.quote_revision = j.quote_revision) AND (a.attempt_id = j.attempt_id))))
                  WHERE ((o_1.state = 'done'::text) AND a.consent_granted AND (a.consent_purpose = 'order_marketing'::text) AND ((a.woo_order_id)::text = ((convert_from(o_1.body, 'UTF8'::name))::jsonb #>> '{resource,id}'::text[])))
                UNION ALL
                 SELECT o_1.event_id,
                    o_1.topic,
                    (convert_from(o_1.body, 'UTF8'::name))::jsonb AS convert_from,
                    a.origin_installation,
                    a.checkout_id,
                    a.consent_subject,
                    a.consent_version
                   FROM ((((payment_outbox o_1
                     JOIN payment_outbox_receipts rec ON (((rec.event_id = o_1.event_id) AND (rec.digest = o_1.digest))))
                     JOIN payment_refunds r ON (((o_1.business_key = ('refund:'::text || (r.command_id)::text)))))
                     JOIN payment_captures p ON (((p.id = r.receipt_id))))
                     JOIN checkout_attempts a ON (((a.checkout_id = p.checkout_id) AND (a.quote_revision = p.quote_revision) AND (a.attempt_id = p.attempt_id))))
                  WHERE ((o_1.topic = 'order.refunded'::text) AND (o_1.state = 'done'::text) AND (r.state = 'projected'::text) AND a.consent_granted AND (a.consent_purpose = 'order_marketing'::text) AND ((a.woo_order_id)::text = ((convert_from(o_1.body, 'UTF8'::name))::jsonb #>> '{resource,id}'::text[])) AND ((r.woo_refund_id)::text = ((convert_from(o_1.body, 'UTF8'::name))::jsonb #>> '{resource,refund_id}'::text[])))) o
             JOIN checkout_cart_commits c ON (((o.origin_installation = c.source_id) AND (o.consent_subject = c.checkout_id))))
          WHERE ((o.checkout_id = (c.checkout_id)::text) AND (c.consent_version = o.consent_version) AND c.marketing AND (c.preference_at <= ((o.envelope ->> 'time'::text))::timestamp with time zone) AND (c.consent_expires > statement_timestamp()) AND (c.source_id = (SELECT store_id FROM public.store_identity)))
        UNION ALL
         SELECT c.announced_change,
            'checkout.abandoned'::text,
            c.announced_at,
            (recovery_resource_id(g.id))::text AS recovery_resource_id,
            ''::text
           FROM (checkout_cart_commits c
             JOIN recovery_generations g ON (((g.source_id = c.source_id) AND (g.id = c.recovery_id))))
          WHERE ((c.announced_change = c.change_id) AND (c.announced_consent = c.consent_version) AND c.marketing AND (c.preference_at <= c.announced_at) AND (c.consent_expires > statement_timestamp()) AND (g.state = 'abandoned'::text) AND (g.expires_at > statement_timestamp()) AND (c.source_id = (SELECT store_id FROM public.store_identity)) AND (NOT (EXISTS ( SELECT
                   FROM checkout_recovery_suppressions s
                  WHERE ((s.source_id = g.source_id) AND (s.id = g.id))))))) f;

CREATE VIEW checkout_policy_witnesses WITH (security_barrier='true') AS
 SELECT a.checkout_id,
    a.quote_revision,
    a.attempt_id,
        CASE
            WHEN (q.policy IS NULL) THEN ((a.woo_site IS NULL) OR (NOT (EXISTS ( SELECT
               FROM checkout_cart_commits c
              WHERE (((c.checkout_id)::text = a.checkout_id))))))
            ELSE ((jsonb_typeof((q.policy -> 'pages'::text)) = 'object'::text) AND (NOT (EXISTS ( SELECT
               FROM (jsonb_each((q.policy -> 'pages'::text)) p(key, value)
                 CROSS JOIN LATERAL ( SELECT checkout_policy_pins(a.origin_installation, ((p.value ->> 'id'::text))::bigint, (q.policy ->> 'market'::text), (q.policy ->> 'locale'::text), ( SELECT COALESCE(jsonb_agg(jsonb_build_object('market_id', t.market_id, 'locale', t.locale, 'field', t.field, 'value', t.value, 'revision', t.revision)), '[]'::jsonb) AS "coalesce"
                               FROM translation_fields t
                              WHERE ((t.source_id = a.origin_installation) AND (t.object_id = ((p.value ->> 'id'::text))::bigint) AND (t.object_type = 'page'::text) AND (t.market_id = ANY (ARRAY[''::text, (q.policy ->> 'market'::text)])) AND (t.locale = ANY (ARRAY[''::text, (q.policy ->> 'locale'::text)]))))) AS fields) f)
              WHERE (((p.value -> 'revisions'::text) IS DISTINCT FROM (f.fields -> 'revisions'::text)) OR ((p.value ->> 'localized_digest'::text) IS DISTINCT FROM COALESCE((f.fields ->> 'digest'::text), (p.value ->> 'native_digest'::text))))))))
        END AS current_policy
   FROM (checkout_attempts a
     CROSS JOIN LATERAL ( SELECT ((a.frozen_quote -> 'Quote'::text) -> 'policy'::text) AS policy) q);

CREATE VIEW payment_receipt_pairings WITH (security_barrier='true') AS
 SELECT p.id,
    p.woo_order_id AS order_id,
    p.order_version
   FROM payment_captures p
  WHERE (p.order_version IS NOT NULL);

CREATE VIEW checkout_review_context WITH (security_barrier='true') AS
 SELECT c.id AS receipt_id,
    a.version AS attempt_version,
    c.order_version,
    c.woo_hold_reasons,
    a.stock,
    a.projection
   FROM (payment_captures c
     JOIN checkout_attempts a USING (checkout_id, quote_revision, attempt_id))
  WHERE ((a.source = c.source) AND (a.woo_order_id = c.woo_order_id) AND (a.provider_ref = c.payment_reference) AND (a.order_version = c.order_version) AND (a.funds = 'captured'::text) AND (a.eligibility = 'shipping_blocked'::text));

CREATE TABLE collection_products (
    collection_id bigint NOT NULL,
    product_id bigint NOT NULL,
    "position" integer,
    manual boolean
);

CREATE TABLE collection_publications (
    term_id bigint NOT NULL,
    published boolean NOT NULL,
    revision uuid DEFAULT gen_random_uuid() NOT NULL,
    CONSTRAINT collection_publications_term_id_check CHECK ((term_id > 0))
);

CREATE TABLE collections (
    id bigint NOT NULL,
    title text,
    slug text,
    description text,
    image jsonb,
    mode text NOT NULL,
    storefront_visible boolean,
    sort_order text,
    rules jsonb,
    sources jsonb,
    seo_title text,
    seo_description text,
    template_suffix text,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT collections_mode_check CHECK ((mode = ANY (ARRAY['manual'::text, 'automated'::text]))),
    CONSTRAINT collections_version_check CHECK ((version > 0))
);

ALTER TABLE collections ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME collections_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE content_entries (
    id bigint NOT NULL,
    kind text NOT NULL,
    blog_id bigint,
    title text,
    slug text,
    status text NOT NULL,
    excerpt text,
    body_html text,
    author_name text,
    image jsonb,
    tags jsonb,
    seo_title text,
    seo_description text,
    template_suffix text,
    version bigint DEFAULT 1 NOT NULL,
    published_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT content_entries_kind_check CHECK ((kind = ANY (ARRAY['page'::text, 'article'::text, 'blog'::text]))),
    CONSTRAINT content_entries_status_check CHECK ((status = ANY (ARRAY['publish'::text, 'draft'::text, 'pending'::text, 'private'::text]))),
    CONSTRAINT content_entries_version_check CHECK ((version > 0))
);

ALTER TABLE content_entries ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME content_entries_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE conversion_receipts (
    source_id uuid NOT NULL,
    category_id bigint NOT NULL,
    collection_id bigint NOT NULL,
    original_path text NOT NULL,
    CONSTRAINT conversion_receipts_category_id_check CHECK ((category_id > 0)),
    CONSTRAINT conversion_receipts_collection_id_check CHECK ((collection_id > 0)),
    CONSTRAINT conversion_receipts_original_path_check CHECK ((((octet_length(original_path) >= 2) AND (octet_length(original_path) <= 2048)) AND ("left"(original_path, 1) = '/'::text) AND ("left"(original_path, 2) <> '//'::text) AND (original_path !~ '[?#[:cntrl:]]'::text))),
    CONSTRAINT conversion_receipts_source_id_check CHECK ((source_id <> '00000000-0000-0000-0000-000000000000'::uuid))
);

CREATE TABLE custom_text_index (
    definition_id bigint NOT NULL,
    entry_id bigint NOT NULL,
    field_id bigint NOT NULL,
    value text NOT NULL COLLATE pg_catalog."C",
    unique_id boolean NOT NULL,
    CONSTRAINT custom_text_index_value_check CHECK ((length(value) <= 255))
);

CREATE TABLE customer_addresses (
    id bigint NOT NULL,
    customer_id bigint NOT NULL,
    kind text,
    first_name text,
    last_name text,
    company text,
    address1 text,
    address2 text,
    city text,
    state text,
    postcode text,
    country_code text,
    phone text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE customer_addresses ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME customer_addresses_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE customers (
    id bigint NOT NULL,
    email text,
    first_name text,
    last_name text,
    phone text,
    accepts_marketing boolean,
    note text,
    tags jsonb,
    metadata jsonb,
    default_billing_address_id bigint,
    default_shipping_address_id bigint,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    -- Tags are their own lower-case keys: at most 50 trimmed strings of 1 to 40 characters.
    CONSTRAINT customers_tags_check CHECK (((tags IS NULL) OR CASE WHEN (jsonb_typeof(tags) = 'array'::text) THEN ((jsonb_array_length(tags) <= 50) AND (NOT jsonb_path_exists(tags, '$[*]?(@.type() != "string" || @ == "" || @ like_regex "^.{41,}$" flag "s" || @ like_regex "^\\s|\\s$")'::jsonpath)) AND (tags = (lower((tags)::text))::jsonb)) ELSE false END)),
    CONSTRAINT customers_version_check CHECK ((version > 0))
);

ALTER TABLE customers ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME customers_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE discounts (
    id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
    title text NOT NULL,
    method text NOT NULL CHECK (method IN ('automatic','code')),
    status text NOT NULL CHECK (status IN ('draft','active','archived')),
    starts_at timestamptz NOT NULL,
    ends_at timestamptz CHECK (ends_at > starts_at),
    priority integer NOT NULL DEFAULT 0,
    market_ids text[] NOT NULL DEFAULT '{}',
    exclusive_group text,
    combinable boolean NOT NULL DEFAULT true,
    cap_minor bigint CHECK (cap_minor > 0),
    currency text CHECK (currency ~ '^[A-Z]{3}$'),
    definition jsonb NOT NULL CHECK (jsonb_typeof(definition) = 'object' AND definition ? 'version'),
    expression text,
    usage_limit integer CHECK (usage_limit > 0),
    per_customer_limit integer CHECK (per_customer_limit > 0),
    revision integer NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX discounts_active_window_idx ON discounts(status, starts_at, ends_at) WHERE status = 'active';

CREATE TABLE discount_code_batches (
    id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
    discount_id bigint NOT NULL REFERENCES discounts(id),
    total integer NOT NULL CHECK (total BETWEEN 1 AND 1000000),
    generated integer NOT NULL DEFAULT 0 CHECK (generated BETWEEN 0 AND total),
    prefix text NOT NULL CHECK (length(prefix) <= 32),
    length integer NOT NULL CHECK (length BETWEEN 4 AND 32),
    status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','completed','failed')),
    failure text,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((status = 'completed') = (generated = total)),
    CHECK ((status = 'failed') = (failure IS NOT NULL))
);

CREATE TABLE discount_codes (
    id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
    discount_id bigint NOT NULL REFERENCES discounts(id) ON DELETE CASCADE,
    code text NOT NULL CHECK (btrim(code) <> ''),
    archived_at timestamptz,
    normalized_code text GENERATED ALWAYS AS (CASE WHEN archived_at IS NULL THEN lower(code) END) STORED UNIQUE,
    batch_id bigint REFERENCES discount_code_batches(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX discount_codes_discount_idx ON discount_codes(discount_id);

CREATE TABLE exit_archive_objects (
    generation uuid NOT NULL,
    name text NOT NULL,
    bytes bigint NOT NULL,
    sha256 bytea NOT NULL,
    gc_after timestamp with time zone NOT NULL,
    recorded_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT exit_archive_objects_bytes_check CHECK ((bytes > 0)),
    CONSTRAINT exit_archive_objects_name_check CHECK ((name ~ '^[a-z0-9][a-z0-9.-]{0,127}$'::text)),
    CONSTRAINT exit_archive_objects_sha256_check CHECK ((octet_length(sha256) = 32))
);

CREATE TABLE exit_archives (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    request_id uuid NOT NULL,
    requested_by uuid,
    requested_at timestamp with time zone DEFAULT now() NOT NULL,
    state text NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    generation uuid,
    lease_until timestamp with time zone,
    attempts integer DEFAULT 0 NOT NULL,
    retry_at timestamp with time zone DEFAULT now() NOT NULL,
    manifest_sha256 bytea,
    archive_bytes bigint,
    archive_files integer,
    ready_at timestamp with time zone,
    expires_at timestamp with time zone,
    CONSTRAINT exit_archives_archive_bytes_check CHECK ((archive_bytes > 0)),
    CONSTRAINT exit_archives_archive_files_check CHECK ((archive_files > 0)),
    CONSTRAINT exit_archives_attempts_check CHECK ((attempts >= 0)),
    CONSTRAINT exit_archives_check CHECK (((state = 'withdrawn'::text) = (reason <> ''::text))),
    CONSTRAINT exit_archives_check1 CHECK (((state = 'withdrawn'::text) OR (requested_by IS NOT NULL))),
    CONSTRAINT exit_archives_check2 CHECK (((state = ANY (ARRAY['building'::text, 'ready'::text])) = (generation IS NOT NULL))),
    CONSTRAINT exit_archives_check3 CHECK (((state = 'building'::text) = (lease_until IS NOT NULL))),
    CONSTRAINT exit_archives_check4 CHECK (((state = 'ready'::text) = (num_nonnulls(manifest_sha256, archive_bytes, archive_files, ready_at, expires_at) = 5))),
    CONSTRAINT exit_archives_check5 CHECK (((state = 'ready'::text) OR (num_nonnulls(manifest_sha256, archive_bytes, archive_files, ready_at, expires_at) = 0))),
    CONSTRAINT exit_archives_manifest_sha256_check CHECK ((octet_length(manifest_sha256) = 32)),
    CONSTRAINT exit_archives_reason_check CHECK ((reason = ANY (ARRAY[''::text, 'erasure'::text, 'expired'::text, 'failed'::text]))),
    CONSTRAINT exit_archives_state_check CHECK ((state = ANY (ARRAY['requested'::text, 'building'::text, 'ready'::text, 'withdrawn'::text])))
);

CREATE TABLE extension_usage (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    used_rows bigint DEFAULT 0 NOT NULL,
    used_bytes bigint DEFAULT 0 NOT NULL,
    CONSTRAINT extension_usage_used_bytes_check CHECK ((used_bytes >= 0)),
    CONSTRAINT extension_usage_used_rows_check CHECK ((used_rows >= 0))
);

CREATE TABLE inventory_operation_receipts (
    request_id uuid NOT NULL,
    action text,
    target_id bigint,
    intent_digest bytea,
    status text,
    resource_id bigint,
    response jsonb,
    expires_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE media_files (
    id bigint NOT NULL,
    name text,
    filename text,
    mime_type text,
    storage_key text,
    url text,
    preview_url text,
    alt_text text,
    size_bytes bigint,
    width integer,
    height integer,
    sha256 bytea,
    idempotency_key text,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT media_files_version_check CHECK ((version > 0))
);

ALTER TABLE media_files ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME media_files_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE menus (
    id bigint NOT NULL,
    handle text,
    title text,
    items jsonb,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT menus_version_check CHECK ((version > 0))
);

ALTER TABLE menus ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME menus_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

ALTER TABLE metaobject_definitions ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME metaobject_definitions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

ALTER TABLE metaobject_entries ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME metaobject_entries_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

ALTER TABLE native_metafield_documents ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME native_metafield_documents_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE order_discounts (
    order_id bigint NOT NULL,
    id bigint NOT NULL,
    rule_id uuid,
    code text,
    title text,
    discount_amount numeric(20,6),
    discount_tax numeric(20,6)
);

ALTER TABLE order_discounts ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME order_discounts_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE order_fulfillment_plans (
    order_id bigint NOT NULL,
    "position" integer NOT NULL,
    line_id bigint NOT NULL,
    owner_id bigint,
    location_id bigint,
    quantity integer,
    backorder boolean
);

CREATE TABLE order_fulfillments (
    order_id bigint NOT NULL,
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    location_id bigint,
    status text,
    tracking_company text,
    tracking_number text,
    tracking_url text,
    items jsonb,
    notify_customer boolean,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE order_lines (
    order_id bigint NOT NULL,
    id bigint NOT NULL,
    product_id bigint,
    variant_id bigint,
    owner_id bigint,
    title text,
    variant_title text,
    sku text,
    image_url text,
    quantity integer,
    virtual boolean,
    backorders text,
    unit_price numeric(20,6),
    subtotal_net numeric(20,6),
    total_net numeric(20,6),
    subtotal_tax numeric(20,6),
    total_tax numeric(20,6),
    taxes_by_rate jsonb,
    refunded_qty integer,
    refunded_net numeric(20,6),
    refunded_tax numeric(20,6),
    deducted_qty integer
);

ALTER TABLE order_lines ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME order_lines_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE order_notes (
    order_id bigint NOT NULL,
    id bigint NOT NULL,
    author_kind text,
    author_name text,
    customer_visible boolean,
    body text,
    email_meta jsonb,
    email_html text,
    event_key text,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE order_notes ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME order_notes_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE order_operation_receipts (
    order_id bigint NOT NULL,
    intent_key uuid NOT NULL,
    action text,
    intent_digest bytea,
    status text,
    response jsonb,
    review_note text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE order_refunds (
    order_id bigint NOT NULL,
    id bigint NOT NULL,
    ledger_refund_id uuid,
    kind text,
    provider_reference text,
    reason text,
    amount numeric(20,6),
    tax_amount numeric(20,6),
    refund_shipping boolean,
    lines jsonb,
    shipping_lines jsonb,
    restocked boolean,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE order_refunds ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME order_refunds_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE order_return_lines (
    return_id uuid NOT NULL,
    line_id bigint NOT NULL,
    authorized_qty integer,
    received_qty integer,
    restocked_qty integer,
    damaged_qty integer
);

CREATE TABLE order_returns (
    order_id bigint NOT NULL,
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    status text,
    reason text,
    replacement_order_id bigint,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE order_shipping_lines (
    order_id bigint NOT NULL,
    id bigint NOT NULL,
    rate_id text,
    method_title text,
    amount numeric(20,6),
    tax numeric(20,6),
    taxes_by_rate jsonb,
    shipments jsonb,
    refunded_total numeric(20,6),
    refunded_tax numeric(20,6)
);

ALTER TABLE order_shipping_lines ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME order_shipping_lines_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

ALTER TABLE orders ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME orders_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE FUNCTION record_checkout_fulfillment(uuid, jsonb, timestamp with time zone) RETURNS boolean
    LANGUAGE sql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    BEGIN ATOMIC
 SELECT
    FROM payment_captures c
   WHERE ((c.id = (($2 ->> 'receipt'::text))::uuid))
  FOR UPDATE OF c;
 WITH completed_order AS (
          SELECT o.id FROM orders o
          WHERE o.id=($2->>'Order')::bigint AND o.checkout_id::text=$2->>'Checkout'
            AND o.order_state='completed' AND o.completed_at=$3 AND o.funds_state IN ('paid','partially_refunded')
            AND o.provider_reference=$2->>'Payment' AND cardinality(o.fulfillment_holds)=0
          FOR SHARE OF o
         ), verified AS (
          SELECT checkout_fulfillment_source($1) AS source FROM completed_order
         ), completed AS (
          UPDATE checkout_attempts a SET native_completed_at = $3, completion_claim = NULL::uuid
            FROM verified v
           WHERE ((a.completion_claim = $1) AND (v.source = $2) AND ($3 >= (($2 ->> 'recorded_at'::text))::timestamp with time zone) AND ($3 <= clock_timestamp()))
           RETURNING a.woo_order_id
         ), fact AS (
          SELECT c.woo_order_id,
             gen_random_uuid() AS event
            FROM completed c
         ), posted AS (
          INSERT INTO payment_outbox (event_id, topic, business_key, body)  SELECT
                     f.event,
                     'order.fulfilled',
                     ('checkout:'::text || ($2 ->> 'prepare'::text)),
                     convert_to((jsonb_build_object('version', 1, 'origin', 'platform', 'id', f.event, 'store_id', (SELECT store_id FROM public.store_identity), 'type', 'order.fulfilled', 'time', $3, 'resource', jsonb_build_object('kind', 'order', 'id', (f.woo_order_id)::text)))::text, 'UTF8'::name) AS convert_to
                    FROM fact f ON CONFLICT(topic, business_key) DO NOTHING
           RETURNING 1 AS "?column?"
         )
  SELECT (EXISTS ( SELECT
            FROM posted)) AS "exists";
END;

-- A local change wakes only the affected order. Claim and publication
-- commit together, including when capture evidence arrives after completion.
CREATE FUNCTION announce_native_paid_conversion() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE base name := 'public'; event uuid;
BEGIN
    EXECUTE format($q$UPDATE %I.order_operation_receipts SET status='completed',updated_at=now()
        WHERE order_id=$1 AND action='order.conversion' AND status='pending' RETURNING intent_key$q$,TG_TABLE_SCHEMA)
        INTO event USING NEW.id;
    IF event IS NOT NULL THEN
        EXECUTE format('INSERT INTO %I.watermill_platform_events(uuid,payload,metadata,transaction_id) VALUES($1,$2,''{}'',pg_current_xact_id())',base)
            USING event::text,jsonb_build_object('id',event,'version',1,'type','order.conversion','store_id',(SELECT store_id FROM public.store_identity),
                'origin','platform','time',NEW.paid_at,'resource',jsonb_build_object('kind','order','id',NEW.id::text));
    END IF;
    RETURN NULL;
END $_$;

CREATE FUNCTION wake_native_fulfillment() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE order_id bigint; done_at timestamptz; nonce uuid := gen_random_uuid(); proof jsonb;
BEGIN
    IF TG_TABLE_NAME='orders' THEN
        order_id := NEW.id;
    ELSIF TG_TABLE_NAME='payment_refunds' THEN
        EXECUTE format('SELECT woo_order_id FROM %I.payment_captures WHERE id=$1', TG_TABLE_SCHEMA)
            INTO order_id USING NEW.receipt_id;
    ELSE
        order_id := NEW.woo_order_id;
    END IF;
    EXECUTE format('SELECT completed_at FROM %I.orders WHERE id=$1 AND order_state=''completed'' AND completed_at IS NOT NULL FOR SHARE', TG_TABLE_SCHEMA)
        INTO done_at USING order_id;
    IF done_at IS NULL THEN RETURN NULL; END IF;
    EXECUTE format($q$UPDATE %I.checkout_attempts SET completion_claim=$2, completion_due=statement_timestamp()+interval '1 minute'
        WHERE woo_order_id=$1 AND native_completed_at IS NULL AND eligibility='eligible' AND stock='deducted' AND projection='paid'$q$, TG_TABLE_SCHEMA) USING order_id,nonce;
    EXECUTE format('SELECT %I.checkout_fulfillment_source($1)',TG_TABLE_SCHEMA) INTO proof USING nonce;
    IF proof IS NOT NULL THEN
        EXECUTE format('SELECT %I.record_checkout_fulfillment($1,$2,$3)',TG_TABLE_SCHEMA) USING nonce,proof,done_at;
    END IF;
    RETURN NULL;
END $_$;

CREATE VIEW payment_capture_history WITH (security_barrier='true') AS
 SELECT id,
    source,
    checkout_id,
    quote_revision,
    attempt_id,
    provider,
    mode,
    merchant,
    connection_generation,
    provider_order,
    payment_reference,
    currency,
    captured_minor,
    original_lines,
    recorded_at,
    woo_order_id,
    disputes,
    currency_scale
   FROM payment_captures;

CREATE VIEW payment_drain_status WITH (security_barrier='true') AS
 SELECT epoch,
    ((EXISTS ( SELECT
           FROM payment_captures c
          )) AND (NOT (EXISTS ( SELECT
           FROM payment_captures c
          WHERE (((c.window_epoch IS DISTINCT FROM s.epoch) OR (c.window_revision IS DISTINCT FROM c.dispute_revision) OR (c.refund_closed_at > statement_timestamp()) OR (c.dispute_closed_at > statement_timestamp()) OR (c.woo_order_id IS NULL) OR (c.original_lines IS NULL) OR (EXISTS ( SELECT
                   FROM jsonb_each_text(c.disputes) decision(key, value)
                  WHERE (decision.value IS DISTINCT FROM 'cleared'::text)))))))) AND (NOT (EXISTS ( SELECT
           FROM payment_refunds r
          WHERE ((r.state <> ALL (ARRAY['failed'::text, 'projected'::text])))))) AND (NOT (EXISTS ( SELECT
           FROM payment_outbox o
          WHERE (((o.state <> 'done'::text) OR (NOT (EXISTS ( SELECT
                   FROM payment_outbox_receipts a
                  WHERE ((a.event_id = o.event_id) AND (a.consumer = 'payment_outbox'::text) AND (a.digest = o.digest))))))))))) AS drained
   FROM (SELECT (extract(epoch FROM requested_at) * 1000000)::bigint AS epoch
         FROM store_exit WHERE phase = 'pending') s;

CREATE VIEW payment_grant_status WITH (security_barrier='true') AS
 SELECT provider,
    mode,
    generation,
    source,
    merchant,
        CASE
            WHEN enrollment_pending THEN 'unavailable'::text
            ELSE COALESCE(ended, 'active'::text)
        END AS state
   FROM payment_grants;

CREATE VIEW payment_hold_work WITH (security_barrier='true') AS
 SELECT o.event_id,
    o.digest,
    o.wake_hash,
    o.hold_version,
    o.hold_required,
    c.checkout_id,
    c.quote_revision,
    c.attempt_id,
    c.woo_order_id,
    c.payment_reference
   FROM (payment_outbox o
     JOIN payment_captures c ON (((c.id = o.hold_receipt))))
  WHERE ((o.state = 'working'::text) AND (o.due_at > clock_timestamp()) AND (NOT o.recheck_resolved) AND (o.wake_hash IS NOT NULL) AND (o.hold_version IS NOT NULL));

CREATE VIEW payment_refund_history WITH (security_barrier='true') AS
 SELECT encode(sha256((uuid_send((SELECT store_id FROM public.store_identity)) || uuid_send(command_id))), 'hex'::text) AS id,
    receipt_id,
    actor_id,
    amount_minor,
    prior_refunded,
    lines,
    kind,
    state,
    refund_reference,
    woo_refund_id,
    created_at
   FROM payment_refunds;

CREATE VIEW jobs_payment_refund_history WITH (security_barrier='true') AS
 SELECT h.*, r.command_id, r.expected_version
 FROM payment_refund_history h
 JOIN payment_refunds r ON h.id = encode(sha256(uuid_send((SELECT store_id FROM public.store_identity)) || uuid_send(r.command_id)), 'hex');

CREATE VIEW payment_refund_work WITH (security_barrier='true') AS
 SELECT o.event_id,
    o.digest,
    o.wake_hash,
    r.command_id,
    c.checkout_id,
    c.quote_revision,
    c.attempt_id,
    c.woo_order_id,
    c.currency,
    c.currency_scale,
    r.expected_version,
    r.refund_reference,
    r.lines,
    r.amount_minor,
    (c.captured_minor - r.prior_refunded) AS remaining,
    c.captured_minor,
    c.payment_reference
   FROM ((payment_outbox o
     JOIN payment_refunds r ON (((o.business_key = ('refund:'::text || (r.command_id)::text)))))
     JOIN payment_captures c ON (((c.id = r.receipt_id))))
  WHERE ((o.topic = 'payment.recheck'::text) AND (o.state = 'working'::text) AND (o.due_at > clock_timestamp()) AND (NOT o.recheck_resolved) AND (o.wake_hash IS NOT NULL) AND (r.state = 'confirmed'::text) AND (r.expected_version IS NOT NULL));

CREATE TABLE price_intervals (
    concrete_id bigint NOT NULL,
    market text NOT NULL,
    currency text NOT NULL,
    scale integer NOT NULL,
    starts_at timestamp with time zone NOT NULL,
    ends_at timestamp with time zone NOT NULL,
    tax_basis bytea NOT NULL,
    unit_minor bigint NOT NULL,
    CONSTRAINT price_intervals_check CHECK ((ends_at > starts_at)),
    CONSTRAINT price_intervals_concrete_id_check CHECK ((concrete_id > 0)),
    CONSTRAINT price_intervals_currency_check CHECK ((currency ~ '^[A-Z]{3}$'::text)),
    CONSTRAINT price_intervals_market_check CHECK (((length(market) >= 1) AND (length(market) <= 128))),
    CONSTRAINT price_intervals_scale_check CHECK (((scale >= 0) AND (scale <= 4))),
    CONSTRAINT price_intervals_tax_basis_check CHECK ((octet_length(tax_basis) = 32)),
    CONSTRAINT price_intervals_unit_minor_check CHECK ((unit_minor >= 0))
);

CREATE TABLE privacy_erasures (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    requested_by uuid NOT NULL,
    requested_at timestamp with time zone DEFAULT now() NOT NULL,
    email text DEFAULT ''::text NOT NULL,
    customer_source_id uuid,
    customer_id bigint,
    state text DEFAULT 'pending'::text NOT NULL,
    review_source uuid DEFAULT '00000000-0000-0000-0000-000000000000'::uuid NOT NULL,
    review_after bigint DEFAULT 0 NOT NULL,
    lease_token uuid,
    lease_until timestamp with time zone,
    attempts integer DEFAULT 0 NOT NULL,
    retry_at timestamp with time zone DEFAULT now() NOT NULL,
    scanned_at timestamp with time zone,
    completed_at timestamp with time zone,
    CONSTRAINT privacy_erasures_attempts_check CHECK ((attempts >= 0)),
    CONSTRAINT privacy_erasures_check CHECK (((customer_source_id IS NULL) = (customer_id IS NULL))),
    CONSTRAINT privacy_erasures_check1 CHECK (((state = 'completed'::text) = ((email = ''::text) AND (customer_id IS NULL)))),
    CONSTRAINT privacy_erasures_check2 CHECK (((lease_token IS NULL) = (lease_until IS NULL))),
    CONSTRAINT privacy_erasures_check4 CHECK (((state = ANY (ARRAY['purging'::text, 'completed'::text])) = (scanned_at IS NOT NULL))),
    CONSTRAINT privacy_erasures_check5 CHECK (((state = 'completed'::text) = (completed_at IS NOT NULL))),
    CONSTRAINT privacy_erasures_check6 CHECK (((state <> 'completed'::text) OR (lease_token IS NULL))),
    CONSTRAINT privacy_erasures_customer_id_check CHECK ((customer_id > 0)),
    CONSTRAINT privacy_erasures_email_check CHECK (((email = lower(btrim(email))) AND (length(email) <= 254))),
    CONSTRAINT privacy_erasures_review_after_check CHECK ((review_after >= 0)),
    CONSTRAINT privacy_erasures_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'reviews'::text, 'accounts'::text, 'purging'::text, 'completed'::text])))
);

CREATE TABLE product_brand_links (
    product_id bigint NOT NULL,
    brand_id bigint NOT NULL
);

CREATE TABLE product_brands (
    id bigint NOT NULL,
    name text,
    slug text,
    description text,
    image jsonb,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT product_brands_version_check CHECK ((version > 0))
);

ALTER TABLE product_brands ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME product_brands_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE product_feed_id_claims (
    source_id uuid NOT NULL,
    rule_key text NOT NULL,
    claim_kind text NOT NULL,
    owner_id bigint NOT NULL,
    preferred text NOT NULL COLLATE pg_catalog."C",
    offer_id text NOT NULL COLLATE pg_catalog."C",
    CONSTRAINT product_feed_id_claims_check CHECK ((((offer_id = preferred) OR (offer_id = (owner_id)::text)) OR (offer_id = ('merqa-fallback-'::text || (owner_id)::text)))),
    CONSTRAINT product_feed_id_claims_claim_kind_check CHECK ((claim_kind = ANY (ARRAY['item'::text, 'group'::text]))),
    CONSTRAINT product_feed_id_claims_owner_id_check CHECK ((owner_id > 0)),
    CONSTRAINT product_feed_id_claims_preferred_check CHECK ((((char_length(preferred) >= 1) AND (char_length(preferred) <= 50)) AND (lower(preferred) !~~ 'merqa-fallback-%'::text))),
    CONSTRAINT product_feed_id_claims_rule_key_check CHECK ((rule_key ~ '^[0-9a-f]{64}$'::text)),
    CONSTRAINT product_feed_id_claims_source_id_check CHECK ((source_id <> '00000000-0000-0000-0000-000000000000'::uuid))
);

CREATE TABLE product_options (
    id bigint NOT NULL,
    product_id bigint NOT NULL,
    name text,
    "position" integer,
    "values" jsonb
);

ALTER TABLE product_options ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME product_options_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE product_tag_links (
    product_id bigint NOT NULL,
    tag_id bigint NOT NULL
);

CREATE TABLE product_tags (
    id bigint NOT NULL,
    name text,
    slug text,
    description text,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT product_tags_version_check CHECK ((version > 0))
);

ALTER TABLE product_tags ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME product_tags_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE product_variants (
    id bigint NOT NULL,
    product_id bigint NOT NULL,
    title text,
    sku text,
    regular_price numeric(20,6),
    sale_price numeric(20,6),
    manage_stock boolean,
    stock_status text,
    backorders text,
    virtual boolean,
    weight numeric(14,4),
    length numeric(14,4),
    width numeric(14,4),
    height numeric(14,4),
    image jsonb,
    option_values jsonb,
    "position" integer,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    status text DEFAULT 'publish'::text NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    CONSTRAINT product_variants_status_check CHECK ((status = ANY (ARRAY['publish'::text, 'private'::text]))),
    CONSTRAINT product_variants_version_check CHECK ((version > 0))
);

CREATE SEQUENCE product_variants_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

CREATE TABLE products (
    id bigint NOT NULL,
    title text NOT NULL,
    slug text NOT NULL,
    status text NOT NULL,
    online_store boolean,
    product_kind text NOT NULL,
    description text,
    short_description text,
    sku text,
    regular_price numeric(20,6),
    sale_price numeric(20,6),
    manage_stock boolean,
    stock_status text,
    low_stock_threshold integer,
    backorders text,
    virtual boolean,
    downloadable boolean,
    featured boolean,
    weight numeric(14,4),
    length numeric(14,4),
    width numeric(14,4),
    height numeric(14,4),
    tax_status text,
    tax_class text,
    vendor text,
    product_type text,
    seo_title text,
    seo_description text,
    template_suffix text,
    images jsonb,
    attributes jsonb,
    metadata jsonb,
    version bigint DEFAULT 1 NOT NULL,
    published_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT products_product_kind_check CHECK ((product_kind = ANY (ARRAY['simple'::text, 'variable'::text]))),
    CONSTRAINT products_status_check CHECK ((status = ANY (ARRAY['active'::text, 'draft'::text, 'archived'::text]))),
    CONSTRAINT products_version_check CHECK ((version > 0))
);

ALTER TABLE products ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME products_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

ALTER TABLE ONLY product_variants ALTER COLUMN id SET DEFAULT nextval('products_id_seq'::regclass);

CREATE TABLE recovery_sessions (
    source_id uuid NOT NULL,
    session_hash bytea NOT NULL,
    revision bigint NOT NULL,
    mutated_at timestamp with time zone NOT NULL,
    CONSTRAINT recovery_sessions_revision_check CHECK ((revision > 0)),
    CONSTRAINT recovery_sessions_session_hash_check CHECK ((octet_length(session_hash) = 32))
);

CREATE TABLE review_media_uploads (
    source_id uuid NOT NULL,
    review_id bigint NOT NULL,
    id uuid NOT NULL,
    request_id uuid NOT NULL,
    content_type text NOT NULL,
    body_bytes bigint NOT NULL,
    source_sha256 bytea NOT NULL,
    reserved_at timestamp with time zone NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    state text DEFAULT 'reserved'::text NOT NULL,
    staging_cleaned boolean DEFAULT false NOT NULL,
    media_id bigint NOT NULL,
    lease_token uuid,
    lease_until timestamp with time zone,
    attempts integer DEFAULT 0 NOT NULL,
    retry_at timestamp with time zone DEFAULT now() NOT NULL,
    actual_bytes bigint DEFAULT 0 NOT NULL,
    actual_sha256 bytea,
    approved_version bigint DEFAULT 0 NOT NULL,
    output_cleaned boolean DEFAULT false NOT NULL,
    gc_after timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT review_media_uploads_attempts_check CHECK ((attempts >= 0)),
    CONSTRAINT review_media_uploads_check CHECK (((expires_at > reserved_at) AND (expires_at <= (reserved_at + '00:05:00'::interval)))),
    CONSTRAINT review_media_uploads_check1 CHECK ((((content_type = ANY (ARRAY['image/jpeg'::text, 'image/png'::text, 'image/webp'::text])) AND ((body_bytes >= 1) AND (body_bytes <= 5242880))) OR ((content_type = ANY (ARRAY['video/mp4'::text, 'video/webm'::text])) AND ((body_bytes >= 1) AND (body_bytes <= 20971520))))),
    CONSTRAINT review_media_uploads_check2 CHECK ((((lease_token IS NULL) = (lease_until IS NULL)) AND ((state = 'validating'::text) = (lease_token IS NOT NULL)))),
    CONSTRAINT review_media_uploads_check3 CHECK ((((actual_sha256 IS NULL) AND (actual_bytes = 0)) OR ((actual_sha256 IS NOT NULL) AND (octet_length(actual_sha256) = 32) AND ((actual_bytes >= 1) AND (actual_bytes <=
CASE
    WHEN (content_type ~~ 'video/%'::text) THEN 20971520
    ELSE 5242880
END))))),
    CONSTRAINT review_media_uploads_check4 CHECK (((state <> 'ready'::text) OR (actual_sha256 IS NOT NULL))),
    CONSTRAINT review_media_uploads_check5 CHECK (((approved_version >= 0) AND ((approved_version = 0) OR (state = 'ready'::text)))),
    CONSTRAINT review_media_uploads_source_sha256_check CHECK ((octet_length(source_sha256) = 32)),
    CONSTRAINT review_media_uploads_state_check CHECK ((state = ANY (ARRAY['reserved'::text, 'queued'::text, 'validating'::text, 'ready'::text, 'rejected'::text, 'expired'::text, 'canceled'::text])))
);

ALTER TABLE review_media_uploads ALTER COLUMN media_id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME review_media_uploads_media_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE review_moderation_receipts (
    source_id uuid NOT NULL,
    review_id bigint NOT NULL,
    operation_key text NOT NULL,
    fingerprint bytea NOT NULL,
    result jsonb NOT NULL,
    CONSTRAINT review_moderation_receipts_fingerprint_check CHECK ((octet_length(fingerprint) = 32))
);

CREATE TABLE review_records (
    source_id uuid NOT NULL,
    id bigint NOT NULL,
    product_id bigint NOT NULL,
    parent_id bigint,
    purchase_binding text,
    import_key text,
    rating smallint NOT NULL,
    body text NOT NULL,
    title text DEFAULT ''::text NOT NULL,
    author text NOT NULL,
    author_email text DEFAULT ''::text NOT NULL,
    verified boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    status text DEFAULT 'unapproved'::text NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    merchant_reply boolean DEFAULT false NOT NULL,
    draft_expires_at timestamp with time zone,
    CONSTRAINT review_draft_private CHECK (((draft_expires_at IS NULL) OR ((status = 'unapproved'::text) AND (parent_id IS NULL) AND (import_key IS NULL) AND (rating = 0) AND (body = ''::text) AND (author = ''::text) AND (author_email = ''::text) AND (NOT verified)))),
    CONSTRAINT review_records_check CHECK (((parent_id IS NULL) OR ((parent_id <> id) AND (rating = 0) AND (purchase_binding IS NULL)))),
    CONSTRAINT review_records_check1 CHECK (((NOT merchant_reply) OR (parent_id IS NOT NULL))),
    CONSTRAINT review_records_product_id_check CHECK ((product_id > 0)),
    CONSTRAINT review_records_rating_check CHECK (((rating >= 0) AND (rating <= 5))),
    CONSTRAINT review_records_status_check CHECK ((status = ANY (ARRAY['approved'::text, 'unapproved'::text, 'spam'::text, 'trash'::text]))),
    CONSTRAINT review_records_version_check CHECK ((version > 0))
);

CREATE VIEW review_public_records WITH (security_barrier='true') AS
 SELECT source_id,
    id,
    product_id,
    parent_id,
    created_at,
    rating,
    body,
    title,
    verified,
        CASE
            WHEN (verified AND (parent_id IS NULL) AND (TRIM(BOTH FROM author) ~ '[[:space:]]'::text)) THEN (((regexp_replace(TRIM(BOTH FROM author), '[[:space:]].*$'::text, ''::text) || ' '::text) || upper("left"(regexp_replace(TRIM(BOTH FROM author), '^.*[[:space:]]'::text, ''::text), 1))) || '.'::text)
            ELSE author
        END AS reviewer
   FROM review_records r
  WHERE ((status = 'approved'::text) AND ((parent_id IS NULL) OR (EXISTS ( SELECT
           FROM review_records p
          WHERE (((p.source_id = r.source_id) AND (p.product_id = r.product_id) AND (p.id = r.parent_id)) AND (p.status = 'approved'::text) AND (p.parent_id IS NULL))))));

SET LOCAL search_path TO public, commerce;

CREATE TABLE merchant_media_retention (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    state text NOT NULL,
    entitled boolean NOT NULL,
    observed_at timestamp with time zone NOT NULL,
    purge_after timestamp with time zone,
    generation bigint DEFAULT 0 NOT NULL,
    revision bigint DEFAULT 1 NOT NULL,
    delivered_revision bigint DEFAULT 0 NOT NULL,
    delivery_due_at timestamp with time zone DEFAULT '1970-01-01 01:00:00+01'::timestamp with time zone NOT NULL,
    purge_lease uuid,
    purge_leased_until timestamp with time zone,
    purge_requested_at timestamp with time zone,
    CONSTRAINT merchant_media_retention_check CHECK (((delivered_revision >= 0) AND (delivered_revision <= revision))),
    CONSTRAINT merchant_media_retention_check1 CHECK (((state = 'purging'::text) = ((purge_lease IS NOT NULL) AND (purge_leased_until IS NOT NULL)))),
    CONSTRAINT merchant_media_retention_generation_check CHECK ((generation >= 0)),
    CONSTRAINT merchant_media_retention_revision_check CHECK ((revision > 0)),
    CONSTRAINT merchant_media_retention_state_check CHECK ((state = ANY (ARRAY['active'::text, 'grace_retention'::text, 'purging'::text, 'purged'::text])))
);

SET LOCAL search_path TO commerce, public;

CREATE VIEW review_public_media WITH (security_barrier='true') AS
 SELECT u.source_id,
    u.review_id,
    r.product_id,
    u.id AS upload_id,
    u.media_id,
    u.content_type,
    u.actual_bytes,
    u.actual_sha256
   FROM ((review_media_uploads u
     JOIN review_public_records r ON (((r.source_id = u.source_id) AND (r.id = u.review_id))))
     JOIN stores s ON ((s.singleton)))
  WHERE ((u.state = 'ready'::text) AND (u.approved_version > 0) AND (NOT s.edge_paused) AND (NOT s.billing_paused) AND (s.suspended_at IS NULL) AND (NOT (EXISTS ( SELECT
           FROM store_exit e
          ))) AND (NOT (EXISTS ( SELECT
           FROM merchant_media_retention m
          WHERE ((m.state <> 'active'::text))))));

ALTER TABLE review_records ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME review_records_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE stock_balances (
    owner_id bigint NOT NULL,
    location_id bigint NOT NULL,
    quantity bigint NOT NULL,
    CONSTRAINT stock_balances_quantity_check CHECK (((location_id = 0) OR (quantity >= 0)))
);

CREATE TABLE stock_commands (
    command_id uuid NOT NULL,
    owner_id bigint NOT NULL,
    location_id bigint NOT NULL,
    expected_version uuid NOT NULL,
    expected_stock bigint NOT NULL,
    delta bigint NOT NULL,
    digest bytea NOT NULL,
    state text NOT NULL,
    CONSTRAINT stock_commands_delta_check CHECK ((delta <> 0)),
    CONSTRAINT stock_commands_digest_check CHECK ((octet_length(digest) = 32)),
    CONSTRAINT stock_commands_state_check CHECK ((state = ANY (ARRAY['partial_or_unknown'::text, 'applied'::text, 'recount'::text, 'resolved_without_replay'::text])))
);

CREATE TABLE stock_document_lines (
    document_id bigint NOT NULL,
    owner_id bigint NOT NULL,
    product_title text,
    sku text,
    ordered_qty integer,
    dispatched_qty integer,
    received_qty integer,
    returned_qty integer
);

CREATE TABLE stock_documents (
    id bigint NOT NULL,
    kind text NOT NULL,
    status text,
    source_location_id bigint,
    destination_location_id bigint,
    supplier_or_ref text,
    expected_date date,
    note text,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT stock_documents_kind_check CHECK ((kind = ANY (ARRAY['purchase_order'::text, 'transfer'::text]))),
    CONSTRAINT stock_documents_version_check CHECK ((version > 0))
);

ALTER TABLE stock_documents ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME stock_documents_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE stock_holds (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    order_id bigint,
    checkout_id uuid,
    owner_id bigint,
    location_id bigint,
    quantity integer,
    expires_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT stock_holds_quantity_check CHECK ((quantity > 0))
);

CREATE TABLE stock_locations (
    location_id bigint NOT NULL,
    rank integer NOT NULL,
    active boolean DEFAULT true NOT NULL,
    fulfills_online boolean DEFAULT true NOT NULL,
    pickup_enabled boolean DEFAULT false NOT NULL,
    country_code text DEFAULT ''::text NOT NULL,
    CONSTRAINT stock_locations_check CHECK (((NOT pickup_enabled) OR (active AND fulfills_online AND (country_code ~ '^[A-Z]{2}$'::text)))),
    CONSTRAINT stock_locations_location_id_check CHECK (((location_id > 0) OR ((location_id = 0) AND (rank = 0) AND active AND (NOT pickup_enabled)))),
    CONSTRAINT stock_locations_rank_check CHECK (((location_id = 0) OR (rank > 0)))
);

CREATE TABLE stock_movements (
    id bigint NOT NULL,
    owner_id bigint,
    location_id bigint,
    before_balance integer,
    after_balance integer,
    owner_total integer,
    delta integer,
    reason text,
    reference_kind text,
    reference_id text,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE stock_movements ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME stock_movements_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE stock_owners (
    owner_id bigint NOT NULL,
    version uuid DEFAULT gen_random_uuid() NOT NULL,
    location_unverified boolean DEFAULT false NOT NULL,
    CONSTRAINT stock_owners_owner_id_check CHECK ((owner_id > 0))
);

CREATE TABLE store_settings (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    id bigint NOT NULL,
    currency text,
    price_decimals smallint,
    weight_unit text,
    dimension_unit text,
    base_country text,
    base_state text,
    base_city text,
    base_postcode text,
    base_address text,
    prices_include_tax boolean,
    tax_based_on text,
    shipping_tax_class text,
    hold_stock_minutes integer,
    low_stock_threshold integer,
    manage_stock_enabled boolean,
    inventory_locked boolean,
    taxes_reviewed_at timestamp with time zone,
    checkout_settings jsonb,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT store_settings_version_check CHECK ((version > 0))
);

ALTER TABLE store_settings ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME store_settings_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE storefront_redirect_receipts (
    source_id uuid NOT NULL,
    key text NOT NULL,
    intent bytea NOT NULL,
    response jsonb NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    CONSTRAINT storefront_redirect_receipts_intent_check CHECK ((octet_length(intent) = 32))
);

CREATE TABLE storefront_redirect_versions (
    source_id uuid NOT NULL,
    revision bigint DEFAULT 0 NOT NULL,
    last_id bigint DEFAULT 0 NOT NULL,
    CONSTRAINT storefront_redirect_versions_last_id_check CHECK ((last_id >= 0)),
    CONSTRAINT storefront_redirect_versions_revision_check CHECK ((revision >= 0)),
    CONSTRAINT storefront_redirect_versions_source_id_check CHECK ((source_id <> '00000000-0000-0000-0000-000000000000'::uuid))
);

CREATE TABLE storefront_redirects (
    source_id uuid NOT NULL,
    id bigint NOT NULL,
    source_path text NOT NULL,
    target text NOT NULL,
    kind text NOT NULL,
    resource_id bigint NOT NULL,
    CONSTRAINT storefront_redirects_check CHECK ((((kind = 'manual'::text) AND (resource_id = 0) AND (target <> ''::text)) OR ((kind = ANY (ARRAY['product'::text, 'page'::text, 'post'::text, 'merqa_collection'::text])) AND (resource_id > 0) AND (target = ''::text)))),
    CONSTRAINT storefront_redirects_id_check CHECK ((id > 0)),
    CONSTRAINT storefront_redirects_source_path_check CHECK ((("left"(source_path, 1) = '/'::text) AND (octet_length(source_path) <= 1024))),
    CONSTRAINT storefront_redirects_target_check CHECK ((octet_length(target) <= 1024))
);

CREATE TABLE tax_rates (
    id bigint NOT NULL,
    country_code text,
    state_code text,
    postcode_pattern text,
    city_pattern text,
    tax_class text,
    name text,
    rate numeric(10,6),
    priority integer,
    compound boolean,
    shipping boolean,
    "position" integer,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT tax_rates_version_check CHECK ((version > 0))
);

ALTER TABLE tax_rates ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME tax_rates_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE translation_search_texts (
    source_id uuid NOT NULL,
    product_id bigint NOT NULL,
    market_id text NOT NULL,
    locale text NOT NULL,
    title text DEFAULT ''::text NOT NULL,
    short_description text DEFAULT ''::text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    title_lower text DEFAULT ''::text NOT NULL,
    body_lower text DEFAULT ''::text NOT NULL,
    search_tsv tsvector DEFAULT ''::tsvector NOT NULL,
    CONSTRAINT translation_search_texts_description_check CHECK ((octet_length(description) <= 1024)),
    CONSTRAINT translation_search_texts_product_id_check CHECK ((product_id > 0)),
    CONSTRAINT translation_search_texts_short_description_check CHECK ((octet_length(short_description) <= 1024))
);

SET LOCAL search_path TO public, commerce;

CREATE TABLE account_codes (
    user_id uuid NOT NULL,
    purpose text NOT NULL,
    code_hash bytea NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    created_at timestamp with time zone NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    CONSTRAINT account_codes_attempts_check CHECK (((attempts >= 0) AND (attempts <= 5))),
    CONSTRAINT account_codes_check CHECK ((expires_at > created_at)),
    CONSTRAINT account_codes_code_hash_check CHECK ((octet_length(code_hash) = 32)),
    CONSTRAINT account_codes_purpose_check CHECK ((purpose = ANY (ARRAY['reset'::text, 'verify'::text])))
);

CREATE TABLE account_mail_limits (
    user_id uuid NOT NULL,
    purpose text NOT NULL,
    last_requested_at timestamp with time zone NOT NULL,
    window_started_at timestamp with time zone NOT NULL,
    request_count integer NOT NULL,
    CONSTRAINT account_mail_limits_purpose_check CHECK ((purpose = ANY (ARRAY['reset'::text, 'verify'::text]))),
    CONSTRAINT account_mail_limits_request_count_check CHECK (((request_count >= 1) AND (request_count <= 5)))
);

CREATE TABLE application_installations (
    id uuid NOT NULL,
    creator_id uuid NOT NULL,
    token_id uuid,
    name text NOT NULL,
    topics text[] NOT NULL,
    desired_state text NOT NULL,
    revision bigint NOT NULL,
    created_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    config bytea,
    warning_event_id uuid,
    warning_at timestamp with time zone,
    CONSTRAINT application_installations_config_check CHECK (((config IS NULL) OR ((octet_length(config) >= 1) AND (octet_length(config) <= 8192)))),
    CONSTRAINT application_installations_desired_state_check CHECK ((desired_state = ANY (ARRAY['active'::text, 'paused'::text, 'removed'::text]))),
    CONSTRAINT application_installations_name_check CHECK (((length(name) >= 1) AND (length(name) <= 80))),
    CONSTRAINT application_installations_removed_config_check CHECK (((desired_state <> 'removed'::text) OR (config IS NULL))),
    CONSTRAINT application_installations_revision_check CHECK ((revision > 0)),
    CONSTRAINT application_installations_topics_check CHECK (((cardinality(topics) >= 1) AND (cardinality(topics) <= 32)))
);

CREATE VIEW app_event_applications WITH (security_barrier='true') AS
 SELECT id,
    topics
   FROM application_installations
  WHERE ((desired_state = 'active'::text) AND (config IS NOT NULL));

CREATE TABLE app_event_deliveries (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    event_id uuid NOT NULL,
    revision bigint NOT NULL,
    topic text NOT NULL,
    state text NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp with time zone DEFAULT now() NOT NULL,
    lease_until timestamp with time zone,
    deadline_at timestamp with time zone NOT NULL,
    last_status integer,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    finished_at timestamp with time zone,
    application_id uuid,
    body text,
    round integer DEFAULT 1 NOT NULL,
    total_attempts integer DEFAULT 0 NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT app_event_deliveries_attempts_check CHECK ((attempts >= 0)),
    CONSTRAINT app_event_deliveries_body_check CHECK (((body IS NULL) OR ((octet_length(body) >= 2) AND (octet_length(body) <= 16384)))),
    CONSTRAINT app_event_deliveries_last_status_check CHECK (((last_status IS NULL) OR ((last_status >= 0) AND (last_status <= 599)))),
    CONSTRAINT app_event_deliveries_reason_check CHECK ((reason ~ '^[a-z_]{0,40}$'::text)),
    CONSTRAINT app_event_deliveries_round_check CHECK ((round >= 1)),
    CONSTRAINT app_event_deliveries_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'sending'::text, 'retry'::text, 'accepted'::text, 'failed'::text, 'expired'::text, 'cancelled'::text]))),
    CONSTRAINT app_event_deliveries_target_check CHECK (application_id IS NOT NULL AND body IS NOT NULL),
    CONSTRAINT app_event_deliveries_total_attempts_check CHECK ((total_attempts >= 0))
);

CREATE TABLE billing_entitlement_observations (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    state text NOT NULL,
    plan text DEFAULT ''::text NOT NULL,
    features text[] DEFAULT '{}'::text[] NOT NULL,
    grace_end timestamp with time zone,
    observed_at timestamp with time zone NOT NULL,
    CONSTRAINT billing_entitlement_observations_state_check CHECK ((state = ANY (ARRAY['free'::text, 'trialing'::text, 'active'::text, 'grace'::text, 'expired'::text])))
);

CREATE TABLE audit_events (
    id bigint NOT NULL,
    user_id uuid,
    action text NOT NULL,
    resource_type text NOT NULL,
    resource_id text NOT NULL,
    changes jsonb DEFAULT '{}'::jsonb NOT NULL,
    outcome text NOT NULL,
    error text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    minimized boolean DEFAULT true NOT NULL,
    CONSTRAINT audit_events_action_check CHECK ((action ~ '^[a-z_]+\.[a-z_]+$'::text)),
    CONSTRAINT audit_events_outcome_check CHECK ((outcome = ANY (ARRAY['succeeded'::text, 'failed'::text, 'unknown'::text])))
);

ALTER TABLE audit_events ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME audit_events_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE billing_lifecycle (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    desired_paused boolean DEFAULT false NOT NULL,
    revision bigint DEFAULT 0 NOT NULL,
    delivered_revision bigint DEFAULT 0 NOT NULL,
    checked_at timestamp with time zone DEFAULT '1970-01-01 01:00:00+01'::timestamp with time zone NOT NULL,
    due_at timestamp with time zone DEFAULT now(),
    delivered_at timestamp with time zone DEFAULT '1970-01-01 01:00:00+01'::timestamp with time zone NOT NULL,
    preview_terms jsonb,
    CONSTRAINT billing_lifecycle_check CHECK (((delivered_revision >= 0) AND (delivered_revision <= revision))),
    CONSTRAINT billing_lifecycle_revision_check CHECK (((revision >= 0) AND (revision <= '9007199254740991'::bigint)))
);


CREATE TABLE checkout_health_counts (
    bucket timestamp with time zone NOT NULL,
    stage text NOT NULL,
    outcome text NOT NULL,
    n bigint NOT NULL,
    CONSTRAINT checkout_health_counts_bucket_check CHECK ((bucket = date_trunc('minute'::text, bucket))),
    CONSTRAINT checkout_health_counts_check CHECK ((((stage = ANY (ARRAY['submit'::text, 'complete'::text])) AND (outcome = ANY (ARRAY['ok'::text, 'origin'::text, 'validation'::text, 'acknowledgement'::text, 'admission'::text, 'shopper'::text, 'declined'::text]))) OR ((stage = 'methods'::text) AND (outcome = ANY (ARRAY['ok'::text, 'origin'::text, 'no_methods'::text]))) OR ((stage = 'page'::text) AND (outcome = ANY (ARRAY['ok'::text, 'origin'::text]))) OR ((stage = 'quote'::text) AND (outcome = ANY (ARRAY['ok'::text, 'origin'::text, 'no_shipping'::text, 'validation'::text]))) OR ((stage = 'relay'::text) AND (outcome = ANY (ARRAY['ok'::text, 'declined'::text, 'provider'::text, 'code_limit'::text]))) OR ((stage = 'webhook'::text) AND (outcome = ANY (ARRAY['ok'::text, 'delivery'::text]))) OR ((stage = 'paid'::text) AND (outcome = 'ok'::text)))),
    CONSTRAINT checkout_health_counts_n_check CHECK ((n > 0))
);

CREATE TABLE consent_daily (
    market text NOT NULL,
    day date NOT NULL,
    shown bigint DEFAULT 0 NOT NULL,
    accepted bigint DEFAULT 0 NOT NULL,
    rejected bigint DEFAULT 0 NOT NULL
);

CREATE TABLE consent_minute_budget (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    window_start timestamp with time zone NOT NULL,
    used integer NOT NULL,
    CONSTRAINT consent_minute_budget_used_check CHECK ((used > 0))
);

CREATE TABLE custom_domains (
    host text NOT NULL,
    token text NOT NULL,
    phase text DEFAULT 'pending'::text NOT NULL,
    provider_id text DEFAULT ''::text NOT NULL,
    provider_status text DEFAULT ''::text NOT NULL,
    ssl_status text DEFAULT ''::text NOT NULL,
    records jsonb DEFAULT '[]'::jsonb NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    checked_at timestamp with time zone DEFAULT '1970-01-01 01:00:00+01'::timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    check_revision bigint DEFAULT 0 NOT NULL,
    checking_until timestamp with time zone DEFAULT '1970-01-01 01:00:00+01'::timestamp with time zone NOT NULL,
    reclaiming boolean DEFAULT false NOT NULL,
    CONSTRAINT custom_domains_phase_check CHECK ((phase = ANY (ARRAY['pending'::text, 'provisioning'::text, 'validating'::text, 'active'::text, 'deleting'::text])))
);

CREATE TABLE customer_account_bindings (
    source_id uuid NOT NULL,
    customer_id bigint NOT NULL,
    wishlist bigint[] DEFAULT '{}'::bigint[] NOT NULL,
    CONSTRAINT customer_account_bindings_customer_id_check CHECK ((customer_id > 0)),
    CONSTRAINT customer_account_bindings_wishlist_check CHECK ((cardinality(wishlist) <= 50))
);

CREATE TABLE customer_signin_codes (
    source_id uuid NOT NULL,
    address_hash bytea NOT NULL,
    code_hash bytea NOT NULL,
    customer_id bigint NOT NULL,
    issued_at timestamp with time zone NOT NULL,
    attempts_left smallint NOT NULL,
    CONSTRAINT customer_signin_codes_attempts_left_check CHECK (((attempts_left >= 0) AND (attempts_left <= 5))),
    CONSTRAINT customer_signin_codes_customer_id_check CHECK ((customer_id >= 0))
);

CREATE TABLE customer_signin_events (
    source_id uuid NOT NULL,
    issued boolean NOT NULL,
    attempted_at timestamp with time zone NOT NULL,
    address_hash bytea NOT NULL,
    network_hash bytea NOT NULL
);

CREATE TABLE developer_attempts (
    device_hash bytea NOT NULL,
    user_code_hash bytea NOT NULL,
    device_name text NOT NULL,
    scopes text[] NOT NULL,
    state text DEFAULT 'pending'::text NOT NULL,
    user_id uuid,
    expires_at timestamp with time zone NOT NULL,
    next_poll_at timestamp with time zone NOT NULL,
    interval_seconds integer DEFAULT 5 NOT NULL,
    CONSTRAINT developer_attempts_check1 CHECK (((state <> ALL (ARRAY['approved'::text, 'consumed'::text])) OR (user_id IS NOT NULL))),
    CONSTRAINT developer_attempts_device_hash_check CHECK ((octet_length(device_hash) = 32)),
    CONSTRAINT developer_attempts_device_name_check CHECK (((char_length(device_name) >= 1) AND (char_length(device_name) <= 80))),
    CONSTRAINT developer_attempts_interval_seconds_check CHECK (((interval_seconds >= 5) AND (interval_seconds <= 60))),
    CONSTRAINT developer_attempts_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'approved'::text, 'denied'::text, 'consumed'::text]))),
    CONSTRAINT developer_attempts_user_code_hash_check CHECK ((octet_length(user_code_hash) = 32))
);

CREATE TABLE developer_grants (
    id uuid NOT NULL,
    user_id uuid NOT NULL,
    device_name text NOT NULL,
    scopes text[] NOT NULL,
    access_hash bytea NOT NULL,
    refresh_hash bytea NOT NULL,
    access_expires_at timestamp with time zone NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    revoked boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone NOT NULL,
    last_used_at timestamp with time zone NOT NULL,
    CONSTRAINT developer_grants_access_hash_check CHECK ((octet_length(access_hash) = 32)),
    CONSTRAINT developer_grants_device_name_check CHECK (((char_length(device_name) >= 1) AND (char_length(device_name) <= 80))),
    CONSTRAINT developer_grants_refresh_hash_check CHECK ((octet_length(refresh_hash) = 32))
);

CREATE TABLE developer_refresh_history (
    token_hash bytea NOT NULL,
    grant_id uuid NOT NULL,
    CONSTRAINT developer_refresh_history_token_hash_check CHECK ((octet_length(token_hash) = 32))
);

CREATE TABLE domains (
    host text NOT NULL,
    kind text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    is_primary boolean DEFAULT false NOT NULL,
    serves_market boolean DEFAULT false NOT NULL,
    CONSTRAINT domains_host_check CHECK (((host = lower(host)) AND (host <> ''::text))),
    CONSTRAINT domains_kind_check CHECK ((kind = ANY (ARRAY['platform'::text, 'custom'::text])))
);

CREATE TABLE edge_cache_state (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    generation bigint DEFAULT 1 NOT NULL,
    purged_generation bigint DEFAULT 0 NOT NULL,
    bridge_revision text DEFAULT ''::text NOT NULL,
    retry_at timestamp with time zone DEFAULT now() NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    followup_at timestamp with time zone,
    polled_at timestamp with time zone DEFAULT '1970-01-01 01:00:00+01'::timestamp with time zone NOT NULL,
    purge_tags text[] DEFAULT '{}'::text[] NOT NULL,
    scoped_generation bigint DEFAULT 0 NOT NULL,
    followup_tags text[],
    theme_generation bigint DEFAULT 0 NOT NULL,
    email_marketing_enabled boolean DEFAULT false NOT NULL,
    pending_since timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE event_consumptions (
    event_id uuid NOT NULL,
    consumer text NOT NULL,
    consumed_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE event_quarantine (
    consumer text NOT NULL,
    event_id text NOT NULL,
    scope text NOT NULL CHECK (scope IN ('store', 'platform')),
    class text NOT NULL,
    error text NOT NULL,
    payload_sha256 bytea NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    replay_queued_at timestamp with time zone,
    replayed_at timestamp with time zone,
    replay_outcome text,
    CONSTRAINT event_quarantine_class_check CHECK ((class = ANY (ARRAY['malformed_payload'::text, 'invalid_data'::text, 'constraint_violation'::text]))),
    CONSTRAINT event_quarantine_consumer_check CHECK ((consumer ~ '^[a-z0-9_]{1,40}$'::text)),
    CONSTRAINT event_quarantine_error_check CHECK ((char_length(error) <= 300)),
    CONSTRAINT event_quarantine_event_id_check CHECK (((char_length(event_id) >= 1) AND (char_length(event_id) <= 100))),
    CONSTRAINT event_quarantine_payload_sha256_check CHECK ((octet_length(payload_sha256) = 32)),
    CONSTRAINT event_quarantine_replay_outcome_check CHECK ((replay_outcome = ANY (ARRAY['failed'::text, 'retry_later'::text, 'not_in_log'::text, 'digest_mismatch'::text, 'superseded'::text])))
);

CREATE TABLE event_receipts (
    event_id uuid NOT NULL,
    body_hash bytea NOT NULL,
    received_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT event_receipts_body_hash_check CHECK ((octet_length(body_hash) = 32))
);

CREATE TABLE exit_payment_facts (
    section text NOT NULL,
    row_key jsonb NOT NULL,
    fact jsonb NOT NULL,
    CONSTRAINT exit_payment_facts_fact_check CHECK ((jsonb_typeof(fact) = 'object'::text)),
    CONSTRAINT exit_payment_facts_row_key_check CHECK ((jsonb_typeof(row_key) = 'array'::text)),
    CONSTRAINT exit_payment_facts_section_check CHECK ((section = ANY (ARRAY['connections'::text, 'captures'::text, 'refunds'::text, 'checkout_attempts'::text, 'checkout_commands'::text, 'cart_commits'::text])))
);

CREATE SEQUENCE membership_revision
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

CREATE TABLE memberships (
    user_id uuid NOT NULL,
    role text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    revision bigint DEFAULT nextval('membership_revision'::regclass) NOT NULL,
    suspended_at timestamp with time zone,
    CONSTRAINT memberships_revision_check CHECK ((revision > 0)),
    CONSTRAINT memberships_role_check CHECK ((role = 'owner'::text))
);

CREATE TABLE team_invitations (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    email text NOT NULL,
    role text NOT NULL,
    grants text[] DEFAULT '{}'::text[] NOT NULL,
    token_hash bytea NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    accepted_by uuid,
    accepted_at timestamp with time zone,
    revoked_at timestamp with time zone,
    role_id uuid,
    CONSTRAINT team_invitations_check CHECK (((grants <@ ARRAY['orders.refund'::text, 'products.delete'::text]) AND ((role = 'staff'::text) OR (cardinality(grants) = 0)))),
    CONSTRAINT team_invitations_check1 CHECK (((accepted_by IS NULL) = (accepted_at IS NULL))),
    CONSTRAINT team_invitations_custom_role_check CHECK (((role_id IS NULL) OR (role = 'custom'::text))),
    CONSTRAINT team_invitations_email_check CHECK (((email = lower(email)) AND (email ~ '^[^@[:space:]]+@[^@[:space:]]+$'::text))),
    CONSTRAINT team_invitations_role_check CHECK ((role = ANY (ARRAY['staff'::text, 'marketer'::text, 'designer'::text, 'developer'::text, 'custom'::text]))),
    CONSTRAINT team_invitations_token_hash_check CHECK ((octet_length(token_hash) = 32))
);

CREATE SEQUENCE team_member_revision
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

CREATE TABLE team_members (
    user_id uuid NOT NULL,
    role text NOT NULL,
    grants text[] DEFAULT '{}'::text[] NOT NULL,
    revision bigint DEFAULT nextval('team_member_revision'::regclass) NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    suspended_at timestamp with time zone,
    role_id uuid,
    CONSTRAINT team_members_check CHECK (((grants <@ ARRAY['orders.refund'::text, 'products.delete'::text]) AND ((role = 'staff'::text) OR (cardinality(grants) = 0)))),
    CONSTRAINT team_members_custom_role_check CHECK (((role = 'custom'::text) = (role_id IS NOT NULL))),
    CONSTRAINT team_members_revision_check CHECK ((revision > 0)),
    CONSTRAINT team_members_role_check CHECK ((role = ANY (ARRAY['staff'::text, 'marketer'::text, 'designer'::text, 'developer'::text, 'custom'::text])))
);

CREATE TABLE users (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    email text NOT NULL,
    name text NOT NULL,
    password_hash text NOT NULL,
    failed_sign_ins integer DEFAULT 0 NOT NULL,
    locked_until timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    email_verified_at timestamp with time zone,
    locale text,
    CONSTRAINT users_email_check CHECK (((email = lower(email)) AND (email ~ '^[^@[:space:]]+@[^@[:space:]]+$'::text))),
    CONSTRAINT users_locale_check CHECK ((locale = ANY (ARRAY['en'::text, 'es'::text, 'fr'::text, 'de'::text, 'zh-CN'::text]))),
    CONSTRAINT users_name_check CHECK (((char_length(name) >= 1) AND (char_length(name) <= 100)))
);

CREATE VIEW expired_unverified_signups AS
 SELECT id,
    created_at
   FROM users u
  WHERE ((email_verified_at IS NULL) AND (created_at <= (now() - '168:00:00'::interval)) AND (NOT (EXISTS ( SELECT 1
           FROM memberships m
          WHERE (m.user_id = u.id)))) AND (NOT (EXISTS ( SELECT 1
           FROM team_members t
          WHERE (t.user_id = u.id)))) AND (NOT (EXISTS ( SELECT 1
           FROM team_invitations i
          WHERE ((i.created_by = u.id) OR (i.accepted_by = u.id))))) AND (NOT (EXISTS ( SELECT 1
           FROM application_installations a
          WHERE (a.creator_id = u.id)))));

CREATE TABLE feed_id_reports (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    report jsonb CONSTRAINT google_offer_reports_report_not_null NOT NULL
);

CREATE TABLE feed_id_rules (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    base text CONSTRAINT google_offer_rules_base_not_null NOT NULL,
    prefix text DEFAULT ''::text CONSTRAINT google_offer_rules_prefix_not_null NOT NULL,
    suffix text DEFAULT ''::text CONSTRAINT google_offer_rules_suffix_not_null NOT NULL,
    meta_key text DEFAULT ''::text CONSTRAINT google_offer_rules_meta_key_not_null NOT NULL,
    inherit boolean DEFAULT false CONSTRAINT google_offer_rules_inherit_not_null NOT NULL,
    plugin text CONSTRAINT google_offer_rules_plugin_not_null NOT NULL,
    evidence text CONSTRAINT google_offer_rules_evidence_not_null NOT NULL,
    revision bigint DEFAULT 1 CONSTRAINT google_offer_rules_revision_not_null NOT NULL,
    applied_at timestamp with time zone DEFAULT now() CONSTRAINT google_offer_rules_applied_at_not_null NOT NULL,
    destination text DEFAULT 'google'::text NOT NULL,
    fallback_prefix text DEFAULT ''::text NOT NULL,
    choice text DEFAULT 'imported'::text NOT NULL,
    merchant_selected boolean DEFAULT false NOT NULL,
    imported_rule jsonb,
    imported_plugin text DEFAULT ''::text NOT NULL,
    CONSTRAINT feed_id_rules_choice_check CHECK ((choice = ANY (ARRAY['inherit'::text, 'known'::text, 'imported'::text]))),
    CONSTRAINT feed_id_rules_destination_check CHECK ((destination = ANY (ARRAY[''::text, 'google'::text, 'meta'::text]))),
    CONSTRAINT feed_id_rules_evidence_check CHECK ((evidence = ANY (ARRAY['plugin'::text, 'google'::text, 'merchant'::text]))),
    CONSTRAINT feed_id_rules_fallback_prefix_check CHECK ((fallback_prefix = ANY (ARRAY[''::text, 'wc_post_id_'::text]))),
    CONSTRAINT feed_id_rules_plugin_check CHECK ((plugin = ANY (ARRAY['google-listings-and-ads'::text, 'woocommerce-product-feeds'::text, 'woo-product-feed-pro'::text, 'webappick-product-feed-for-woocommerce'::text, 'merchant-center'::text, 'facebook-for-woocommerce'::text, 'yith-google-product-feed-for-woocommerce'::text, 'merchant'::text]))),
    CONSTRAINT google_offer_rules_base_check CHECK ((base = ANY (ARRAY['id'::text, 'sku'::text, 'sku_or_id'::text, 'sku_and_id'::text, 'meta'::text]))),
    CONSTRAINT google_offer_rules_check CHECK (((base = 'meta'::text) = (meta_key ~ '^[A-Za-z0-9_-]{1,64}$'::text))),
    CONSTRAINT google_offer_rules_check1 CHECK (((base = 'meta'::text) OR (NOT inherit))),
    CONSTRAINT google_offer_rules_prefix_check CHECK ((prefix ~ '^[A-Za-z0-9_.:/-]{0,32}$'::text)),
    CONSTRAINT google_offer_rules_revision_check CHECK ((revision > 0)),
    CONSTRAINT google_offer_rules_suffix_check CHECK ((suffix ~ '^[A-Za-z0-9_.:/-]{0,32}$'::text))
);

CREATE TABLE font_faces (
    family_id uuid NOT NULL,
    style text NOT NULL,
    weight integer NOT NULL,
    subset text NOT NULL,
    unicode_range text DEFAULT ''::text NOT NULL,
    sha256 bytea NOT NULL,
    size integer NOT NULL,
    format text NOT NULL,
    CONSTRAINT font_faces_format_check CHECK ((format = ANY (ARRAY['woff2'::text, 'woff'::text]))),
    CONSTRAINT font_faces_sha256_check CHECK ((octet_length(sha256) = 32)),
    CONSTRAINT font_faces_size_check CHECK ((size > 0)),
    CONSTRAINT font_faces_style_check CHECK ((style = ANY (ARRAY['normal'::text, 'italic'::text]))),
    CONSTRAINT font_faces_subset_check CHECK ((subset ~ '^[a-z0-9-]{1,40}$'::text)),
    CONSTRAINT font_faces_unicode_range_check CHECK ((char_length(unicode_range) <= 4000)),
    CONSTRAINT font_faces_weight_check CHECK ((((weight >= 100) AND (weight <= 900)) AND ((weight % 100) = 0)))
);

CREATE TABLE font_families (
    id uuid NOT NULL,
    scope text NOT NULL CHECK (scope IN ('store', 'platform')),
    handle text NOT NULL,
    name text NOT NULL,
    category text NOT NULL,
    fallback text NOT NULL,
    license text NOT NULL,
    source text NOT NULL,
    status text DEFAULT 'active'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT font_families_category_check CHECK ((category = ANY (ARRAY['sans_serif'::text, 'serif'::text, 'display'::text, 'handwriting'::text, 'monospace'::text]))),
    CONSTRAINT font_families_check CHECK (((scope = 'platform') = (handle !~ '^custom_'::text))),
    CONSTRAINT font_families_fallback_check CHECK (((char_length(fallback) >= 1) AND (char_length(fallback) <= 200))),
    CONSTRAINT font_families_handle_check CHECK ((handle ~ '^[a-z0-9][a-z0-9_]{0,62}$'::text)),
    CONSTRAINT font_families_license_check CHECK (((char_length(license) >= 1) AND (char_length(license) <= 40))),
    CONSTRAINT font_families_name_check CHECK (((char_length(name) >= 1) AND (char_length(name) <= 100))),
    CONSTRAINT font_families_source_check CHECK (((char_length(source) >= 1) AND (char_length(source) <= 200))),
    CONSTRAINT font_families_status_check CHECK ((status = ANY (ARRAY['active'::text, 'retired'::text])))
);

CREATE TABLE google_tag_containers (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    container_id text NOT NULL,
    CONSTRAINT google_tag_containers_container_id_check CHECK (((container_id = ''::text) OR (container_id ~ '^GTM-[A-Z0-9]{4,20}$'::text)))
);

CREATE TABLE inplace_origins (
    host text NOT NULL,
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    source_url text NOT NULL,
    origin_ip text NOT NULL,
    media_base text NOT NULL,
    renewal text NOT NULL,
    original_dns text NOT NULL,
    connection_updated_at timestamp with time zone NOT NULL,
    state text DEFAULT 'prepared'::text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT inplace_origins_renewal_check CHECK ((renewal = ANY (ARRAY['dns'::text, 'http'::text]))),
    CONSTRAINT inplace_origins_state_check CHECK ((state = ANY (ARRAY['prepared'::text, 'armed'::text, 'live'::text, 'rollback'::text, 'restored'::text])))
);

CREATE TABLE integration_limits (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    quota_window timestamp with time zone NOT NULL,
    quota_used integer NOT NULL,
    CONSTRAINT integration_limits_quota_used_check CHECK ((quota_used >= 0))
);

CREATE TABLE integration_requests (
    id uuid NOT NULL,
    token_id uuid NOT NULL,
    operation text NOT NULL,
    started_at timestamp with time zone NOT NULL,
    lease_until timestamp with time zone NOT NULL,
    finished_at timestamp with time zone,
    status integer DEFAULT 0 NOT NULL,
    CONSTRAINT integration_requests_operation_check CHECK (((length(operation) >= 1) AND (length(operation) <= 100))),
    CONSTRAINT integration_requests_status_check CHECK (((status = 0) OR ((status >= 100) AND (status <= 599))))
);

CREATE TABLE integration_tokens (
    id uuid NOT NULL,
    user_id uuid NOT NULL,
    name text NOT NULL,
    scopes text[] NOT NULL,
    token_hash bytea NOT NULL,
    created_at timestamp with time zone NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    revoked_at timestamp with time zone,
    last_used_at timestamp with time zone,
    quota_window timestamp with time zone NOT NULL,
    quota_used integer DEFAULT 0 NOT NULL,
    deleted_at timestamp with time zone,
    revision bigint DEFAULT 1 NOT NULL,
    CONSTRAINT integration_tokens_deleted_inactive CHECK (((deleted_at IS NULL) OR (revoked_at IS NOT NULL) OR (expires_at <= deleted_at))),
    CONSTRAINT integration_tokens_name_check CHECK (((length(name) >= 1) AND (length(name) <= 80))),
    CONSTRAINT integration_tokens_quota_used_check CHECK ((quota_used >= 0)),
    CONSTRAINT integration_tokens_revision_check CHECK ((revision > 0)),
    CONSTRAINT integration_tokens_scopes_check CHECK (cardinality(scopes) BETWEEN 1 AND 24 AND scopes <@ ARRAY['products.read'::text, 'products.write'::text, 'inventory.read'::text, 'inventory.write'::text, 'collections.read'::text, 'collections.write'::text, 'discounts.read'::text, 'discounts.write'::text, 'markets.read'::text, 'orders.read'::text, 'orders.write'::text, 'shipments.write'::text, 'recoveries.read'::text, 'recoveries.write'::text, 'reviews.read'::text, 'reviews.write'::text, 'reviews.settings'::text, 'forms.read'::text, 'subscriptions.read'::text, 'customers.read'::text, 'customers.write'::text]),
    CONSTRAINT integration_tokens_token_hash_check CHECK ((octet_length(token_hash) = 32))
);

CREATE TABLE merchant_media_uploads (
    id uuid NOT NULL,
    request_id uuid NOT NULL,
    content_type text NOT NULL,
    body_bytes bigint NOT NULL,
    source_sha256 bytea NOT NULL,
    state text DEFAULT 'reserved'::text NOT NULL,
    reserved_at timestamp with time zone NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    publication_id uuid DEFAULT gen_random_uuid() NOT NULL,
    validation_deadline timestamp with time zone DEFAULT '1970-01-01 01:00:00+01'::timestamp with time zone NOT NULL,
    validation_due_at timestamp with time zone DEFAULT '1970-01-01 01:00:00+01'::timestamp with time zone NOT NULL,
    validation_lease uuid,
    validation_leased_until timestamp with time zone DEFAULT '1970-01-01 01:00:00+01'::timestamp with time zone NOT NULL,
    validation_attempts integer DEFAULT 0 NOT NULL,
    staging_cleaned boolean DEFAULT false NOT NULL,
    public_key text DEFAULT ''::text NOT NULL,
    CONSTRAINT merchant_media_uploads_body_bytes_check CHECK (((body_bytes >= 1) AND (body_bytes <=
CASE
    WHEN (content_type ~~ 'video/%'::text) THEN 104857600
    ELSE 20971520
END))),
    CONSTRAINT merchant_media_uploads_check CHECK (((expires_at > reserved_at) AND (expires_at <= (reserved_at + '00:05:00'::interval)))),
    CONSTRAINT merchant_media_uploads_check1 CHECK (((state <> 'ready'::text) OR (public_key <> ''::text))),
    CONSTRAINT merchant_media_uploads_content_type_check CHECK ((content_type = ANY (ARRAY['image/jpeg'::text, 'image/png'::text, 'image/webp'::text, 'image/gif'::text, 'image/avif'::text, 'application/pdf'::text, 'video/mp4'::text, 'video/webm'::text]))),
    CONSTRAINT merchant_media_uploads_source_sha256_check CHECK ((octet_length(source_sha256) = 32)),
    CONSTRAINT merchant_media_uploads_state_check CHECK ((state = ANY (ARRAY['reserved'::text, 'queued'::text, 'publishing'::text, 'ready'::text, 'rejected'::text, 'expired'::text, 'canceled'::text]))),
    CONSTRAINT merchant_media_uploads_validation_attempts_check CHECK ((validation_attempts >= 0))
);

CREATE TABLE merchant_media_usage (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    allocated_bytes bigint DEFAULT 0 NOT NULL,
    CONSTRAINT merchant_media_usage_allocated_bytes_check CHECK ((allocated_bytes >= 0))
);

CREATE TABLE meta_conversion_deliveries (
    order_id bigint NOT NULL,
    event_id uuid DEFAULT gen_random_uuid() NOT NULL,
    event_time timestamp with time zone NOT NULL,
    state text DEFAULT 'pending'::text NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT meta_conversion_deliveries_order_id_check CHECK ((order_id > 0)),
    CONSTRAINT meta_conversion_deliveries_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'held'::text, 'sent'::text, 'failed'::text, 'skipped'::text])))
);

CREATE TABLE meta_conversion_settings (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    pixel_id text NOT NULL,
    sealed_token bytea NOT NULL,
    revision uuid DEFAULT gen_random_uuid() NOT NULL,
    enabled boolean NOT NULL,
    test_event_code text DEFAULT ''::text NOT NULL,
    state text NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    funnel_events text[],
    CONSTRAINT meta_conversion_settings_funnel_events_check CHECK ((funnel_events <@ ARRAY['PageView'::text, 'ViewContent'::text, 'AddToCart'::text, 'InitiateCheckout'::text])),
    CONSTRAINT meta_conversion_settings_pixel_id_check CHECK ((pixel_id ~ '^[1-9][0-9]{0,24}$'::text)),
    CONSTRAINT meta_conversion_settings_state_check CHECK ((state = ANY (ARRAY['active'::text, 'unverified'::text, 'needs_token'::text])))
);

CREATE TABLE meta_funnel_daily (
    day date NOT NULL,
    sent bigint DEFAULT 0 NOT NULL
);

CREATE TABLE meta_funnel_events (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    event_id text NOT NULL,
    visitor text NOT NULL,
    priority integer NOT NULL,
    payload jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone DEFAULT (now() + '24:00:00'::interval) NOT NULL,
    due_at timestamp with time zone DEFAULT now() NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    lease uuid,
    CONSTRAINT meta_funnel_events_payload_check CHECK ((octet_length((payload)::text) <= 16384)),
    CONSTRAINT meta_funnel_events_priority_check CHECK (((priority >= 1) AND (priority <= 4)))
);

CREATE VIEW meta_funnel_intake AS
 SELECT COALESCE(funnel_events, ARRAY['PageView'::text, 'ViewContent'::text, 'AddToCart'::text, 'InitiateCheckout'::text]) AS events
   FROM meta_conversion_settings
  WHERE (enabled AND (state <> 'needs_token'::text));

CREATE TABLE meta_funnel_receipts (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    event_id text NOT NULL,
    seen_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE migrator_runs (
    module text NOT NULL,
    source_plugin text NOT NULL,
    source_id uuid NOT NULL,
    id uuid NOT NULL,
    state text NOT NULL,
    revision bigint DEFAULT 1 NOT NULL,
    cursor jsonb DEFAULT '{}'::jsonb NOT NULL,
    error_class text DEFAULT ''::text NOT NULL,
    started_at timestamp with time zone DEFAULT now() NOT NULL,
    public_key text,
    sealed_key bytea,
    source_url text DEFAULT ''::text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT migrator_runs_pairing_check CHECK ((((sealed_key IS NOT NULL) = (state = ANY (ARRAY['pairing'::text, 'connected'::text]))) AND ((source_url <> ''::text) = (state = 'connected'::text)))),
    CONSTRAINT migrator_runs_state_check CHECK (module = 'session' AND state IN ('pairing', 'connected', 'expired'))
);

CREATE TABLE notification_deliveries (
    event_id uuid NOT NULL,
    template text NOT NULL,
    state text DEFAULT 'pending'::text NOT NULL,
    provider text DEFAULT ''::text NOT NULL,
    provider_id text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    test boolean DEFAULT false NOT NULL,
    recipient text DEFAULT ''::text NOT NULL,
    order_number text DEFAULT ''::text NOT NULL,
    last_failed_at timestamp with time zone,
    accepted_at timestamp with time zone,
    failure_reason text DEFAULT ''::text NOT NULL,
    order_id bigint DEFAULT 0 NOT NULL,
    CONSTRAINT notification_deliveries_order_id_check CHECK ((order_id >= 0)),
    CONSTRAINT notification_deliveries_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'sending'::text, 'accepted'::text, 'failed'::text, 'unknown'::text, 'skipped'::text])))
);

CREATE TABLE notification_settings (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    revision bigint DEFAULT 1 NOT NULL,
    sealed_config bytea NOT NULL,
    verified_revision bigint DEFAULT 0 NOT NULL
);

CREATE TABLE notification_template_texts (
    key text NOT NULL,
    language text NOT NULL,
    subject text NOT NULL,
    html text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT notification_template_texts_language_check CHECK ((language ~ '^[a-z]{2,3}$'::text))
);

CREATE TABLE notification_templates (
    key text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    subject text NOT NULL,
    html text NOT NULL,
    revision bigint DEFAULT 1 NOT NULL
);

CREATE TABLE oneclick_unsubscribes (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    kind text NOT NULL,
    token_hash bytea NOT NULL,
    sealed bytea NOT NULL,
    state text DEFAULT 'pending'::text NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    bridge_attempts integer DEFAULT 0 NOT NULL,
    first_attempt_at timestamp with time zone,
    last_status integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp with time zone DEFAULT now() NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    finished_at timestamp with time zone,
    CONSTRAINT oneclick_unsubscribes_attempts_check CHECK ((attempts >= 0)),
    CONSTRAINT oneclick_unsubscribes_check CHECK (((bridge_attempts >= 0) AND (bridge_attempts <= attempts))),
    CONSTRAINT oneclick_unsubscribes_finished CHECK (((state = ANY (ARRAY['done'::text, 'refused'::text])) = (finished_at IS NOT NULL))),
    CONSTRAINT oneclick_unsubscribes_kind_check CHECK ((kind = 'reviews'::text)),
    CONSTRAINT oneclick_unsubscribes_last_status_check CHECK (((last_status >= 0) AND (last_status <= 599))),
    CONSTRAINT oneclick_unsubscribes_reached CHECK (((bridge_attempts = 0) = (first_attempt_at IS NULL))),
    CONSTRAINT oneclick_unsubscribes_sealed_check CHECK ((octet_length(sealed) <= 1024)),
    CONSTRAINT oneclick_unsubscribes_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'failed'::text, 'done'::text, 'refused'::text]))),
    CONSTRAINT oneclick_unsubscribes_token_hash_check CHECK ((octet_length(token_hash) = 32))
);

CREATE TABLE ops_audit_events (
    id bigint NOT NULL,
    staff_id uuid,
    staff_email text NOT NULL,
    action text NOT NULL,
    target_type text NOT NULL,
    target_id text NOT NULL,
    scope text NOT NULL CHECK (scope IN ('store', 'platform')),
    reason text DEFAULT ''::text NOT NULL,
    changes jsonb DEFAULT '{}'::jsonb NOT NULL,
    outcome text NOT NULL,
    error text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT ops_audit_events_action_check CHECK ((action ~ '^[a-z_]+\.[a-z_]+$'::text)),
    CONSTRAINT ops_audit_events_outcome_check CHECK ((outcome = ANY (ARRAY['succeeded'::text, 'failed'::text])))
);

ALTER TABLE ops_audit_events ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME ops_audit_events_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE ops_settings (
    key text NOT NULL,
    value jsonb DEFAULT '{}'::jsonb NOT NULL,
    secret bytea,
    updated_by uuid,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT ops_settings_key_check CHECK ((key = ANY (ARRAY['cloudflare'::text, 'cloudflare_access'::text, 'billing'::text, 'email'::text, 'public_assets_r2'::text, 'order_pack_settings'::text, 'billing_catalog_sync'::text, 'checkout_health'::text, 'checkout_health_recipients'::text, 'speed_comparison'::text, 'stripe_relay_codes'::text]))),
    CONSTRAINT ops_settings_value_check CHECK ((jsonb_typeof(value) = 'object'::text))
);

CREATE TABLE ops_staff (
    id uuid NOT NULL,
    email text NOT NULL,
    name text NOT NULL,
    password_hash text NOT NULL,
    role text NOT NULL,
    totp_secret bytea,
    totp_pending bytea,
    totp_enrolled_at timestamp with time zone,
    last_totp_step bigint DEFAULT 0 NOT NULL,
    failed_sign_ins integer DEFAULT 0 NOT NULL,
    locked_until timestamp with time zone,
    disabled_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT ops_staff_check CHECK (((totp_secret IS NULL) = (totp_enrolled_at IS NULL))),
    CONSTRAINT ops_staff_email_check CHECK (((email = lower(email)) AND ((char_length(email) >= 3) AND (char_length(email) <= 254)))),
    CONSTRAINT ops_staff_name_check CHECK (((char_length(name) >= 1) AND (char_length(name) <= 100))),
    CONSTRAINT ops_staff_role_check CHECK ((role = ANY (ARRAY['operator'::text, 'viewer'::text])))
);

CREATE TABLE preview_sessions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    theme_id uuid NOT NULL,
    token_hash bytea NOT NULL,
    kind text NOT NULL,
    "overlay" jsonb DEFAULT '{}'::jsonb NOT NULL,
    sequence bigint DEFAULT 0 NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    revision_id uuid,
    custom_data_grant text DEFAULT ''::text NOT NULL,
    overlay_object_id uuid,
    overlay_object_sequence bigint,
    CONSTRAINT preview_custom_data_grant_size CHECK ((octet_length(custom_data_grant) <= 4096)),
    CONSTRAINT preview_overlay_reference CHECK ((((overlay_object_id IS NULL) AND (overlay_object_sequence IS NULL)) OR ((overlay_object_id IS NOT NULL) AND (overlay_object_sequence IS NOT NULL) AND (overlay_object_sequence = sequence) AND (kind = 'editor'::text)))),
    CONSTRAINT preview_sessions_kind_check CHECK ((kind = ANY (ARRAY['editor'::text, 'link'::text, 'revision'::text]))),
    CONSTRAINT preview_sessions_revision_mode CHECK ((((kind = 'editor'::text) AND (revision_id IS NULL)) OR ((kind = ANY (ARRAY['link'::text, 'revision'::text])) AND (revision_id IS NOT NULL)))),
    CONSTRAINT preview_sessions_sequence_check CHECK ((sequence >= 0)),
    CONSTRAINT preview_sessions_token_hash_check CHECK ((octet_length(token_hash) = 32))
);

CREATE TABLE product_feed_links (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    destination text NOT NULL,
    market_id text NOT NULL,
    language text NOT NULL,
    token_hash bytea NOT NULL,
    sealed_token bytea NOT NULL,
    object_id uuid,
    file_hash text DEFAULT ''::text NOT NULL,
    file_size bigint DEFAULT 0 NOT NULL,
    source_site text DEFAULT ''::text NOT NULL,
    items integer,
    generated_at timestamp with time zone,
    validated_at timestamp with time zone,
    error_code text DEFAULT ''::text NOT NULL,
    last_fetched_at timestamp with time zone,
    fetched_by text,
    published_key uuid,
    published_source_id uuid,
    CONSTRAINT product_feed_links_destination_check CHECK ((destination = ANY (ARRAY['google'::text, 'meta'::text]))),
    CONSTRAINT product_feed_links_token_hash_check CHECK ((octet_length(token_hash) = 32))
);

CREATE TABLE product_feed_reclaims (
    object_id uuid NOT NULL,
    file_hash text NOT NULL,
    ticket uuid DEFAULT gen_random_uuid() NOT NULL,
    attempted_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL
);

CREATE SEQUENCE regional_config_revision_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

CREATE TABLE regional_assignments (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    desired_node_id uuid,
    active_node_id uuid,
    revision bigint DEFAULT nextval('regional_config_revision_seq'::regclass) NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    strict_revision bigint DEFAULT 0 NOT NULL
);

CREATE TABLE regional_nodes (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name text NOT NULL,
    region text NOT NULL,
    origin text NOT NULL,
    token_hash bytea NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    last_seen_at timestamp with time zone,
    build text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT regional_nodes_name_check CHECK (((length(name) >= 1) AND (length(name) <= 100))),
    CONSTRAINT regional_nodes_origin_check CHECK ((origin ~ '^https://'::text)),
    CONSTRAINT regional_nodes_region_check CHECK (((length(region) >= 1) AND (length(region) <= 64))),
    CONSTRAINT regional_nodes_token_hash_check CHECK ((octet_length(token_hash) = 32))
);

CREATE TABLE review_deliveries (
    operation_id text NOT NULL,
    state text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    order_id bigint DEFAULT 0 NOT NULL,
    customer text DEFAULT '' NOT NULL,
    CONSTRAINT review_deliveries_operation_id_check CHECK ((length(operation_id) = 64)),
    CONSTRAINT review_deliveries_state_check CHECK ((state = ANY (ARRAY['retry'::text, 'accepted'::text, 'failed'::text, 'unknown'::text, 'acknowledged'::text, 'suppressed'::text])))
);

CREATE TABLE review_settings (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    admin_key bytea NOT NULL,
    storefront_key bytea NOT NULL,
    enabled boolean DEFAULT false NOT NULL,
    delay_days integer DEFAULT 7 NOT NULL,
    enabled_at timestamp with time zone DEFAULT now() NOT NULL,
    scan_page integer DEFAULT 1 NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    reminder_days integer DEFAULT 0 NOT NULL,
    CONSTRAINT review_settings_delay_days_check CHECK (((delay_days >= 1) AND (delay_days <= 90))),
    CONSTRAINT review_settings_reminder_days_check CHECK (((reminder_days >= 0) AND (reminder_days <= 30))),
    CONSTRAINT review_settings_scan_page_check CHECK ((scan_page >= 1))
);

CREATE TABLE runtime_manifest_files (
    manifest_hash text NOT NULL,
    sha256 bytea NOT NULL,
    object_id uuid,
    CONSTRAINT runtime_manifest_files_sha256_check CHECK ((octet_length(sha256) = 32))
);

CREATE TABLE runtime_manifests (
    hash text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    retired_at timestamp with time zone,
    file_indexed boolean DEFAULT false NOT NULL,
    shared_objects boolean DEFAULT false NOT NULL,
    CONSTRAINT runtime_manifests_hash_check CHECK ((hash ~ '^[0-9a-f]{64}$'::text))
);

CREATE TABLE sealing_key_directory (
    service text NOT NULL,
    public_keys bytea NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT sealing_key_directory_public_keys_check CHECK ((((octet_length(public_keys) >= 32) AND (octet_length(public_keys) <= 256)) AND ((octet_length(public_keys) % 32) = 0))),
    CONSTRAINT sealing_key_directory_service_check CHECK ((service = 'jobs'::text))
);

CREATE TABLE session_buffer (
    bucket_start timestamp with time zone NOT NULL,
    channel text NOT NULL,
    source text NOT NULL,
    landing text NOT NULL,
    device text NOT NULL,
    country text NOT NULL,
    sessions bigint DEFAULT 0 NOT NULL,
    cart_sessions bigint DEFAULT 0 NOT NULL,
    checkout_sessions bigint DEFAULT 0 NOT NULL,
    batch_id uuid,
    claimed_at timestamp with time zone,
    deliver_to_pg boolean DEFAULT false NOT NULL,
    CONSTRAINT session_buffer_bucket_start_check CHECK (((((date_part('minute'::text, bucket_start))::integer % 15) = 0) AND (date_part('second'::text, bucket_start) = (0)::double precision))),
    CONSTRAINT session_buffer_cart_sessions_check CHECK ((cart_sessions >= 0)),
    CONSTRAINT session_buffer_channel_check CHECK ((channel = ANY (ARRAY['direct'::text, 'organic_search'::text, 'social'::text, 'email'::text, 'paid'::text, 'referral'::text, 'paid_search'::text, 'paid_social'::text, 'paid_other'::text, 'organic_social'::text]))),
    CONSTRAINT session_buffer_check CHECK (((batch_id IS NULL) = (claimed_at IS NULL))),
    CONSTRAINT session_buffer_checkout_sessions_check CHECK ((checkout_sessions >= 0)),
    CONSTRAINT session_buffer_country_check CHECK ((country ~ '^([A-Z]{2})?$'::text)),
    CONSTRAINT session_buffer_device_check CHECK ((device = ANY (ARRAY['desktop'::text, 'mobile'::text, 'tablet'::text]))),
    CONSTRAINT session_buffer_landing_check CHECK ((length(landing) <= 200)),
    CONSTRAINT session_buffer_pg_claimed CHECK (((NOT deliver_to_pg) OR (batch_id IS NOT NULL))),
    CONSTRAINT session_buffer_sessions_check CHECK ((sessions >= 0)),
    CONSTRAINT session_buffer_source_check CHECK ((length(source) <= 255))
);

CREATE TABLE session_drops (
    day date NOT NULL,
    sessions bigint NOT NULL,
    CONSTRAINT session_drops_sessions_check CHECK ((sessions >= 0))
);

CREATE TABLE sessions (
    token_hash bytea NOT NULL,
    user_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    CONSTRAINT sessions_token_hash_check CHECK ((octet_length(token_hash) = 32))
);

CREATE TABLE shipping_options (
    id bigint NOT NULL,
    market_id text NOT NULL,
    "position" integer NOT NULL,
    enabled boolean NOT NULL,
    title text NOT NULL,
    free_over text DEFAULT ''::text NOT NULL,
    rates jsonb NOT NULL,
    delivery text DEFAULT 'address'::text NOT NULL,
    carriers text[] DEFAULT '{}'::text[] NOT NULL,
    CONSTRAINT shipping_options_carriers_by_delivery CHECK (((delivery = 'pickup_point'::text) = (cardinality(carriers) > 0))),
    CONSTRAINT shipping_options_carriers_check CHECK ((cardinality(carriers) <= 10)),
    CONSTRAINT shipping_options_delivery_check CHECK ((delivery = ANY (ARRAY['address'::text, 'pickup_point'::text])))
);

ALTER TABLE shipping_options ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME shipping_options_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE site_verification_tags (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name text NOT NULL,
    content text NOT NULL,
    CONSTRAINT site_verification_tags_content_check CHECK ((((octet_length(content) >= 1) AND (octet_length(content) <= 256)) AND (content ~ '^[A-Za-z0-9_./:+-]+={0,2}$'::text) AND (content !~* '^(javascript|data|vbscript):'::text))),
    CONSTRAINT site_verification_tags_name_check CHECK ((name = ANY (ARRAY['google-site-verification'::text, 'facebook-domain-verification'::text, 'p:domain_verify'::text, 'msvalidate.01'::text])))
);

CREATE TABLE starter_release_files (
    digest bytea NOT NULL,
    path text NOT NULL,
    sha256 bytea NOT NULL,
    size integer NOT NULL,
    CONSTRAINT starter_release_files_path_check CHECK (((char_length(path) >= 1) AND (char_length(path) <= 200))),
    CONSTRAINT starter_release_files_sha256_check CHECK ((octet_length(sha256) = 32)),
    CONSTRAINT starter_release_files_size_check CHECK ((size >= 0))
);

CREATE TABLE starter_releases (
    digest bytea NOT NULL,
    version text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT starter_releases_digest_check CHECK ((octet_length(digest) = 32)),
    CONSTRAINT starter_releases_version_check CHECK (((char_length(version) >= 1) AND (char_length(version) <= 50)))
);

CREATE TABLE store_blocked_product_counts (
    scan_day date NOT NULL,
    scanned_at timestamp with time zone NOT NULL,
    counts jsonb NOT NULL,
    CONSTRAINT store_blocked_product_counts_counts_check CHECK ((jsonb_typeof(counts) = 'object'::text))
);

CREATE TABLE store_gateways (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    scanned_at timestamp with time zone NOT NULL,
    gateways jsonb DEFAULT '[]'::jsonb NOT NULL,
    CONSTRAINT store_gateways_gateways_check CHECK ((jsonb_typeof(gateways) = 'array'::text))
);

CREATE TABLE store_job_status (
    job text NOT NULL,
    last_run_at timestamp with time zone NOT NULL,
    last_ok_at timestamp with time zone,
    consecutive_failures integer DEFAULT 0 NOT NULL,
    last_error text,
    last_slow boolean DEFAULT false NOT NULL,
    reconcile_pending boolean,
    activity_at timestamp with time zone,
    sweep_started_at timestamp with time zone,
    CONSTRAINT store_job_status_consecutive_failures_check CHECK ((consecutive_failures >= 0)),
    CONSTRAINT store_job_status_job_check CHECK ((job ~ '^[a-z_]+$'::text))
);

CREATE TABLE store_markets (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    version bigint DEFAULT 1 NOT NULL,
    markets jsonb NOT NULL,
    fx jsonb DEFAULT '{}'::jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE store_payment_connections (
    provider text NOT NULL,
    live boolean NOT NULL,
    generation bigint DEFAULT 0 NOT NULL,
    status text NOT NULL,
    provider_account_id text,
    charges_enabled boolean DEFAULT false NOT NULL,
    bound_at timestamp with time zone,
    state_hash bytea,
    session_hash bytea,
    initiated_by uuid,
    state_expires_at timestamp with time zone,
    updated_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT store_payment_connections_check CHECK ((((status = ANY (ARRAY['connected'::text, 'disconnecting'::text, 'disconnect_review'::text])) = ((provider_account_id IS NOT NULL) AND (bound_at IS NOT NULL))) AND ((NOT charges_enabled) OR (status = 'connected'::text)) AND ((provider_account_id IS NULL) OR (generation > 0)) AND ((status = ANY (ARRAY['pending_oauth'::text, 'exchanging'::text])) = ((state_hash IS NOT NULL) AND (session_hash IS NOT NULL) AND (initiated_by IS NOT NULL) AND (state_expires_at IS NOT NULL))))),
    CONSTRAINT store_payment_connections_generation_check CHECK ((generation >= 0)),
    CONSTRAINT store_payment_connections_provider_check CHECK ((provider ~ '^[a-z][a-z0-9_]{0,31}$'::text)),
    CONSTRAINT store_payment_connections_session_hash_check CHECK ((octet_length(session_hash) = 32)),
    CONSTRAINT store_payment_connections_state_hash_check CHECK ((octet_length(state_hash) = 32)),
    CONSTRAINT store_payment_connections_status_check CHECK ((status = ANY (ARRAY['disconnected'::text, 'pending_oauth'::text, 'exchanging'::text, 'connected'::text, 'retry_required'::text, 'disconnecting'::text, 'disconnect_review'::text, 'revoked'::text])))
);

CREATE TABLE store_runtime (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    revision bigint DEFAULT 0 NOT NULL,
    delivered_revision bigint DEFAULT 0 NOT NULL,
    changed_at timestamp with time zone DEFAULT now() NOT NULL,
    due_at timestamp with time zone DEFAULT now() NOT NULL,
    failures integer DEFAULT 0 NOT NULL,
    last_intent text DEFAULT ''::text NOT NULL,
    directory jsonb,
    directory_revision bigint DEFAULT 0 NOT NULL
);

CREATE TABLE store_scan_findings (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    scan_started_at timestamp with time zone NOT NULL,
    scanned_at timestamp with time zone NOT NULL,
    findings jsonb NOT NULL,
    CONSTRAINT store_scan_findings_findings_check CHECK ((jsonb_typeof(findings) = 'object'::text))
);

CREATE TABLE storefront_challenge_nonces (
    nonce uuid NOT NULL,
    expires_at timestamp with time zone NOT NULL
);

CREATE SEQUENCE team_role_revision
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

CREATE TABLE team_roles (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    permissions text[] DEFAULT '{}'::text[] NOT NULL,
    revision bigint DEFAULT nextval('team_role_revision'::regclass) NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT team_roles_description_check CHECK ((char_length(description) <= 200)),
    CONSTRAINT team_roles_name_check CHECK ((((char_length(name) >= 1) AND (char_length(name) <= 60)) AND (name = btrim(name)))),
    CONSTRAINT team_roles_revision_check CHECK ((revision > 0))
);

CREATE TABLE theme_blobs (
    sha256 bytea NOT NULL,
    body bytea NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT theme_blobs_sha256_check CHECK ((octet_length(sha256) = 32))
);

CREATE TABLE theme_catalog_release_files (
    entry_id uuid NOT NULL,
    release_id uuid NOT NULL,
    path text NOT NULL,
    sha256 bytea NOT NULL,
    size integer NOT NULL,
    CONSTRAINT theme_catalog_release_files_sha256_check CHECK ((octet_length(sha256) = 32)),
    CONSTRAINT theme_catalog_release_files_size_check CHECK ((size >= 0))
);

CREATE TABLE theme_files (
    theme_id uuid NOT NULL,
    path text NOT NULL,
    sha256 bytea NOT NULL,
    size integer NOT NULL,
    CONSTRAINT theme_files_path_check CHECK (((char_length(path) >= 1) AND (char_length(path) <= 200))),
    CONSTRAINT theme_files_sha256_check CHECK ((octet_length(sha256) = 32)),
    CONSTRAINT theme_files_size_check CHECK ((size >= 0))
);

CREATE TABLE theme_revision_files (
    revision_id uuid NOT NULL,
    path text NOT NULL,
    sha256 bytea NOT NULL,
    size integer NOT NULL,
    CONSTRAINT theme_revision_files_sha256_check CHECK ((octet_length(sha256) = 32)),
    CONSTRAINT theme_revision_files_size_check CHECK ((size >= 0))
);

CREATE TABLE theme_upload_files (
    operation_id uuid NOT NULL,
    path text NOT NULL,
    kind text NOT NULL,
    sha256 bytea NOT NULL,
    size integer NOT NULL,
    ready boolean NOT NULL,
    staged boolean DEFAULT false NOT NULL,
    CONSTRAINT theme_upload_files_kind_check CHECK ((kind = ANY (ARRAY['document'::text, 'asset'::text, 'development'::text]))),
    CONSTRAINT theme_upload_files_sha256_check CHECK ((octet_length(sha256) = 32)),
    CONSTRAINT theme_upload_files_size_check CHECK ((size >= 0))
);

CREATE TABLE theme_uploads (
    id uuid NOT NULL,
    source_theme_id uuid,
    target_theme_id uuid,
    base_revision_id uuid,
    target_base_version bigint,
    digest bytea NOT NULL,
    request_hash bytea NOT NULL,
    state text DEFAULT 'prepared'::text NOT NULL,
    revision_id uuid,
    committed_version bigint,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone DEFAULT (now() + '24:00:00'::interval) NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    unpublished_name text,
    proposed_theme_id uuid,
    CONSTRAINT theme_upload_target_shape CHECK ((((unpublished_name IS NULL) AND (proposed_theme_id IS NULL) AND (source_theme_id IS NOT NULL) AND (target_theme_id IS NOT NULL) AND (base_revision_id IS NOT NULL) AND (target_base_version IS NOT NULL)) OR ((unpublished_name IS NOT NULL) AND (proposed_theme_id IS NOT NULL) AND (source_theme_id IS NULL) AND (base_revision_id IS NULL) AND (target_base_version IS NULL) AND (((state = 'committed'::text) AND (target_theme_id IS NOT NULL) AND (target_theme_id = proposed_theme_id)) OR ((state <> 'committed'::text) AND (target_theme_id IS NULL)))))),
    CONSTRAINT theme_uploads_check CHECK (((state = 'committed'::text) = ((revision_id IS NOT NULL) AND (committed_version IS NOT NULL)))),
    CONSTRAINT theme_uploads_digest_check CHECK ((octet_length(digest) = 32)),
    CONSTRAINT theme_uploads_request_hash_check CHECK ((octet_length(request_hash) = 32)),
    CONSTRAINT theme_uploads_state_check CHECK ((state = ANY (ARRAY['prepared'::text, 'transferring'::text, 'committed'::text, 'aborted'::text, 'expired'::text, 'conflict'::text]))),
    CONSTRAINT theme_uploads_target_base_version_check CHECK ((target_base_version > 0)),
    CONSTRAINT theme_uploads_unpublished_name_check CHECK (((char_length(unpublished_name) >= 1) AND (char_length(unpublished_name) <= 100)))
);

CREATE VIEW theme_body_references AS
 SELECT theme_files.sha256
   FROM theme_files
UNION ALL
 SELECT theme_revision_files.sha256
   FROM theme_revision_files
UNION ALL
 SELECT starter_release_files.sha256
   FROM starter_release_files
UNION ALL
 SELECT f.sha256
   FROM (theme_upload_files f
     JOIN theme_uploads u ON (((u.id = f.operation_id))))
  WHERE (f.ready AND (u.state = ANY (ARRAY['prepared'::text, 'transferring'::text])) AND (u.expires_at > now()))
UNION ALL
 SELECT font_faces.sha256
   FROM font_faces
UNION ALL
 SELECT theme_catalog_release_files.sha256
   FROM theme_catalog_release_files;

CREATE TABLE theme_catalog_entries (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    handle text NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    image_url text DEFAULT ''::text NOT NULL,
    demo_url text DEFAULT ''::text NOT NULL,
    listed boolean DEFAULT false NOT NULL,
    generation bigint DEFAULT 1 NOT NULL,
    current_release_id uuid,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT theme_catalog_entries_check CHECK (((NOT listed) OR (current_release_id IS NOT NULL))),
    CONSTRAINT theme_catalog_entries_description_check CHECK ((char_length(description) <= 2000)),
    CONSTRAINT theme_catalog_entries_generation_check CHECK ((generation > 0)),
    CONSTRAINT theme_catalog_entries_handle_check CHECK ((handle ~ '^[a-z][a-z0-9-]{1,39}$'::text)),
    CONSTRAINT theme_catalog_entries_name_check CHECK (((char_length(name) >= 1) AND (char_length(name) <= 100)))
);

CREATE TABLE theme_catalog_releases (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    entry_id uuid NOT NULL,
    sequence bigint NOT NULL,
    version text NOT NULL,
    notes text DEFAULT ''::text NOT NULL,
    manifest_digest bytea NOT NULL,
    package_object_id uuid NOT NULL,
    request_hash bytea NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT theme_catalog_releases_manifest_digest_check CHECK ((octet_length(manifest_digest) = 32)),
    CONSTRAINT theme_catalog_releases_notes_check CHECK ((char_length(notes) <= 4000)),
    CONSTRAINT theme_catalog_releases_request_hash_check CHECK ((octet_length(request_hash) = 32)),
    CONSTRAINT theme_catalog_releases_sequence_check CHECK ((sequence > 0)),
    CONSTRAINT theme_catalog_releases_version_check CHECK (((char_length(version) >= 1) AND (char_length(version) <= 64)))
);

CREATE TABLE theme_content_objects (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    kind text NOT NULL,
    sha256 bytea NOT NULL,
    size bigint NOT NULL,
    protected_until timestamp with time zone NOT NULL,
    verified boolean DEFAULT false NOT NULL,
    candidate_at timestamp with time zone,
    retiring boolean DEFAULT false NOT NULL,
    CONSTRAINT theme_content_objects_kind_check CHECK ((kind = ANY (ARRAY['objects'::text, 'packages'::text, 'snapshots'::text]))),
    CONSTRAINT theme_content_objects_sha256_check CHECK ((octet_length(sha256) = 32)),
    CONSTRAINT theme_content_objects_size_check CHECK (((size >= 0) AND (size <= 67108864)))
);

CREATE TABLE theme_creation_receipts (
    operation_id uuid NOT NULL,
    request_hash bytea NOT NULL,
    theme_id uuid NOT NULL,
    revision_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT theme_creation_receipts_request_hash_check CHECK ((octet_length(request_hash) = 32))
);

CREATE TABLE theme_exit_provenance (
    kind text NOT NULL,
    subject_id uuid NOT NULL,
    theme_id uuid GENERATED ALWAYS AS (
CASE
    WHEN (kind = 'library'::text) THEN subject_id
    ELSE NULL::uuid
END) STORED,
    revision_id uuid GENERATED ALWAYS AS (
CASE
    WHEN (kind = 'revisions'::text) THEN subject_id
    ELSE NULL::uuid
END) STORED,
    starter_digest bytea,
    starter_version text,
    catalog_entry_id uuid,
    catalog_release_id uuid,
    CONSTRAINT theme_exit_provenance_check CHECK (((starter_digest IS NULL) = (starter_version IS NULL))),
    CONSTRAINT theme_exit_provenance_check1 CHECK (((octet_length(starter_digest) = 32) AND ((char_length(starter_version) >= 1) AND (char_length(starter_version) <= 50)))),
    CONSTRAINT theme_exit_provenance_check2 CHECK (((catalog_entry_id IS NULL) = (catalog_release_id IS NULL))),
    CONSTRAINT theme_exit_provenance_check3 CHECK (((starter_digest IS NOT NULL) OR (catalog_release_id IS NOT NULL))),
    CONSTRAINT theme_exit_provenance_kind_check CHECK ((kind = ANY (ARRAY['library'::text, 'revisions'::text])))
);

CREATE TABLE theme_gc_candidates (
    sha256 bytea NOT NULL,
    first_unreferenced_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT theme_gc_candidates_sha256_check CHECK ((octet_length(sha256) = 32))
);

CREATE TABLE theme_origins (
    theme_id uuid NOT NULL,
    source_theme_id uuid NOT NULL,
    source_revision_id uuid NOT NULL
);

CREATE TABLE theme_publication_pins (
    slot text NOT NULL,
    revision_id uuid NOT NULL,
    CONSTRAINT theme_publication_pins_slot_check CHECK ((slot = ANY (ARRAY['current'::text, 'previous'::text])))
);

CREATE TABLE theme_publications (
    id uuid NOT NULL,
    theme_id uuid NOT NULL,
    revision_id uuid NOT NULL,
    previous_revision_id uuid,
    theme_version bigint NOT NULL,
    request_hash bytea NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT theme_publications_request_hash_check CHECK ((octet_length(request_hash) = 32))
);

CREATE TABLE theme_revisions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    theme_id uuid NOT NULL,
    theme_version bigint NOT NULL,
    predecessor_id uuid,
    actor_id uuid,
    source text NOT NULL,
    protocol_version integer DEFAULT 1 NOT NULL,
    digest bytea NOT NULL,
    starter_release bytea,
    starter_version text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    created_xid xid8 DEFAULT pg_current_xact_id() NOT NULL,
    catalog_entry_id uuid,
    catalog_release_id uuid,
    CONSTRAINT theme_revisions_digest_check CHECK ((octet_length(digest) = 32)),
    CONSTRAINT theme_revisions_protocol_version_check CHECK ((protocol_version = 1)),
    CONSTRAINT theme_revisions_source_check CHECK ((source = ANY (ARRAY['baseline'::text, 'install'::text, 'save'::text, 'copy'::text, 'update'::text, 'restore'::text, 'cli'::text, 'generate'::text, 'translation'::text, 'import'::text]))),
    CONSTRAINT theme_revisions_theme_version_check CHECK ((theme_version > 0))
);

CREATE TABLE theme_schedules (
    id uuid NOT NULL,
    theme_id uuid NOT NULL,
    revision_id uuid NOT NULL,
    theme_version bigint NOT NULL,
    request jsonb NOT NULL,
    request_hash bytea NOT NULL,
    requires_custom_data boolean NOT NULL,
    run_at timestamp with time zone NOT NULL,
    state text DEFAULT 'pending'::text NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT theme_schedules_request_hash_check CHECK ((octet_length(request_hash) = 32)),
    CONSTRAINT theme_schedules_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'committed'::text, 'cancelled'::text, 'failed'::text]))),
    CONSTRAINT theme_schedules_theme_version_check CHECK ((theme_version > 0))
);

CREATE TABLE theme_snapshots (
    theme_id uuid NOT NULL,
    object_id uuid,
    content_type text DEFAULT ''::text NOT NULL,
    captured_version bigint DEFAULT 0 NOT NULL,
    state text DEFAULT 'pending'::text NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp with time zone DEFAULT now() NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    captured_at timestamp with time zone,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT theme_snapshots_attempts_check CHECK ((attempts >= 0)),
    CONSTRAINT theme_snapshots_captured_version_check CHECK ((captured_version >= 0)),
    CONSTRAINT theme_snapshots_content_type_check CHECK ((content_type = ANY (ARRAY[''::text, 'image/jpeg'::text, 'image/png'::text]))),
    CONSTRAINT theme_snapshots_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'capturing'::text, 'ready'::text, 'failed'::text])))
);

CREATE TABLE theme_storage_control (
    singleton boolean DEFAULT true NOT NULL,
    phase text NOT NULL,
    epoch bigint DEFAULT 1 NOT NULL,
    CONSTRAINT theme_storage_control_epoch_check CHECK ((epoch > 0)),
    CONSTRAINT theme_storage_control_phase_check CHECK ((phase = ANY (ARRAY['legacy'::text, 'frozen_legacy'::text, 'primary'::text, 'frozen_primary'::text]))),
    CONSTRAINT theme_storage_control_singleton_check CHECK (singleton)
);

CREATE TABLE theme_write_limits (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    budget_day date DEFAULT ((now() AT TIME ZONE 'UTC'::text))::date NOT NULL,
    objects_used integer DEFAULT 0 NOT NULL,
    bytes_used bigint DEFAULT 0 NOT NULL,
    ticket uuid,
    queued_at timestamp with time zone,
    active boolean DEFAULT false NOT NULL,
    expires_at timestamp with time zone,
    CONSTRAINT theme_write_limits_bytes_used_check CHECK ((bytes_used >= 0)),
    CONSTRAINT theme_write_limits_check CHECK ((((ticket IS NULL) AND (queued_at IS NULL) AND (expires_at IS NULL) AND (NOT active)) OR ((ticket IS NOT NULL) AND (queued_at IS NOT NULL) AND (expires_at IS NOT NULL)))),
    CONSTRAINT theme_write_limits_objects_used_check CHECK ((objects_used >= 0))
);

CREATE TABLE themes (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name text NOT NULL,
    role text NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    starter_release bytea,
    starter_version text,
    catalog_entry_id uuid,
    catalog_release_id uuid,
    CONSTRAINT themes_name_check CHECK (((char_length(name) >= 1) AND (char_length(name) <= 100))),
    CONSTRAINT themes_role_check CHECK ((role = ANY (ARRAY['main'::text, 'unpublished'::text]))),
    CONSTRAINT themes_starter_lineage CHECK (((starter_release IS NULL) = (starter_version IS NULL))),
    CONSTRAINT themes_version_check CHECK ((version > 0))
);

CREATE TABLE tracking_import_reports (
    singleton boolean DEFAULT true NOT NULL CHECK (singleton),
    report jsonb NOT NULL
);

SET LOCAL search_path TO commerce, public;

ALTER TABLE ONLY analytics_session_buckets
    ADD CONSTRAINT analytics_session_buckets_pkey PRIMARY KEY (bucket_start, channel);

ALTER TABLE ONLY catalog_prices
    ADD CONSTRAINT catalog_prices_pkey PRIMARY KEY (catalog_id, concrete_id);

ALTER TABLE ONLY catalog_settings
    ADD CONSTRAINT catalog_settings_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY checkout_attempts
    ADD CONSTRAINT checkout_attempts_pkey PRIMARY KEY (checkout_id, quote_revision, attempt_id);

ALTER TABLE ONLY checkout_cart_commits
    ADD CONSTRAINT checkout_cart_commits_pkey PRIMARY KEY (source_id, checkout_id);

ALTER TABLE ONLY checkout_cart_commits
    ADD CONSTRAINT checkout_cart_commits_store_id_source_id_session_hash_key UNIQUE (source_id, session_hash);

ALTER TABLE ONLY checkout_commands
    ADD CONSTRAINT checkout_commands_pkey PRIMARY KEY (checkout_id, quote_revision, attempt_id, command_id);

ALTER TABLE ONLY checkout_commands
    ADD CONSTRAINT checkout_commands_store_id_command_id_key UNIQUE (command_id);

ALTER TABLE ONLY collection_products
    ADD CONSTRAINT collection_products_pkey PRIMARY KEY (collection_id, product_id);

ALTER TABLE ONLY collection_publications
    ADD CONSTRAINT collection_publications_pkey PRIMARY KEY (term_id);

ALTER TABLE ONLY collections
    ADD CONSTRAINT collections_pkey PRIMARY KEY (id);

ALTER TABLE ONLY collections
    ADD CONSTRAINT collections_store_id_slug_key UNIQUE (slug);

ALTER TABLE ONLY content_entries
    ADD CONSTRAINT content_entries_pkey PRIMARY KEY (id);

ALTER TABLE ONLY conversion_receipts
    ADD CONSTRAINT conversion_receipts_pkey PRIMARY KEY (source_id, category_id);

ALTER TABLE ONLY conversion_receipts
    ADD CONSTRAINT conversion_receipts_store_id_source_id_collection_id_key UNIQUE (source_id, collection_id);

ALTER TABLE ONLY conversion_receipts
    ADD CONSTRAINT conversion_receipts_store_id_source_id_original_path_key UNIQUE (source_id, original_path);

ALTER TABLE ONLY custom_data_commands
    ADD CONSTRAINT custom_data_commands_pkey PRIMARY KEY (operation, idempotency_key);

ALTER TABLE ONLY custom_field_definitions
    ADD CONSTRAINT custom_field_definitions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY custom_field_definitions
    ADD CONSTRAINT custom_field_definitions_store_id_definition_id_id_key UNIQUE (definition_id, id);

ALTER TABLE ONLY custom_field_definitions
    ADD CONSTRAINT custom_field_definitions_store_id_definition_id_key_key UNIQUE (definition_id, key);

ALTER TABLE ONLY custom_reference_edges
    ADD CONSTRAINT custom_reference_edges_pkey PRIMARY KEY (entry_id, field_id, "position");

ALTER TABLE ONLY custom_reference_edges
    ADD CONSTRAINT custom_reference_edges_store_id_entry_id_field_id_target_id_key UNIQUE (entry_id, field_id, target_id);

ALTER TABLE ONLY custom_reference_targets
    ADD CONSTRAINT custom_reference_targets_pkey PRIMARY KEY (field_id, target_definition_id);

ALTER TABLE ONLY custom_text_index
    ADD CONSTRAINT custom_text_index_pkey PRIMARY KEY (entry_id, field_id);

ALTER TABLE ONLY customer_addresses
    ADD CONSTRAINT customer_addresses_pkey PRIMARY KEY (id);

ALTER TABLE ONLY customer_addresses
    ADD CONSTRAINT customer_addresses_store_id_customer_id_id_key UNIQUE (customer_id, id);

ALTER TABLE ONLY customers
    ADD CONSTRAINT customers_pkey PRIMARY KEY (id);

ALTER TABLE ONLY exit_archive_objects
    ADD CONSTRAINT exit_archive_objects_pkey PRIMARY KEY (generation, name);

ALTER TABLE ONLY exit_archives
    ADD CONSTRAINT exit_archives_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY extension_usage
    ADD CONSTRAINT extension_usage_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY inventory_operation_receipts
    ADD CONSTRAINT inventory_operation_receipts_pkey PRIMARY KEY (request_id);

ALTER TABLE ONLY media_files
    ADD CONSTRAINT media_files_pkey PRIMARY KEY (id);

ALTER TABLE ONLY media_files
    ADD CONSTRAINT media_files_store_id_idempotency_key_key UNIQUE (idempotency_key);

ALTER TABLE ONLY menus
    ADD CONSTRAINT menus_pkey PRIMARY KEY (id);

ALTER TABLE ONLY menus
    ADD CONSTRAINT menus_store_id_handle_key UNIQUE (handle);

ALTER TABLE ONLY metaobject_definitions
    ADD CONSTRAINT metaobject_definitions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY metaobject_definitions
    ADD CONSTRAINT metaobject_definitions_store_id_type_key UNIQUE (type);

ALTER TABLE ONLY metaobject_entries
    ADD CONSTRAINT metaobject_entries_pkey PRIMARY KEY (id);

ALTER TABLE ONLY metaobject_entries
    ADD CONSTRAINT metaobject_entries_store_id_definition_id_handle_key UNIQUE (definition_id, handle);

ALTER TABLE ONLY metaobject_entries
    ADD CONSTRAINT metaobject_entries_store_id_definition_id_id_key UNIQUE (definition_id, id);

ALTER TABLE ONLY native_field_definitions
    ADD CONSTRAINT native_field_definitions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY native_field_definitions
    ADD CONSTRAINT native_field_definitions_store_id_owner_type_namespace_key_key UNIQUE (owner_type, namespace, key);

ALTER TABLE ONLY native_metafield_documents
    ADD CONSTRAINT native_metafield_documents_pkey PRIMARY KEY (id);

ALTER TABLE ONLY native_metafield_documents
    ADD CONSTRAINT native_metafield_documents_store_id_source_id_owner_type_ow_key UNIQUE (source_id, owner_type, owner_id);

ALTER TABLE ONLY order_discounts
    ADD CONSTRAINT order_discounts_pkey PRIMARY KEY (id);

ALTER TABLE ONLY order_fulfillment_plans
    ADD CONSTRAINT order_fulfillment_plans_pkey PRIMARY KEY (order_id, "position");

ALTER TABLE ONLY order_fulfillments
    ADD CONSTRAINT order_fulfillments_pkey PRIMARY KEY (id);

ALTER TABLE ONLY order_lines
    ADD CONSTRAINT order_lines_pkey PRIMARY KEY (id);

ALTER TABLE ONLY order_notes
    ADD CONSTRAINT order_notes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY order_operation_receipts
    ADD CONSTRAINT order_operation_receipts_pkey PRIMARY KEY (intent_key);

ALTER TABLE ONLY order_refunds
    ADD CONSTRAINT order_refunds_pkey PRIMARY KEY (id);

ALTER TABLE ONLY order_return_lines
    ADD CONSTRAINT order_return_lines_pkey PRIMARY KEY (return_id, line_id);

ALTER TABLE ONLY order_returns
    ADD CONSTRAINT order_returns_pkey PRIMARY KEY (id);

ALTER TABLE ONLY order_shipping_lines
    ADD CONSTRAINT order_shipping_lines_pkey PRIMARY KEY (id);

ALTER TABLE ONLY orders
    ADD CONSTRAINT orders_pkey PRIMARY KEY (id);

ALTER TABLE ONLY orders
    ADD CONSTRAINT orders_store_id_number_key UNIQUE (number);

ALTER TABLE ONLY orders
    ADD CONSTRAINT orders_store_id_order_key_key UNIQUE (order_key);

ALTER TABLE ONLY payment_captures
    ADD CONSTRAINT payment_captures_pkey PRIMARY KEY (id);

ALTER TABLE ONLY payment_captures
    ADD CONSTRAINT payment_captures_provider_mode_merchant_payment_reference_key UNIQUE (provider, mode, merchant, payment_reference);

ALTER TABLE ONLY payment_captures
    ADD CONSTRAINT payment_captures_store_id_checkout_id_quote_revision_attemp_key UNIQUE (checkout_id, quote_revision, attempt_id);

ALTER TABLE ONLY payment_grants
    ADD CONSTRAINT payment_grants_pkey PRIMARY KEY (provider, mode, generation);

ALTER TABLE ONLY payment_outbox
    ADD CONSTRAINT payment_outbox_pkey PRIMARY KEY (event_id);

ALTER TABLE ONLY payment_outbox_receipts
    ADD CONSTRAINT payment_outbox_receipts_pkey PRIMARY KEY (event_id, consumer);

ALTER TABLE ONLY payment_outbox
    ADD CONSTRAINT payment_outbox_store_id_topic_business_key_key UNIQUE (topic, business_key);

ALTER TABLE ONLY payment_refunds
    ADD CONSTRAINT payment_refunds_pkey PRIMARY KEY (command_id);

ALTER TABLE ONLY payment_refunds
    ADD CONSTRAINT payment_refunds_store_id_receipt_id_refund_reference_key UNIQUE (receipt_id, refund_reference);

ALTER TABLE ONLY price_intervals
    ADD CONSTRAINT price_intervals_pkey PRIMARY KEY (concrete_id, market, currency, scale, starts_at);

ALTER TABLE ONLY privacy_erasures
    ADD CONSTRAINT privacy_erasures_pkey PRIMARY KEY (id);

ALTER TABLE ONLY product_brand_links
    ADD CONSTRAINT product_brand_links_pkey PRIMARY KEY (product_id, brand_id);

ALTER TABLE ONLY product_brands
    ADD CONSTRAINT product_brands_pkey PRIMARY KEY (id);

ALTER TABLE ONLY product_brands
    ADD CONSTRAINT product_brands_store_id_slug_key UNIQUE (slug);

ALTER TABLE ONLY product_feed_id_claims
    ADD CONSTRAINT product_feed_id_claims_pkey PRIMARY KEY (source_id, rule_key, claim_kind, owner_id);

ALTER TABLE ONLY product_feed_id_claims
    ADD CONSTRAINT product_feed_id_claims_store_id_source_id_rule_key_claim_ki_key UNIQUE (source_id, rule_key, claim_kind, offer_id);

ALTER TABLE ONLY product_options
    ADD CONSTRAINT product_options_pkey PRIMARY KEY (id);

ALTER TABLE ONLY product_tag_links
    ADD CONSTRAINT product_tag_links_pkey PRIMARY KEY (product_id, tag_id);

ALTER TABLE ONLY product_tags
    ADD CONSTRAINT product_tags_pkey PRIMARY KEY (id);

ALTER TABLE ONLY product_tags
    ADD CONSTRAINT product_tags_store_id_slug_key UNIQUE (slug);

ALTER TABLE ONLY product_variants
    ADD CONSTRAINT product_variants_pkey PRIMARY KEY (id);

ALTER TABLE ONLY products
    ADD CONSTRAINT products_pkey PRIMARY KEY (id);

ALTER TABLE ONLY products
    ADD CONSTRAINT products_store_id_slug_key UNIQUE (slug);

ALTER TABLE ONLY recovery_generations
    ADD CONSTRAINT recovery_generations_pkey PRIMARY KEY (source_id, id);

ALTER TABLE ONLY recovery_sessions
    ADD CONSTRAINT recovery_sessions_pkey PRIMARY KEY (source_id, session_hash);

ALTER TABLE ONLY review_media_uploads
    ADD CONSTRAINT review_media_uploads_pkey PRIMARY KEY (id);

ALTER TABLE ONLY review_media_uploads
    ADD CONSTRAINT review_media_uploads_store_id_media_id_key UNIQUE (media_id);

ALTER TABLE ONLY review_media_uploads
    ADD CONSTRAINT review_media_uploads_store_id_request_id_key UNIQUE (request_id);

ALTER TABLE ONLY review_moderation_receipts
    ADD CONSTRAINT review_moderation_receipts_pkey PRIMARY KEY (source_id, review_id, operation_key);

ALTER TABLE ONLY review_records
    ADD CONSTRAINT review_records_pkey PRIMARY KEY (source_id, id);

ALTER TABLE ONLY review_records
    ADD CONSTRAINT review_records_store_id_source_id_import_key_key UNIQUE (source_id, import_key);


ALTER TABLE ONLY review_records
    ADD CONSTRAINT review_records_store_id_source_id_product_id_id_key UNIQUE (source_id, product_id, id);

ALTER TABLE ONLY review_records
    ADD CONSTRAINT review_records_store_id_source_id_product_id_purchase_bindi_key UNIQUE (source_id, product_id, purchase_binding);

ALTER TABLE ONLY stock_balances
    ADD CONSTRAINT stock_balances_pkey PRIMARY KEY (owner_id, location_id);

ALTER TABLE ONLY stock_commands
    ADD CONSTRAINT stock_commands_pkey PRIMARY KEY (command_id);

ALTER TABLE ONLY stock_document_lines
    ADD CONSTRAINT stock_document_lines_pkey PRIMARY KEY (document_id, owner_id);

ALTER TABLE ONLY stock_documents
    ADD CONSTRAINT stock_documents_pkey PRIMARY KEY (id);

ALTER TABLE ONLY stock_holds
    ADD CONSTRAINT stock_holds_pkey PRIMARY KEY (id);

ALTER TABLE ONLY stock_locations
    ADD CONSTRAINT stock_locations_pkey PRIMARY KEY (location_id);

ALTER TABLE ONLY stock_movements
    ADD CONSTRAINT stock_movements_pkey PRIMARY KEY (id);

ALTER TABLE ONLY stock_owners
    ADD CONSTRAINT stock_owners_pkey PRIMARY KEY (owner_id);

ALTER TABLE ONLY store_settings
    ADD CONSTRAINT store_settings_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY store_settings
    ADD CONSTRAINT store_settings_id_key UNIQUE (id);

ALTER TABLE ONLY storefront_redirect_receipts
    ADD CONSTRAINT storefront_redirect_receipts_pkey PRIMARY KEY (source_id, key);

ALTER TABLE ONLY storefront_redirect_versions
    ADD CONSTRAINT storefront_redirect_versions_pkey PRIMARY KEY (source_id);

ALTER TABLE ONLY storefront_redirects
    ADD CONSTRAINT storefront_redirects_pkey PRIMARY KEY (source_id, id);

ALTER TABLE ONLY storefront_redirects
    ADD CONSTRAINT storefront_redirects_store_id_source_id_source_path_key UNIQUE (source_id, source_path);

ALTER TABLE ONLY tax_rates
    ADD CONSTRAINT tax_rates_pkey PRIMARY KEY (id);

ALTER TABLE ONLY translation_fields
    ADD CONSTRAINT translation_fields_pkey PRIMARY KEY (source_id, object_type, object_id, market_id, locale, field);

ALTER TABLE ONLY translation_search_texts
    ADD CONSTRAINT translation_search_texts_pkey PRIMARY KEY (source_id, product_id, market_id, locale);

SET LOCAL search_path TO public, commerce;

ALTER TABLE ONLY account_codes
    ADD CONSTRAINT account_codes_pkey PRIMARY KEY (user_id, purpose);

ALTER TABLE ONLY account_mail_limits
    ADD CONSTRAINT account_mail_limits_pkey PRIMARY KEY (user_id, purpose);

ALTER TABLE ONLY app_event_deliveries
    ADD CONSTRAINT app_event_deliveries_event_id_application_id_key UNIQUE (event_id, application_id);

ALTER TABLE ONLY app_event_deliveries
    ADD CONSTRAINT app_event_deliveries_pkey PRIMARY KEY (id);

ALTER TABLE app_event_deliveries
    ADD CONSTRAINT app_event_deliveries_topic_check CHECK ((topic = ANY (ARRAY['form.submitted'::text, 'app.test'::text, 'catalog.sync_required'::text, 'product.changed'::text, 'product.deleted'::text, 'inventory.changed'::text, 'collection.changed'::text, 'collection.deleted'::text, 'discount.changed'::text, 'discount.deleted'::text, 'checkout.abandoned'::text, 'order.created'::text, 'order.paid'::text, 'order.fulfilled'::text, 'order.cancelled'::text, 'order.refunded'::text, 'subscription.changed'::text, 'product.viewed'::text, 'cart.added'::text]))) NOT VALID;

ALTER TABLE ONLY application_installations
    ADD CONSTRAINT application_installations_pkey PRIMARY KEY (id);

ALTER TABLE ONLY application_installations
    ADD CONSTRAINT application_installations_store_id_id_key UNIQUE (id);

ALTER TABLE ONLY audit_events
    ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);

ALTER TABLE ONLY billing_entitlement_observations
    ADD CONSTRAINT billing_entitlement_observations_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY billing_lifecycle
    ADD CONSTRAINT billing_lifecycle_pkey PRIMARY KEY (singleton);


ALTER TABLE ONLY checkout_health_counts
    ADD CONSTRAINT checkout_health_counts_pkey PRIMARY KEY (bucket, stage, outcome);

ALTER TABLE ONLY consent_daily
    ADD CONSTRAINT consent_daily_pkey PRIMARY KEY (day, market);

ALTER TABLE ONLY consent_minute_budget
    ADD CONSTRAINT consent_minute_budget_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY custom_domains
    ADD CONSTRAINT custom_domains_pkey PRIMARY KEY (host);

ALTER TABLE ONLY customer_account_bindings
    ADD CONSTRAINT customer_account_bindings_pkey PRIMARY KEY (source_id, customer_id);

ALTER TABLE ONLY customer_account_sessions
    ADD CONSTRAINT customer_account_sessions_pkey PRIMARY KEY (source_id, session_hash);

ALTER TABLE ONLY customer_signin_codes
    ADD CONSTRAINT customer_signin_codes_pkey PRIMARY KEY (source_id, address_hash);

ALTER TABLE ONLY developer_attempts
    ADD CONSTRAINT developer_attempts_pkey PRIMARY KEY (device_hash);

ALTER TABLE ONLY developer_attempts
    ADD CONSTRAINT developer_attempts_user_code_hash_key UNIQUE (user_code_hash);

ALTER TABLE ONLY developer_grants
    ADD CONSTRAINT developer_grants_access_hash_key UNIQUE (access_hash);

ALTER TABLE ONLY developer_grants
    ADD CONSTRAINT developer_grants_pkey PRIMARY KEY (id);

ALTER TABLE ONLY developer_grants
    ADD CONSTRAINT developer_grants_refresh_hash_key UNIQUE (refresh_hash);

ALTER TABLE ONLY developer_refresh_history
    ADD CONSTRAINT developer_refresh_history_pkey PRIMARY KEY (token_hash);

ALTER TABLE ONLY domains
    ADD CONSTRAINT domains_pkey PRIMARY KEY (host);

ALTER TABLE ONLY edge_cache_state
    ADD CONSTRAINT edge_cache_state_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY event_consumptions
    ADD CONSTRAINT event_consumptions_pkey PRIMARY KEY (event_id, consumer);

ALTER TABLE ONLY event_quarantine
    ADD CONSTRAINT event_quarantine_pkey PRIMARY KEY (consumer, event_id);

ALTER TABLE ONLY event_receipts
    ADD CONSTRAINT event_receipts_pkey PRIMARY KEY (event_id);

ALTER TABLE ONLY exit_payment_facts
    ADD CONSTRAINT exit_payment_facts_pkey PRIMARY KEY (section, row_key);

ALTER TABLE ONLY feed_id_rules
    ADD CONSTRAINT feed_id_rules_pkey PRIMARY KEY (destination);

ALTER TABLE ONLY font_faces
    ADD CONSTRAINT font_faces_pkey PRIMARY KEY (family_id, style, weight, subset);

ALTER TABLE ONLY font_families
    ADD CONSTRAINT font_families_pkey PRIMARY KEY (id);

ALTER TABLE ONLY feed_id_reports
    ADD CONSTRAINT google_offer_reports_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY google_tag_containers
    ADD CONSTRAINT google_tag_containers_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY inplace_origins
    ADD CONSTRAINT inplace_origins_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY inplace_origins
    ADD CONSTRAINT inplace_origins_host_key UNIQUE (host);

ALTER TABLE ONLY integration_limits
    ADD CONSTRAINT integration_limits_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY integration_requests
    ADD CONSTRAINT integration_requests_pkey PRIMARY KEY (id);

ALTER TABLE ONLY integration_tokens
    ADD CONSTRAINT integration_tokens_pkey PRIMARY KEY (id);

ALTER TABLE ONLY integration_tokens
    ADD CONSTRAINT integration_tokens_store_id_id_key UNIQUE (id);

ALTER TABLE ONLY integration_tokens
    ADD CONSTRAINT integration_tokens_token_hash_key UNIQUE (token_hash);

ALTER TABLE ONLY memberships
    ADD CONSTRAINT memberships_pkey PRIMARY KEY (user_id);

ALTER TABLE ONLY merchant_media_retention
    ADD CONSTRAINT merchant_media_retention_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY merchant_media_uploads
    ADD CONSTRAINT merchant_media_uploads_pkey PRIMARY KEY (id);

ALTER TABLE ONLY merchant_media_uploads
    ADD CONSTRAINT merchant_media_uploads_store_id_request_id_key UNIQUE (request_id);

ALTER TABLE ONLY merchant_media_usage
    ADD CONSTRAINT merchant_media_usage_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY meta_conversion_deliveries
    ADD CONSTRAINT meta_conversion_deliveries_pkey PRIMARY KEY (order_id);

ALTER TABLE ONLY meta_conversion_settings
    ADD CONSTRAINT meta_conversion_settings_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY meta_funnel_daily
    ADD CONSTRAINT meta_funnel_daily_pkey PRIMARY KEY (day);

ALTER TABLE ONLY meta_funnel_events
    ADD CONSTRAINT meta_funnel_events_pkey PRIMARY KEY (event_id);

ALTER TABLE ONLY meta_funnel_receipts
    ADD CONSTRAINT meta_funnel_receipts_pkey PRIMARY KEY (event_id);

ALTER TABLE ONLY migrator_runs
    ADD CONSTRAINT migrator_runs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY migrator_runs
    ADD CONSTRAINT migrator_runs_store_id_module_key UNIQUE (module);

-- Durable source mappings outlive the disposable pairing and its sealed key.
CREATE TABLE commerce.migrator_receipts (
    run_id uuid REFERENCES public.migrator_runs(id) ON DELETE SET NULL,
    source_kind text NOT NULL CHECK (source_kind <> ''),
    source_id text NOT NULL CHECK (source_id <> ''),
    target_type text NOT NULL CHECK (target_type <> ''),
    target_id bigint NOT NULL CHECK (target_id > 0),
    content_digest bytea NOT NULL CHECK (octet_length(content_digest) = 32),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (source_kind, source_id, target_type)
);

ALTER TABLE ONLY notification_deliveries
    ADD CONSTRAINT notification_deliveries_pkey PRIMARY KEY (event_id);

ALTER TABLE ONLY notification_settings
    ADD CONSTRAINT notification_settings_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY notification_template_texts
    ADD CONSTRAINT notification_template_texts_pkey PRIMARY KEY (key, language);

ALTER TABLE ONLY notification_templates
    ADD CONSTRAINT notification_templates_pkey PRIMARY KEY (key);

ALTER TABLE ONLY oneclick_unsubscribes
    ADD CONSTRAINT oneclick_unsubscribes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY ops_audit_events
    ADD CONSTRAINT ops_audit_events_pkey PRIMARY KEY (id);

ALTER TABLE ONLY ops_settings
    ADD CONSTRAINT ops_settings_pkey PRIMARY KEY (key);

ALTER TABLE ONLY ops_staff
    ADD CONSTRAINT ops_staff_email_key UNIQUE (email);

ALTER TABLE ONLY ops_staff
    ADD CONSTRAINT ops_staff_pkey PRIMARY KEY (id);

ALTER TABLE ONLY preview_sessions
    ADD CONSTRAINT preview_sessions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY preview_sessions
    ADD CONSTRAINT preview_sessions_token_hash_key UNIQUE (token_hash);

ALTER TABLE ONLY product_feed_links
    ADD CONSTRAINT product_feed_links_pkey PRIMARY KEY (id);

ALTER TABLE ONLY product_feed_links
    ADD CONSTRAINT product_feed_links_store_id_destination_market_id_language_key UNIQUE (destination, market_id, language);

ALTER TABLE ONLY product_feed_links
    ADD CONSTRAINT product_feed_links_token_hash_key UNIQUE (token_hash);

ALTER TABLE ONLY product_feed_reclaims
    ADD CONSTRAINT product_feed_reclaims_pkey PRIMARY KEY (object_id, file_hash);

ALTER TABLE ONLY product_feed_reclaims
    ADD CONSTRAINT product_feed_reclaims_ticket_key UNIQUE (ticket);

ALTER TABLE ONLY regional_assignments
    ADD CONSTRAINT regional_assignments_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY regional_nodes
    ADD CONSTRAINT regional_nodes_origin_key UNIQUE (origin);

ALTER TABLE ONLY regional_nodes
    ADD CONSTRAINT regional_nodes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY review_deliveries
    ADD CONSTRAINT review_deliveries_pkey PRIMARY KEY (operation_id);

ALTER TABLE ONLY review_settings
    ADD CONSTRAINT review_settings_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY runtime_manifest_files
    ADD CONSTRAINT runtime_manifest_files_pkey PRIMARY KEY (manifest_hash, sha256);

ALTER TABLE ONLY runtime_manifests
    ADD CONSTRAINT runtime_manifests_pkey PRIMARY KEY (hash);

ALTER TABLE ONLY sealing_key_directory
    ADD CONSTRAINT sealing_key_directory_pkey PRIMARY KEY (service);

ALTER TABLE ONLY session_drops
    ADD CONSTRAINT session_drops_pkey PRIMARY KEY (day);

ALTER TABLE ONLY sessions
    ADD CONSTRAINT sessions_pkey PRIMARY KEY (token_hash);

ALTER TABLE ONLY shipping_options
    ADD CONSTRAINT shipping_options_pkey PRIMARY KEY (id);

ALTER TABLE ONLY site_verification_tags
    ADD CONSTRAINT site_verification_tags_pkey PRIMARY KEY (id);

ALTER TABLE ONLY site_verification_tags
    ADD CONSTRAINT site_verification_tags_store_id_name_content_key UNIQUE (name, content);

ALTER TABLE ONLY starter_release_files
    ADD CONSTRAINT starter_release_files_pkey PRIMARY KEY (digest, path);

ALTER TABLE ONLY starter_releases
    ADD CONSTRAINT starter_releases_digest_version_key UNIQUE (digest, version);

ALTER TABLE ONLY starter_releases
    ADD CONSTRAINT starter_releases_pkey PRIMARY KEY (digest);

ALTER TABLE ONLY store_blocked_product_counts
    ADD CONSTRAINT store_blocked_product_counts_pkey PRIMARY KEY (scan_day);

ALTER TABLE ONLY store_exit
    ADD CONSTRAINT store_exit_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY store_gateways
    ADD CONSTRAINT store_gateways_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY store_job_status
    ADD CONSTRAINT store_job_status_pkey PRIMARY KEY (job);

ALTER TABLE ONLY store_markets
    ADD CONSTRAINT store_markets_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY store_payment_connections
    ADD CONSTRAINT store_payment_connections_pkey PRIMARY KEY (provider, live);

ALTER TABLE ONLY store_runtime
    ADD CONSTRAINT store_runtime_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY store_scan_findings
    ADD CONSTRAINT store_scan_findings_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY storefront_challenge_nonces
    ADD CONSTRAINT storefront_challenge_nonces_pkey PRIMARY KEY (nonce);

ALTER TABLE ONLY stores
    ADD CONSTRAINT stores_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY team_invitations
    ADD CONSTRAINT team_invitations_pkey PRIMARY KEY (id);

ALTER TABLE ONLY team_invitations
    ADD CONSTRAINT team_invitations_token_hash_key UNIQUE (token_hash);

ALTER TABLE ONLY team_members
    ADD CONSTRAINT team_members_pkey PRIMARY KEY (user_id);

ALTER TABLE ONLY team_roles
    ADD CONSTRAINT team_roles_pkey PRIMARY KEY (id);

ALTER TABLE ONLY team_roles
    ADD CONSTRAINT team_roles_store_id_id_key UNIQUE (id);

ALTER TABLE ONLY theme_blobs
    ADD CONSTRAINT theme_blobs_pkey PRIMARY KEY (sha256);

ALTER TABLE ONLY theme_catalog_entries
    ADD CONSTRAINT theme_catalog_entries_handle_key UNIQUE (handle);

ALTER TABLE ONLY theme_catalog_entries
    ADD CONSTRAINT theme_catalog_entries_pkey PRIMARY KEY (id);

ALTER TABLE ONLY theme_catalog_release_files
    ADD CONSTRAINT theme_catalog_release_files_pkey PRIMARY KEY (release_id, path);

ALTER TABLE ONLY theme_catalog_releases
    ADD CONSTRAINT theme_catalog_releases_entry_id_id_key UNIQUE (entry_id, id);

ALTER TABLE ONLY theme_catalog_releases
    ADD CONSTRAINT theme_catalog_releases_entry_id_sequence_key UNIQUE (entry_id, sequence);

ALTER TABLE ONLY theme_catalog_releases
    ADD CONSTRAINT theme_catalog_releases_entry_id_version_key UNIQUE (entry_id, version);

ALTER TABLE ONLY theme_catalog_releases
    ADD CONSTRAINT theme_catalog_releases_pkey PRIMARY KEY (id);

ALTER TABLE ONLY theme_content_objects
    ADD CONSTRAINT theme_content_objects_kind_sha256_key UNIQUE (kind, sha256);

ALTER TABLE ONLY theme_content_objects
    ADD CONSTRAINT theme_content_objects_pkey PRIMARY KEY (id);

ALTER TABLE ONLY theme_creation_receipts
    ADD CONSTRAINT theme_creation_receipts_pkey PRIMARY KEY (operation_id);

ALTER TABLE ONLY theme_exit_provenance
    ADD CONSTRAINT theme_exit_provenance_pkey PRIMARY KEY (kind, subject_id);

ALTER TABLE ONLY theme_files
    ADD CONSTRAINT theme_files_pkey PRIMARY KEY (theme_id, path);

ALTER TABLE ONLY theme_gc_candidates
    ADD CONSTRAINT theme_gc_candidates_pkey PRIMARY KEY (sha256);

ALTER TABLE ONLY theme_origins
    ADD CONSTRAINT theme_origins_pkey PRIMARY KEY (theme_id);

ALTER TABLE ONLY theme_publication_pins
    ADD CONSTRAINT theme_publication_pins_pkey PRIMARY KEY (slot);

ALTER TABLE ONLY theme_publications
    ADD CONSTRAINT theme_publications_pkey PRIMARY KEY (id);

ALTER TABLE ONLY theme_revision_files
    ADD CONSTRAINT theme_revision_files_pkey PRIMARY KEY (revision_id, path);

ALTER TABLE ONLY theme_revisions
    ADD CONSTRAINT theme_revisions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY theme_revisions
    ADD CONSTRAINT theme_revisions_store_id_id_key UNIQUE (id);

ALTER TABLE ONLY theme_revisions
    ADD CONSTRAINT theme_revisions_theme_id_theme_version_key UNIQUE (theme_id, theme_version);

ALTER TABLE ONLY theme_schedules
    ADD CONSTRAINT theme_schedules_pkey PRIMARY KEY (id);

ALTER TABLE ONLY theme_snapshots
    ADD CONSTRAINT theme_snapshots_pkey PRIMARY KEY (theme_id);

ALTER TABLE ONLY theme_storage_control
    ADD CONSTRAINT theme_storage_control_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY theme_upload_files
    ADD CONSTRAINT theme_upload_files_pkey PRIMARY KEY (operation_id, path);

ALTER TABLE ONLY theme_uploads
    ADD CONSTRAINT theme_uploads_pkey PRIMARY KEY (id);

ALTER TABLE ONLY theme_write_limits
    ADD CONSTRAINT theme_write_limits_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY themes
    ADD CONSTRAINT themes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY themes
    ADD CONSTRAINT themes_store_id_id_key UNIQUE (id);

ALTER TABLE ONLY tracking_import_reports
    ADD CONSTRAINT tracking_import_reports_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY users
    ADD CONSTRAINT users_email_key UNIQUE (email);

ALTER TABLE ONLY users
    ADD CONSTRAINT users_pkey PRIMARY KEY (id);


SET LOCAL search_path TO commerce, public;

CREATE INDEX checkout_abandon_due ON checkout_attempts USING btree (abandon_at) WHERE ((abandoned_at IS NULL) AND (funds = 'unpaid'::text));

CREATE INDEX checkout_cart_due ON checkout_cart_commits USING btree (abandon_at);

CREATE INDEX checkout_cart_unannounced ON checkout_cart_commits USING btree (abandon_at) WHERE ((recovery_id IS NOT NULL) AND (announced_change IS DISTINCT FROM change_id));

CREATE INDEX checkout_command_pending ON checkout_commands USING btree (created_at) WHERE (state = ANY (ARRAY['pending'::text, 'claimed'::text, 'uncertain'::text]));

CREATE INDEX checkout_fulfillment_due ON checkout_attempts USING btree (completion_due) WHERE ((native_completed_at IS NULL) AND (eligibility = 'eligible'::text) AND (stock = 'deducted'::text) AND (projection = 'paid'::text));

CREATE UNIQUE INDEX checkout_initial_prepare ON checkout_commands USING btree (checkout_id, quote_revision, attempt_id) WHERE (operation = 'prepare'::text);

CREATE INDEX checkout_location_open ON checkout_attempts USING btree (woo_site) WHERE (location_phase = 'held'::text);

CREATE UNIQUE INDEX checkout_open_purchase ON checkout_attempts USING btree (checkout_id) WHERE ((funds <> ALL (ARRAY['failed'::text, 'cancelled'::text])) OR (stock <> ALL (ARRAY['none'::text, 'released'::text])) OR (projection = 'mismatch'::text));

CREATE UNIQUE INDEX checkout_payment_admission_request ON checkout_commands USING btree (admission_request) WHERE (admission_request IS NOT NULL);

CREATE INDEX checkout_payment_admission_window ON checkout_commands USING btree (admission_mode, admission_at) WHERE (admission_at IS NOT NULL);

CREATE INDEX checkout_payment_outcome_window ON checkout_commands USING btree (admission_mode, admission_result_at) WHERE (admission_result_at IS NOT NULL);

CREATE INDEX checkout_payment_source_cool ON checkout_commands USING btree (admission_mode, source_cool_until) WHERE (source_cool_until IS NOT NULL);

CREATE INDEX checkout_payment_store_attack ON checkout_commands USING btree (admission_mode, store_attack_until) WHERE (store_attack_until IS NOT NULL);

CREATE INDEX checkout_recovery_order_email ON checkout_attempts USING btree (origin_installation, lower(btrim((frozen_quote #>> '{Quote,billing_address,email}'::text[])))) WHERE (woo_order_id IS NOT NULL);

CREATE UNIQUE INDEX checkout_selected_provider ON payment_grants USING btree (provider) WHERE (checkout_selection = 'selected'::text);

CREATE INDEX custom_data_commands_expiry ON custom_data_commands USING btree (expires_at);

CREATE INDEX custom_data_commands_metafield_receipts ON custom_data_commands USING btree (result_id) WHERE (operation = 'metafields.patch'::text);

CREATE UNIQUE INDEX custom_id_unique ON custom_text_index USING btree (field_id, value) WHERE unique_id;

CREATE INDEX custom_reference_inbound ON custom_reference_edges USING btree (target_id, entry_id);

CREATE INDEX custom_text_seek ON custom_text_index USING btree (field_id, value, entry_id);

CREATE INDEX customers_tags_idx ON customers USING gin (tags jsonb_path_ops);

CREATE INDEX exit_archive_objects_gc ON exit_archive_objects USING btree (gc_after);

CREATE INDEX exit_archives_due ON exit_archives USING btree (retry_at) WHERE (state = ANY (ARRAY['requested'::text, 'building'::text]));

CREATE INDEX exit_archives_expiry ON exit_archives USING btree (expires_at) WHERE (state = 'ready'::text);

CREATE INDEX metaobject_entries_public_prefix_idx ON metaobject_entries USING btree (definition_id, handle COLLATE "C", id) WHERE (status = 'active'::text);

CREATE INDEX payment_captures_dispute_sweep ON payment_captures USING btree (dispute_sweep_due_at, id) WHERE (provider = ANY (ARRAY['stripe'::text, 'mollie'::text, 'paypal'::text]));

CREATE INDEX payment_grants_merchant_idx ON payment_grants USING btree (provider, mode, merchant) WHERE (sealed IS NOT NULL);

CREATE INDEX orders_erp_modified ON orders (updated_at DESC, id DESC);

CREATE INDEX orders_checkout ON orders USING btree (checkout_id) WHERE (checkout_id IS NOT NULL);

CREATE INDEX order_operation_receipts_order ON order_operation_receipts USING btree (order_id, action);

CREATE INDEX stock_holds_order ON stock_holds USING btree (order_id);

CREATE UNIQUE INDEX payment_hold_reserved ON payment_outbox USING btree (hold_receipt) WHERE ((hold_version IS NOT NULL) AND (NOT recheck_resolved));

CREATE UNIQUE INDEX payment_outbox_active ON payment_outbox USING btree ((true)) WHERE (state = ANY (ARRAY['queued'::text, 'working'::text]));

CREATE INDEX payment_outbox_due ON payment_outbox USING btree (created_at, event_id) WHERE (state = ANY (ARRAY['ready'::text, 'queued'::text, 'working'::text]));

CREATE INDEX payment_outbox_last_turn ON payment_outbox USING btree (last_turn DESC NULLS LAST);


CREATE UNIQUE INDEX payment_refunds_unresolved ON payment_refunds USING btree (receipt_id) WHERE (state = ANY (ARRAY['pending'::text, 'confirmed'::text]));

CREATE INDEX privacy_erasures_due ON privacy_erasures USING btree (retry_at, id) WHERE (state <> 'completed'::text);

CREATE UNIQUE INDEX privacy_erasures_open ON privacy_erasures USING btree (email, COALESCE(customer_source_id, '00000000-0000-0000-0000-000000000000'::uuid), COALESCE(customer_id, (0)::bigint)) WHERE (state <> 'completed'::text);

CREATE INDEX privacy_erasures_recent ON privacy_erasures USING btree (requested_at DESC, id);

CREATE INDEX recovery_abandon_due ON recovery_generations USING btree (mutated_at) WHERE (state = 'active'::text);

CREATE INDEX recovery_erasure_email ON recovery_generations USING btree (lower(btrim(email)), source_id, id);

CREATE INDEX recovery_lease_due ON recovery_generations USING btree (lease_until) WHERE (state = 'restoring'::text);

CREATE UNIQUE INDEX recovery_open_session ON recovery_generations USING btree (source_id, session_hash) WHERE (state = ANY (ARRAY['active'::text, 'abandoned'::text, 'restoring'::text, 'interrupted'::text]));

CREATE UNIQUE INDEX recovery_public_identity ON recovery_generations USING btree (source_id, recovery_resource_id(id));

CREATE INDEX recovery_retention ON recovery_generations USING btree (expires_at);

CREATE INDEX recovery_session_retention ON recovery_sessions USING btree (mutated_at);

CREATE INDEX review_buyer_draft_due ON review_records USING btree (draft_expires_at, id) WHERE (draft_expires_at IS NOT NULL);

CREATE INDEX review_media_by_root ON review_media_uploads USING btree (source_id, review_id, id);

CREATE INDEX review_media_cleanup ON review_media_uploads USING btree (expires_at, id) WHERE ((NOT staging_cleaned) AND (state = ANY (ARRAY['expired'::text, 'canceled'::text, 'rejected'::text, 'ready'::text])));

CREATE INDEX review_media_due ON review_media_uploads USING btree (expires_at, id) WHERE (state = 'reserved'::text);

CREATE INDEX review_media_output_gc ON review_media_uploads USING btree (gc_after, id) WHERE ((actual_sha256 IS NOT NULL) AND (NOT output_cleaned) AND (state = ANY (ARRAY['expired'::text, 'canceled'::text, 'rejected'::text])));

CREATE INDEX review_media_slots ON review_media_uploads USING btree (source_id, review_id) WHERE (state = ANY (ARRAY['reserved'::text, 'queued'::text, 'validating'::text, 'ready'::text]));

CREATE INDEX review_media_validate_due ON review_media_uploads USING btree (retry_at, id) WHERE (state = ANY (ARRAY['queued'::text, 'validating'::text]));

CREATE INDEX review_records_public_page ON review_records USING btree (source_id, product_id, parent_id, created_at DESC, id DESC) WHERE (status = 'approved'::text);

CREATE UNIQUE INDEX stock_command_in_flight ON stock_commands USING btree (owner_id) WHERE (state = ANY (ARRAY['partial_or_unknown'::text, 'recount'::text]));

CREATE UNIQUE INDEX stock_locations_rank ON stock_locations USING btree (rank) WHERE active;

CREATE INDEX storefront_redirect_receipts_expiry ON storefront_redirect_receipts USING btree (source_id, expires_at);

CREATE INDEX storefront_redirects_incoming ON storefront_redirects USING btree (source_id, split_part(target, '?'::text, 1)) WHERE (kind = 'manual'::text);

CREATE UNIQUE INDEX translation_fields_object_locale_field_key ON translation_fields (object_type, object_id, market_id, locale, field);

CREATE UNIQUE INDEX translation_fields_slug ON translation_fields USING btree (source_id, object_type, value, market_id, locale) WHERE ((field = 'slug'::text) AND (value <> ''::text));

CREATE INDEX translation_search_texts_body_trgm_idx ON translation_search_texts USING gin (body_lower public.gin_trgm_ops);

CREATE INDEX translation_search_texts_lookup_idx ON translation_search_texts USING btree (source_id, market_id, locale, product_id);

CREATE INDEX translation_search_texts_title_trgm_idx ON translation_search_texts USING gin (title_lower public.gin_trgm_ops);

CREATE INDEX translation_search_texts_tsv_idx ON translation_search_texts USING gin (search_tsv);

SET LOCAL search_path TO public, commerce;

CREATE INDEX app_event_deliveries_application ON app_event_deliveries USING btree (application_id, created_at DESC, id DESC) WHERE (application_id IS NOT NULL);

CREATE INDEX app_event_deliveries_due ON app_event_deliveries USING btree (next_attempt_at) WHERE (state = ANY (ARRAY['pending'::text, 'retry'::text, 'sending'::text]));

CREATE INDEX app_event_deliveries_prune_idx ON app_event_deliveries USING btree (finished_at) WHERE (state = ANY (ARRAY['accepted'::text, 'failed'::text, 'cancelled'::text]));

CREATE INDEX app_event_deliveries_queued_application ON app_event_deliveries USING btree (application_id) WHERE ((application_id IS NOT NULL) AND (state = ANY (ARRAY['pending'::text, 'retry'::text, 'sending'::text])));

CREATE INDEX app_event_deliveries_store ON app_event_deliveries USING btree (created_at DESC);

CREATE INDEX application_installations_store ON application_installations USING btree (created_at DESC, id DESC);

CREATE INDEX application_installations_token ON application_installations USING btree (token_id) WHERE (token_id IS NOT NULL);

CREATE INDEX audit_events_created_idx ON audit_events USING btree (created_at);

CREATE INDEX audit_events_resource_id_idx ON audit_events USING btree (resource_type, resource_id, id DESC);

CREATE INDEX audit_events_store_id_idx ON audit_events USING btree (id DESC);

CREATE INDEX audit_events_unminimized_idx ON audit_events USING btree (id) WHERE (NOT minimized);

CREATE INDEX billing_lifecycle_due_idx ON billing_lifecycle USING btree (due_at);



CREATE INDEX checkout_health_counts_bucket ON checkout_health_counts USING btree (bucket);


CREATE INDEX customer_account_sessions_expiry ON customer_account_sessions USING btree (expires_at);

CREATE INDEX customer_signin_codes_expiry ON customer_signin_codes USING btree (issued_at);

CREATE INDEX customer_signin_events_expiry ON customer_signin_events USING btree (attempted_at);

CREATE INDEX customer_signin_events_window ON customer_signin_events USING btree (issued, attempted_at);

CREATE INDEX developer_attempts_expiry ON developer_attempts USING btree (expires_at);

CREATE INDEX developer_grants_expires_idx ON developer_grants USING btree (expires_at);


CREATE INDEX developer_grants_user ON developer_grants USING btree (user_id);

CREATE UNIQUE INDEX domains_one_platform ON domains USING btree ((true)) WHERE (kind = 'platform'::text);

CREATE UNIQUE INDEX domains_one_primary ON domains USING btree ((true)) WHERE is_primary;


CREATE INDEX edge_cache_state_due_idx ON edge_cache_state USING btree (retry_at) WHERE ((generation <> purged_generation) OR (followup_at IS NOT NULL));

CREATE INDEX event_consumptions_consumed_idx ON event_consumptions USING btree (consumed_at);

CREATE INDEX event_quarantine_created_idx ON event_quarantine USING btree (created_at);


CREATE INDEX event_receipts_received_idx ON event_receipts USING btree (received_at);

CREATE INDEX font_faces_sha256_idx ON font_faces USING btree (sha256);

CREATE INDEX font_families_listing ON font_families USING btree (category, name) WHERE (status = 'active'::text);

CREATE UNIQUE INDEX font_families_platform_handle ON font_families USING btree (handle) WHERE (scope = 'platform');

CREATE UNIQUE INDEX font_families_store_handle ON font_families USING btree (handle) WHERE (scope = 'store');

CREATE INDEX integration_requests_active ON integration_requests USING btree (lease_until) WHERE (finished_at IS NULL);

CREATE INDEX integration_requests_store ON integration_requests USING btree (started_at DESC, id);

CREATE INDEX integration_tokens_store ON integration_tokens USING btree (created_at DESC);


CREATE INDEX merchant_media_retention_delivery_idx ON merchant_media_retention USING btree (delivery_due_at) WHERE (delivered_revision < revision);

CREATE INDEX merchant_media_retention_due ON merchant_media_retention USING btree (purge_after) WHERE (state = ANY (ARRAY['grace_retention'::text, 'purging'::text]));

CREATE INDEX merchant_media_uploads_cleanup_idx ON merchant_media_uploads USING btree (expires_at) WHERE (NOT staging_cleaned);

CREATE INDEX merchant_media_uploads_expiring ON merchant_media_uploads USING btree (expires_at) WHERE (state = 'reserved'::text);

CREATE INDEX merchant_media_uploads_validation_due ON merchant_media_uploads USING btree (validation_due_at) WHERE (state = ANY (ARRAY['queued'::text, 'publishing'::text]));

CREATE INDEX meta_conversion_retention ON meta_conversion_deliveries USING btree (updated_at) WHERE (state = 'sent'::text);

CREATE INDEX meta_funnel_due ON meta_funnel_events USING btree (due_at);

CREATE INDEX meta_funnel_expiry ON meta_funnel_events USING btree (expires_at);

CREATE INDEX meta_funnel_pressure ON meta_funnel_events USING btree (priority, created_at);

CREATE INDEX meta_funnel_receipt_age ON meta_funnel_receipts USING btree (seen_at DESC);

CREATE INDEX meta_funnel_receipt_expiry ON meta_funnel_receipts USING btree (seen_at);

CREATE INDEX meta_funnel_withdrawal ON meta_funnel_events USING btree (visitor);

CREATE INDEX notification_deliveries_accepted_time ON notification_deliveries USING btree (template, accepted_at DESC) WHERE ((NOT test) AND (accepted_at IS NOT NULL));

CREATE INDEX notification_deliveries_attention_idx ON notification_deliveries USING btree (created_at DESC, event_id) WHERE ((NOT test) AND (state = ANY (ARRAY['failed'::text, 'unknown'::text])));

CREATE INDEX notification_deliveries_created_idx ON notification_deliveries USING btree (created_at);

CREATE INDEX notification_deliveries_failed_time ON notification_deliveries USING btree (last_failed_at) WHERE ((NOT test) AND (last_failed_at IS NOT NULL));

CREATE INDEX notification_deliveries_recent ON notification_deliveries USING btree (created_at DESC, event_id);

CREATE INDEX oneclick_unsubscribes_created_idx ON oneclick_unsubscribes USING btree (created_at);

CREATE INDEX oneclick_unsubscribes_due_idx ON oneclick_unsubscribes USING btree (next_attempt_at) WHERE (state = ANY (ARRAY['pending'::text, 'failed'::text]));

CREATE UNIQUE INDEX oneclick_unsubscribes_token ON oneclick_unsubscribes USING btree (kind, token_hash);

CREATE INDEX ops_audit_events_store_id_idx ON ops_audit_events USING btree (id DESC) WHERE (scope = 'store');

CREATE INDEX ops_audit_events_time ON ops_audit_events USING btree (created_at DESC, id DESC);

CREATE INDEX preview_overlay_object ON preview_sessions USING btree (overlay_object_id) WHERE (overlay_object_id IS NOT NULL);

CREATE INDEX preview_sessions_expires ON preview_sessions USING btree (expires_at);

CREATE INDEX preview_sessions_revision ON preview_sessions USING btree (revision_id) WHERE (revision_id IS NOT NULL);

CREATE INDEX product_feed_links_object_version ON product_feed_links USING btree (COALESCE(object_id, id), file_hash);

CREATE INDEX product_feed_reclaims_due ON product_feed_reclaims USING btree (attempted_at, ticket);

CREATE INDEX regional_assignments_active ON regional_assignments USING btree (active_node_id);

CREATE INDEX regional_assignments_desired ON regional_assignments USING btree (desired_node_id);

CREATE INDEX review_deliveries_state_updated_idx ON review_deliveries USING btree (state, updated_at);

CREATE INDEX runtime_manifest_file_hash ON runtime_manifest_files USING btree (sha256);

CREATE INDEX runtime_manifest_file_object ON runtime_manifest_files USING btree (object_id) WHERE (object_id IS NOT NULL);

CREATE INDEX runtime_manifest_unindexed ON runtime_manifests USING btree (hash) WHERE (NOT file_indexed);

CREATE INDEX runtime_manifests_created ON runtime_manifests USING btree (created_at);

CREATE INDEX runtime_manifests_retired_idx ON runtime_manifests USING btree (retired_at) WHERE (retired_at IS NOT NULL);

CREATE INDEX session_buffer_batch ON session_buffer USING btree (batch_id) WHERE (batch_id IS NOT NULL);

CREATE INDEX session_buffer_due ON session_buffer USING btree (bucket_start) WHERE (batch_id IS NULL);

CREATE UNIQUE INDEX session_buffer_open ON session_buffer USING btree (bucket_start, channel, source, landing, device, country) WHERE (batch_id IS NULL);

CREATE INDEX session_buffer_store_claimed_idx ON session_buffer USING btree (claimed_at) WHERE (batch_id IS NOT NULL);

CREATE INDEX sessions_expires_idx ON sessions USING btree (expires_at);

CREATE INDEX sessions_user_id ON sessions USING btree (user_id);

CREATE INDEX shipping_options_market_idx ON shipping_options USING btree (market_id, "position");

CREATE INDEX starter_release_files_sha256_idx ON starter_release_files USING btree (sha256);

CREATE INDEX store_exit_pending_idx ON store_exit USING btree (requested_at) WHERE (phase = 'pending'::text);

CREATE UNIQUE INDEX store_payment_connections_active_account ON store_payment_connections USING btree (provider, live, provider_account_id) WHERE (provider_account_id IS NOT NULL);

CREATE UNIQUE INDEX store_payment_connections_oauth_state ON store_payment_connections USING btree (state_hash) WHERE (state_hash IS NOT NULL);

CREATE INDEX store_runtime_pending_idx ON store_runtime USING btree (due_at) WHERE ((delivered_revision < revision) OR (directory_revision < delivered_revision));

CREATE INDEX storefront_challenge_nonces_expiry_idx ON storefront_challenge_nonces USING btree (expires_at);

CREATE UNIQUE INDEX team_invitation_pending ON team_invitations USING btree (email) WHERE ((accepted_at IS NULL) AND (revoked_at IS NULL));

CREATE INDEX team_invitations_role ON team_invitations USING btree (role_id) WHERE (role_id IS NOT NULL);

CREATE INDEX team_members_role ON team_members USING btree (role_id) WHERE (role_id IS NOT NULL);

CREATE INDEX team_members_user ON team_members USING btree (user_id);

CREATE UNIQUE INDEX team_roles_name ON team_roles USING btree (lower(name));

CREATE INDEX theme_catalog_release_file_hash ON theme_catalog_release_files USING btree (sha256);

CREATE INDEX theme_content_objects_gc ON theme_content_objects USING btree (protected_until, id);

CREATE INDEX theme_creation_receipt_age ON theme_creation_receipts USING btree (created_at);

CREATE INDEX theme_exit_provenance_revision ON theme_exit_provenance USING btree (revision_id) WHERE (revision_id IS NOT NULL);

CREATE INDEX theme_exit_provenance_theme ON theme_exit_provenance USING btree (theme_id) WHERE (theme_id IS NOT NULL);

CREATE INDEX theme_files_sha256 ON theme_files USING btree (sha256);

CREATE INDEX theme_gc_candidates_age ON theme_gc_candidates USING btree (first_unreferenced_at);

CREATE INDEX theme_publications_expiry ON theme_publications USING btree (created_at);

CREATE INDEX theme_revision_files_hash ON theme_revision_files USING btree (sha256);

CREATE INDEX theme_revisions_store_theme ON theme_revisions USING btree (theme_id, theme_version DESC);

CREATE INDEX theme_schedule_due ON theme_schedules USING btree (run_at) WHERE (state = 'pending'::text);

CREATE UNIQUE INDEX theme_schedule_pending_store ON theme_schedules USING btree ((true)) WHERE (state = 'pending'::text);

CREATE INDEX theme_snapshots_due ON theme_snapshots USING btree (next_attempt_at, theme_id) WHERE (state = ANY (ARRAY['pending'::text, 'capturing'::text, 'failed'::text]));

CREATE INDEX theme_snapshots_object ON theme_snapshots USING btree (object_id) WHERE (object_id IS NOT NULL);

CREATE INDEX theme_upload_files_hash ON theme_upload_files USING btree (sha256) WHERE ready;

CREATE INDEX theme_uploads_expiry ON theme_uploads USING btree (expires_at);

CREATE INDEX theme_uploads_store_state_idx ON theme_uploads USING btree (state);

CREATE INDEX theme_write_limits_queue ON theme_write_limits USING btree (active, queued_at) WHERE (ticket IS NOT NULL);

CREATE UNIQUE INDEX themes_one_main_per_store ON themes USING btree ((true)) WHERE (role = 'main'::text);

CREATE INDEX themes_store_created ON themes USING btree (created_at);

CREATE INDEX users_unverified_signup_age ON users USING btree (created_at, id) WHERE (email_verified_at IS NULL);


SET LOCAL search_path TO commerce, public;

CREATE TRIGGER cart_recovery_projection AFTER INSERT OR UPDATE OF change_id ON checkout_cart_commits FOR EACH ROW EXECUTE FUNCTION project_cart_recovery();

CREATE TRIGGER checkout_abandon_event AFTER UPDATE OF announced_change ON checkout_cart_commits FOR EACH ROW WHEN ((new.announced_change IS DISTINCT FROM old.announced_change)) EXECUTE FUNCTION announce_cart_recovery();

CREATE TRIGGER checkout_cart_frozen BEFORE UPDATE OF revision ON checkout_cart_commits FOR EACH ROW EXECUTE FUNCTION check_committed_checkout();

CREATE TRIGGER checkout_grant_selection_fence BEFORE UPDATE ON payment_grants FOR EACH ROW EXECUTE FUNCTION fence_checkout_grant_selection();

CREATE TRIGGER announce_native_paid_conversion AFTER UPDATE OF paid_at ON orders FOR EACH ROW
    WHEN (OLD.paid_at IS NULL AND NEW.paid_at IS NOT NULL AND NEW.funds_state='paid' AND NEW.payment_method IS DISTINCT FROM 'merqa_test') EXECUTE FUNCTION announce_native_paid_conversion();

CREATE TRIGGER wake_fulfilled_order AFTER UPDATE OF order_state,completed_at,fulfillment_holds,funds_state ON orders
    FOR EACH ROW WHEN (NEW.order_state='completed' AND NEW.completed_at IS NOT NULL) EXECUTE FUNCTION wake_native_fulfillment();
CREATE TRIGGER wake_eligible_checkout AFTER UPDATE OF eligibility,stock,projection ON checkout_attempts
    FOR EACH ROW WHEN (NEW.eligibility='eligible' AND NEW.native_completed_at IS NULL) EXECUTE FUNCTION wake_native_fulfillment();
CREATE TRIGGER wake_fulfillable_capture AFTER INSERT OR UPDATE OF disputes,woo_hold_reasons ON payment_captures
    FOR EACH ROW WHEN (NEW.woo_order_id IS NOT NULL) EXECUTE FUNCTION wake_native_fulfillment();
CREATE TRIGGER wake_projected_refund AFTER UPDATE OF state ON payment_refunds
    FOR EACH ROW WHEN (OLD.state IS DISTINCT FROM NEW.state AND NEW.state IN ('projected','failed')) EXECUTE FUNCTION wake_native_fulfillment();


CREATE TRIGGER checkout_native_order BEFORE INSERT ON checkout_attempts FOR EACH ROW WHEN ((new.woo_site IS NULL)) EXECUTE FUNCTION bind_native_checkout();

CREATE TRIGGER checkout_location_admit AFTER INSERT ON checkout_attempts FOR EACH ROW WHEN ((jsonb_array_length((new.inventory_identity -> 'Shipments'::text)) > 0)) EXECUTE FUNCTION admit_checkout_locations();

CREATE TRIGGER checkout_location_debit AFTER UPDATE OF stock ON checkout_attempts FOR EACH ROW WHEN ((((old.location_phase = 'held'::text) AND (new.location_phase = 'deducted'::text)) OR ((old.location_phase = 'deducted'::text) AND (new.location_phase = 'released'::text)))) EXECUTE FUNCTION apply_checkout_location_debit();

CREATE TRIGGER checkout_location_transition BEFORE UPDATE OF location_phase, stock ON checkout_attempts FOR EACH ROW EXECUTE FUNCTION checkout_location_transition();

CREATE TRIGGER fence_payment_drain BEFORE INSERT OR DELETE OR UPDATE ON payment_captures FOR EACH ROW EXECUTE FUNCTION fence_payment_drain_write();

CREATE TRIGGER fence_payment_drain BEFORE INSERT OR DELETE OR UPDATE ON payment_outbox FOR EACH ROW EXECUTE FUNCTION fence_payment_drain_write();

CREATE TRIGGER fence_payment_drain BEFORE INSERT OR DELETE OR UPDATE ON payment_outbox_receipts FOR EACH ROW EXECUTE FUNCTION fence_payment_drain_write();

CREATE TRIGGER fence_payment_drain BEFORE INSERT OR DELETE OR UPDATE ON payment_refunds FOR EACH ROW EXECUTE FUNCTION fence_payment_drain_write();

CREATE TRIGGER metaobject_allowlist_reference_delete AFTER DELETE ON custom_reference_targets REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION touch_metaobject_reference_revision();

CREATE TRIGGER metaobject_allowlist_reference_insert AFTER INSERT ON custom_reference_targets REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION touch_metaobject_reference_revision();

CREATE TRIGGER metaobject_allowlist_reference_update AFTER UPDATE ON custom_reference_targets REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION touch_metaobject_reference_revision();

CREATE TRIGGER metaobject_definition_cursor_revision BEFORE INSERT OR UPDATE OF id, type, storefront_access ON metaobject_definitions FOR EACH ROW EXECUTE FUNCTION assign_metaobject_cursor_revision();

CREATE TRIGGER metaobject_edge_reference_delete AFTER DELETE ON custom_reference_edges REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION touch_metaobject_reference_revision();

CREATE TRIGGER metaobject_edge_reference_insert AFTER INSERT ON custom_reference_edges REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION touch_metaobject_reference_revision();

CREATE TRIGGER metaobject_edge_reference_update AFTER UPDATE ON custom_reference_edges REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION touch_metaobject_reference_revision();

CREATE TRIGGER metaobject_entry_cursor_delete AFTER DELETE ON metaobject_entries REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION touch_metaobject_cursor_revision();

CREATE TRIGGER metaobject_entry_cursor_insert AFTER INSERT ON metaobject_entries REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION touch_metaobject_cursor_revision();

CREATE TRIGGER metaobject_entry_cursor_update AFTER UPDATE ON metaobject_entries REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION touch_metaobject_cursor_revision();

CREATE TRIGGER metaobject_entry_reference_update AFTER UPDATE ON metaobject_entries REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION touch_metaobject_reference_revision();

CREATE TRIGGER metaobject_field_cursor_delete AFTER DELETE ON custom_field_definitions REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION touch_metaobject_cursor_revision();

CREATE TRIGGER metaobject_field_cursor_insert AFTER INSERT ON custom_field_definitions REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION touch_metaobject_cursor_revision();

CREATE TRIGGER metaobject_field_cursor_update AFTER UPDATE ON custom_field_definitions REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION touch_metaobject_cursor_revision();

CREATE TRIGGER metaobject_field_reference_revision BEFORE INSERT OR UPDATE OF id, definition_id, key, public, is_list, value_type ON custom_field_definitions FOR EACH ROW EXECUTE FUNCTION assign_metaobject_reference_revision();

CREATE TRIGGER payment_capture_window_evidence BEFORE INSERT OR UPDATE OF window_epoch, window_revision, window_method, refund_closed_at, dispute_closed_at ON payment_captures FOR EACH ROW EXECUTE FUNCTION check_capture_window_evidence();

CREATE TRIGGER publish_payment_receipt AFTER INSERT ON payment_outbox_receipts FOR EACH ROW EXECUTE FUNCTION publish_payment_receipt();

CREATE TRIGGER reserved_location_balance BEFORE DELETE OR UPDATE OF quantity ON stock_balances FOR EACH ROW EXECUTE FUNCTION guard_checkout_location_balance();

CREATE FUNCTION commerce.delete_object_translations() RETURNS trigger
    LANGUAGE plpgsql SET search_path = pg_catalog
AS $$
BEGIN
    DELETE FROM commerce.translation_fields WHERE object_type = TG_ARGV[0] AND object_id = OLD.id;
    RETURN OLD;
END
$$;

CREATE TRIGGER remove_product_translations AFTER DELETE ON commerce.products FOR EACH ROW EXECUTE FUNCTION commerce.delete_object_translations('product');
CREATE TRIGGER remove_variant_translations AFTER DELETE ON commerce.product_variants FOR EACH ROW EXECUTE FUNCTION commerce.delete_object_translations('product_variant');
CREATE TRIGGER remove_collection_translations AFTER DELETE ON commerce.collections FOR EACH ROW EXECUTE FUNCTION commerce.delete_object_translations('merqa_collection');
CREATE TRIGGER remove_page_translations AFTER DELETE ON commerce.content_entries FOR EACH ROW WHEN (OLD.kind = 'page') EXECUTE FUNCTION commerce.delete_object_translations('page');

CREATE TRIGGER translation_search_text_delete AFTER DELETE ON translation_fields FOR EACH ROW WHEN (((old.object_type = 'product'::text) AND (old.field = ANY (ARRAY['title'::text, 'short_description'::text, 'description'::text])))) EXECUTE FUNCTION sync_translation_search_text();

CREATE TRIGGER translation_search_text_insert AFTER INSERT ON translation_fields FOR EACH ROW WHEN (((new.object_type = 'product'::text) AND (new.field = ANY (ARRAY['title'::text, 'short_description'::text, 'description'::text])))) EXECUTE FUNCTION sync_translation_search_text();

CREATE TRIGGER translation_search_text_update AFTER UPDATE ON translation_fields FOR EACH ROW WHEN ((((old.object_type = 'product'::text) AND (old.field = ANY (ARRAY['title'::text, 'short_description'::text, 'description'::text]))) OR ((new.object_type = 'product'::text) AND (new.field = ANY (ARRAY['title'::text, 'short_description'::text, 'description'::text]))))) EXECUTE FUNCTION sync_translation_search_text();

CREATE TRIGGER wake_hold AFTER UPDATE OF disputes ON payment_captures FOR EACH ROW WHEN ((new.dispute_revision <> old.dispute_revision)) EXECUTE FUNCTION wake_payment_dispute_hold();

CREATE TRIGGER zz_checkout_committed BEFORE INSERT ON checkout_attempts FOR EACH ROW WHEN ((new.woo_site IS NOT NULL)) EXECUTE FUNCTION check_committed_checkout();

SET LOCAL search_path TO public, commerce;




CREATE TRIGGER domain_primary_default BEFORE INSERT ON domains FOR EACH ROW EXECUTE FUNCTION domain_primary_default();

CREATE TRIGGER edge_pause_changed AFTER UPDATE OF edge_paused, billing_paused, suspended_at ON stores FOR EACH ROW WHEN (((old.edge_paused IS DISTINCT FROM new.edge_paused) OR (old.billing_paused IS DISTINCT FROM new.billing_paused) OR (old.suspended_at IS DISTINCT FROM new.suspended_at))) EXECUTE FUNCTION edge_pause_changed();

CREATE TRIGGER edge_purge_backlog BEFORE UPDATE ON edge_cache_state FOR EACH ROW WHEN (((new.generation <> new.purged_generation) AND ((old.generation = old.purged_generation) OR (new.purged_generation > old.purged_generation)))) EXECUTE FUNCTION edge_backlog_started();

CREATE TRIGGER edge_store_created AFTER INSERT ON stores FOR EACH ROW EXECUTE FUNCTION edge_store_created();

CREATE TRIGGER edge_theme_changed AFTER INSERT OR DELETE OR UPDATE ON themes FOR EACH ROW EXECUTE FUNCTION edge_theme_changed();

CREATE TRIGGER font_faces_gc_reference AFTER INSERT ON font_faces FOR EACH ROW EXECUTE FUNCTION reset_theme_gc_candidate();

CREATE TRIGGER inplace_origin_changed AFTER INSERT OR DELETE OR UPDATE ON inplace_origins FOR EACH ROW EXECUTE FUNCTION inplace_origin_changed();

CREATE TRIGGER invalidate_meta_funnel AFTER UPDATE OF enabled, state, pixel_id, funnel_events ON meta_conversion_settings FOR EACH ROW EXECUTE FUNCTION meta_funnel_settings_changed();

CREATE TRIGGER preview_overlay_sequence_changed BEFORE UPDATE OF sequence ON preview_sessions FOR EACH ROW EXECUTE FUNCTION clear_stale_preview_overlay_reference();

CREATE TRIGGER queue_old_feed_object AFTER DELETE OR UPDATE OF object_id, file_hash ON product_feed_links FOR EACH ROW EXECUTE FUNCTION enqueue_old_feed_object();


CREATE TRIGGER regional_domains AFTER INSERT OR DELETE OR UPDATE ON domains FOR EACH ROW EXECUTE FUNCTION regional_config_changed();

CREATE TRIGGER regional_font_faces AFTER INSERT OR DELETE OR UPDATE ON font_faces FOR EACH ROW EXECUTE FUNCTION regional_config_changed();

CREATE TRIGGER regional_fonts AFTER INSERT OR DELETE OR UPDATE ON font_families FOR EACH ROW EXECUTE FUNCTION regional_config_changed();

CREATE TRIGGER regional_google_tag AFTER INSERT OR DELETE OR UPDATE ON google_tag_containers FOR EACH ROW EXECUTE FUNCTION regional_config_changed();

CREATE TRIGGER regional_meta_conversions AFTER INSERT OR DELETE OR UPDATE OF enabled ON meta_conversion_settings FOR EACH ROW EXECUTE FUNCTION regional_config_changed();

CREATE TRIGGER regional_origins AFTER INSERT OR DELETE OR UPDATE ON inplace_origins FOR EACH ROW EXECUTE FUNCTION regional_config_changed();

CREATE TRIGGER regional_reviews AFTER INSERT OR DELETE OR UPDATE ON review_settings FOR EACH ROW EXECUTE FUNCTION regional_config_changed();

CREATE TRIGGER regional_revision_fence BEFORE INSERT OR UPDATE OF desired_node_id, revision, strict_revision ON regional_assignments FOR EACH ROW EXECUTE FUNCTION regional_revision_fence();

CREATE TRIGGER regional_site_verification AFTER INSERT OR DELETE ON site_verification_tags FOR EACH ROW EXECUTE FUNCTION regional_config_changed();

CREATE TRIGGER regional_stores AFTER UPDATE ON stores FOR EACH ROW EXECUTE FUNCTION regional_config_changed();

CREATE TRIGGER regional_themes AFTER INSERT OR DELETE OR UPDATE ON themes FOR EACH ROW EXECUTE FUNCTION regional_config_changed();

CREATE TRIGGER starter_release_files_gc_reference AFTER INSERT ON starter_release_files FOR EACH ROW EXECUTE FUNCTION reset_theme_gc_candidate();

CREATE TRIGGER starter_release_object_fence BEFORE INSERT ON starter_release_files FOR EACH ROW EXECUTE FUNCTION enforce_theme_content_generation();

CREATE TRIGGER store_directory_changed AFTER UPDATE ON store_runtime FOR EACH ROW EXECUTE FUNCTION store_directory_changed();

CREATE TRIGGER theme_files_rows_inserted AFTER INSERT ON theme_files REFERENCING NEW TABLE AS written_rows FOR EACH STATEMENT EXECUTE FUNCTION theme_file_rows_written();

CREATE TRIGGER theme_files_rows_updated AFTER UPDATE ON theme_files REFERENCING NEW TABLE AS written_rows FOR EACH STATEMENT EXECUTE FUNCTION theme_file_rows_written();

CREATE TRIGGER theme_font_object_fence BEFORE INSERT OR UPDATE ON font_faces FOR EACH ROW EXECUTE FUNCTION enforce_theme_content_generation();

CREATE TRIGGER theme_legacy_overlay_fence BEFORE UPDATE OF "overlay" ON preview_sessions FOR EACH ROW EXECUTE FUNCTION fence_legacy_theme_overlay();

CREATE TRIGGER theme_legacy_write_fence BEFORE INSERT OR UPDATE ON theme_blobs FOR EACH STATEMENT EXECUTE FUNCTION fence_legacy_theme_writes();

CREATE TRIGGER theme_revision_file_guard BEFORE DELETE ON theme_revision_files FOR EACH ROW EXECUTE FUNCTION guard_theme_revision_files();

CREATE TRIGGER theme_revision_file_immutable BEFORE UPDATE ON theme_revision_files FOR EACH ROW EXECUTE FUNCTION reject_theme_revision_mutation();

CREATE TRIGGER theme_revision_files_rows_inserted AFTER INSERT ON theme_revision_files REFERENCING NEW TABLE AS written_rows FOR EACH STATEMENT EXECUTE FUNCTION theme_file_rows_written();

CREATE TRIGGER theme_revision_immutable BEFORE UPDATE ON theme_revisions FOR EACH ROW EXECUTE FUNCTION reject_theme_revision_mutation();

CREATE TRIGGER theme_upload_files_gc_reference AFTER INSERT OR UPDATE ON theme_upload_files FOR EACH ROW WHEN (new.ready) EXECUTE FUNCTION reset_theme_gc_candidate();

CREATE TRIGGER theme_upload_object_fence BEFORE INSERT OR UPDATE OF ready ON theme_upload_files FOR EACH ROW EXECUTE FUNCTION enforce_theme_content_generation();

SET LOCAL search_path TO commerce, public;

ALTER TABLE ONLY catalog_prices
    ADD CONSTRAINT catalog_prices_store_id_origin_key_fkey FOREIGN KEY (singleton) REFERENCES catalog_settings(singleton) ON DELETE CASCADE;

ALTER TABLE ONLY checkout_commands
    ADD CONSTRAINT checkout_commands_store_id_checkout_id_quote_revision_atte_fkey FOREIGN KEY (checkout_id, quote_revision, attempt_id) REFERENCES checkout_attempts(checkout_id, quote_revision, attempt_id) ON DELETE CASCADE;

ALTER TABLE ONLY collection_products
    ADD CONSTRAINT collection_products_store_id_collection_id_fkey FOREIGN KEY (collection_id) REFERENCES collections(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY collection_products
    ADD CONSTRAINT collection_products_store_id_product_id_fkey FOREIGN KEY (product_id) REFERENCES products(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY content_entries
    ADD CONSTRAINT content_entries_store_id_blog_id_fkey FOREIGN KEY (blog_id) REFERENCES content_entries(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY custom_field_definitions
    ADD CONSTRAINT custom_field_definitions_store_id_definition_id_fkey FOREIGN KEY (definition_id) REFERENCES metaobject_definitions(id) ON DELETE CASCADE;

ALTER TABLE ONLY custom_reference_edges
    ADD CONSTRAINT custom_reference_edges_store_id_definition_id_entry_id_fkey FOREIGN KEY (definition_id, entry_id) REFERENCES metaobject_entries(definition_id, id) ON DELETE CASCADE;

ALTER TABLE ONLY custom_reference_edges
    ADD CONSTRAINT custom_reference_edges_store_id_definition_id_field_id_fkey FOREIGN KEY (definition_id, field_id) REFERENCES custom_field_definitions(definition_id, id) ON DELETE CASCADE;

ALTER TABLE ONLY custom_reference_edges
    ADD CONSTRAINT custom_reference_edges_store_id_field_id_target_definition_fkey FOREIGN KEY (field_id, target_definition_id) REFERENCES custom_reference_targets(field_id, target_definition_id);

ALTER TABLE ONLY custom_reference_edges
    ADD CONSTRAINT custom_reference_edges_store_id_target_definition_id_targe_fkey FOREIGN KEY (target_definition_id, target_id) REFERENCES metaobject_entries(definition_id, id);

ALTER TABLE ONLY custom_reference_targets
    ADD CONSTRAINT custom_reference_targets_store_id_field_id_fkey FOREIGN KEY (field_id) REFERENCES custom_field_definitions(id) ON DELETE CASCADE;

ALTER TABLE ONLY custom_reference_targets
    ADD CONSTRAINT custom_reference_targets_store_id_target_definition_id_fkey FOREIGN KEY (target_definition_id) REFERENCES metaobject_definitions(id);

ALTER TABLE ONLY custom_text_index
    ADD CONSTRAINT custom_text_index_store_id_definition_id_entry_id_fkey FOREIGN KEY (definition_id, entry_id) REFERENCES metaobject_entries(definition_id, id) ON DELETE CASCADE;

ALTER TABLE ONLY custom_text_index
    ADD CONSTRAINT custom_text_index_store_id_definition_id_field_id_fkey FOREIGN KEY (definition_id, field_id) REFERENCES custom_field_definitions(definition_id, id) ON DELETE CASCADE;

ALTER TABLE ONLY customer_addresses
    ADD CONSTRAINT customer_addresses_store_id_customer_id_fkey FOREIGN KEY (customer_id) REFERENCES customers(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY customers
    ADD CONSTRAINT customers_store_id_id_default_billing_address_id_fkey FOREIGN KEY (id, default_billing_address_id) REFERENCES customer_addresses(customer_id, id) DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY customers
    ADD CONSTRAINT customers_store_id_id_default_shipping_address_id_fkey FOREIGN KEY (id, default_shipping_address_id) REFERENCES customer_addresses(customer_id, id) DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY metaobject_entries
    ADD CONSTRAINT metaobject_entries_store_id_definition_id_fkey FOREIGN KEY (definition_id) REFERENCES metaobject_definitions(id);

ALTER TABLE ONLY order_discounts
    ADD CONSTRAINT order_discounts_store_id_order_id_fkey FOREIGN KEY (order_id) REFERENCES orders(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY order_fulfillment_plans
    ADD CONSTRAINT order_fulfillment_plans_store_id_line_id_fkey FOREIGN KEY (line_id) REFERENCES order_lines(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY order_fulfillment_plans
    ADD CONSTRAINT order_fulfillment_plans_store_id_order_id_fkey FOREIGN KEY (order_id) REFERENCES orders(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY order_fulfillments
    ADD CONSTRAINT order_fulfillments_store_id_order_id_fkey FOREIGN KEY (order_id) REFERENCES orders(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY order_lines
    ADD CONSTRAINT order_lines_store_id_order_id_fkey FOREIGN KEY (order_id) REFERENCES orders(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY order_notes
    ADD CONSTRAINT order_notes_store_id_order_id_fkey FOREIGN KEY (order_id) REFERENCES orders(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY order_operation_receipts
    ADD CONSTRAINT order_operation_receipts_store_id_order_id_fkey FOREIGN KEY (order_id) REFERENCES orders(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY order_refunds
    ADD CONSTRAINT order_refunds_store_id_order_id_fkey FOREIGN KEY (order_id) REFERENCES orders(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY order_return_lines
    ADD CONSTRAINT order_return_lines_store_id_line_id_fkey FOREIGN KEY (line_id) REFERENCES order_lines(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY order_return_lines
    ADD CONSTRAINT order_return_lines_store_id_return_id_fkey FOREIGN KEY (return_id) REFERENCES order_returns(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY order_returns
    ADD CONSTRAINT order_returns_store_id_order_id_fkey FOREIGN KEY (order_id) REFERENCES orders(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY order_shipping_lines
    ADD CONSTRAINT order_shipping_lines_store_id_order_id_fkey FOREIGN KEY (order_id) REFERENCES orders(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY payment_outbox_receipts
    ADD CONSTRAINT payment_outbox_receipts_store_id_event_id_fkey FOREIGN KEY (event_id) REFERENCES payment_outbox(event_id);

ALTER TABLE ONLY payment_outbox
    ADD CONSTRAINT payment_outbox_store_id_hold_receipt_fkey FOREIGN KEY (hold_receipt) REFERENCES payment_captures(id);

ALTER TABLE ONLY payment_refunds
    ADD CONSTRAINT payment_refunds_store_id_receipt_id_fkey FOREIGN KEY (receipt_id) REFERENCES payment_captures(id);

ALTER TABLE ONLY product_brand_links
    ADD CONSTRAINT product_brand_links_store_id_brand_id_fkey FOREIGN KEY (brand_id) REFERENCES product_brands(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY product_brand_links
    ADD CONSTRAINT product_brand_links_store_id_product_id_fkey FOREIGN KEY (product_id) REFERENCES products(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY product_options
    ADD CONSTRAINT product_options_store_id_product_id_fkey FOREIGN KEY (product_id) REFERENCES products(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY product_tag_links
    ADD CONSTRAINT product_tag_links_store_id_product_id_fkey FOREIGN KEY (product_id) REFERENCES products(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY product_tag_links
    ADD CONSTRAINT product_tag_links_store_id_tag_id_fkey FOREIGN KEY (tag_id) REFERENCES product_tags(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY product_variants
    ADD CONSTRAINT product_variants_store_id_product_id_fkey FOREIGN KEY (product_id) REFERENCES products(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY review_media_uploads
    ADD CONSTRAINT review_media_uploads_store_id_source_id_review_id_fkey FOREIGN KEY (source_id, review_id) REFERENCES review_records(source_id, id);

ALTER TABLE ONLY review_moderation_receipts
    ADD CONSTRAINT review_moderation_receipts_store_id_source_id_review_id_fkey FOREIGN KEY (source_id, review_id) REFERENCES review_records(source_id, id) ON DELETE CASCADE;

ALTER TABLE ONLY review_records
    ADD CONSTRAINT review_records_store_id_source_id_product_id_parent_id_fkey FOREIGN KEY (source_id, product_id, parent_id) REFERENCES review_records(source_id, product_id, id) ON DELETE CASCADE;

ALTER TABLE ONLY stock_balances
    ADD CONSTRAINT stock_balances_store_id_origin_key_location_id_fkey FOREIGN KEY (location_id) REFERENCES stock_locations(location_id) ON DELETE CASCADE;

ALTER TABLE ONLY stock_balances
    ADD CONSTRAINT stock_balances_store_id_origin_key_owner_id_fkey FOREIGN KEY (owner_id) REFERENCES stock_owners(owner_id) ON DELETE CASCADE;

ALTER TABLE ONLY stock_commands
    ADD CONSTRAINT stock_commands_store_id_origin_key_owner_id_location_id_fkey FOREIGN KEY (owner_id, location_id) REFERENCES stock_balances(owner_id, location_id) ON DELETE CASCADE;

ALTER TABLE ONLY stock_document_lines
    ADD CONSTRAINT stock_document_lines_store_id_document_id_fkey FOREIGN KEY (document_id) REFERENCES stock_documents(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY storefront_redirect_receipts
    ADD CONSTRAINT storefront_redirect_receipts_store_id_source_id_fkey FOREIGN KEY (source_id) REFERENCES storefront_redirect_versions(source_id) ON DELETE CASCADE;

ALTER TABLE ONLY storefront_redirects
    ADD CONSTRAINT storefront_redirects_store_id_source_id_fkey FOREIGN KEY (source_id) REFERENCES storefront_redirect_versions(source_id) ON DELETE CASCADE;

SET LOCAL search_path TO public, commerce;

ALTER TABLE ONLY account_codes
    ADD CONSTRAINT account_codes_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY account_mail_limits
    ADD CONSTRAINT account_mail_limits_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY app_event_deliveries
    ADD CONSTRAINT app_event_deliveries_store_id_application_id_fkey FOREIGN KEY (application_id) REFERENCES application_installations(id) ON DELETE CASCADE;

ALTER TABLE ONLY application_installations
    ADD CONSTRAINT application_installations_creator_id_fkey FOREIGN KEY (creator_id) REFERENCES users(id);

ALTER TABLE ONLY application_installations
    ADD CONSTRAINT application_installations_store_id_token_id_fkey FOREIGN KEY (token_id) REFERENCES integration_tokens(id) ON DELETE SET NULL (token_id);

ALTER TABLE ONLY audit_events
    ADD CONSTRAINT audit_events_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE SET NULL;


ALTER TABLE ONLY customer_account_sessions
    ADD CONSTRAINT customer_account_sessions_store_id_source_id_customer_id_fkey FOREIGN KEY (source_id, customer_id) REFERENCES customer_account_bindings(source_id, customer_id) ON DELETE CASCADE;

ALTER TABLE ONLY developer_attempts
    ADD CONSTRAINT developer_attempts_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY developer_grants
    ADD CONSTRAINT developer_grants_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY developer_refresh_history
    ADD CONSTRAINT developer_refresh_history_grant_id_fkey FOREIGN KEY (grant_id) REFERENCES developer_grants(id) ON DELETE CASCADE;

ALTER TABLE ONLY font_faces
    ADD CONSTRAINT font_faces_family_id_fkey FOREIGN KEY (family_id) REFERENCES font_families(id) ON DELETE CASCADE;

ALTER TABLE ONLY inplace_origins
    ADD CONSTRAINT inplace_origins_host_fkey FOREIGN KEY (host) REFERENCES custom_domains(host) ON DELETE CASCADE;

ALTER TABLE ONLY integration_requests
    ADD CONSTRAINT integration_requests_store_id_token_id_fkey FOREIGN KEY (token_id) REFERENCES integration_tokens(id) ON DELETE CASCADE;

ALTER TABLE ONLY integration_tokens
    ADD CONSTRAINT integration_tokens_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY memberships
    ADD CONSTRAINT memberships_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY merchant_media_retention
    ADD CONSTRAINT merchant_media_retention_store_id_fkey FOREIGN KEY (singleton) REFERENCES merchant_media_usage(singleton) ON DELETE CASCADE;

ALTER TABLE ONLY meta_funnel_events
    ADD CONSTRAINT meta_funnel_events_store_id_fkey FOREIGN KEY (singleton) REFERENCES meta_conversion_settings(singleton) ON DELETE CASCADE;

ALTER TABLE ONLY meta_funnel_receipts
    ADD CONSTRAINT meta_funnel_receipts_store_id_fkey FOREIGN KEY (singleton) REFERENCES meta_conversion_settings(singleton) ON DELETE CASCADE;

ALTER TABLE ONLY ops_audit_events
    ADD CONSTRAINT ops_audit_events_staff_id_fkey FOREIGN KEY (staff_id) REFERENCES ops_staff(id) ON DELETE SET NULL;

ALTER TABLE ONLY ops_settings
    ADD CONSTRAINT ops_settings_updated_by_fkey FOREIGN KEY (updated_by) REFERENCES ops_staff(id) ON DELETE SET NULL;

ALTER TABLE ONLY preview_sessions
    ADD CONSTRAINT preview_sessions_overlay_object_id_fkey FOREIGN KEY (overlay_object_id) REFERENCES theme_content_objects(id);

ALTER TABLE ONLY preview_sessions
    ADD CONSTRAINT preview_sessions_revision_fk FOREIGN KEY (revision_id) REFERENCES theme_revisions(id) ON DELETE CASCADE;

ALTER TABLE ONLY preview_sessions
    ADD CONSTRAINT preview_sessions_store_id_theme_id_fkey FOREIGN KEY (theme_id) REFERENCES themes(id) ON DELETE CASCADE;

ALTER TABLE ONLY regional_assignments
    ADD CONSTRAINT regional_assignments_active_node_id_fkey FOREIGN KEY (active_node_id) REFERENCES regional_nodes(id);

ALTER TABLE ONLY regional_assignments
    ADD CONSTRAINT regional_assignments_desired_node_id_fkey FOREIGN KEY (desired_node_id) REFERENCES regional_nodes(id);

ALTER TABLE ONLY runtime_manifest_files
    ADD CONSTRAINT runtime_manifest_files_object_id_fkey FOREIGN KEY (object_id) REFERENCES theme_content_objects(id);

ALTER TABLE ONLY runtime_manifest_files
    ADD CONSTRAINT runtime_manifest_files_store_id_manifest_hash_fkey FOREIGN KEY (manifest_hash) REFERENCES runtime_manifests(hash) ON DELETE CASCADE;

ALTER TABLE ONLY sessions
    ADD CONSTRAINT sessions_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY starter_release_files
    ADD CONSTRAINT starter_release_files_digest_fkey FOREIGN KEY (digest) REFERENCES starter_releases(digest) ON DELETE CASCADE;

ALTER TABLE ONLY team_invitations
    ADD CONSTRAINT team_invitations_accepted_by_fkey FOREIGN KEY (accepted_by) REFERENCES users(id);

ALTER TABLE ONLY team_invitations
    ADD CONSTRAINT team_invitations_created_by_fkey FOREIGN KEY (created_by) REFERENCES users(id);

ALTER TABLE ONLY team_invitations
    ADD CONSTRAINT team_invitations_role_id_fkey FOREIGN KEY (role_id) REFERENCES team_roles(id);

ALTER TABLE ONLY team_members
    ADD CONSTRAINT team_members_role_id_fkey FOREIGN KEY (role_id) REFERENCES team_roles(id);

ALTER TABLE ONLY team_members
    ADD CONSTRAINT team_members_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY theme_catalog_entries
    ADD CONSTRAINT theme_catalog_current_release FOREIGN KEY (id, current_release_id) REFERENCES theme_catalog_releases(entry_id, id);

ALTER TABLE ONLY themes
    ADD CONSTRAINT theme_catalog_origin FOREIGN KEY (catalog_entry_id, catalog_release_id) REFERENCES theme_catalog_releases(entry_id, id) MATCH FULL;

ALTER TABLE ONLY theme_catalog_release_files
    ADD CONSTRAINT theme_catalog_release_files_entry_id_release_id_fkey FOREIGN KEY (entry_id, release_id) REFERENCES theme_catalog_releases(entry_id, id);

ALTER TABLE ONLY theme_catalog_releases
    ADD CONSTRAINT theme_catalog_releases_entry_id_fkey FOREIGN KEY (entry_id) REFERENCES theme_catalog_entries(id);

ALTER TABLE ONLY theme_catalog_releases
    ADD CONSTRAINT theme_catalog_releases_package_object_id_fkey FOREIGN KEY (package_object_id) REFERENCES theme_content_objects(id);

ALTER TABLE ONLY theme_exit_provenance
    ADD CONSTRAINT theme_exit_provenance_store_id_revision_id_fkey FOREIGN KEY (revision_id) REFERENCES theme_revisions(id) ON DELETE CASCADE;

ALTER TABLE ONLY theme_exit_provenance
    ADD CONSTRAINT theme_exit_provenance_store_id_theme_id_fkey FOREIGN KEY (theme_id) REFERENCES themes(id) ON DELETE CASCADE;

ALTER TABLE ONLY theme_files
    ADD CONSTRAINT theme_files_store_id_theme_id_fkey FOREIGN KEY (theme_id) REFERENCES themes(id) ON DELETE CASCADE;

ALTER TABLE ONLY theme_origins
    ADD CONSTRAINT theme_origins_store_id_theme_id_fkey FOREIGN KEY (theme_id) REFERENCES themes(id) ON DELETE CASCADE;

ALTER TABLE ONLY theme_publication_pins
    ADD CONSTRAINT theme_publication_pins_store_id_revision_id_fkey FOREIGN KEY (revision_id) REFERENCES theme_revisions(id) DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY theme_revisions
    ADD CONSTRAINT theme_revision_catalog_origin FOREIGN KEY (catalog_entry_id, catalog_release_id) REFERENCES theme_catalog_releases(entry_id, id) MATCH FULL;

ALTER TABLE ONLY theme_revision_files
    ADD CONSTRAINT theme_revision_files_store_id_revision_id_fkey FOREIGN KEY (revision_id) REFERENCES theme_revisions(id) ON DELETE CASCADE;

ALTER TABLE ONLY theme_revisions
    ADD CONSTRAINT theme_revisions_store_id_theme_id_fkey FOREIGN KEY (theme_id) REFERENCES themes(id) ON DELETE CASCADE;

ALTER TABLE ONLY theme_snapshots
    ADD CONSTRAINT theme_snapshots_object_id_fkey FOREIGN KEY (object_id) REFERENCES theme_content_objects(id) ON DELETE SET NULL;

ALTER TABLE ONLY theme_snapshots
    ADD CONSTRAINT theme_snapshots_store_id_theme_id_fkey FOREIGN KEY (theme_id) REFERENCES themes(id) ON DELETE CASCADE;

ALTER TABLE ONLY theme_upload_files
    ADD CONSTRAINT theme_upload_files_store_id_operation_id_fkey FOREIGN KEY (operation_id) REFERENCES theme_uploads(id) ON DELETE CASCADE;

ALTER TABLE ONLY theme_uploads
    ADD CONSTRAINT theme_uploads_store_id_source_theme_id_fkey FOREIGN KEY (source_theme_id) REFERENCES themes(id) ON DELETE CASCADE;

ALTER TABLE ONLY theme_uploads
    ADD CONSTRAINT theme_uploads_store_id_target_theme_id_fkey FOREIGN KEY (target_theme_id) REFERENCES themes(id) ON DELETE CASCADE;

ALTER TABLE ONLY themes
    ADD CONSTRAINT themes_starter_release_fkey FOREIGN KEY (starter_release, starter_version) REFERENCES starter_releases(digest, version);


SET LOCAL search_path TO commerce, public;

REVOKE ALL ON FUNCTION admit_checkout_locations() FROM PUBLIC;

REVOKE ALL ON FUNCTION announce_cart_recovery() FROM PUBLIC;

REVOKE ALL ON FUNCTION apply_checkout_location_debit() FROM PUBLIC;

REVOKE ALL ON FUNCTION assign_metaobject_cursor_revision() FROM PUBLIC;

REVOKE ALL ON FUNCTION assign_metaobject_reference_revision() FROM PUBLIC;


REVOKE ALL ON FUNCTION bind_native_checkout() FROM PUBLIC;

REVOKE ALL ON FUNCTION check_capture_window_evidence() FROM PUBLIC;

REVOKE ALL ON FUNCTION check_committed_checkout() FROM PUBLIC;

REVOKE ALL ON FUNCTION check_public_metaobject_page_limit(p_limit integer) FROM PUBLIC;

REVOKE ALL ON FUNCTION checkout_fulfillment_source(uuid) FROM PUBLIC;

REVOKE ALL ON FUNCTION checkout_location_transition() FROM PUBLIC;

REVOKE ALL ON FUNCTION checkout_named_lines(identity jsonb) FROM PUBLIC;

REVOKE ALL ON FUNCTION checkout_policy_fields(origin uuid, page bigint, market text, language text) FROM PUBLIC;

REVOKE ALL ON FUNCTION checkout_public_tenders() FROM PUBLIC;


REVOKE ALL ON FUNCTION checkout_session_payment(uuid, text) FROM PUBLIC;



REVOKE ALL ON FUNCTION erase_customer_custom_data(uuid, bigint) FROM PUBLIC;

REVOKE ALL ON FUNCTION fence_checkout_grant_selection() FROM PUBLIC;

REVOKE ALL ON FUNCTION fence_payment_drain_write() FROM PUBLIC;

REVOKE ALL ON FUNCTION guard_checkout_location_balance() FROM PUBLIC;

REVOKE ALL ON FUNCTION project_cart_recovery() FROM PUBLIC;

REVOKE ALL ON FUNCTION public_metaobject_count(p_type text, p_prefix text) FROM PUBLIC;

REVOKE ALL ON FUNCTION public_metaobject_page(p_type text, p_prefix text, p_after_id bigint, p_by_handle boolean, p_reverse boolean, p_after_handle text, p_limit integer) FROM PUBLIC;

REVOKE ALL ON FUNCTION public_metaobject_reference_stamps(p_type text, p_keys text[]) FROM PUBLIC;

REVOKE ALL ON FUNCTION public_metaobject_single_references(p_type text, p_entries bigint[], p_keys text[]) FROM PUBLIC;

REVOKE ALL ON FUNCTION publish_checkout_abandonment() FROM PUBLIC;

REVOKE ALL ON FUNCTION publish_payment_receipt() FROM PUBLIC;

REVOKE ALL ON FUNCTION announce_native_paid_conversion() FROM PUBLIC;

REVOKE ALL ON FUNCTION wake_native_fulfillment() FROM PUBLIC;

REVOKE ALL ON FUNCTION record_checkout_fulfillment(uuid, jsonb, timestamp with time zone) FROM PUBLIC;

REVOKE ALL ON FUNCTION touch_metaobject_cursor_revision() FROM PUBLIC;

REVOKE ALL ON FUNCTION touch_metaobject_reference_revision() FROM PUBLIC;

REVOKE ALL ON FUNCTION wake_payment_dispute_hold() FROM PUBLIC;


SET LOCAL search_path TO public, commerce;

-- Menu IDs are local to a menu. Option values are strings local to an option.
-- The editor exposes a stable JS-safe numeric key across reordering and store restores.
CREATE FUNCTION commerce.translation_child_id(owner_id bigint, child_key text) RETURNS bigint
    LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE SET search_path = pg_catalog
AS $$
 SELECT 1 + (('x'||left(encode(sha256(convert_to(owner_id::text || ':' || child_key,'UTF8')), 'hex'),13))::bit(52)::bigint);
$$;

CREATE FUNCTION commerce.translation_menu_items(nodes jsonb) RETURNS SETOF jsonb
    LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE SET search_path = pg_catalog
AS $$
 WITH RECURSIVE tree(item) AS (
   SELECT value FROM jsonb_array_elements(nodes)
   UNION ALL
   SELECT child.value FROM tree CROSS JOIN LATERAL
     jsonb_array_elements(CASE jsonb_typeof(item->'items') WHEN 'array' THEN item->'items' ELSE '[]' END) child
 )
 SELECT jsonb_build_object('key', CASE WHEN coalesce(item->>'id','0') <> '0' THEN 'id:' || (item->>'id')
             ELSE 'key:' || (item->>'key') END, 'title', item->>'title') FROM tree
 WHERE coalesce(item->>'id','0') <> '0' OR coalesce(item->>'key','') <> '';
$$;

CREATE FUNCTION commerce.cleanup_child_translations() RETURNS trigger
    LANGUAGE plpgsql SET search_path = pg_catalog
AS $$
BEGIN
 IF TG_TABLE_NAME = 'menus' THEN
   DELETE FROM commerce.translation_fields t WHERE t.object_type='menu_item' AND t.object_id IN (
     SELECT commerce.translation_child_id(OLD.id,removed.child_key) FROM (
       SELECT i->>'key' AS child_key FROM commerce.translation_menu_items(OLD.items) i
       EXCEPT SELECT i->>'key' FROM commerce.translation_menu_items(NEW.items) i
     ) removed);
 ELSE
   DELETE FROM commerce.translation_fields t WHERE t.object_type='attribute_term' AND t.object_id IN (
     SELECT commerce.translation_child_id(OLD.id,removed.value) FROM (
       SELECT value FROM jsonb_array_elements_text(OLD.values)
       EXCEPT SELECT value FROM jsonb_array_elements_text(NEW.values)
     ) removed);
 END IF;
 RETURN NULL;
END;
$$;

CREATE TRIGGER remove_menu_item_translations AFTER UPDATE OF items OR DELETE ON commerce.menus FOR EACH ROW EXECUTE FUNCTION commerce.cleanup_child_translations();
CREATE TRIGGER remove_option_value_translations AFTER UPDATE OF values OR DELETE ON commerce.product_options FOR EACH ROW EXECUTE FUNCTION commerce.cleanup_child_translations();
CREATE TRIGGER remove_post_translations AFTER DELETE ON commerce.content_entries FOR EACH ROW WHEN (OLD.kind='article') EXECUTE FUNCTION commerce.delete_object_translations('post');
CREATE TRIGGER remove_image_translations AFTER DELETE ON commerce.media_files FOR EACH ROW EXECUTE FUNCTION commerce.delete_object_translations('image');

-- Nonempty fields are resolved independently; the last entry admits a market-only override.
CREATE FUNCTION commerce.translation_locales(market_key text, requested text) RETURNS text[]
    LANGUAGE sql STABLE SET search_path = pg_catalog
AS $$
 SELECT array_remove(ARRAY[
   NULLIF(requested,''),
   (SELECT coalesce(m->'languages'->>0,'en_US') FROM public.store_markets s,
     LATERAL jsonb_array_elements(s.markets) m WHERE m->>'id'=market_key LIMIT 1),
   COALESCE((SELECT jsonb_path_query_first(s.markets, '$[*] ? (@.primary == true)') #>> '{languages,0}'
             FROM public.store_markets s), 'en_US'), ''
 ], NULL);
$$;

CREATE TABLE commerce.discount_usage (
    discount_id bigint PRIMARY KEY REFERENCES commerce.discounts ON DELETE CASCADE,
    used integer NOT NULL DEFAULT 0 CHECK (used >= 0)
);

CREATE TABLE commerce.discount_redemptions (
    id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
    discount_id bigint NOT NULL REFERENCES commerce.discounts,
    code_id bigint REFERENCES commerce.discount_codes ON DELETE SET NULL,
    order_id bigint NOT NULL REFERENCES commerce.orders,
    customer_key text NOT NULL,
    status text NOT NULL DEFAULT 'claimed' CHECK (status IN ('claimed', 'released')),
    claimed_at timestamptz NOT NULL DEFAULT now(),
    released_at timestamptz,
    CHECK ((status = 'released') = (released_at IS NOT NULL)),
    UNIQUE (discount_id, order_id)
);

CREATE INDEX discount_redemptions_customer_idx ON commerce.discount_redemptions(discount_id, customer_key) WHERE status = 'claimed';

CREATE TABLE commerce.order_discount_allocations (
    order_line_id bigint NOT NULL REFERENCES commerce.order_lines,
    discount_id bigint NOT NULL REFERENCES commerce.discounts,
    amount_minor bigint NOT NULL CHECK (amount_minor >= 0),
    refunded_minor bigint NOT NULL DEFAULT 0 CHECK (refunded_minor BETWEEN 0 AND amount_minor),
    occupied_quantity bigint NOT NULL DEFAULT 0 CHECK (occupied_quantity >= 0),
    is_gift boolean NOT NULL DEFAULT false,
    PRIMARY KEY (order_line_id, discount_id)
);

-- All order writers release in the same transaction as the terminal transition.
CREATE FUNCTION commerce.release_order_discount_usage() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
DECLARE
    claimed_rule bigint;
BEGIN
    FOR claimed_rule IN
        UPDATE commerce.discount_redemptions SET status = 'released', released_at = now()
        WHERE order_id = NEW.id AND status = 'claimed' RETURNING discount_id
    LOOP
        UPDATE commerce.discount_usage SET used = used - 1 WHERE discount_id = claimed_rule;
    END LOOP;
    RETURN NEW;
END;
$$;
REVOKE ALL ON FUNCTION commerce.release_order_discount_usage() FROM PUBLIC;
CREATE TRIGGER release_order_discount_usage AFTER UPDATE OF order_state ON commerce.orders
FOR EACH ROW WHEN (NEW.order_state IN ('cancelled','failed'))
EXECUTE FUNCTION commerce.release_order_discount_usage();

-- A declined order can be paid again. Reacquire its released redemptions
-- before accepting a new payment attempt, or before an offline state change.
CREATE FUNCTION commerce.reclaim_order_discount_usage(target bigint) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    claim record;
    customer_limit integer;
BEGIN
    FOR claim IN SELECT discount_id, customer_key FROM commerce.discount_redemptions
        WHERE order_id=target AND status='released' ORDER BY discount_id FOR UPDATE
    LOOP
        UPDATE commerce.discount_usage u SET used=u.used+1 FROM commerce.discounts d
        WHERE u.discount_id=claim.discount_id AND d.id=u.discount_id
          AND (d.usage_limit IS NULL OR u.used<d.usage_limit)
        RETURNING d.per_customer_limit INTO customer_limit;
        IF NOT FOUND OR (customer_limit IS NOT NULL AND customer_limit <=
          (SELECT count(*) FROM commerce.discount_redemptions r WHERE r.discount_id=claim.discount_id
             AND r.customer_key=claim.customer_key AND r.status='claimed')) THEN
            RAISE EXCEPTION 'discount usage exhausted' USING ERRCODE='check_violation';
        END IF;
        UPDATE commerce.discount_redemptions SET status='claimed', released_at=NULL
        WHERE order_id=target AND discount_id=claim.discount_id;
    END LOOP;
END;
$$;
REVOKE ALL ON FUNCTION commerce.reclaim_order_discount_usage(bigint) FROM PUBLIC;

CREATE FUNCTION commerce.retry_discounted_order() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF TG_TABLE_NAME='orders' THEN
        PERFORM commerce.reclaim_order_discount_usage(NEW.id);
    ELSIF NOT EXISTS (SELECT FROM commerce.checkout_attempts a WHERE
        (a.checkout_id,a.quote_revision,a.attempt_id)=(NEW.checkout_id,NEW.quote_revision,NEW.attempt_id)) THEN
        PERFORM commerce.reclaim_order_discount_usage(NEW.woo_order_id);
    END IF;
    RETURN NEW;
END;
$$;
REVOKE ALL ON FUNCTION commerce.retry_discounted_order() FROM PUBLIC;
CREATE TRIGGER retry_discounted_order BEFORE UPDATE OF order_state ON commerce.orders
FOR EACH ROW WHEN (OLD.order_state IN ('failed','cancelled') AND NEW.order_state NOT IN ('failed','cancelled'))
EXECUTE FUNCTION commerce.retry_discounted_order();
CREATE TRIGGER retry_discounted_checkout BEFORE INSERT ON commerce.checkout_attempts
FOR EACH ROW WHEN (NEW.woo_site IS NULL AND NEW.attempt_id>1)
EXECUTE FUNCTION commerce.retry_discounted_order();

INSERT INTO theme_storage_control VALUES (true, 'legacy', 1);

-- Match the selected product(s), preserving sorted positions of previously materialized peers.
CREATE FUNCTION commerce.recompute_collection_members(target_collections bigint[],target_product bigint,native_source uuid)
RETURNS TABLE(collection_id bigint,product_id bigint) LANGUAGE sql VOLATILE AS $membership$
WITH selected AS (
    SELECT c.id,c.sort_order,c.mode,c.sources,c.rules FROM commerce.collections c
    WHERE (0=ANY(target_collections) OR c.id=ANY(target_collections))
), sources AS (
    SELECT c.id,c.sort_order,src AS source FROM selected c CROSS JOIN LATERAL
        jsonb_array_elements(CASE WHEN jsonb_typeof(c.sources)='array' AND jsonb_array_length(c.sources)>0 THEN c.sources
          ELSE jsonb_build_array(jsonb_build_object('rules',c.rules,'product_ids',
            (SELECT coalesce(jsonb_agg(cp.product_id),'[]') FROM commerce.collection_products cp
             WHERE cp.collection_id=c.id AND cp.manual))) END) src
), matches AS (
    SELECT s.id AS collection_id,p.id AS product_id,p.title,p.created_at,s.sort_order,
       bool_or(EXISTS (SELECT FROM jsonb_array_elements_text(nullif(s.source->'product_ids','null'::jsonb)) v WHERE v=p.id::text)) AS manual
    FROM sources s JOIN commerce.products p ON (target_product=0 OR p.id=target_product)
    WHERE NOT EXISTS (SELECT FROM jsonb_array_elements_text(nullif(s.source->'excluded_product_ids','null'::jsonb)) v WHERE v=p.id::text)
      AND (EXISTS (SELECT FROM jsonb_array_elements_text(nullif(s.source->'product_ids','null'::jsonb)) v WHERE v=p.id::text)
        OR (SELECT CASE WHEN s.source#>>'{rules,match}'='any' THEN bool_or(matched) ELSE bool_and(matched) END
            FROM jsonb_array_elements(nullif(s.source#>'{rules,conditions}','null'::jsonb)) condition
            CROSS JOIN LATERAL (SELECT condition->>'field' AS field,condition->>'operator' AS op,lower(trim(condition->>'value')) AS val) c
            CROSS JOIN LATERAL (SELECT CASE c.field
              WHEN 'metafield' THEN (
                SELECT CASE
                  WHEN d.is_list THEN (doc.values_json #> ARRAY[d.namespace,d.key]) ? (condition->>'value')
                  WHEN d.value_type IN ('number_integer','number_decimal') THEN CASE c.op
                    WHEN 'gt' THEN v.val::numeric > c.val::numeric WHEN 'gte' THEN v.val::numeric >= c.val::numeric
                    WHEN 'lt' THEN v.val::numeric < c.val::numeric WHEN 'lte' THEN v.val::numeric <= c.val::numeric
                    ELSE v.val::numeric = c.val::numeric END
                  WHEN d.value_type='date' THEN CASE c.op WHEN 'before' THEN v.val COLLATE "C" < c.val ELSE v.val COLLATE "C" > c.val END
                  ELSE CASE c.op WHEN 'starts_with' THEN starts_with(v.val,condition->>'value')
                    WHEN 'contains' THEN strpos(v.val,condition->>'value')>0 ELSE v.val=condition->>'value' END
                  END
                FROM commerce.native_field_definitions d
                JOIN commerce.native_metafield_documents doc ON doc.owner_type='product' AND doc.owner_id=p.id
                  AND doc.source_id=native_source
                CROSS JOIN LATERAL (SELECT doc.values_json #>> ARRAY[d.namespace,d.key] AS val) v
                WHERE d.owner_type='product' AND d.namespace || '.' || d.key=condition->>'metafield_key')
              WHEN 'title' THEN CASE WHEN c.op IN ('contains','not_contains') THEN strpos(lower(p.title),c.val)>0 ELSE lower(p.title)=c.val END
              WHEN 'vendor' THEN lower(coalesce(p.vendor,''))=c.val
              WHEN 'product_type' THEN lower(coalesce(p.product_type,''))=c.val
              WHEN 'stock_status' THEN coalesce(p.stock_status,'instock')=c.val
              WHEN 'price' THEN CASE WHEN c.op='gt' THEN price.effective>c.val::numeric ELSE price.effective<c.val::numeric END
              WHEN 'on_sale' THEN coalesce(price.on_sale,false)
              WHEN 'tag' THEN EXISTS (SELECT FROM commerce.product_tags t JOIN commerce.product_tag_links l ON l.tag_id=t.id WHERE l.product_id=p.id AND lower(t.name)=c.val)
              WHEN 'brand' THEN EXISTS (SELECT FROM commerce.product_brands t JOIN commerce.product_brand_links l ON l.brand_id=t.id WHERE l.product_id=p.id AND lower(t.name)=c.val)
              ELSE NULL END AS truth
              FROM (SELECT CASE WHEN p.product_kind='variable' THEN min(coalesce(v.sale_price,v.regular_price)) ELSE coalesce(p.sale_price,p.regular_price) END AS effective,
                       CASE WHEN p.product_kind='variable' THEN bool_or(v.sale_price<v.regular_price) ELSE p.sale_price<p.regular_price END AS on_sale
                    FROM commerce.product_variants v WHERE v.product_id=p.id AND v.status='publish') price) m
            CROSS JOIN LATERAL (SELECT coalesce(m.truth <> (c.op IN ('neq','not_contains','is_false')),false) AS matched) result
            WHERE NOT coalesce((condition->>'disabled')::bool,false)))
    GROUP BY s.id,p.id,p.title,p.created_at,s.sort_order
)
, ranked_input AS (
    SELECT * FROM matches
    UNION ALL
    SELECT c.id,p.id,p.title,p.created_at,c.sort_order,l.manual
    FROM selected c JOIN commerce.collection_products l ON l.collection_id=c.id
    JOIN commerce.products p ON p.id=l.product_id
    WHERE target_product<>0 AND l.product_id<>target_product
), members AS (
    SELECT m.*,row_number() OVER (PARTITION BY collection_id ORDER BY
       CASE WHEN sort_order='title_desc' THEN lower(title) END DESC, CASE WHEN sort_order='oldest' THEN created_at END,
       CASE WHEN sort_order='newest' THEN created_at END DESC,lower(title),product_id)::int AS pos FROM ranked_input m
), removed AS (
    DELETE FROM commerce.collection_products l USING selected c WHERE l.collection_id=c.id
      AND NOT EXISTS (SELECT FROM members m WHERE m.collection_id=l.collection_id AND m.product_id=l.product_id)
    RETURNING l.collection_id,l.product_id
), written AS (
INSERT INTO commerce.collection_products AS current(collection_id,product_id,position,manual)
SELECT m.collection_id,m.product_id,m.pos,m.manual FROM members m
ON CONFLICT(collection_id,product_id) DO UPDATE SET position=excluded.position,manual=excluded.manual
WHERE (current.position,current.manual) IS DISTINCT FROM (excluded.position,excluded.manual)
RETURNING current.collection_id,current.product_id
)
SELECT * FROM removed UNION SELECT * FROM written;
$membership$;
REVOKE ALL ON FUNCTION commerce.recompute_collection_members(bigint[],bigint,uuid) FROM PUBLIC;
CREATE TABLE public.media_storage_settings (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    revision uuid NOT NULL,
    backend text NOT NULL CHECK (backend IN ('local', 'r2', 's3')),
    endpoint text NOT NULL,
    region text NOT NULL,
    bucket text NOT NULL,
    public_base_url text NOT NULL,
    path_style boolean NOT NULL,
    sealed_credentials bytea,
    sealing_key_id text,
    state text NOT NULL CHECK (state IN ('active', 'copying', 'failed')),
    copy_cursor text NOT NULL DEFAULT '',
    copy_epoch bigint NOT NULL DEFAULT 0,
    previous jsonb,
    verified_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((sealed_credentials IS NULL) = (sealing_key_id IS NULL)),
    CHECK ((backend = 's3') = (sealed_credentials IS NOT NULL))
);

CREATE INDEX media_files_copy_key_idx ON commerce.media_files (storage_key COLLATE "C", id) WHERE storage_key IS NOT NULL;


CREATE TABLE commerce.forms (
 id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
 handle text NOT NULL UNIQUE CHECK(handle ~ '^[a-z][a-z0-9_-]{0,39}$'),
 title text NOT NULL CHECK(length(title) BETWEEN 1 AND 120),
 fields jsonb NOT NULL CHECK(jsonb_typeof(fields)='array'),
 notify_emails text[] NOT NULL DEFAULT '{}',
 success_message text NOT NULL DEFAULT '',
 status text NOT NULL CHECK(status IN ('active','archived')),
 create_key text NOT NULL UNIQUE, create_digest bytea NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE commerce.form_submissions (
 id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
 form_id bigint NOT NULL REFERENCES commerce.forms ON DELETE CASCADE,
 client_key text, UNIQUE(form_id, client_key),
 values_json jsonb NOT NULL CHECK(jsonb_typeof(values_json)='object'),
 email_normalized text, locale text NOT NULL DEFAULT '', market_id bigint,
 created_at timestamptz NOT NULL DEFAULT now(),
 mail_state text NOT NULL CHECK(mail_state IN ('pending','sent','skipped'))
);
CREATE INDEX form_submissions_form_created_idx ON commerce.form_submissions(form_id,created_at DESC,id DESC);

-- The public-facing role may create only the notification for its new receipt.
-- An offline restore inserts rows directly and never wakes the mail worker.
CREATE FUNCTION commerce.submit_form(p_form bigint, p_fields jsonb, p_values jsonb, p_email text, p_locale text, p_key text)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE receipt bigint; state text;
BEGIN
 INSERT INTO commerce.form_submissions(form_id,values_json,email_normalized,locale,client_key,mail_state)
 SELECT id,p_values,NULLIF(p_email,''),p_locale,NULLIF(p_key,''),CASE WHEN cardinality(notify_emails)>0 THEN 'pending' ELSE 'skipped' END
 FROM commerce.forms WHERE id=p_form AND status='active' AND fields=p_fields
 FOR SHARE
 ON CONFLICT(form_id,client_key) DO NOTHING
 RETURNING id,mail_state INTO receipt,state;
 IF receipt IS NULL AND p_key<>'' THEN
   SELECT -s.id INTO receipt FROM commerce.form_submissions s JOIN commerce.forms f ON f.id=s.form_id
   WHERE s.form_id=p_form AND s.client_key=p_key AND s.values_json=p_values AND f.status='active';
   IF receipt IS NULL AND EXISTS (SELECT FROM commerce.form_submissions WHERE form_id=p_form AND client_key=p_key) THEN
     RAISE EXCEPTION 'intent conflict' USING ERRCODE='23505';
   END IF;
 END IF;
 IF state='pending' THEN
   INSERT INTO public.river_job(kind,queue,args,max_attempts)
   VALUES ('formmail','notifications',jsonb_build_object('submission_id',receipt),25);
   PERFORM pg_notify('public.river_insert','{"queue":"notifications"}');
 END IF;
 RETURN receipt;
END $$;
REVOKE ALL ON FUNCTION commerce.submit_form(bigint,jsonb,jsonb,text,text,text) FROM PUBLIC;

CREATE TABLE public.shipping_provider_connections (
 provider text PRIMARY KEY CHECK (provider IN ('shippo','sendcloud')),
 sealed_credentials bytea NOT NULL,
 sealing_key_id text NOT NULL,
 verified_at timestamptz NOT NULL,
 settings jsonb NOT NULL DEFAULT '{}'
);

CREATE TABLE commerce.shipping_labels (
 id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
 order_id bigint NOT NULL REFERENCES commerce.orders(id) DEFERRABLE INITIALLY DEFERRED,
 fulfillment_id uuid REFERENCES commerce.order_fulfillments(id) DEFERRABLE INITIALLY DEFERRED,
 provider text NOT NULL CHECK (provider IN ('shippo','sendcloud')),
 idempotency_key text NOT NULL UNIQUE,
 attempt integer NOT NULL CHECK (attempt > 0),
 provider_shipment_id text,
 status text NOT NULL CHECK (status IN ('requested','purchased','failed','void_requested','voided')),
 carrier text NOT NULL,
 service text NOT NULL,
 tracking_number text,
 amount_minor bigint CHECK (amount_minor >= 0),
 currency text,
 failure text,
 receipt jsonb NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE NULLS NOT DISTINCT (order_id,fulfillment_id,attempt)
);

CREATE UNIQUE INDEX shipping_labels_active_idx ON commerce.shipping_labels(order_id,fulfillment_id)
 NULLS NOT DISTINCT WHERE status IN ('requested','purchased','void_requested');
CREATE UNIQUE INDEX shipping_labels_client_key_idx ON commerce.shipping_labels(order_id,(receipt->>'client_key')) WHERE receipt ? 'client_key';
CREATE INDEX shipping_labels_pending_idx ON commerce.shipping_labels(updated_at)
 WHERE status IN ('requested','void_requested');

CREATE TABLE commerce.cdn_purge_outbox (
  event_id text PRIMARY KEY DEFAULT gen_random_uuid()::text,
  revision bigint GENERATED ALWAYS AS IDENTITY UNIQUE,
  scope text NOT NULL DEFAULT 'shop' CHECK (scope = 'shop'),
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','delivered','dead')),
  attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  next_attempt_at timestamptz NOT NULL DEFAULT now(),
  last_error text,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX cdn_purge_outbox_due_idx ON commerce.cdn_purge_outbox(next_attempt_at) WHERE status = 'pending';
CREATE INDEX cdn_purge_outbox_backlog_idx ON commerce.cdn_purge_outbox(status, created_at) WHERE status <> 'delivered';

-- Pool startup sets merqa.cdn_purge on hosted writers. Transaction-local coalescing
-- also follows savepoint rollback. NOTIFY is visible only after a successful commit.
CREATE FUNCTION commerce.enqueue_cdn_purge() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
BEGIN
  IF current_setting('merqa.cdn_purge', true) = 'on'
     AND current_setting('merqa.cdn_enqueued', true) IS DISTINCT FROM 'yes' THEN
    INSERT INTO commerce.cdn_purge_outbox DEFAULT VALUES;
    PERFORM set_config('merqa.cdn_enqueued', 'yes', true);
    -- River subscribes to this queue already. The durable wake survives a listener reconnect.
    INSERT INTO public.river_job(kind,queue,args,max_attempts)
    VALUES ('cdn_purge','periodic','{}'::jsonb,25);
    PERFORM pg_notify('public.river_insert','{"queue":"periodic"}');
    PERFORM pg_notify('merqa_cdn_purge', '');
  END IF;
  RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION commerce.enqueue_cdn_purge() FROM PUBLIC;
-- Woo pages suppress native row wakes until the final checkpoint commits.
CREATE TRIGGER cdn_purge_import_completion AFTER UPDATE OF cursor ON public.migrator_runs
  FOR EACH ROW WHEN (NEW.cursor->>'kind' = 'write' AND NEW.cursor->>'state' = 'completed'
      AND OLD.cursor->>'state' IS DISTINCT FROM 'completed')
  EXECUTE FUNCTION commerce.enqueue_cdn_purge();

CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.products
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.product_variants
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.product_options
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.product_brands
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.product_brand_links
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.product_tags
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.product_tag_links
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.catalog_settings
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.catalog_prices
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.price_intervals
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.collections
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.collection_products
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.collection_publications
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.content_entries
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.menus
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.media_files
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.store_settings
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON commerce.translation_fields
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON public.themes
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON public.theme_publications
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON public.store_markets
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON public.stores
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON public.domains
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();

CREATE TABLE public.storefront_code_injection (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    head_html text NOT NULL DEFAULT '' CHECK (length(head_html) <= 65536),
    body_end_html text NOT NULL DEFAULT '' CHECK (length(body_end_html) <= 65536),
    script_origins text[] NOT NULL DEFAULT '{}',
    connect_origins text[] NOT NULL DEFAULT '{}',
    script_hashes text[] NOT NULL DEFAULT '{}',
    style_hashes text[] NOT NULL DEFAULT '{}',
    revision integer NOT NULL DEFAULT 0 CHECK (revision >= 0),
    updated_at timestamptz NOT NULL DEFAULT now(),
    updated_by uuid NOT NULL
);

CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON public.storefront_code_injection
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
-- Klaviyo built-in integration.
CREATE TABLE public.klaviyo_settings (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    sealed_api_key bytea NOT NULL CHECK (octet_length(sealed_api_key) > 0),
    sealing_key_id text NOT NULL,
    account_name text NOT NULL DEFAULT '',
    list_id text,
    enabled boolean NOT NULL,
    verified_at timestamptz NOT NULL
);
CREATE TABLE public.klaviyo_deliveries (
    event_id text PRIMARY KEY,
    customer_id bigint NOT NULL,
    kind text NOT NULL,
    payload jsonb NOT NULL,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','retrying','delivered','dead')),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    last_error text,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);
CREATE INDEX klaviyo_deliveries_due_idx ON public.klaviyo_deliveries(next_attempt_at) WHERE status IN ('pending','retrying');
CREATE INDEX klaviyo_deliveries_customer_idx ON public.klaviyo_deliveries(customer_id) WHERE status IN ('pending','retrying');
CREATE FUNCTION public.klaviyo_cancel_customer() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
BEGIN
    UPDATE public.klaviyo_deliveries SET status='dead', last_error='consent_withdrawn', finished_at=now(),updated_at=now()
      WHERE customer_id=OLD.id AND status IN ('pending','retrying');
    RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION public.klaviyo_cancel_customer() FROM PUBLIC;
CREATE TRIGGER klaviyo_customer_consent AFTER UPDATE OF accepts_marketing,email ON commerce.customers
    FOR EACH ROW WHEN (NEW.accepts_marketing IS NOT TRUE OR NEW.email IS DISTINCT FROM OLD.email) EXECUTE FUNCTION public.klaviyo_cancel_customer();
CREATE TRIGGER klaviyo_customer_deleted AFTER DELETE ON commerce.customers
    FOR EACH ROW EXECUTE FUNCTION public.klaviyo_cancel_customer();
CREATE FUNCTION public.klaviyo_cancel_settings() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
BEGIN
    UPDATE public.klaviyo_deliveries SET status='dead', last_error=CASE WHEN TG_OP='DELETE' THEN 'disconnected' ELSE 'connection_changed' END, finished_at=now(),updated_at=now()
      WHERE status IN ('pending','retrying');
    RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION public.klaviyo_cancel_settings() FROM PUBLIC;
CREATE TRIGGER klaviyo_settings_changed AFTER UPDATE OR DELETE ON public.klaviyo_settings
    FOR EACH ROW EXECUTE FUNCTION public.klaviyo_cancel_settings();

-- Email identity survives between confirmation and registration of a customer account.
CREATE TABLE public.marketing_subscriptions (
    id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
    email text NOT NULL UNIQUE CHECK (email = lower(btrim(email)) AND email <> ''),
    customer_id bigint REFERENCES commerce.customers(id) ON DELETE CASCADE,
    confirmed_at timestamptz,
    requested_at timestamptz NOT NULL DEFAULT now(),
    confirmation_digest bytea UNIQUE,
    unsubscribe_digest bytea UNIQUE,
    browser_digest bytea UNIQUE,
    CHECK (confirmed_at IS NULL OR confirmation_digest IS NULL)
);
CREATE INDEX marketing_subscriptions_request_idx ON public.marketing_subscriptions(requested_at);
CREATE INDEX marketing_subscriptions_customer_idx ON public.marketing_subscriptions(customer_id) WHERE customer_id IS NOT NULL;
ALTER TABLE public.klaviyo_deliveries ALTER COLUMN customer_id DROP NOT NULL;
ALTER TABLE public.klaviyo_deliveries ADD COLUMN subscription_id bigint;
ALTER TABLE public.klaviyo_deliveries ADD CHECK (customer_id IS NOT NULL OR subscription_id IS NOT NULL);
CREATE INDEX klaviyo_delivery_subscription_idx ON public.klaviyo_deliveries(subscription_id) WHERE status IN ('pending','retrying');
CREATE FUNCTION public.marketing_bind_customer() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
BEGIN
    IF TG_OP='UPDATE' AND NEW.email IS DISTINCT FROM OLD.email THEN
        DELETE FROM public.marketing_subscriptions WHERE customer_id=OLD.id;
    END IF;
    UPDATE public.marketing_subscriptions SET customer_id=NEW.id
      WHERE email=lower(btrim(NEW.email)) AND customer_id IS NULL AND confirmed_at IS NOT NULL;
    RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION public.marketing_bind_customer() FROM PUBLIC;
CREATE TRIGGER marketing_bind_customer AFTER INSERT OR UPDATE OF email ON commerce.customers
    FOR EACH ROW EXECUTE FUNCTION public.marketing_bind_customer();
CREATE FUNCTION public.marketing_withdraw_customer() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
BEGIN
    DELETE FROM public.marketing_subscriptions WHERE customer_id=NEW.id AND confirmed_at IS NOT NULL;
    RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION public.marketing_withdraw_customer() FROM PUBLIC;
CREATE TRIGGER marketing_withdraw_customer AFTER UPDATE OF accepts_marketing ON commerce.customers
    FOR EACH ROW WHEN (NEW.accepts_marketing IS FALSE) EXECUTE FUNCTION public.marketing_withdraw_customer();
CREATE FUNCTION public.marketing_cancel_subscription() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
BEGIN
    UPDATE public.klaviyo_deliveries SET status='dead',last_error='consent_withdrawn',updated_at=now(),finished_at=now()
      WHERE (subscription_id=OLD.id OR customer_id=OLD.customer_id) AND status IN ('pending','retrying');
    RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION public.marketing_cancel_subscription() FROM PUBLIC;
CREATE TRIGGER marketing_cancel_subscription AFTER DELETE ON public.marketing_subscriptions
    FOR EACH ROW EXECUTE FUNCTION public.marketing_cancel_subscription();

-- A native checkout and its ledger receipt can observe the same transition in either order.
CREATE UNIQUE INDEX order_checkout_publication ON commerce.order_operation_receipts(order_id,action)
    WHERE action IN ('publish.order.created','publish.order.paid');

-- Snapshot a consent-admitted order's allocations at enqueue time. Producers
-- retain their write-only access to allocations; this trigger returns no read API.
CREATE FUNCTION commerce.snapshot_klaviyo_discounts() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE
    allocations jsonb;
BEGIN
    SELECT jsonb_agg(jsonb_build_object('rule_id',t.discount_id,'rule_name',d.title,
            'code',c.code,'amount_minor',t.amount_minor) ORDER BY t.discount_id)
      INTO allocations
      FROM (
          SELECT a.discount_id,sum(a.amount_minor) AS amount_minor
          FROM commerce.order_lines l JOIN commerce.order_discount_allocations a ON a.order_line_id=l.id
          WHERE l.order_id=(NEW.payload->>'order_id')::bigint GROUP BY a.discount_id
      ) t
      JOIN commerce.discounts d ON d.id=t.discount_id
      LEFT JOIN commerce.discount_redemptions r ON r.discount_id=t.discount_id AND r.order_id=(NEW.payload->>'order_id')::bigint
      LEFT JOIN commerce.discount_codes c ON c.id=r.code_id;
    IF allocations IS NOT NULL THEN
        NEW.payload := NEW.payload || jsonb_build_object('discount_allocations',allocations);
    END IF;
    RETURN NEW;
END;
$$;
REVOKE ALL ON FUNCTION commerce.snapshot_klaviyo_discounts() FROM PUBLIC;
CREATE TRIGGER klaviyo_snapshot_discounts BEFORE INSERT ON public.klaviyo_deliveries
    FOR EACH ROW WHEN (NEW.kind IN ('order.created','order.placed','order.paid','order.fulfilled'))
    EXECUTE FUNCTION commerce.snapshot_klaviyo_discounts();

CREATE FUNCTION commerce.publish_native_order(topic text, order_id bigint, event uuid, occurred timestamptz, publication text)
RETURNS void LANGUAGE plpgsql SET search_path=pg_catalog AS $$
DECLARE
    purchase record;
    recipient text;
    envelope jsonb;
    admitted boolean := false;
    first_decision boolean := true;
    bus_topic text := topic;
BEGIN
    IF publication NOT IN ('native','ledger','klaviyo') THEN RAISE EXCEPTION 'unsupported publication'; END IF;
    IF topic NOT IN ('order.created','order.paid','order.fulfilled') THEN RAISE EXCEPTION 'unsupported native order event'; END IF;
    SELECT o.checkout_id,o.customer_id,o.checkout_marketing_until,o.number,o.total_amount,o.currency INTO purchase
    FROM commerce.orders o WHERE o.id=order_id;
    IF publication <> 'native' AND purchase.checkout_id IS NOT NULL AND topic IN ('order.created','order.paid') THEN
        INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
            VALUES(order_id,event,'publish.'||topic,'completed','{}') ON CONFLICT DO NOTHING;
        first_decision := FOUND;
    END IF;

    -- Serialize with disconnect and withdrawal. Only the identity goes on the shared bus.
    PERFORM pg_advisory_xact_lock_shared(hashtextextended('klaviyo_settings',0));
    IF first_decision AND purchase.customer_id IS NOT NULL AND (purchase.checkout_id IS NULL OR purchase.checkout_marketing_until > statement_timestamp())
       AND EXISTS(SELECT FROM public.klaviyo_settings WHERE enabled) THEN
        SELECT c.email INTO recipient FROM commerce.customers c WHERE c.id=purchase.customer_id
          AND c.email IS NOT NULL AND c.email <> '' AND (c.accepts_marketing OR EXISTS(
            SELECT FROM public.marketing_subscriptions s WHERE s.customer_id=c.id AND s.email=lower(btrim(c.email))
              AND s.confirmed_at IS NOT NULL)) FOR SHARE OF c;
    END IF;
    IF recipient IS NOT NULL THEN
        INSERT INTO public.klaviyo_deliveries(event_id,customer_id,kind,payload)
            VALUES(event::text,purchase.customer_id,topic,jsonb_build_object('email',recipient,'order_id',order_id,
                'occurred_at',occurred,'number',purchase.number,'total',purchase.total_amount::text,'currency',purchase.currency));
        admitted := true;
    END IF;
    -- Online checkout can commit before Payments has its authoritative fact.
    -- Wake Jobs for its accepted row now. Only the ledger emits the public order event.
    IF publication = 'klaviyo' THEN
        IF NOT admitted THEN RETURN; END IF;
        bus_topic := 'klaviyo.delivery_requested';
    END IF;
    IF publication = 'ledger' OR admitted OR EXISTS(SELECT FROM public.app_event_applications WHERE topic=ANY(topics)) THEN
        envelope := jsonb_build_object('version',1,'id',event,'store_id',(SELECT store_id FROM public.store_identity),
            'time',occurred,'type',bus_topic,'origin','platform','klaviyo_evaluated',true,
            'resource',jsonb_build_object('kind','order','id',order_id::text));
        INSERT INTO public.watermill_platform_events(uuid,payload,metadata,transaction_id)
            VALUES(event::text,envelope,'{}',pg_current_xact_id());
    END IF;
END;
$$;
REVOKE ALL ON FUNCTION commerce.publish_native_order(text,bigint,uuid,timestamptz,text) FROM PUBLIC;

-- Jobs can wake marketing only for a settled checkout. It cannot append arbitrary bus messages.
CREATE FUNCTION commerce.publish_settled_checkout(bigint) RETURNS void
LANGUAGE sql SECURITY DEFINER SET search_path=pg_catalog AS $$
    SELECT commerce.publish_native_order('order.paid',o.id,gen_random_uuid(),statement_timestamp(),'klaviyo')
    FROM commerce.orders o WHERE o.id=$1 AND o.checkout_id IS NOT NULL AND o.paid_at IS NOT NULL AND o.funds_state='paid';
$$;
REVOKE ALL ON FUNCTION commerce.publish_settled_checkout(bigint) FROM PUBLIC;


CREATE TABLE commerce.payment_reconciliation_runs (
 id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
 provider text NOT NULL CHECK(provider IN ('stripe','paypal')),
 mode text NOT NULL CHECK(mode IN ('test','live')), merchant text NOT NULL,
 window_start timestamptz NOT NULL, window_end timestamptz NOT NULL CHECK(window_end > window_start),
 status text NOT NULL CHECK(status IN ('running','completed','failed')), failure text,
 started_at timestamptz NOT NULL DEFAULT now(), finished_at timestamptz,
 CHECK((status='running') = (finished_at IS NULL))
);
CREATE UNIQUE INDEX reconciliation_one_running ON commerce.payment_reconciliation_runs(provider,mode,merchant) WHERE status='running';
CREATE INDEX reconciliation_last_run ON commerce.payment_reconciliation_runs(provider,mode,merchant,id DESC);
CREATE TABLE commerce.payment_reconciliation_findings (
 id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
 provider text NOT NULL CHECK(provider IN ('stripe','paypal')),
 mode text NOT NULL CHECK(mode IN ('test','live')), merchant text NOT NULL,
 provider_txn_id text NOT NULL, kind text NOT NULL CHECK(kind IN ('missing_in_ledger','missing_at_provider','amount','currency','status')),
 ledger_ref text, expected jsonb, actual jsonb, occurred_at timestamptz NOT NULL,
 status text NOT NULL DEFAULT 'open' CHECK(status IN ('open','acknowledged','auto_closed')),
 mail_pending boolean NOT NULL DEFAULT true, first_seen_at timestamptz NOT NULL DEFAULT now(), last_seen_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(provider,mode,merchant,provider_txn_id,kind)
);
CREATE FUNCTION commerce.request_payment_reconciliation() RETURNS void
LANGUAGE sql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
INSERT INTO commerce.payment_reconciliation_runs(provider,mode,merchant,window_start,window_end,status)
SELECT DISTINCT provider,mode,merchant,date_trunc('second',now())-interval '7 days',
date_trunc('second',now())-CASE provider WHEN 'paypal' THEN interval '3 hours' ELSE interval '1 hour' END,'running'
FROM commerce.payment_grants WHERE provider IN ('stripe','paypal') AND ended IS NULL AND sealed IS NOT NULL
ON CONFLICT(provider,mode,merchant) WHERE status='running' DO NOTHING;
$$;
REVOKE ALL ON FUNCTION commerce.request_payment_reconciliation() FROM PUBLIC;
COMMIT;
