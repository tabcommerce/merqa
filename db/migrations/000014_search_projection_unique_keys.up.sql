-- previous-release: c4afe74d96d6a915414e20aaaadf5c1dbd7962b4
-- The previous release never reads commerce.translation_search_texts; it only maintains it by trigger.

-- 1. Search projection. One row per product and language holds the lowercased plain-text title and
-- summary: (market_id, locale) = ('', '') is the store's own language, every other key is a translation.
-- The store's own row also holds the product's SKUs, so a search reads this one table.
-- Statement-level triggers maintain it, so one statement costs one projection pass and no per-row lock.
DROP TRIGGER translation_search_text_insert ON commerce.translation_fields;
DROP TRIGGER translation_search_text_update ON commerce.translation_fields;
DROP TRIGGER translation_search_text_delete ON commerce.translation_fields;
DROP FUNCTION commerce.sync_translation_search_text();
DROP FUNCTION commerce.refresh_translation_search_text(uuid, bigint, text, text);
DROP TABLE commerce.translation_search_texts;

-- A NULL column means "no text"; the triggers also use NULL for "this statement did not touch the field".
CREATE TABLE commerce.translation_search_texts (
    product_id bigint NOT NULL,
    market_id text NOT NULL,
    locale text NOT NULL,
    title_lower text,
    summary_lower text,
    sku_lower text,
    CONSTRAINT translation_search_texts_pkey PRIMARY KEY (product_id, market_id, locale),
    CONSTRAINT translation_search_texts_product_id_check CHECK (product_id > 0)
);

-- The searched form of a title or summary: plain text (tags and entities resolved), at most 1024 bytes, lowercased.
CREATE FUNCTION commerce.search_text(value text) RETURNS text
LANGUAGE sql IMMUTABLE SET search_path = pg_catalog, pg_temp
RETURN lower(commerce.plain_snippet(value, 1024));

-- The SKUs a search finds a product by: its own and its published variants', one per line.
CREATE FUNCTION commerce.project_product_search_skus(ids bigint[]) RETURNS void
LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    INSERT INTO commerce.translation_search_texts AS s (product_id, market_id, locale, sku_lower)
    SELECT k.id, '', '', lower(nullif(concat_ws(E'\n', nullif(max(p.sku), ''), string_agg(v.sku, E'\n' ORDER BY v.id)), ''))
    FROM (SELECT DISTINCT i.id FROM unnest(ids) AS i(id) WHERE i.id IS NOT NULL) k
    LEFT JOIN commerce.products p ON p.id = k.id
    LEFT JOIN commerce.product_variants v ON v.product_id = k.id AND v.status = 'publish' AND v.sku <> ''
    GROUP BY k.id
    HAVING max(p.id) IS NOT NULL OR count(v.id) > 0
    ON CONFLICT (product_id, market_id, locale) DO UPDATE SET sku_lower = EXCLUDED.sku_lower;
$$;

INSERT INTO commerce.translation_search_texts(product_id, market_id, locale, title_lower, summary_lower)
SELECT p.id, '', '', commerce.search_text(p.title), commerce.search_text(p.short_description)
FROM commerce.products p;
SELECT commerce.project_product_search_skus(ARRAY(SELECT p.id FROM commerce.products p));

INSERT INTO commerce.translation_search_texts(product_id, market_id, locale, title_lower, summary_lower)
SELECT t.object_id, t.market_id, t.locale,
       max(commerce.search_text(t.value)) FILTER (WHERE t.field = 'title'),
       max(commerce.search_text(t.value)) FILTER (WHERE t.field = 'short_description')
FROM commerce.translation_fields t
WHERE t.object_type = 'product' AND t.field IN ('title', 'short_description') AND t.value <> ''
GROUP BY t.object_id, t.market_id, t.locale;

-- The store's own language: every product has a row, removed with the product together with its translations' rows.
-- Variants may be written before, with or after their product; each trigger sets only the columns it owns.
CREATE FUNCTION commerce.project_product_search_inserted() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE ids bigint[];
BEGIN
    INSERT INTO commerce.translation_search_texts AS s (product_id, market_id, locale, title_lower, summary_lower)
    SELECT n.id, '', '', commerce.search_text(n.title), commerce.search_text(n.short_description)
    FROM inserted n
    ON CONFLICT (product_id, market_id, locale) DO UPDATE
        SET title_lower = EXCLUDED.title_lower, summary_lower = EXCLUDED.summary_lower;
    SELECT array_agg(n.id) INTO ids FROM inserted n WHERE n.sku <> '';
    IF ids IS NOT NULL THEN
        PERFORM commerce.project_product_search_skus(ids);
    END IF;
    RETURN NULL;
END
$$;

CREATE FUNCTION commerce.project_product_search_updated() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE ids bigint[];
BEGIN
    INSERT INTO commerce.translation_search_texts AS s (product_id, market_id, locale, title_lower, summary_lower)
    SELECT n.id, '', '', commerce.search_text(n.title), commerce.search_text(n.short_description)
    FROM after n JOIN before o ON o.id = n.id
    WHERE (o.title, o.short_description) IS DISTINCT FROM (n.title, n.short_description)
    ON CONFLICT (product_id, market_id, locale) DO UPDATE
        SET title_lower = EXCLUDED.title_lower, summary_lower = EXCLUDED.summary_lower;
    SELECT array_agg(n.id) INTO ids FROM after n JOIN before o ON o.id = n.id WHERE o.sku IS DISTINCT FROM n.sku;
    IF ids IS NOT NULL THEN
        PERFORM commerce.project_product_search_skus(ids);
    END IF;
    RETURN NULL;
END
$$;

CREATE FUNCTION commerce.project_product_search_deleted() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    DELETE FROM commerce.translation_search_texts s USING before o WHERE s.product_id = o.id;
    RETURN NULL;
END
$$;

CREATE FUNCTION commerce.project_variant_search_skus() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE ids bigint[];
BEGIN
    IF TG_OP = 'INSERT' THEN
        SELECT array_agg(DISTINCT n.product_id) INTO ids FROM after n WHERE n.sku <> '';
    ELSIF TG_OP = 'DELETE' THEN
        SELECT array_agg(DISTINCT o.product_id) INTO ids FROM before o WHERE o.sku <> '';
    ELSE
        SELECT array_agg(DISTINCT x.product_id) INTO ids
        FROM after n JOIN before o ON o.id = n.id CROSS JOIN LATERAL (VALUES (o.product_id), (n.product_id)) x(product_id)
        WHERE (o.product_id, o.sku, o.status) IS DISTINCT FROM (n.product_id, n.sku, n.status);
    END IF;
    IF ids IS NOT NULL THEN
        PERFORM commerce.project_product_search_skus(ids);
    END IF;
    RETURN NULL;
END
$$;

-- Translations. A new field row has no earlier value, so an insert only adds text. Two transactions may
-- write the title and the summary of one product and language at the same time: each sets only its own
-- column, and ON CONFLICT DO UPDATE applies that to the row the other one committed.
CREATE FUNCTION commerce.project_translation_search_inserted() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    INSERT INTO commerce.translation_search_texts AS s (product_id, market_id, locale, title_lower, summary_lower)
    SELECT n.object_id, n.market_id, n.locale,
           max(commerce.search_text(n.value)) FILTER (WHERE n.field = 'title'),
           max(commerce.search_text(n.value)) FILTER (WHERE n.field = 'short_description')
    FROM inserted n
    WHERE n.object_type = 'product' AND n.field IN ('title', 'short_description') AND n.value <> ''
    GROUP BY n.object_id, n.market_id, n.locale
    ON CONFLICT (product_id, market_id, locale) DO UPDATE
        SET title_lower = coalesce(EXCLUDED.title_lower, s.title_lower),
            summary_lower = coalesce(EXCLUDED.summary_lower, s.summary_lower);
    RETURN NULL;
END
$$;

-- Updates and deletes re-read the changed fields: '' for a field that is now empty or gone. A statement
-- that changes neither text nor key (the store identity rewrite of a restore) projects nothing.
CREATE FUNCTION commerce.project_translation_search_changed() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    products bigint[];
    markets text[];
    locales text[];
BEGIN
    IF TG_OP = 'UPDATE' THEN
        WITH changed AS (
            SELECT DISTINCT d.object_id, d.market_id, d.locale, d.field FROM (
                (SELECT o.object_id, o.market_id, o.locale, o.field, o.value FROM before o
                 WHERE o.object_type = 'product' AND o.field IN ('title', 'short_description')
                 EXCEPT ALL
                 SELECT n.object_id, n.market_id, n.locale, n.field, n.value FROM after n
                 WHERE n.object_type = 'product' AND n.field IN ('title', 'short_description'))
                UNION ALL
                (SELECT n.object_id, n.market_id, n.locale, n.field, n.value FROM after n
                 WHERE n.object_type = 'product' AND n.field IN ('title', 'short_description')
                 EXCEPT ALL
                 SELECT o.object_id, o.market_id, o.locale, o.field, o.value FROM before o
                 WHERE o.object_type = 'product' AND o.field IN ('title', 'short_description'))
            ) d
        ), saved AS (
            INSERT INTO commerce.translation_search_texts AS s (product_id, market_id, locale, title_lower, summary_lower)
            SELECT c.object_id, c.market_id, c.locale,
                   max(commerce.search_text(coalesce(t.value, ''))) FILTER (WHERE c.field = 'title'),
                   max(commerce.search_text(coalesce(t.value, ''))) FILTER (WHERE c.field = 'short_description')
            FROM changed c
            LEFT JOIN commerce.translation_fields t ON t.object_type = 'product' AND t.object_id = c.object_id
                AND t.market_id = c.market_id AND t.locale = c.locale AND t.field = c.field
            GROUP BY c.object_id, c.market_id, c.locale
            ON CONFLICT (product_id, market_id, locale) DO UPDATE
                SET title_lower = coalesce(EXCLUDED.title_lower, s.title_lower),
                    summary_lower = coalesce(EXCLUDED.summary_lower, s.summary_lower)
            RETURNING s.product_id, s.market_id, s.locale, s.title_lower, s.summary_lower
        )
        SELECT array_agg(v.product_id), array_agg(v.market_id), array_agg(v.locale) INTO products, markets, locales
        FROM saved v WHERE coalesce(v.title_lower, '') = '' AND coalesce(v.summary_lower, '') = '';
    ELSE
        WITH saved AS (
            INSERT INTO commerce.translation_search_texts AS s (product_id, market_id, locale, title_lower, summary_lower)
            SELECT c.object_id, c.market_id, c.locale,
                   max(commerce.search_text(coalesce(t.value, ''))) FILTER (WHERE c.field = 'title'),
                   max(commerce.search_text(coalesce(t.value, ''))) FILTER (WHERE c.field = 'short_description')
            FROM (SELECT DISTINCT o.object_id, o.market_id, o.locale, o.field FROM before o
                  WHERE o.object_type = 'product' AND o.field IN ('title', 'short_description')) c
            LEFT JOIN commerce.translation_fields t ON t.object_type = 'product' AND t.object_id = c.object_id
                AND t.market_id = c.market_id AND t.locale = c.locale AND t.field = c.field
            GROUP BY c.object_id, c.market_id, c.locale
            ON CONFLICT (product_id, market_id, locale) DO UPDATE
                SET title_lower = coalesce(EXCLUDED.title_lower, s.title_lower),
                    summary_lower = coalesce(EXCLUDED.summary_lower, s.summary_lower)
            RETURNING s.product_id, s.market_id, s.locale, s.title_lower, s.summary_lower
        )
        SELECT array_agg(v.product_id), array_agg(v.market_id), array_agg(v.locale) INTO products, markets, locales
        FROM saved v WHERE coalesce(v.title_lower, '') = '' AND coalesce(v.summary_lower, '') = '';
    END IF;
    IF products IS NOT NULL THEN
        DELETE FROM commerce.translation_search_texts s
        USING unnest(products, markets, locales) AS e(product_id, market_id, locale)
        WHERE (s.product_id, s.market_id, s.locale) = (e.product_id, e.market_id, e.locale)
          AND coalesce(s.title_lower, '') = '' AND coalesce(s.summary_lower, '') = '';
    END IF;
    RETURN NULL;
END
$$;

REVOKE ALL ON FUNCTION commerce.project_product_search_skus(bigint[]), commerce.project_product_search_inserted(),
    commerce.project_product_search_updated(), commerce.project_product_search_deleted(),
    commerce.project_variant_search_skus(), commerce.project_translation_search_inserted(),
    commerce.project_translation_search_changed() FROM PUBLIC;

CREATE TRIGGER search_text_insert AFTER INSERT ON commerce.products
    REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION commerce.project_product_search_inserted();
CREATE TRIGGER search_text_update AFTER UPDATE ON commerce.products
    REFERENCING OLD TABLE AS before NEW TABLE AS after FOR EACH STATEMENT EXECUTE FUNCTION commerce.project_product_search_updated();
CREATE TRIGGER search_text_delete AFTER DELETE ON commerce.products
    REFERENCING OLD TABLE AS before FOR EACH STATEMENT EXECUTE FUNCTION commerce.project_product_search_deleted();
CREATE TRIGGER search_sku_insert AFTER INSERT ON commerce.product_variants
    REFERENCING NEW TABLE AS after FOR EACH STATEMENT EXECUTE FUNCTION commerce.project_variant_search_skus();
CREATE TRIGGER search_sku_update AFTER UPDATE ON commerce.product_variants
    REFERENCING OLD TABLE AS before NEW TABLE AS after FOR EACH STATEMENT EXECUTE FUNCTION commerce.project_variant_search_skus();
CREATE TRIGGER search_sku_delete AFTER DELETE ON commerce.product_variants
    REFERENCING OLD TABLE AS before FOR EACH STATEMENT EXECUTE FUNCTION commerce.project_variant_search_skus();
CREATE TRIGGER search_text_insert AFTER INSERT ON commerce.translation_fields
    REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION commerce.project_translation_search_inserted();
CREATE TRIGGER search_text_update AFTER UPDATE ON commerce.translation_fields
    REFERENCING OLD TABLE AS before NEW TABLE AS after FOR EACH STATEMENT EXECUTE FUNCTION commerce.project_translation_search_changed();
CREATE TRIGGER search_text_delete AFTER DELETE ON commerce.translation_fields
    REFERENCING OLD TABLE AS before FOR EACH STATEMENT EXECUTE FUNCTION commerce.project_translation_search_changed();

-- 2. One customer per address, compared the way sign-in compares it. Two accounts that already share an
-- address are a merchant decision (orders, addresses and sign-in belong to one of them), so the migration
-- stops and names them instead of choosing.
DO $$
DECLARE duplicates text;
BEGIN
    SELECT string_agg(format('%s (customer ids %s)', d.address, d.ids), '; ') INTO duplicates FROM (
        SELECT lower(c.email) AS address, string_agg(c.id::text, ', ' ORDER BY c.id) AS ids
        FROM commerce.customers c WHERE c.email <> ''
        GROUP BY lower(c.email) HAVING count(*) > 1 ORDER BY lower(c.email) LIMIT 20
    ) d;
    IF duplicates IS NOT NULL THEN
        RAISE EXCEPTION 'customers share an email address: %', duplicates
            USING HINT = 'Keep one customer per address (move the orders and addresses to it, then delete or re-address the others) and run the migration again. See db/README.md, "Unique keys".';
    END IF;
END
$$;
CREATE UNIQUE INDEX customers_email_key ON commerce.customers (lower(email)) WHERE email <> '';

-- 3. One page, blog or article per URL: a page or blog by its slug, an article by its slug within its blog.
-- Among entries that already share a URL the oldest keeps it, as the storefront served that one; the others
-- get their id appended.
UPDATE commerce.content_entries e SET slug = e.slug || '-' || e.id, version = e.version + 1, updated_at = now()
WHERE e.slug <> '' AND EXISTS (
    SELECT FROM commerce.content_entries o
    WHERE o.kind = e.kind AND coalesce(o.blog_id, 0) = coalesce(e.blog_id, 0) AND o.slug = e.slug AND o.id < e.id);
CREATE UNIQUE INDEX content_entries_slug_key ON commerce.content_entries (kind, coalesce(blog_id, 0), slug) WHERE slug <> '';

-- 4. A product's and a variant's metafield document goes with its owner, in the owner's transaction.
CREATE FUNCTION commerce.delete_owner_metafields() RETURNS trigger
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
REVOKE ALL ON FUNCTION commerce.delete_owner_metafields() FROM PUBLIC;
CREATE TRIGGER remove_product_metafields AFTER DELETE ON commerce.products
    FOR EACH ROW EXECUTE FUNCTION commerce.delete_owner_metafields('product');
CREATE TRIGGER remove_variant_metafields AFTER DELETE ON commerce.product_variants
    FOR EACH ROW EXECUTE FUNCTION commerce.delete_owner_metafields('variant');

-- Documents left behind by products and variants deleted before this migration.
WITH erased AS (
    DELETE FROM commerce.native_metafield_documents d
    WHERE (d.owner_type = 'product' AND NOT EXISTS (SELECT FROM commerce.products p WHERE p.id = d.owner_id))
       OR (d.owner_type = 'variant' AND NOT EXISTS (SELECT FROM commerce.product_variants v WHERE v.id = d.owner_id))
    RETURNING d.id
), expired AS (
    DELETE FROM commerce.custom_data_commands c USING erased e
    WHERE c.operation = 'metafields.patch' AND c.result_id = e.id AND c.expires_at <= now()
)
UPDATE commerce.custom_data_commands c
SET result_id = 0, result_revision = 0, result_json = NULL, request_digest = decode(repeat('00', 32), 'hex')
FROM erased e
WHERE c.operation = 'metafields.patch' AND c.result_id = e.id AND c.expires_at > now();
