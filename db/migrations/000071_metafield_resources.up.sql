-- previous-release: packages/contracts/custom-data.md
ALTER TABLE commerce.native_field_definitions
 DROP CONSTRAINT native_field_definitions_owner_type_check,
 ADD CONSTRAINT native_field_definitions_owner_type_check CHECK (owner_type IN ('shop','page','article','product','variant','customer','order','collection','file','market','location','transfer','blog','draft_order','company','company_location'));
ALTER TABLE commerce.native_metafield_documents
 DROP CONSTRAINT native_metafield_documents_owner_type_check,
 ADD CONSTRAINT native_metafield_documents_owner_type_check CHECK (owner_type IN ('shop','page','article','product','variant','customer','order','collection','file','market','location','transfer','blog','draft_order','company','company_location'));
ALTER TABLE commerce.native_field_definitions
 DROP CONSTRAINT native_field_definitions_value_type_check,
 ADD CONSTRAINT native_field_definitions_value_type_check CHECK (
   (value_type IN ('single_line_text_field', 'number_integer', 'number_decimal', 'date', 'date_time', 'color', 'url', 'link', 'rating', 'antenna_gain', 'area', 'battery_charge_capacity', 'battery_energy_capacity', 'capacitance', 'concentration', 'data_storage_capacity', 'data_transfer_rate', 'dimension', 'display_density', 'distance', 'duration', 'electric_current', 'electrical_resistance', 'energy', 'frequency', 'illuminance', 'inductance', 'luminous_flux', 'mass_flow_rate', 'power', 'pressure', 'resolution', 'rotational_speed', 'sound_level', 'speed', 'temperature', 'thermal_power', 'voltage', 'volume', 'volumetric_flow_rate', 'weight', 'boolean', 'multi_line_text_field', 'rich_text_field', 'json', 'money', 'language'))
   OR value_type IN ('single_line_text_field','page_reference','article_reference','product_reference','variant_reference','file_reference','collection_reference','blog_reference','company_reference','customer_reference','order_reference','mixed_reference','metaobject_reference','image_reference','video_reference','id','email','choice_list'));
ALTER TABLE commerce.native_field_definitions
 DROP CONSTRAINT native_field_definitions_customer_check,
 ADD CONSTRAINT native_field_definitions_customer_check CHECK (
   (NOT public_read OR (owner_type IN ('customer','product','variant') AND value_type NOT IN ('file_reference','collection_reference','blog_reference','company_reference','customer_reference','order_reference','mixed_reference','metaobject_reference','image_reference','video_reference','id','email','choice_list')))
   AND (owner_type <> 'customer' OR ((NOT public_read OR (value_type='single_line_text_field' AND NOT is_list)))));
CREATE OR REPLACE FUNCTION commerce.delete_owner_metafields() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
DECLARE
    store uuid := (SELECT i.store_id FROM public.store_identity i);
    owner text := TG_ARGV[0];
    target_id bigint;
    remaining jsonb;
    freed_rows bigint;
    freed_bytes bigint;
BEGIN
    IF owner = 'content' THEN
        owner := OLD.kind;
        IF owner NOT IN ('page', 'article','blog') THEN RETURN OLD; END IF;
    END IF;
    IF owner='market' THEN
        remaining := CASE WHEN TG_OP='DELETE' THEN '[]'::jsonb ELSE NEW.markets END;
    ELSIF owner='location' THEN
        target_id := OLD.location_id;
    ELSE
        target_id := OLD.id;
    END IF;
    IF store IS NULL THEN RETURN OLD; END IF;
    PERFORM pg_advisory_xact_lock(hashtextextended('custom-data:' || store::text, 0));
    -- Same receipt handling as commerce.erase_customer_custom_data: a replayed patch finds no result.
    WITH erased AS (
        DELETE FROM commerce.native_metafield_documents d
        WHERE d.source_id = store AND (d.owner_type = owner OR (owner='order' AND d.owner_type='draft_order')) AND (
          d.owner_id = target_id OR (owner='market' AND NOT EXISTS (
            SELECT FROM jsonb_array_elements(remaining) m WHERE m->>'id'=d.owner_key)))
        RETURNING d.id, d.values_json
    ), expired AS (
        DELETE FROM commerce.custom_data_commands c USING erased e
        WHERE c.operation = 'metafields.patch' AND c.result_id = e.id AND c.expires_at <= now()
    ), retained AS (
        UPDATE commerce.custom_data_commands c
        SET result_id = 0, result_revision = 0, result_json = NULL, request_digest = decode(repeat('00', 32), 'hex')
        FROM erased e
        WHERE c.operation = 'metafields.patch' AND c.result_id = e.id AND c.expires_at > now()
    )
    SELECT count(*), coalesce(sum(commerce.custom_values_bytes(e.values_json)), 0)
    INTO freed_rows, freed_bytes FROM erased e;
    IF freed_rows > 0 THEN
        UPDATE commerce.extension_usage u
        SET used_rows = greatest(u.used_rows - freed_rows, 0), used_bytes = greatest(u.used_bytes - freed_bytes, 0);
    END IF;
    RETURN OLD;
END
$$;

ALTER TABLE commerce.native_field_definitions
 ADD COLUMN targets bigint[] NOT NULL DEFAULT '{}',
 ADD COLUMN choices text[] NOT NULL DEFAULT '{}';
CREATE TABLE commerce.company_records (
 id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
 parent_id bigint REFERENCES commerce.company_records(id),
 name text NOT NULL CHECK(length(btrim(name)) BETWEEN 1 AND 160),
 revision bigint NOT NULL DEFAULT 1 CHECK(revision>0)
);
CREATE INDEX company_record_parent ON commerce.company_records(parent_id,id);
CREATE TRIGGER remove_company_fields AFTER DELETE ON commerce.company_records
 FOR EACH ROW WHEN (OLD.parent_id IS NULL) EXECUTE FUNCTION commerce.delete_owner_metafields('company');
CREATE TRIGGER remove_company_location_fields AFTER DELETE ON commerce.company_records
 FOR EACH ROW WHEN (OLD.parent_id IS NOT NULL) EXECUTE FUNCTION commerce.delete_owner_metafields('company_location');
