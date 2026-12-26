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
     AND COALESCE(o.customer_id,0)=0 AND lower(btrim(o.billing_address->>'email'))=target_email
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
DROP TRIGGER link_subscription_profile ON public.marketing_subscriptions;
DROP TRIGGER link_recovery_profile ON commerce.recovery_generations;
DROP TRIGGER link_order_profile ON commerce.orders;
DROP FUNCTION commerce.link_contact_profile();
DROP FUNCTION commerce.link_order_profile();
DROP FUNCTION commerce.ensure_customer_profile(text,jsonb,timestamptz);
-- Profiles and order ownership are customer data. Do not delete them on downgrade.
ALTER TABLE commerce.orders DROP COLUMN guest_checkout;
