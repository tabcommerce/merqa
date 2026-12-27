-- previous-release: packages/contracts/customer-workspace.md
-- The customer is the owner. Checkout authentication is an independent fact.
ALTER TABLE commerce.orders ADD COLUMN guest_checkout boolean NOT NULL DEFAULT false;

-- Honor imported IDs even when they were explicitly assigned.
SELECT setval('commerce.customers_id_seq', greatest(last_value,coalesce((SELECT max(id) FROM commerce.customers),0)),is_called OR EXISTS(SELECT FROM commerce.customers))
FROM commerce.customers_id_seq;

CREATE FUNCTION commerce.ensure_customer_profile(address text, details jsonb, since timestamptz)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE
    normalized text := lower(btrim(address));
    profile bigint;
BEGIN
    IF normalized IS NULL OR normalized !~ '^[^@[:space:]]+@[^@[:space:]]+$' THEN RETURN NULL; END IF;
    PERFORM pg_advisory_xact_lock(hashtextextended('storefront-customers:' || (SELECT store_id FROM public.store_identity)::text,0));
    SELECT id INTO profile FROM commerce.customers WHERE lower(email)=normalized AND email<>'';
    IF FOUND THEN RETURN profile; END IF;
    INSERT INTO commerce.customers(email,first_name,last_name,phone,accepts_marketing,note,tags,metadata,created_at)
    VALUES(normalized,coalesce(details->>'first_name',''),coalesce(details->>'last_name',''),coalesce(details->>'phone',''),false,'','[]','{}',since)
    RETURNING id INTO profile;
    RETURN profile;
END $$;
REVOKE ALL ON FUNCTION commerce.ensure_customer_profile(text,jsonb,timestamptz) FROM PUBLIC;

-- Backfill customer identities, keeping billing and shipping snapshots intact.
WITH people AS (
    SELECT DISTINCT ON (lower(btrim(billing_address->>'email')))
      lower(btrim(billing_address->>'email')) AS email,billing_address,
      min(created_at) OVER (PARTITION BY lower(btrim(billing_address->>'email'))) AS since
    FROM commerce.orders
    WHERE coalesce(customer_id,0)=0 AND order_state IS DISTINCT FROM 'checkout-draft'
    ORDER BY lower(btrim(billing_address->>'email')),created_at DESC,id DESC
)
SELECT commerce.ensure_customer_profile(email,billing_address,since) FROM people;
UPDATE commerce.orders o SET customer_id=c.id, guest_checkout=true FROM commerce.customers c
WHERE coalesce(o.customer_id,0)=0 AND o.order_state IS DISTINCT FROM 'checkout-draft'
 AND lower(c.email)=lower(btrim(o.billing_address->>'email')) AND c.email<>'';
SELECT commerce.ensure_customer_profile(email,'{}',min(created_at))
FROM commerce.recovery_generations WHERE expires_at>now() GROUP BY email;
SELECT commerce.ensure_customer_profile(email,'{}',confirmed_at)
FROM public.marketing_subscriptions WHERE confirmed_at IS NOT NULL AND customer_id IS NULL;

CREATE FUNCTION commerce.link_order_profile() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
    IF NEW.order_state='checkout-draft' OR coalesce(NEW.customer_id,0)>0 THEN RETURN NEW; END IF;
    IF TG_OP='UPDATE' AND OLD.order_state IS DISTINCT FROM 'checkout-draft' THEN RETURN NEW; END IF;
    NEW.guest_checkout := true;
    NEW.customer_id := commerce.ensure_customer_profile(NEW.billing_address->>'email',NEW.billing_address,NEW.created_at);
    RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.link_order_profile() FROM PUBLIC;
CREATE TRIGGER link_order_profile BEFORE INSERT OR UPDATE OF order_state ON commerce.orders
FOR EACH ROW EXECUTE FUNCTION commerce.link_order_profile();

CREATE FUNCTION commerce.link_contact_profile() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
    IF TG_TABLE_NAME='recovery_generations' THEN
        PERFORM commerce.ensure_customer_profile(NEW.email,'{}',NEW.created_at);
    ELSE
        NEW.customer_id := commerce.ensure_customer_profile(NEW.email,'{}',NEW.confirmed_at);
    END IF;
    RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.link_contact_profile() FROM PUBLIC;
CREATE TRIGGER link_recovery_profile AFTER INSERT ON commerce.recovery_generations
FOR EACH ROW WHEN (NEW.state='active') EXECUTE FUNCTION commerce.link_contact_profile();
CREATE TRIGGER link_subscription_profile BEFORE UPDATE OF confirmed_at ON public.marketing_subscriptions
FOR EACH ROW WHEN (OLD.confirmed_at IS NULL AND NEW.confirmed_at IS NOT NULL)
EXECUTE FUNCTION commerce.link_contact_profile();

CREATE OR REPLACE FUNCTION commerce.erase_guest_order_fields(request_id uuid, token uuid) RETURNS void
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
DECLARE
 src uuid;
 target_email text;
BEGIN
 SELECT store_id INTO STRICT src FROM public.store_identity;
 SELECT e.email INTO STRICT target_email FROM commerce.privacy_erasures e
 WHERE e.id=request_id AND e.state='accounts' AND e.lease_token=token AND e.email<>''
 FOR UPDATE;
 PERFORM pg_advisory_xact_lock(hashtextextended('custom-data:' || src::text,0));
 WITH erased AS (
   DELETE FROM commerce.native_metafield_documents d USING commerce.orders o
   WHERE d.source_id=src AND d.owner_type='order' AND d.owner_id=o.id
     AND o.guest_checkout AND lower(btrim(o.billing_address->>'email'))=target_email
   RETURNING d.id,d.values_json
 ), expired AS (
   DELETE FROM commerce.custom_data_commands c USING erased e
   WHERE c.operation='metafields.patch' AND c.result_id=e.id AND c.expires_at<=now()
 ), retained AS (
   UPDATE commerce.custom_data_commands c
   SET result_id=0,result_revision=0,result_json=NULL,request_digest=decode(repeat('00',32),'hex')
   FROM erased e WHERE c.operation='metafields.patch' AND c.result_id=e.id AND c.expires_at>now()
 ), freed AS (
   SELECT count(*) AS rows,sum(commerce.custom_values_bytes(values_json)) AS bytes FROM erased
 )
 UPDATE commerce.extension_usage u SET used_rows=u.used_rows-f.rows,used_bytes=u.used_bytes-f.bytes
 FROM freed f WHERE f.rows>0;
END $$;
