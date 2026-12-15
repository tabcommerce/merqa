DO $$
BEGIN
 IF commerce.variant_selected_options(700)<>'[{"name":"Color","value":"Green"},{"name":"Option 3","value":"L"}]' THEN RAISE EXCEPTION 'Lost variant selections'; END IF;
 IF commerce.option_value_names(600)<>'["Red","Blue","Green"]' THEN RAISE EXCEPTION 'Option order or deduplication'; END IF;
 IF (SELECT status FROM commerce.product_variants WHERE id=701)<>'private' OR commerce.variant_selected_options(701)->1->>'value'<>'—' THEN RAISE EXCEPTION 'Wildcard not quarantined'; END IF;
 IF EXISTS(SELECT FROM commerce.product_options WHERE id IN (599,602)) THEN RAISE EXCEPTION 'Descriptive or duplicate axis retained'; END IF;
 IF (SELECT count(*) FROM commerce.native_metafield_documents WHERE values_json#>'{custom,material}'='["Silk"]')<>2 THEN RAISE EXCEPTION 'Description lost'; END IF;
 IF (SELECT count(*) FROM commerce.translation_fields WHERE object_type='product_option_value' AND field='name' AND value='Rouge')<>1 OR
    (SELECT count(*) FROM commerce.translation_fields WHERE object_type='metafield_value' AND field='label' AND value='Soie récente' AND source_digest=repeat('b',64))<>1 OR
    EXISTS(SELECT FROM commerce.translation_fields WHERE object_type='attribute_term') THEN RAISE EXCEPTION 'Lost translation identity'; END IF;
 IF (SELECT checkout_settings#>'{discovery,filters}' FROM commerce.store_settings)<>'[{"key":"price"},{"key":"option:color"}]' THEN RAISE EXCEPTION 'Discovery keys'; END IF;
 IF (SELECT count(*) FROM commerce.product_options WHERE product_id=502)<>4 THEN RAISE EXCEPTION 'Lost grandfathered axes'; END IF;
 IF (SELECT count(*) FROM public.migrator_runs WHERE state='expired' AND error_class='restart_required' AND cursor='{}') <> 1 THEN RAISE EXCEPTION 'Import cursor survived'; END IF;
 IF NOT EXISTS(SELECT FROM commerce.native_metafield_documents WHERE owner_id=501 AND values_json#>'{custom,saved}'='["Merchant value"]' AND values_json#>'{custom,a_123}'='["Prefix"]') THEN RAISE EXCEPTION 'Collision or prefix'; END IF;
 IF (SELECT count(*) FROM commerce.native_field_definitions WHERE key LIKE 'attr_%')<>2 THEN RAISE EXCEPTION 'Hash fallback'; END IF;
 BEGIN
   DELETE FROM commerce.variant_option_values WHERE variant_id=700;
   SET CONSTRAINTS ALL IMMEDIATE;
   RAISE EXCEPTION 'Incomplete variant was accepted';
 EXCEPTION WHEN check_violation THEN NULL;
 END;
END $$;

DO $$
DECLARE red bigint := (SELECT id FROM commerce.product_option_values WHERE option_id=600 AND name='Red');
BEGIN
 UPDATE commerce.product_options SET name='Colour' WHERE id=600;
 UPDATE commerce.product_option_values SET name='Crimson' WHERE id=red;
 IF commerce.variant_selected_options(701)->0<>jsonb_build_object('name','Colour','value','Crimson') OR
    NOT EXISTS(SELECT FROM commerce.translation_fields WHERE object_type='product_option_value' AND object_id=red AND value='Rouge') THEN
   RAISE EXCEPTION 'Rename broke the stable selection or translation identity';
 END IF;
 BEGIN
   INSERT INTO commerce.translation_fields SELECT store_id,'attribute_term',red,'','fr_FR','title','lost',repeat('c',64),gen_random_uuid() FROM public.store_identity;
   RAISE EXCEPTION 'Obsolete translation type accepted';
 EXCEPTION WHEN check_violation THEN NULL;
 END;
 BEGIN
   INSERT INTO commerce.variant_option_values SELECT 701,option_id,id FROM commerce.product_option_values WHERE option_id IN
      (SELECT id FROM commerce.product_options WHERE product_id=502) LIMIT 1;
   SET CONSTRAINTS ALL IMMEDIATE;
   RAISE EXCEPTION 'Cross-product assignment accepted';
 EXCEPTION WHEN check_violation THEN NULL;
 END;
END $$;
