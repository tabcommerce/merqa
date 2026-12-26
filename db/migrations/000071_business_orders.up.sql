-- previous-release: packages/contracts/custom-data.md
ALTER TABLE commerce.native_field_definitions ADD COLUMN copy_to_order boolean NOT NULL DEFAULT false
 CHECK (NOT copy_to_order OR (owner_type IN ('draft_order','order') AND external_app_id IS NULL));
ALTER TABLE commerce.company_records ADD COLUMN purchasing jsonb NOT NULL DEFAULT '{}'
 CHECK (jsonb_typeof(purchasing)='object' AND (parent_id IS NOT NULL OR purchasing='{}'));
ALTER TABLE commerce.orders ADD COLUMN business_purchase jsonb NOT NULL DEFAULT '{}'
 CHECK (jsonb_typeof(business_purchase)='object');

-- A converted draft and its order share an order key. Reuse the document, keeping
-- only opted-in fields. Invalidate draft receipts so they cannot replay order data.
CREATE FUNCTION commerce.convert_draft_fields() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE
 src uuid := (SELECT store_id FROM public.store_identity);
 doc commerce.native_metafield_documents;
 copied jsonb;
BEGIN
 IF src IS NULL THEN RETURN NEW; END IF;
 PERFORM pg_advisory_xact_lock(hashtextextended('custom-data:' || src::text,0));
 SELECT * INTO doc FROM commerce.native_metafield_documents
 WHERE source_id=src AND owner_type='draft_order' AND owner_id=NEW.id FOR UPDATE;
 IF NOT FOUND THEN RETURN NEW; END IF;
 SELECT jsonb_object_agg(namespace,entries) INTO copied FROM (
  SELECT d.namespace,jsonb_object_agg(d.key,doc.values_json->d.namespace->d.key) AS entries
  FROM commerce.native_field_definitions d JOIN commerce.native_field_definitions o
   ON (d.namespace,d.key,d.value_type,d.is_list,d.targets,d.choices)=(o.namespace,o.key,o.value_type,o.is_list,o.targets,o.choices)
  WHERE d.owner_type='draft_order' AND o.owner_type='order' AND d.copy_to_order AND o.copy_to_order
   AND (doc.values_json->d.namespace) ? d.key GROUP BY d.namespace
 ) matched;
 IF EXISTS(SELECT FROM commerce.native_field_definitions f JOIN commerce.native_metafield_documents x
    ON x.owner_type='order' AND x.source_id=src AND x.values_json->f.namespace->>f.key=copied->f.namespace->>f.key
    WHERE f.owner_type='order' AND f.value_type='id' AND f.copy_to_order) THEN
   RAISE EXCEPTION 'duplicate order metafield ID' USING ERRCODE='23505';
 END IF;
 UPDATE commerce.custom_data_commands SET result_id=0,result_revision=0,result_json=NULL,request_digest=decode(repeat('00',32),'hex')
  WHERE operation='metafields.patch' AND result_id=doc.id;
 IF copied IS NULL THEN
   DELETE FROM commerce.native_metafield_documents WHERE id=doc.id;
 ELSE
   UPDATE commerce.native_metafield_documents SET owner_type='order',values_json=copied,revision=revision+1,updated_at=now() WHERE id=doc.id;
 END IF;
 UPDATE commerce.extension_usage SET used_rows=greatest(0,used_rows-(copied IS NULL)::int),
   used_bytes=greatest(0,used_bytes-commerce.custom_values_bytes(doc.values_json)+coalesce(commerce.custom_values_bytes(copied),0));
 RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.convert_draft_fields() FROM PUBLIC;
CREATE TRIGGER convert_draft_fields AFTER UPDATE OF order_state ON commerce.orders FOR EACH ROW
 WHEN (OLD.order_state='checkout-draft' AND NEW.order_state IN ('pending','processing','on-hold','completed'))
 EXECUTE FUNCTION commerce.convert_draft_fields();

CREATE FUNCTION commerce.revoke_buyer() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 UPDATE commerce.company_records SET purchasing=jsonb_set(purchasing,'{buyers}',(purchasing->'buyers')-OLD.id::text),revision=revision+1
 WHERE purchasing->'buyers' ? OLD.id::text;
 RETURN OLD;
END $$;
REVOKE ALL ON FUNCTION commerce.revoke_buyer() FROM PUBLIC;
CREATE TRIGGER revoke_buyer AFTER DELETE ON commerce.customers FOR EACH ROW EXECUTE FUNCTION commerce.revoke_buyer();
CREATE TRIGGER revoke_changed_buyer AFTER UPDATE OF email ON commerce.customers FOR EACH ROW
 WHEN (lower(OLD.email) IS DISTINCT FROM lower(NEW.email)) EXECUTE FUNCTION commerce.revoke_buyer();

-- Check location membership under a row lock at placement, including a
-- concurrent change between pricing and order insertion.
CREATE FUNCTION commerce.check_purchase_location(location_id bigint,buyer bigint,expected bigint) RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 PERFORM 1 FROM commerce.company_records l WHERE l.id=location_id AND l.revision=expected
  AND l.purchasing->'buyers' ? buyer::text FOR SHARE;
 RETURN FOUND;
END $$;
REVOKE ALL ON FUNCTION commerce.check_purchase_location(bigint,bigint,bigint) FROM PUBLIC;
