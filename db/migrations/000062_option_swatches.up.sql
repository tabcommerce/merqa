-- The storefront may see the swatch of a linked option, never the entry document.
CREATE VIEW commerce.option_swatches WITH (security_barrier=true) AS
SELECT v.id AS value_id, e.values_json->>'hex' AS color, m.url AS image
FROM commerce.product_option_values v
JOIN commerce.metaobject_entries e ON e.id=v.metaobject_id AND e.status='active' AND e.deleted_at IS NULL
JOIN commerce.metaobject_definitions d ON d.id=e.definition_id AND d.type='merqa_color'
LEFT JOIN commerce.media_files m ON m.id=CASE WHEN e.values_json->>'image_id' ~ '^[0-9]{1,18}$'
    THEN (e.values_json->>'image_id')::bigint END AND m.mime_type LIKE 'image/%'
WHERE e.values_json->>'hex' ~ '^#[0-9A-Fa-f]{6}$';
