-- previous-release: 91cd8b31836ef6e7ca510d9a54ff1b46bcaf7c47
DO $$ BEGIN
 IF EXISTS(SELECT FROM commerce.checkout_attempts WHERE frozen_quote#>>'{Quote,payment_part}' IS NOT NULL)
 THEN RAISE EXCEPTION 'previous schema cannot represent company card receipts'; END IF;
END $$;
DROP INDEX commerce.checkout_open_purchase;
CREATE UNIQUE INDEX checkout_open_purchase ON commerce.checkout_attempts USING btree (checkout_id) WHERE ((funds <> ALL (ARRAY['failed'::text, 'cancelled'::text])) OR (stock <> ALL (ARRAY['none'::text, 'released'::text])) OR (projection = 'mismatch'::text));
ALTER TABLE commerce.checkout_attempts DROP CONSTRAINT checkout_attempts_projection_check,
 ADD CONSTRAINT checkout_attempts_projection_check CHECK ((projection = ANY (ARRAY['absent'::text, 'checkout-draft'::text, 'pending'::text, 'on-hold'::text, 'paid'::text, 'failed'::text, 'cancelled'::text, 'mismatch'::text])));

CREATE OR REPLACE FUNCTION commerce.bind_native_checkout() RETURNS trigger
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

DROP FUNCTION commerce.company_card_part(bigint);

DROP TRIGGER bind_company_card_refund ON commerce.payment_refunds;
DROP FUNCTION commerce.bind_company_card_refund();

CREATE OR REPLACE VIEW commerce.download_access AS
 SELECT x.*, (x.eligible AND (x.expires IS NULL OR x.expires>statement_timestamp())
 AND (x.max_downloads=0 OR x.used<x.max_downloads)) AS available
 FROM (SELECT g.*,l.order_id,l.title,l.product_id,o.customer_id,o.number,f.name,f.bytes,
 greatest(g.extended_until,o.paid_at + NULLIF(g.lifetime_days,0)*interval '1 day') AS expires,
 coalesce(o.funds_state IN ('paid','captured','partially_refunded') AND o.paid_at IS NOT NULL
 AND o.order_state NOT IN ('cancelled','failed','draft','checkout-draft')
 AND o.cancelled_at IS NULL AND g.revoked_at IS NULL
 AND (o.payment_method IS DISTINCT FROM 'merqa_test' OR EXISTS (
   SELECT FROM public.stores WHERE samples_installed AND password_enabled AND sample_payment
 ))
 AND NOT ('dispute'=ANY(coalesce(o.fulfillment_holds,'{}')))
 AND NOT EXISTS(SELECT FROM commerce.disputed_orders d WHERE d.order_id=o.id)
 AND (coalesce(o.total_amount,0)<=0 OR coalesce(o.refunded_total,0)<o.total_amount)
 AND (SELECT coalesce(sum(a.quantity),0)<l.quantity AND
       (basis.gross<=0 OR coalesce(sum(a.net+a.tax),0)<basis.gross)
      FROM commerce.order_refund_allocations a WHERE a.line_id=l.id),false) AS eligible
 FROM commerce.download_grants g JOIN commerce.order_lines l ON l.id=g.line_id
 JOIN commerce.orders o ON o.id=l.order_id JOIN commerce.digital_files f ON f.id=g.file_id
 -- Refund entitlement follows the actual captured cents, including any
 -- residual assigned between two taxes or between different lines.
 CROSS JOIN LATERAL (
   SELECT coalesce((SELECT ((c.original_lines->l.id::text->>'net')::numeric+
        coalesce((SELECT sum(t.value::numeric) FROM jsonb_each_text(
           nullif(c.original_lines->l.id::text->'taxes','null'::jsonb)) t),0))
        /power(10::numeric,c.currency_scale)
      FROM commerce.payment_captures c
      WHERE c.woo_order_id=o.id AND c.checkout_id=o.checkout_id::text
        AND c.payment_reference=o.provider_reference AND c.currency=o.currency
        AND c.currency_scale=o.price_decimals AND c.original_lines IS NOT NULL),
      round(coalesce(l.total_net,0),coalesce(o.price_decimals,6))+
      round(coalesce(l.total_tax,0),coalesce(o.price_decimals,6))) AS gross
 ) basis) x;
CREATE OR REPLACE FUNCTION commerce.checkout_fulfillment_source(uuid) RETURNS jsonb
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    BEGIN ATOMIC
 SELECT jsonb_build_object('Store', ( SELECT store_identity.store_id
            FROM public.store_identity), 'Checkout', a.checkout_id, 'Revision', a.quote_revision, 'Attempt', a.attempt_id, 'Order', a.woo_order_id, 'Version', c.order_version, 'Currency', c.currency, 'Captured', c.captured_minor, 'Scale', c.currency_scale, 'Payment', c.payment_reference, 'Refunds', COALESCE(r.ids, '[]'::jsonb), 'Projected', COALESCE(r.projected, (0)::numeric), 'receipt', c.id, 'prepare', j.command_id, 'recorded_at', date_trunc('second'::text, c.recorded_at)) AS jsonb_build_object
    FROM (((commerce.checkout_attempts a
      JOIN commerce.payment_captures c ON (((c.checkout_id = a.checkout_id) AND (c.quote_revision = a.quote_revision) AND (c.attempt_id = a.attempt_id) AND (c.woo_order_id = a.woo_order_id) AND (c.payment_reference = a.provider_ref))))
      JOIN commerce.checkout_commands j ON (((j.checkout_id = a.checkout_id) AND (j.quote_revision = a.quote_revision) AND (j.attempt_id = a.attempt_id) AND (j.operation = 'prepare'::text) AND (j.state = 'completed'::text))))
      LEFT JOIN LATERAL ( SELECT sum(f.amount_minor) AS projected,
             jsonb_agg(f.woo_refund_id ORDER BY f.woo_refund_id) AS ids
            FROM commerce.payment_refunds f
           WHERE ((f.receipt_id = c.id) AND (f.state = 'projected'::text))) r ON (true))
   WHERE ((a.completion_claim = $1) AND (a.completion_due > statement_timestamp()) AND (a.native_completed_at IS NULL) AND (a.eligibility = 'eligible'::text) AND (a.stock = 'deducted'::text) AND (a.projection = 'paid'::text) AND (a.funds = ANY (ARRAY['captured'::text, 'partially_refunded'::text])) AND (NOT jsonb_path_exists(c.disputes, '$.*?(@ != "cleared")'::jsonpath)) AND (c.woo_hold_reasons = '{}'::text[]) AND ((c.captured_minor)::numeric > COALESCE(r.projected, (0)::numeric)) AND (NOT (EXISTS ( SELECT
            FROM commerce.payment_refunds f
           WHERE ((f.receipt_id = c.id) AND (f.state = ANY (ARRAY['pending'::text, 'confirmed'::text])))))) AND (NOT (EXISTS ( SELECT
            FROM public.store_exit e
           WHERE (e.phase <> 'connected'::text)))));
END;
