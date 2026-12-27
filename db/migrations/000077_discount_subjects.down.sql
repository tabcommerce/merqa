DROP FUNCTION commerce.review_discount_identity(bigint,bigint,text);
DROP TRIGGER erase_discount_identity ON commerce.privacy_erasures;
DROP FUNCTION commerce.erase_discount_identity();
DROP TRIGGER check_discount_review ON commerce.orders;
DROP FUNCTION commerce.check_discount_review();
DROP TRIGGER keep_discount_subject ON commerce.customers;
DROP FUNCTION commerce.keep_discount_subject();
ALTER TABLE commerce.discount_redemptions ADD COLUMN customer_key text;
UPDATE commerce.discount_redemptions r SET customer_key='customer:' || c.id::text
FROM commerce.customers c WHERE c.discount_subject_id=r.subject_id;
UPDATE commerce.discount_redemptions SET customer_key='unresolved:' || id::text WHERE customer_key IS NULL;
ALTER TABLE commerce.discount_redemptions
    ALTER COLUMN customer_key SET NOT NULL,
    DROP COLUMN subject_id,
    DROP COLUMN identity_review,
    DROP COLUMN quota_review;
CREATE INDEX discount_redemptions_customer_idx ON commerce.discount_redemptions(discount_id,customer_key) WHERE status='claimed';
ALTER TABLE commerce.customers DROP COLUMN discount_subject_id;

CREATE OR REPLACE FUNCTION commerce.release_order_discount_usage() RETURNS trigger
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
CREATE OR REPLACE FUNCTION commerce.reclaim_order_discount_usage(target bigint) RETURNS void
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
CREATE OR REPLACE FUNCTION commerce.retry_discounted_order() RETURNS trigger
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
