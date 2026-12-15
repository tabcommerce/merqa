-- previous-release: docs/plan/2026-12-11-options-metafields-plan.md
-- Variant filters use the same text-list and numeric/boolean shapes as product filters.
ALTER TABLE commerce.native_field_definitions
 DROP CONSTRAINT native_field_definitions_check,
 DROP CONSTRAINT native_field_definitions_value_type_check,
 ADD CONSTRAINT native_field_definitions_check CHECK (NOT is_list OR value_type LIKE '%\_reference'
   OR (owner_type IN ('product','variant') AND value_type='single_line_text_field')),
 ADD CONSTRAINT native_field_definitions_value_type_check CHECK (
   (owner_type='product' AND value_type='date')
   OR (owner_type IN ('product','variant') AND value_type IN ('boolean','number_decimal','number_integer'))
   OR value_type IN ('single_line_text_field','page_reference','article_reference','product_reference','variant_reference'));

ALTER TABLE commerce.native_field_definitions
 ADD COLUMN filterable boolean NOT NULL DEFAULT false,
 ADD COLUMN position integer,
 ADD CONSTRAINT native_field_definitions_filterable_check CHECK (
   NOT filterable OR (public_read AND owner_type IN ('product','variant') AND
   (value_type='single_line_text_field' OR (NOT is_list AND value_type IN ('number_integer','number_decimal','boolean')))));

CREATE TABLE commerce.metafield_filter_values (
 definition_id bigint NOT NULL REFERENCES commerce.native_field_definitions(id) ON DELETE CASCADE,
 product_id bigint NOT NULL REFERENCES commerce.products(id) ON DELETE CASCADE,
 variant_id bigint NOT NULL DEFAULT 0,
 value_text text NOT NULL,
 value_num numeric,
 PRIMARY KEY(definition_id,product_id,variant_id,value_text)
);
CREATE INDEX metafield_filter_values_owner ON commerce.metafield_filter_values(product_id,variant_id);
CREATE INDEX metafield_filter_values_variant ON commerce.metafield_filter_values(variant_id) WHERE variant_id<>0;
CREATE INDEX metafield_filter_values_lookup ON commerce.metafield_filter_values(definition_id,value_text,product_id);
CREATE INDEX metafield_filter_values_range ON commerce.metafield_filter_values(definition_id,value_num) WHERE value_num IS NOT NULL;

-- NULL arguments rebuild the entire derived index after offline restore.
CREATE FUNCTION commerce.rebuild_metafield_filter_values(def_id bigint DEFAULT NULL, kind text DEFAULT NULL, owner bigint DEFAULT NULL)
RETURNS void LANGUAGE plpgsql SET search_path=pg_catalog AS $$
BEGIN
 -- Serialize definition toggles with document refreshes, including cascades outside the API.
 PERFORM pg_advisory_xact_lock(hashtextextended('custom-data:' || (SELECT store_id FROM public.store_identity)::text,0));
 DELETE FROM commerce.metafield_filter_values f
 WHERE (def_id IS NULL OR f.definition_id=def_id) AND (kind IS NULL OR
   (kind='product' AND f.product_id=owner AND f.variant_id=0) OR (kind='variant' AND f.variant_id=owner));
 INSERT INTO commerce.metafield_filter_values
 SELECT DISTINCT d.id,p.id,coalesce(v.id,0),x.value,
   CASE WHEN d.value_type IN ('number_integer','number_decimal') THEN x.value::numeric END
 FROM commerce.native_field_definitions d JOIN commerce.native_metafield_documents m ON m.owner_type=d.owner_type
 LEFT JOIN commerce.product_variants v ON d.owner_type='variant' AND v.id=m.owner_id
 JOIN commerce.products p ON p.id=CASE d.owner_type WHEN 'product' THEN m.owner_id ELSE v.product_id END
 CROSS JOIN LATERAL (SELECT m.values_json->d.namespace->d.key AS raw) item
 CROSS JOIN LATERAL jsonb_array_elements_text(CASE WHEN jsonb_typeof(item.raw)='array' THEN item.raw ELSE jsonb_build_array(item.raw) END) x(value)
 WHERE m.source_id=(SELECT store_id FROM public.store_identity) AND d.filterable AND (def_id IS NULL OR d.id=def_id) AND (kind IS NULL OR (m.owner_type=kind AND m.owner_id=owner))
 AND x.value IS NOT NULL;
END $$;

CREATE FUNCTION commerce.refresh_metafield_filter_values() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog AS $$
BEGIN
 IF TG_TABLE_NAME='native_field_definitions' THEN
   IF NEW.filterable OR (TG_OP='UPDATE' AND OLD.filterable) THEN
     PERFORM commerce.rebuild_metafield_filter_values(NEW.id);
   END IF;
 ELSE
   IF TG_OP='DELETE' OR (TG_OP='UPDATE' AND (OLD.owner_type,OLD.owner_id)<>(NEW.owner_type,NEW.owner_id)) THEN
     IF OLD.owner_type IN ('product','variant') THEN PERFORM commerce.rebuild_metafield_filter_values(NULL,OLD.owner_type,OLD.owner_id); END IF;
   END IF;
   IF TG_OP<>'DELETE' AND NEW.owner_type IN ('product','variant') THEN
     PERFORM commerce.rebuild_metafield_filter_values(NULL,NEW.owner_type,NEW.owner_id);
   END IF;
 END IF;
 RETURN NULL;
END $$;
CREATE TRIGGER refresh_filter_definition AFTER INSERT OR UPDATE OF filterable,public_read,namespace,key,owner_type,value_type,is_list ON commerce.native_field_definitions
 FOR EACH ROW EXECUTE FUNCTION commerce.refresh_metafield_filter_values();
CREATE TRIGGER refresh_filter_document AFTER INSERT OR DELETE OR UPDATE OF source_id,owner_id,owner_type,values_json ON commerce.native_metafield_documents
 FOR EACH ROW EXECUTE FUNCTION commerce.refresh_metafield_filter_values();
