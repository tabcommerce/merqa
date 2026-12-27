-- previous-release: packages/contracts/custom-data.md
-- Existing fields keep their representations. No stored document needs rewriting.
ALTER TABLE commerce.native_field_definitions
 DROP CONSTRAINT native_field_definitions_check,
 DROP CONSTRAINT native_field_definitions_value_type_check,
 ADD CONSTRAINT native_field_definitions_check CHECK (NOT is_list OR value_type LIKE '%\_reference'
   OR (owner_type IN ('product','variant') AND value_type IN ('single_line_text_field', 'number_integer', 'number_decimal', 'date', 'date_time', 'color', 'url', 'link', 'rating', 'antenna_gain', 'area', 'battery_charge_capacity', 'battery_energy_capacity', 'capacitance', 'concentration', 'data_storage_capacity', 'data_transfer_rate', 'dimension', 'display_density', 'distance', 'duration', 'electric_current', 'electrical_resistance', 'energy', 'frequency', 'illuminance', 'inductance', 'luminous_flux', 'mass_flow_rate', 'power', 'pressure', 'resolution', 'rotational_speed', 'sound_level', 'speed', 'temperature', 'thermal_power', 'voltage', 'volume', 'volumetric_flow_rate', 'weight'))),
 ADD CONSTRAINT native_field_definitions_value_type_check CHECK (
   (owner_type IN ('product','variant') AND value_type IN ('single_line_text_field', 'number_integer', 'number_decimal', 'date', 'date_time', 'color', 'url', 'link', 'rating', 'antenna_gain', 'area', 'battery_charge_capacity', 'battery_energy_capacity', 'capacitance', 'concentration', 'data_storage_capacity', 'data_transfer_rate', 'dimension', 'display_density', 'distance', 'duration', 'electric_current', 'electrical_resistance', 'energy', 'frequency', 'illuminance', 'inductance', 'luminous_flux', 'mass_flow_rate', 'power', 'pressure', 'resolution', 'rotational_speed', 'sound_level', 'speed', 'temperature', 'thermal_power', 'voltage', 'volume', 'volumetric_flow_rate', 'weight', 'boolean', 'multi_line_text_field', 'rich_text_field', 'json', 'money', 'language'))
   OR value_type IN ('single_line_text_field','page_reference','article_reference','product_reference','variant_reference'));

CREATE OR REPLACE FUNCTION commerce.count_session_conversion() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    oid_value bigint;
    visit commerce.analytics_pending_sessions%ROWTYPE;
BEGIN
    IF TG_TABLE_NAME = 'orders' THEN
        oid_value := NEW.id;
    ELSE
        oid_value := NEW.order_id;
    END IF;
    DELETE FROM commerce.analytics_pending_sessions s USING commerce.orders o
    WHERE s.order_id = oid_value AND o.id = s.order_id
      AND o.order_state IN ('processing','on-hold','completed')
      AND s.started_at BETWEEN now()-interval '30 days' AND now()
    RETURNING s.* INTO visit;
    IF NOT FOUND THEN RETURN NULL; END IF;

    INSERT INTO commerce.analytics_conversions VALUES (visit.session_hash, visit.started_at)
    ON CONFLICT DO NOTHING;
    IF FOUND THEN
        INSERT INTO commerce.analytics_session_buckets AS b
            (bucket_start, channel, source, landing, device, country, sessions, cart_sessions, checkout_sessions, converted_sessions)
        VALUES (date_bin(interval '15 minutes',visit.started_at,timestamptz '2000-01-01Z'),
                visit.channel,visit.source,visit.landing,visit.device,visit.country,0,0,0,1)
        ON CONFLICT (bucket_start,channel,source,landing,device,country) DO UPDATE
        SET converted_sessions = b.converted_sessions + 1;
    END IF;
    RETURN NULL;
END $$;
REVOKE ALL ON FUNCTION commerce.count_session_conversion() FROM PUBLIC;
