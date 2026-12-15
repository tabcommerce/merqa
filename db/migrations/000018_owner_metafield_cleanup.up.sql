-- previous-release: fdc417b239e3647c8b601b1fe1f6c4f2b7e0e1db
-- The previous release keeps working: it neither creates nor reads the objects added here.

-- The quota size of a metafield document: the length of its compact JSON as Go's encoder writes it,
-- which is how the API charges a document (customdata.ApplyUsage). jsonb prints ": " and ", " where the
-- encoder prints ":" and ",", and the encoder writes < > & U+2028 U+2029 as six-byte \uXXXX escapes.
CREATE FUNCTION commerce.custom_values_bytes(doc jsonb) RETURNS bigint
LANGUAGE sql IMMUTABLE STRICT SET search_path = pg_catalog, pg_temp
RETURN octet_length(doc::text)
     - (SELECT coalesce(sum(CASE jsonb_typeof(n.node)
                                WHEN 'object' THEN greatest(2 * k.members - 1, 0)
                                WHEN 'array' THEN greatest(jsonb_array_length(n.node) - 1, 0)
                                ELSE 0 END), 0)
        FROM jsonb_path_query(doc, 'strict $.**') AS n(node)
        CROSS JOIN LATERAL (SELECT CASE WHEN jsonb_typeof(n.node) = 'object'
                                        THEN (SELECT count(*) FROM jsonb_object_keys(n.node)) ELSE 0 END AS members) k)
     + 5 * length(regexp_replace(doc::text, '[^<>&]', '', 'g'))
     + 3 * length(regexp_replace(doc::text, U&'[^\2028\2029]', '', 'g'));

-- A metafield document goes with its owner, in the owner's transaction, for every owner kind.
-- The trigger takes the lock every custom-data command holds from its first statement
-- (LockCustomDataGraph), so a patch that found the owner commits its document before the trigger looks
-- for one, and a patch that starts later no longer finds the owner. The document's quota is released
-- with it. Runs in READ COMMITTED like every writer of these tables.
CREATE OR REPLACE FUNCTION commerce.delete_owner_metafields() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    store uuid := (SELECT i.store_id FROM public.store_identity i);
    owner text := TG_ARGV[0];
    freed_rows bigint;
    freed_bytes bigint;
BEGIN
    IF owner = 'content' THEN
        owner := OLD.kind;
        IF owner NOT IN ('page', 'article') THEN RETURN OLD; END IF;
    END IF;
    IF store IS NULL THEN RETURN OLD; END IF;
    PERFORM pg_advisory_xact_lock(hashtextextended('custom-data:' || store::text, 0));
    -- Same receipt handling as commerce.erase_customer_custom_data: a replayed patch finds no result.
    WITH erased AS (
        DELETE FROM commerce.native_metafield_documents d
        WHERE d.source_id = store AND d.owner_type = owner AND d.owner_id = OLD.id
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
CREATE TRIGGER remove_content_metafields AFTER DELETE ON commerce.content_entries
    FOR EACH ROW EXECUTE FUNCTION commerce.delete_owner_metafields('content');
CREATE TRIGGER remove_customer_metafields AFTER DELETE ON commerce.customers
    FOR EACH ROW EXECUTE FUNCTION commerce.delete_owner_metafields('customer');

-- Documents of this store left behind by pages, articles and customers deleted before this migration.
-- Documents recorded under another source are not this store's rows to judge and stay.
WITH erased AS (
    DELETE FROM commerce.native_metafield_documents d
    WHERE d.source_id = (SELECT i.store_id FROM public.store_identity i)
      AND ((d.owner_type IN ('page', 'article')
            AND NOT EXISTS (SELECT FROM commerce.content_entries e WHERE e.id = d.owner_id AND e.kind = d.owner_type))
        OR (d.owner_type = 'customer' AND NOT EXISTS (SELECT FROM commerce.customers c WHERE c.id = d.owner_id)))
    RETURNING d.id, d.values_json
), expired AS (
    DELETE FROM commerce.custom_data_commands c USING erased e
    WHERE c.operation = 'metafields.patch' AND c.result_id = e.id AND c.expires_at <= now()
), retained AS (
    UPDATE commerce.custom_data_commands c
    SET result_id = 0, result_revision = 0, result_json = NULL, request_digest = decode(repeat('00', 32), 'hex')
    FROM erased e
    WHERE c.operation = 'metafields.patch' AND c.result_id = e.id AND c.expires_at > now()
), freed AS (
    SELECT count(*) AS n, coalesce(sum(commerce.custom_values_bytes(e.values_json)), 0) AS bytes FROM erased e
)
UPDATE commerce.extension_usage u
SET used_rows = greatest(u.used_rows - f.n, 0), used_bytes = greatest(u.used_bytes - f.bytes, 0)
FROM freed f WHERE f.n > 0;
