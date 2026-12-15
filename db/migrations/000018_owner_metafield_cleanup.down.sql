DROP TRIGGER remove_customer_metafields ON commerce.customers;
DROP TRIGGER remove_content_metafields ON commerce.content_entries;
CREATE OR REPLACE FUNCTION commerce.delete_owner_metafields() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    -- Same receipt handling as commerce.erase_customer_custom_data: a replayed patch finds no result.
    WITH erased AS (
        DELETE FROM commerce.native_metafield_documents d
        WHERE d.source_id = (SELECT i.store_id FROM public.store_identity i)
          AND d.owner_type = TG_ARGV[0] AND d.owner_id = OLD.id
        RETURNING d.id
    ), expired AS (
        DELETE FROM commerce.custom_data_commands c USING erased e
        WHERE c.operation = 'metafields.patch' AND c.result_id = e.id AND c.expires_at <= now()
    )
    UPDATE commerce.custom_data_commands c
    SET result_id = 0, result_revision = 0, result_json = NULL, request_digest = decode(repeat('00', 32), 'hex')
    FROM erased e
    WHERE c.operation = 'metafields.patch' AND c.result_id = e.id AND c.expires_at > now();
    RETURN OLD;
END
$$;
DROP FUNCTION commerce.custom_values_bytes(jsonb);
