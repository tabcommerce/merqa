-- Storefront Custom Data graphs (custom-data-storefront.md "Standalone Custom Data graph") type an
-- entry's public fields. The storefront role reads them here, never the definitions themselves:
-- only public fields of definitions open to the online store.
CREATE VIEW commerce.public_metaobject_fields WITH (security_barrier='true') AS
 SELECT d.type,
    f.key,
    f.value_type,
    f.is_list
   FROM commerce.metaobject_definitions d
     JOIN commerce.custom_field_definitions f ON f.definition_id = d.id
  WHERE d.storefront_access = 'public_read'::text AND f.public;
