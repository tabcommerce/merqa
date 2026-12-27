-- previous-release: packages/contracts/custom-data.md
-- Existing fields keep their representations. No stored document needs rewriting.
ALTER TABLE commerce.native_field_definitions
 DROP CONSTRAINT native_field_definitions_check,
 DROP CONSTRAINT native_field_definitions_value_type_check,
 ADD CONSTRAINT native_field_definitions_check CHECK (NOT is_list OR value_type LIKE '%\_reference'
   OR (value_type IN ('single_line_text_field', 'number_integer', 'number_decimal', 'date', 'date_time', 'color', 'url', 'link', 'rating', 'antenna_gain', 'area', 'battery_charge_capacity', 'battery_energy_capacity', 'capacitance', 'concentration', 'data_storage_capacity', 'data_transfer_rate', 'dimension', 'display_density', 'distance', 'duration', 'electric_current', 'electrical_resistance', 'energy', 'frequency', 'illuminance', 'inductance', 'luminous_flux', 'mass_flow_rate', 'power', 'pressure', 'resolution', 'rotational_speed', 'sound_level', 'speed', 'temperature', 'thermal_power', 'voltage', 'volume', 'volumetric_flow_rate', 'weight'))),
 ADD CONSTRAINT native_field_definitions_value_type_check CHECK (
   (value_type IN ('single_line_text_field', 'number_integer', 'number_decimal', 'date', 'date_time', 'color', 'url', 'link', 'rating', 'antenna_gain', 'area', 'battery_charge_capacity', 'battery_energy_capacity', 'capacitance', 'concentration', 'data_storage_capacity', 'data_transfer_rate', 'dimension', 'display_density', 'distance', 'duration', 'electric_current', 'electrical_resistance', 'energy', 'frequency', 'illuminance', 'inductance', 'luminous_flux', 'mass_flow_rate', 'power', 'pressure', 'resolution', 'rotational_speed', 'sound_level', 'speed', 'temperature', 'thermal_power', 'voltage', 'volume', 'volumetric_flow_rate', 'weight', 'boolean', 'multi_line_text_field', 'rich_text_field', 'json', 'money', 'language'))
   OR value_type IN ('single_line_text_field','page_reference','article_reference','product_reference','variant_reference'));

ALTER TABLE commerce.native_field_definitions
 DROP CONSTRAINT native_field_definitions_owner_type_check,
 ADD CONSTRAINT native_field_definitions_owner_type_check CHECK (owner_type IN ('shop','page','article','product','variant','customer','order','collection','file'));
ALTER TABLE commerce.native_metafield_documents
 DROP CONSTRAINT native_metafield_documents_owner_type_check,
 ADD CONSTRAINT native_metafield_documents_owner_type_check CHECK (owner_type IN ('shop','page','article','product','variant','customer','order','collection','file'));
ALTER TABLE commerce.native_field_definitions
 DROP CONSTRAINT native_field_definitions_customer_check,
 ADD CONSTRAINT native_field_definitions_customer_check CHECK (
   (NOT public_read OR owner_type IN ('customer','product','variant'))
   AND (owner_type <> 'customer' OR (value_type NOT LIKE '%\_reference' AND (NOT public_read OR (value_type='single_line_text_field' AND NOT is_list)))));
CREATE TRIGGER remove_collection_metafields AFTER DELETE ON commerce.collections FOR EACH ROW EXECUTE FUNCTION commerce.delete_owner_metafields('collection');
CREATE TRIGGER remove_file_metafields AFTER DELETE ON commerce.media_files FOR EACH ROW EXECUTE FUNCTION commerce.delete_owner_metafields('file');
