-- previous-release: packages/contracts/custom-data.md
ALTER TABLE commerce.native_field_definitions
 DROP CONSTRAINT native_field_definitions_owner_type_check,
 ADD CONSTRAINT native_field_definitions_owner_type_check CHECK (owner_type IN ('shop','page','article','product','variant','customer','order','collection','file','market','location','transfer'));
ALTER TABLE commerce.native_metafield_documents
 DROP CONSTRAINT native_metafield_documents_owner_type_check,
 ADD CONSTRAINT native_metafield_documents_owner_type_check CHECK (owner_type IN ('shop','page','article','product','variant','customer','order','collection','file','market','location','transfer'));
ALTER TABLE commerce.native_field_definitions
 DROP CONSTRAINT native_field_definitions_value_type_check,
 ADD CONSTRAINT native_field_definitions_value_type_check CHECK (
   (value_type IN ('single_line_text_field', 'number_integer', 'number_decimal', 'date', 'date_time', 'color', 'url', 'link', 'rating', 'antenna_gain', 'area', 'battery_charge_capacity', 'battery_energy_capacity', 'capacitance', 'concentration', 'data_storage_capacity', 'data_transfer_rate', 'dimension', 'display_density', 'distance', 'duration', 'electric_current', 'electrical_resistance', 'energy', 'frequency', 'illuminance', 'inductance', 'luminous_flux', 'mass_flow_rate', 'power', 'pressure', 'resolution', 'rotational_speed', 'sound_level', 'speed', 'temperature', 'thermal_power', 'voltage', 'volume', 'volumetric_flow_rate', 'weight', 'boolean', 'multi_line_text_field', 'rich_text_field', 'json', 'money', 'language'))
   OR value_type IN ('single_line_text_field','page_reference','article_reference','product_reference','variant_reference','file_reference','collection_reference'));
ALTER TABLE commerce.native_field_definitions
 DROP CONSTRAINT native_field_definitions_customer_check,
 ADD CONSTRAINT native_field_definitions_customer_check CHECK (
   (NOT public_read OR (owner_type IN ('customer','product','variant') AND value_type NOT IN ('file_reference','collection_reference')))
   AND (owner_type <> 'customer' OR ((NOT public_read OR (value_type='single_line_text_field' AND NOT is_list)))));
-- Preserve the indexed numeric keys used by catalog joins. Named owners
-- carry their original key, never a hash, ordinal or parsed numeric suffix.
ALTER TABLE commerce.native_metafield_documents
 DROP CONSTRAINT native_metafield_documents_check,
 ALTER COLUMN owner_id DROP NOT NULL,
 ADD COLUMN owner_key text,
 ADD CONSTRAINT native_metafield_documents_check CHECK (
    (owner_type='market' AND owner_id IS NULL AND owner_key IS NOT NULL AND owner_key ~ '^[a-z][a-z0-9-]{0,31}$')
    OR (owner_key IS NULL AND owner_type<>'market' AND owner_id IS NOT NULL
      AND ((owner_type='shop' AND owner_id=0) OR (owner_type<>'shop' AND owner_id>0))));
CREATE UNIQUE INDEX native_named_owner ON commerce.native_metafield_documents(source_id,owner_type,owner_key)
 WHERE owner_key IS NOT NULL;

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
        IF owner NOT IN ('page', 'article') THEN RETURN OLD; END IF;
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
        WHERE d.source_id = store AND d.owner_type = owner AND (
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
CREATE TRIGGER remove_location_metafields AFTER DELETE ON commerce.stock_locations FOR EACH ROW EXECUTE FUNCTION commerce.delete_owner_metafields('location');
CREATE TRIGGER remove_transfer_metafields AFTER DELETE ON commerce.stock_documents FOR EACH ROW WHEN (OLD.kind='transfer') EXECUTE FUNCTION commerce.delete_owner_metafields('transfer');
CREATE TRIGGER remove_market_metafields AFTER DELETE OR UPDATE OF markets ON public.store_markets FOR EACH ROW EXECUTE FUNCTION commerce.delete_owner_metafields('market');
