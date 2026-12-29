-- previous-release: 91cd8b31836ef6e7ca510d9a54ff1b46bcaf7c47
-- Only a fully projected deposit gives up the active checkout slot. Retain
-- the original single active purchase fence across arbitrary quote revisions.
DROP INDEX commerce.checkout_open_purchase;
CREATE UNIQUE INDEX checkout_open_purchase ON commerce.checkout_attempts USING btree (checkout_id) WHERE projection <> 'deposit_received' AND ((funds <> ALL (ARRAY['failed'::text, 'cancelled'::text])) OR (stock <> ALL (ARRAY['none'::text, 'released'::text])) OR (projection = 'mismatch'::text));
ALTER TABLE commerce.checkout_attempts DROP CONSTRAINT checkout_attempts_projection_check,
 ADD CONSTRAINT checkout_attempts_projection_check CHECK ((projection = ANY (ARRAY['deposit_received'::text,'absent'::text, 'checkout-draft'::text, 'pending'::text, 'on-hold'::text, 'paid'::text, 'failed'::text, 'cancelled'::text, 'mismatch'::text])));


-- Return only the part which may be offered. Never expose another buyer's
-- tender, a provider secret, a dispute record or an unbound capture.
CREATE FUNCTION commerce.company_card_part(target bigint) RETURNS text
LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
 SELECT CASE WHEN b->>'deposit_received'='true' THEN 'balance' ELSE 'deposit' END
 FROM commerce.orders o CROSS JOIN LATERAL (SELECT o.business_purchase AS b) purchase
 WHERE o.id=target AND o.source IN ('admin','storefront') AND o.customer_id>0
 AND (o.order_state IN ('pending','failed') OR
      (b->>'deposit_received'='true' AND o.order_state IN ('processing','completed')))
 AND o.funds_state='unpaid' AND o.paid_at IS NULL
 AND o.cancelled_at IS NULL AND coalesce(cardinality(o.fulfillment_holds),0)=0
 AND coalesce(o.refunded_total,0)=0 AND o.price_decimals IN (0,2,3)
 AND coalesce(o.payment_method,'') IN ('','manual','company_terms','merqa_stripe')
 AND b->>'review'='false' AND b->>'terms' IN ('7','15','30','45','60','90')
 AND b->>'location_id' ~ '^[1-9][0-9]*$' AND b->>'deposit_percent' ~ '^[1-9][0-9]?$'
 AND CASE WHEN b->>'deposit_amount' ~ '^[0-9]{1,12}([.][0-9]{1,3})?$'
           AND b->>'balance_amount' ~ '^[0-9]{1,12}([.][0-9]{1,3})?$' THEN
   (b->>'deposit_amount')::numeric>0 AND (b->>'balance_amount')::numeric>0
   AND round((b->>'deposit_amount')::numeric,o.price_decimals)=(b->>'deposit_amount')::numeric
   AND round((b->>'balance_amount')::numeric,o.price_decimals)=(b->>'balance_amount')::numeric
   AND (b->>'deposit_amount')::numeric+(b->>'balance_amount')::numeric=o.total_amount
   ELSE false END
 AND EXISTS(SELECT FROM commerce.order_lines l WHERE l.order_id=o.id)
 AND NOT EXISTS(SELECT FROM commerce.purchase_cycles y WHERE y.order_id=o.id)
 AND (b->>'deposit_received'='true' OR NOT EXISTS(
   SELECT FROM commerce.order_fulfillments f WHERE f.order_id=o.id AND f.status IS DISTINCT FROM 'reversed'))
 AND NOT EXISTS(SELECT FROM commerce.disputed_orders d WHERE d.order_id=o.id)
 AND NOT EXISTS(SELECT FROM commerce.payment_captures c JOIN commerce.payment_refunds r ON r.receipt_id=c.id
                WHERE c.woo_order_id=o.id AND r.state<>'failed')
 AND CASE WHEN b ? 'deposit_reference' THEN
   b->>'deposit_received'='true' AND o.payment_method='merqa_stripe'
   AND b->>'deposit_reference'=o.provider_reference AND EXISTS(
    SELECT FROM commerce.payment_captures c JOIN commerce.checkout_attempts a USING(checkout_id,quote_revision,attempt_id)
    WHERE c.woo_order_id=o.id AND c.checkout_id=o.checkout_id::text AND c.payment_reference=o.provider_reference
    AND c.currency=o.currency AND c.currency_scale=o.price_decimals AND a.projection='deposit_received'
    AND a.funds='captured' AND a.provider_ref=c.payment_reference AND a.quote_revision=1
    AND a.frozen_quote#>>'{Quote,payment_part}'='deposit'
    AND c.captured_minor=(b->>'deposit_amount')::numeric*power(10::numeric,o.price_decimals)
    AND EXISTS(SELECT FROM commerce.payment_grants g WHERE g.provider='stripe'
        AND (g.mode,g.source,g.merchant)=(a.mode,a.source,a.merchant)
        AND g.checkout_selection='selected' AND g.ended IS NULL AND NOT g.enrollment_pending AND g.sealed IS NOT NULL))
 ELSE coalesce(o.provider_reference,'')='' END
$$;
REVOKE ALL ON FUNCTION commerce.company_card_part(bigint) FROM PUBLIC;

CREATE OR REPLACE FUNCTION commerce.bind_native_checkout() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE o record; a record; fresh boolean; part text;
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
    EXECUTE format('SELECT id,order_state,funds_state,payment_method,price_decimals,currency,business_purchase FROM %I.orders WHERE checkout_id=$1::uuid ORDER BY id DESC LIMIT 1 FOR SHARE',TG_TABLE_SCHEMA)
        INTO o USING NEW.checkout_id;
    IF o.id IS NULL OR o.funds_state IS DISTINCT FROM 'unpaid' OR (o.order_state NOT IN ('pending','failed')
      AND NOT (o.order_state IN ('processing','completed') AND o.business_purchase ? 'deposit_amount')) THEN
        RAISE EXCEPTION 'checkout has no payable native order' USING ERRCODE='check_violation';
    END IF;
    IF o.business_purchase ? 'deposit_amount' OR NEW.frozen_quote#>>'{Quote,payment_part}' IS NOT NULL THEN
        part:=commerce.company_card_part(o.id);
        IF part IS NULL OR NEW.provider<>'stripe' OR o.payment_method IS DISTINCT FROM 'merqa_stripe'
          OR NEW.frozen_quote#>>'{Quote,payment_part}' IS DISTINCT FROM part
          OR NEW.quote_revision<>(CASE WHEN part='deposit' THEN 1 ELSE 2 END)
          OR NEW.frozen_quote#>>'{Quote,currency}' IS DISTINCT FROM o.currency
          OR (NEW.frozen_quote->>'Scale')::int IS DISTINCT FROM o.price_decimals
          OR (NEW.frozen_quote->>'Minor')::numeric IS DISTINCT FROM
              (o.business_purchase->>(part||'_amount'))::numeric*power(10::numeric,o.price_decimals)
          OR EXISTS(SELECT FROM commerce.checkout_attempts x WHERE x.checkout_id=NEW.checkout_id
                   AND x.frozen_quote->>'TenderDigest'=NEW.frozen_quote->>'TenderDigest') THEN
            RAISE EXCEPTION 'company payment does not match the outstanding instalment' USING ERRCODE='check_violation';
        END IF;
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
    IF part='balance' AND a.quote_revision=1 AND a.woo_order_id=o.id AND a.woo_site IS NULL
      AND (a.funds,a.stock,a.projection)=('captured','deducted','deposit_received')
      AND a.provider_ref=o.business_purchase->>'deposit_reference' AND NEW.attempt_id=a.attempt_id+1
      AND a.mode=NEW.mode AND a.merchant=NEW.merchant AND a.source=NEW.source THEN
        RETURN NEW;
    END IF;
    IF a.woo_site IS NOT NULL OR (part IS NOT NULL AND NEW.quote_revision<>a.quote_revision) OR a.woo_order_id IS DISTINCT FROM o.id OR a.order_version IS NULL OR NEW.attempt_id<>a.attempt_id+1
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


-- Serialize refund admission with balance admission on the same native order.
-- A provider capture alone is insufficient: the matching order posting must
-- already have been witnessed, and there may be no second charge in flight.
CREATE FUNCTION commerce.bind_company_card_refund() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE receipt record; o record;
BEGIN
 SELECT c.*,a.frozen_quote#>>'{Quote,payment_part}' AS part,a.projection
 INTO receipt FROM commerce.payment_captures c
 JOIN commerce.checkout_attempts a USING(checkout_id,quote_revision,attempt_id)
 WHERE c.id=NEW.receipt_id;
 IF receipt.part IS NULL THEN RETURN NEW; END IF;
 SELECT * INTO o FROM commerce.orders WHERE id=receipt.woo_order_id FOR NO KEY UPDATE;
 IF o.id IS NULL OR o.checkout_id::text IS DISTINCT FROM receipt.checkout_id
   OR receipt.woo_hold_reasons IS NULL OR receipt.currency IS DISTINCT FROM o.currency
   OR receipt.currency_scale IS DISTINCT FROM o.price_decimals
   OR receipt.part NOT IN ('deposit','balance')
   OR receipt.projection IS DISTINCT FROM (CASE WHEN receipt.part='deposit' THEN 'deposit_received' ELSE 'paid' END)
   OR receipt.payment_reference IS DISTINCT FROM (CASE WHEN receipt.part='deposit' THEN o.business_purchase->>'deposit_reference' ELSE o.provider_reference END)
   OR receipt.captured_minor IS DISTINCT FROM (o.business_purchase->>(receipt.part||'_amount'))::numeric*power(10::numeric,o.price_decimals)
   OR EXISTS(SELECT FROM commerce.checkout_attempts a WHERE a.checkout_id=receipt.checkout_id
       AND a.quote_revision=2 AND a.projection NOT IN ('failed','cancelled','paid') AND a.funds<>'cancelled')
 THEN RAISE EXCEPTION 'unsettled company instalment' USING ERRCODE='check_violation',CONSTRAINT='company_card_refund'; END IF;
 RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.bind_company_card_refund() FROM PUBLIC;
CREATE TRIGGER bind_company_card_refund BEFORE INSERT ON commerce.payment_refunds
 FOR EACH ROW EXECUTE FUNCTION commerce.bind_company_card_refund();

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
   SELECT coalesce((SELECT sum(((c.original_lines->l.id::text->>'net')::numeric+
        coalesce((SELECT sum(t.value::numeric) FROM jsonb_each_text(
           nullif(c.original_lines->l.id::text->'taxes','null'::jsonb)) t),0))
        /power(10::numeric,c.currency_scale))
      FROM commerce.payment_captures c
      WHERE c.woo_order_id=o.id AND c.checkout_id=o.checkout_id::text
        AND (c.payment_reference=o.provider_reference OR c.payment_reference=o.business_purchase->>'deposit_reference')
        AND (NOT (o.business_purchase ? 'deposit_amount') OR o.business_purchase ? 'deposit_reference')
        AND c.currency=o.currency
        AND c.currency_scale=o.price_decimals AND c.original_lines IS NOT NULL),
      round(coalesce(l.total_net,0),coalesce(o.price_decimals,6))+
      round(coalesce(l.total_tax,0),coalesce(o.price_decimals,6))) AS gross
 ) basis) x;
CREATE OR REPLACE FUNCTION commerce.checkout_fulfillment_source(uuid) RETURNS jsonb
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    RETURN (
 SELECT jsonb_build_object('Store', ( SELECT store_identity.store_id
            FROM public.store_identity), 'Checkout', a.checkout_id, 'Revision', a.quote_revision, 'Attempt', a.attempt_id, 'Order', a.woo_order_id, 'Version', c.order_version, 'Currency', c.currency, 'Captured', c.captured_minor, 'Scale', c.currency_scale, 'Payment', c.payment_reference, 'Refunds', COALESCE(r.ids, '[]'::jsonb), 'Projected', COALESCE(r.projected, (0)::numeric), 'receipt', c.id, 'prepare', j.command_id, 'recorded_at', date_trunc('second'::text, c.recorded_at)) AS jsonb_build_object
    FROM (((commerce.checkout_attempts a
      JOIN commerce.payment_captures c ON (((c.checkout_id = a.checkout_id) AND (c.quote_revision = a.quote_revision) AND (c.attempt_id = a.attempt_id) AND (c.woo_order_id = a.woo_order_id) AND (c.payment_reference = a.provider_ref))))
      JOIN commerce.checkout_commands j ON (((j.checkout_id = a.checkout_id) AND (j.quote_revision = a.quote_revision) AND (j.attempt_id = a.attempt_id) AND (j.operation = 'prepare'::text) AND (j.state = 'completed'::text))))
      LEFT JOIN LATERAL ( SELECT sum(f.amount_minor) AS projected,
             jsonb_agg(f.woo_refund_id ORDER BY f.woo_refund_id) AS ids
            FROM commerce.payment_refunds f
           WHERE ((f.receipt_id = c.id) AND (f.state = 'projected'::text))) r ON (true))
   WHERE (a.frozen_quote#>>'{Quote,payment_part}' IS NULL OR NOT EXISTS(
     SELECT FROM commerce.payment_captures sibling WHERE sibling.checkout_id=c.checkout_id AND sibling.id<>c.id
       AND (jsonb_path_exists(sibling.disputes,'$.* ? (@ != "cleared")') OR sibling.woo_hold_reasons IS DISTINCT FROM '{}'::text[]
        OR EXISTS(SELECT FROM commerce.payment_refunds sr WHERE sr.receipt_id=sibling.id AND sr.state IN ('pending','confirmed')))))
    AND ((a.completion_claim = $1) AND (a.completion_due > statement_timestamp()) AND (a.native_completed_at IS NULL) AND (a.eligibility = 'eligible'::text) AND (a.stock = 'deducted'::text) AND (a.projection = 'paid'::text) AND (a.funds = ANY (ARRAY['captured'::text, 'partially_refunded'::text])) AND (NOT jsonb_path_exists(c.disputes, '$.*?(@ != "cleared")'::jsonpath)) AND (c.woo_hold_reasons = '{}'::text[]) AND ((c.captured_minor)::numeric > COALESCE(r.projected, (0)::numeric)) AND (NOT (EXISTS ( SELECT
            FROM commerce.payment_refunds f
           WHERE ((f.receipt_id = c.id) AND (f.state = ANY (ARRAY['pending'::text, 'confirmed'::text])))))) AND (NOT (EXISTS ( SELECT
            FROM public.store_exit e
           WHERE (e.phase <> 'connected'::text)))))
);
