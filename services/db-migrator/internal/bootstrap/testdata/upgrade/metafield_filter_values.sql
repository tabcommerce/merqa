DO $$
DECLARE p bigint; d bigint; s uuid := (SELECT store_id FROM public.store_identity);
BEGIN
 INSERT INTO commerce.products(title,slug,status,product_kind) VALUES('Test','filter-check','draft','simple') RETURNING id INTO p;
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read)
 VALUES ('product','custom','fabric','Fabric','single_line_text_field',true,true) RETURNING id INTO d;
 INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json)
 VALUES(s,'product',p,'{"custom":{"fabric":["Cotton","Silk","Cotton"]}}');
 UPDATE commerce.native_field_definitions SET filterable=true WHERE id=d;
 IF (SELECT count(*) FROM commerce.metafield_filter_values WHERE definition_id=d) <> 2 THEN
   RAISE EXCEPTION 'Enabling a filter must index every distinct value';
 END IF;
 UPDATE commerce.native_metafield_documents SET values_json='{"custom":{"fabric":["Linen"]}}' WHERE source_id=s AND owner_type='product' AND owner_id=p;
 IF (SELECT array_agg(value_text) FROM commerce.metafield_filter_values WHERE definition_id=d)
    IS DISTINCT FROM ARRAY['Linen'] THEN RAISE EXCEPTION 'Replacing a list left stale filter values'; END IF;
 UPDATE commerce.native_field_definitions SET filterable=false WHERE id=d;
 IF EXISTS(SELECT FROM commerce.metafield_filter_values WHERE definition_id=d) THEN RAISE EXCEPTION 'Disabled filter retained rows'; END IF;
END $$;

DO $$
DECLARE p bigint; v bigint; d bigint; s uuid := (SELECT store_id FROM public.store_identity);
BEGIN
 INSERT INTO commerce.products(title,slug,status,product_kind) VALUES('Numeric','numeric-filter','draft','variable') RETURNING id INTO p;
 INSERT INTO commerce.product_variants(product_id) VALUES(p) RETURNING id INTO v;
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read,filterable)
 VALUES ('variant','custom','weight','Weight','number_decimal',false,true,true) RETURNING id INTO d;
 INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json)
 VALUES(s,'variant',v,'{"custom":{"weight":"12.50"}}');
 IF NOT EXISTS(SELECT FROM commerce.metafield_filter_values WHERE definition_id=d AND product_id=p AND variant_id=v AND value_num=12.5) THEN
   RAISE EXCEPTION 'Missing variant numeric index';
 END IF;
 BEGIN
   UPDATE commerce.native_field_definitions SET public_read=false WHERE id=d;
   RAISE EXCEPTION 'Private filter accepted';
 EXCEPTION WHEN check_violation THEN NULL;
 END;
 DELETE FROM commerce.product_variants WHERE id=v;
 IF EXISTS(SELECT FROM commerce.metafield_filter_values WHERE definition_id=d) THEN RAISE EXCEPTION 'Deleted variant remained filterable'; END IF;
END $$;
