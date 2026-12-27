-- previous-release: 86c9c159ce596808336c650eb13e5f8fca99329e
-- The profile is the only binding. An email change preserves the subject.
-- Erasing the profile severs the link without discarding global usage.
ALTER TABLE commerce.customers
    ADD COLUMN discount_subject_id uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE;

CREATE FUNCTION commerce.keep_discount_subject() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF NEW.discount_subject_id IS DISTINCT FROM OLD.discount_subject_id THEN
        RAISE EXCEPTION 'discount subject is immutable' USING ERRCODE='check_violation';
    END IF;
    RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.keep_discount_subject() FROM PUBLIC;
CREATE TRIGGER keep_discount_subject BEFORE UPDATE OF discount_subject_id ON commerce.customers
FOR EACH ROW EXECUTE FUNCTION commerce.keep_discount_subject();

ALTER TABLE commerce.discount_redemptions
    ADD COLUMN subject_id uuid REFERENCES commerce.customers(discount_subject_id) ON DELETE SET NULL,
    ADD COLUMN identity_review boolean NOT NULL DEFAULT false,
    ADD COLUMN quota_review boolean NOT NULL DEFAULT false;
-- Never link through today's address alone. The recorded order must own the
-- profile and the original guest snapshot must corroborate the old key.
UPDATE commerce.discount_redemptions r SET subject_id=c.discount_subject_id
FROM commerce.orders o JOIN commerce.customers c ON c.id=o.customer_id
WHERE r.order_id=o.id AND (
    r.customer_key='customer:' || c.id::text OR
    (o.guest_checkout AND lower(btrim(o.billing_address->>'email'))=lower(c.email)
     AND c.email<>'' AND r.customer_key='email:' || lower(c.email))
);
UPDATE commerce.discount_redemptions SET identity_review=true WHERE subject_id IS NULL;
ALTER TABLE commerce.discount_redemptions
    DROP COLUMN customer_key,
    ADD CHECK (NOT identity_review OR subject_id IS NULL),
    ADD CHECK (NOT quota_review OR status='released');
CREATE INDEX discount_redemptions_subject_idx ON commerce.discount_redemptions(discount_id,subject_id) WHERE status='claimed';

CREATE INDEX discount_pending_identity_idx ON commerce.discount_redemptions(discount_id)
    WHERE status='claimed' AND identity_review;

-- An offline decision, executed as the database owner on a stopped store.
-- No runtime role can choose an arbitrary subject or re-link erased claims.
CREATE FUNCTION commerce.review_discount_identity(claim_id bigint, expected_profile bigint, decision text) RETURNS void
LANGUAGE plpgsql SECURITY INVOKER SET search_path=pg_catalog,pg_temp AS $$
DECLARE
    profile bigint;
    rule_id bigint;
    verified uuid;
BEGIN
    SELECT o.customer_id INTO STRICT profile FROM commerce.orders o
    JOIN commerce.discount_redemptions r ON o.id=r.order_id WHERE r.id=claim_id FOR UPDATE OF o;
    SELECT discount_id INTO STRICT rule_id FROM commerce.discount_redemptions
    WHERE id=claim_id AND identity_review FOR UPDATE;
    IF profile IS DISTINCT FROM expected_profile THEN
        RAISE EXCEPTION 'order profile changed' USING ERRCODE='check_violation';
    END IF;
    PERFORM FROM commerce.discount_usage WHERE discount_id=rule_id FOR UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'missing discount usage'; END IF;
    CASE decision
        WHEN 'verified_owner' THEN
            SELECT discount_subject_id INTO STRICT verified FROM commerce.customers
            WHERE id=profile AND nullif(btrim(email),'') IS NOT NULL FOR SHARE;
        WHEN 'keep_anonymous' THEN verified := NULL;
        ELSE RAISE EXCEPTION 'invalid identity decision' USING ERRCODE='check_violation';
    END CASE;
    UPDATE commerce.discount_redemptions SET subject_id=verified,identity_review=false WHERE id=claim_id;
    INSERT INTO public.audit_events(action,resource_type,resource_id,changes,outcome)
    VALUES ('discount.review_identity','discount_redemption',claim_id::text,
            jsonb_build_object('decision',decision,'operator',session_user),'succeeded');
END $$;
REVOKE ALL ON FUNCTION commerce.review_discount_identity(bigint,bigint,text) FROM PUBLIC;

-- Stop before installing a baseline that silently grants or revokes uses.
DO $$
BEGIN
    IF EXISTS (
        SELECT FROM commerce.discount_usage u FULL JOIN (
            SELECT discount_id, count(*) AS n FROM commerce.discount_redemptions
            WHERE status='claimed' GROUP BY discount_id
        ) r USING(discount_id) WHERE coalesce(u.used,0)<>coalesce(r.n,0)
    ) THEN
        RAISE EXCEPTION 'discount usage does not reconcile with claims';
    END IF;
END $$;

CREATE OR REPLACE FUNCTION commerce.release_order_discount_usage() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    claimed_rule bigint;
BEGIN
    FOR claimed_rule IN SELECT discount_id FROM commerce.discount_redemptions
        WHERE order_id=NEW.id AND status='claimed' ORDER BY discount_id FOR UPDATE
    LOOP
        UPDATE commerce.discount_usage SET used=used-1 WHERE discount_id=claimed_rule;
        IF NOT FOUND THEN RAISE EXCEPTION 'missing discount usage'; END IF;
        UPDATE commerce.discount_redemptions SET status='released',released_at=now()
        WHERE order_id=NEW.id AND discount_id=claimed_rule;
    END LOOP;
    RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION commerce.reclaim_order_discount_usage(target bigint) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    claim record;
    customer_limit integer;
BEGIN
    FOR claim IN SELECT discount_id, subject_id FROM commerce.discount_redemptions
        WHERE order_id=target AND status='released' ORDER BY discount_id FOR UPDATE
    LOOP
        UPDATE commerce.discount_usage u SET used=u.used+1 FROM commerce.discounts d
        WHERE u.discount_id=claim.discount_id AND d.id=u.discount_id
          AND (d.usage_limit IS NULL OR u.used<d.usage_limit)
        RETURNING d.per_customer_limit INTO customer_limit;
        IF NOT FOUND OR (customer_limit IS NOT NULL AND (claim.subject_id IS NULL OR EXISTS (
          SELECT FROM commerce.discount_redemptions pending WHERE pending.discount_id=claim.discount_id
             AND pending.status='claimed' AND pending.identity_review)
          OR customer_limit <=
          (SELECT count(*) FROM commerce.discount_redemptions r WHERE r.discount_id=claim.discount_id
             AND r.subject_id=claim.subject_id AND r.status='claimed'))) THEN
            RAISE EXCEPTION 'discount usage exhausted' USING ERRCODE='PUD01';
        END IF;
        UPDATE commerce.discount_redemptions SET status='claimed', released_at=NULL, quota_review=false
        WHERE order_id=target AND discount_id=claim.discount_id;
    END LOOP;
END $$;

CREATE OR REPLACE FUNCTION commerce.retry_discounted_order() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF TG_TABLE_NAME='orders' THEN
        BEGIN
            PERFORM commerce.reclaim_order_discount_usage(NEW.id);
        EXCEPTION WHEN SQLSTATE 'PUD01' THEN
            -- A paid projection with insufficient stock keeps the native
            -- paid marker unset and records the provider reference on hold.
            -- Neither case may discard a settlement or a partially claimed quota.
            IF coalesce(NEW.provider_reference,'')='' OR OLD.funds_state='paid' OR
               NOT coalesce(NEW.funds_state='paid' OR (
                   NEW.order_state='on-hold' AND NEW.stock_state='stock_shortfall'
                   AND 'stock_shortfall'=ANY(NEW.fulfillment_holds)
               ),false) THEN RAISE; END IF;
            IF NOT ('manual_review'=ANY(coalesce(NEW.fulfillment_holds,'{}'))) THEN
                NEW.fulfillment_holds := array_append(NEW.fulfillment_holds,'manual_review');
            END IF;
            UPDATE commerce.discount_redemptions SET quota_review=true
            WHERE order_id=NEW.id AND status='released';
        END;
    ELSIF NOT EXISTS (SELECT FROM commerce.checkout_attempts a WHERE
        (a.checkout_id,a.quote_revision,a.attempt_id)=(NEW.checkout_id,NEW.quote_revision,NEW.attempt_id)) THEN
        PERFORM commerce.reclaim_order_discount_usage(NEW.woo_order_id);
    END IF;
    RETURN NEW;
END $$;

-- Rechecking the quota is mandatory before removing a paid order's hold.
CREATE FUNCTION commerce.check_discount_review() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF EXISTS (SELECT FROM commerce.discount_redemptions WHERE order_id=NEW.id AND quota_review) THEN
        PERFORM commerce.reclaim_order_discount_usage(NEW.id);
    END IF;
    RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.check_discount_review() FROM PUBLIC;
CREATE TRIGGER check_discount_review BEFORE UPDATE OF fulfillment_holds ON commerce.orders
FOR EACH ROW WHEN ('manual_review'=ANY(OLD.fulfillment_holds) AND
    NOT ('manual_review'=ANY(coalesce(NEW.fulfillment_holds,'{}'))) AND NEW.order_state NOT IN ('failed','cancelled'))
EXECUTE FUNCTION commerce.check_discount_review();

-- Erasure also reaches stores that retain the customer profile for accounting.
-- Match order ownership for customer requests and only guest snapshots for email.
CREATE FUNCTION commerce.erase_discount_identity() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    UPDATE commerce.discount_redemptions r SET subject_id=NULL, identity_review=false
    FROM commerce.orders o
    WHERE r.order_id=o.id AND (r.subject_id IS NOT NULL OR r.identity_review) AND (
        (NEW.customer_source_id=(SELECT store_id FROM public.store_identity)
         AND o.customer_id=NEW.customer_id)
        OR (NEW.email<>'' AND o.guest_checkout
            AND lower(btrim(o.billing_address->>'email'))=NEW.email)
    );
    RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.erase_discount_identity() FROM PUBLIC;
CREATE TRIGGER erase_discount_identity AFTER UPDATE OF state ON commerce.privacy_erasures
FOR EACH ROW WHEN (OLD.state='accounts' AND NEW.state='purging')
EXECUTE FUNCTION commerce.erase_discount_identity();
