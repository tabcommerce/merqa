-- previous-release: 000035_app_metafield_namespace
ALTER TABLE commerce.native_field_definitions
 DROP CONSTRAINT native_field_definitions_owner_type_check,
 ADD CONSTRAINT native_field_definitions_owner_type_check CHECK (owner_type IN ('shop','page','article','product','variant','customer','order')),
 ADD CONSTRAINT private_order_fields CHECK (owner_type <> 'order' OR (NOT public_read AND NOT filterable AND position IS NULL));
ALTER TABLE commerce.native_metafield_documents
 DROP CONSTRAINT native_metafield_documents_owner_type_check,
 ADD CONSTRAINT native_metafield_documents_owner_type_check CHECK (owner_type IN ('shop','page','article','product','variant','customer','order'));

CREATE TRIGGER remove_order_metafields AFTER DELETE ON commerce.orders
 FOR EACH ROW EXECUTE FUNCTION commerce.delete_owner_metafields('order');
CREATE TRIGGER anonymize_order_metafields AFTER UPDATE OF customer_id,billing_address ON commerce.orders
 FOR EACH ROW WHEN (
   (OLD.customer_id>0 AND coalesce(NEW.customer_id,0)=0) OR
   (coalesce(btrim(OLD.billing_address->>'email'),'')<>'' AND coalesce(btrim(NEW.billing_address->>'email'),'')='')
 ) EXECUTE FUNCTION commerce.delete_owner_metafields('order');

-- Customer privacy requests keep the financial order. Erase only the native
-- fields and their receipts under the same graph lock as document writes.
CREATE FUNCTION commerce.erase_customer_order_fields(src uuid, customer bigint) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
 IF customer IS NULL OR customer<=0 OR NOT EXISTS (SELECT FROM public.store_identity WHERE store_id=src) THEN RETURN; END IF;
 PERFORM pg_advisory_xact_lock(hashtextextended('custom-data:' || src::text,0));
 WITH erased AS (
   DELETE FROM commerce.native_metafield_documents d USING commerce.orders o
   WHERE d.source_id=src AND d.owner_type='order' AND d.owner_id=o.id AND o.customer_id=customer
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
REVOKE ALL ON FUNCTION commerce.erase_customer_order_fields(uuid,bigint) FROM PUBLIC;

CREATE FUNCTION commerce.remove_customer_order_fields() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
 PERFORM commerce.erase_customer_order_fields((SELECT store_id FROM public.store_identity), OLD.id);
 RETURN OLD;
END $$;
REVOKE ALL ON FUNCTION commerce.remove_customer_order_fields() FROM PUBLIC;
CREATE TRIGGER remove_customer_order_fields AFTER DELETE ON commerce.customers
 FOR EACH ROW EXECUTE FUNCTION commerce.remove_customer_order_fields();
