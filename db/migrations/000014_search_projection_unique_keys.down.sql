DROP TRIGGER remove_variant_metafields ON commerce.product_variants;
DROP TRIGGER remove_product_metafields ON commerce.products;
DROP FUNCTION commerce.delete_owner_metafields();
DROP INDEX commerce.content_entries_slug_key;
DROP INDEX commerce.customers_email_key;

DROP TRIGGER search_text_delete ON commerce.translation_fields;
DROP TRIGGER search_text_update ON commerce.translation_fields;
DROP TRIGGER search_text_insert ON commerce.translation_fields;
DROP TRIGGER search_sku_delete ON commerce.product_variants;
DROP TRIGGER search_sku_update ON commerce.product_variants;
DROP TRIGGER search_sku_insert ON commerce.product_variants;
DROP TRIGGER search_text_delete ON commerce.products;
DROP TRIGGER search_text_update ON commerce.products;
DROP TRIGGER search_text_insert ON commerce.products;
DROP FUNCTION commerce.project_translation_search_changed();
DROP FUNCTION commerce.project_translation_search_inserted();
DROP FUNCTION commerce.project_variant_search_skus();
DROP FUNCTION commerce.project_product_search_deleted();
DROP FUNCTION commerce.project_product_search_updated();
DROP FUNCTION commerce.project_product_search_inserted();
DROP FUNCTION commerce.project_product_search_skus(bigint[]);
DROP TABLE commerce.translation_search_texts;
DROP FUNCTION commerce.search_text(text);

-- The projection of 000001, rebuilt from the translation fields.
CREATE TABLE commerce.translation_search_texts (
    source_id uuid NOT NULL,
    product_id bigint NOT NULL,
    market_id text NOT NULL,
    locale text NOT NULL,
    title text DEFAULT ''::text NOT NULL,
    short_description text DEFAULT ''::text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    title_lower text DEFAULT ''::text NOT NULL,
    body_lower text DEFAULT ''::text NOT NULL,
    search_tsv tsvector DEFAULT ''::tsvector NOT NULL,
    CONSTRAINT translation_search_texts_description_check CHECK ((octet_length(description) <= 1024)),
    CONSTRAINT translation_search_texts_product_id_check CHECK ((product_id > 0)),
    CONSTRAINT translation_search_texts_short_description_check CHECK ((octet_length(short_description) <= 1024))
);

ALTER TABLE ONLY commerce.translation_search_texts
    ADD CONSTRAINT translation_search_texts_pkey PRIMARY KEY (source_id, product_id, market_id, locale);

INSERT INTO commerce.translation_search_texts (source_id, product_id, market_id, locale, title, short_description,
    description, title_lower, body_lower, search_tsv)
SELECT f.source_id, f.object_id, f.market_id, f.locale, f.title, f.excerpt, f.description, lower(f.title),
    lower(concat_ws(' ', nullif(f.excerpt, ''), nullif(f.description, ''))),
    commerce.product_search_vector(f.title, '', f.excerpt, f.description)
FROM (
    SELECT t.source_id, t.object_id, t.market_id, t.locale,
        commerce.plain_snippet(max(t.value) FILTER (WHERE t.field = 'title'), 1024) AS title,
        commerce.plain_snippet(max(t.value) FILTER (WHERE t.field = 'short_description'), 1024) AS excerpt,
        commerce.plain_snippet(max(t.value) FILTER (WHERE t.field = 'description'), 1024) AS description
    FROM commerce.translation_fields t
    WHERE t.object_type = 'product' AND t.field IN ('title', 'short_description', 'description')
    GROUP BY t.source_id, t.object_id, t.market_id, t.locale
) f;

CREATE INDEX translation_search_texts_body_trgm_idx ON commerce.translation_search_texts USING gin (body_lower public.gin_trgm_ops);
CREATE INDEX translation_search_texts_lookup_idx ON commerce.translation_search_texts USING btree (source_id, market_id, locale, product_id);
CREATE INDEX translation_search_texts_title_trgm_idx ON commerce.translation_search_texts USING gin (title_lower public.gin_trgm_ops);
CREATE INDEX translation_search_texts_tsv_idx ON commerce.translation_search_texts USING gin (search_tsv);

CREATE FUNCTION commerce.refresh_translation_search_text(target_source uuid, target_product bigint, target_market text, target_locale text) RETURNS void
    LANGUAGE plpgsql
    AS $$
DECLARE
    title text;
    excerpt text;
    description text;
BEGIN
    -- A product's fields can be edited in different transactions. Serialize
    -- their projection and take a fresh snapshot after acquiring the lock.
    PERFORM pg_advisory_xact_lock(hashtextextended(
        jsonb_build_array('translation_search_texts', target_source, target_product, target_market, target_locale)::text, 0));
    SELECT plain_snippet(max(value) FILTER (WHERE field = 'title'), 1024),
        plain_snippet(max(value) FILTER (WHERE field = 'short_description'), 1024),
        plain_snippet(max(value) FILTER (WHERE field = 'description'), 1024)
    INTO title, excerpt, description
    FROM translation_fields
    WHERE (source_id, object_id, market_id, locale) = (target_source, target_product, target_market, target_locale)
      AND object_type = 'product' AND field IN ('title', 'short_description', 'description')
    HAVING count(*) > 0;

    IF NOT FOUND THEN
        DELETE FROM translation_search_texts
        WHERE (source_id, product_id, market_id, locale) = (target_source, target_product, target_market, target_locale);
        RETURN;
    END IF;

    INSERT INTO translation_search_texts (source_id, product_id, market_id, locale, title, short_description,
        description, title_lower, body_lower, search_tsv)
    VALUES (target_source, target_product, target_market, target_locale, title, excerpt, description,
        lower(title), lower(concat_ws(' ', nullif(excerpt, ''), nullif(description, ''))),
        product_search_vector(title, '', excerpt, description))
    ON CONFLICT (source_id, product_id, market_id, locale) DO UPDATE SET
        title = EXCLUDED.title, short_description = EXCLUDED.short_description, description = EXCLUDED.description,
        title_lower = EXCLUDED.title_lower, body_lower = EXCLUDED.body_lower, search_tsv = EXCLUDED.search_tsv;
END $$;

CREATE FUNCTION commerce.sync_translation_search_text() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    PERFORM set_config('search_path', format('pg_catalog,%I,pg_temp', TG_TABLE_SCHEMA), true);

    IF TG_OP <> 'DELETE' AND NEW.object_type = 'product' AND NEW.field IN ('title', 'short_description', 'description') THEN
        PERFORM refresh_translation_search_text(NEW.source_id, NEW.object_id, NEW.market_id, NEW.locale);
        IF TG_OP = 'INSERT' OR
            (OLD.source_id, OLD.object_type, OLD.object_id, OLD.market_id, OLD.locale) =
            (NEW.source_id, NEW.object_type, NEW.object_id, NEW.market_id, NEW.locale) THEN
            RETURN NEW;
        END IF;
    END IF;
    IF TG_OP <> 'INSERT' AND OLD.object_type = 'product' AND OLD.field IN ('title', 'short_description', 'description') THEN
        PERFORM refresh_translation_search_text(OLD.source_id, OLD.object_id, OLD.market_id, OLD.locale);
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER translation_search_text_delete AFTER DELETE ON commerce.translation_fields FOR EACH ROW WHEN (((old.object_type = 'product'::text) AND (old.field = ANY (ARRAY['title'::text, 'short_description'::text, 'description'::text])))) EXECUTE FUNCTION commerce.sync_translation_search_text();
CREATE TRIGGER translation_search_text_insert AFTER INSERT ON commerce.translation_fields FOR EACH ROW WHEN (((new.object_type = 'product'::text) AND (new.field = ANY (ARRAY['title'::text, 'short_description'::text, 'description'::text])))) EXECUTE FUNCTION commerce.sync_translation_search_text();
CREATE TRIGGER translation_search_text_update AFTER UPDATE ON commerce.translation_fields FOR EACH ROW WHEN ((((old.object_type = 'product'::text) AND (old.field = ANY (ARRAY['title'::text, 'short_description'::text, 'description'::text]))) OR ((new.object_type = 'product'::text) AND (new.field = ANY (ARRAY['title'::text, 'short_description'::text, 'description'::text]))))) EXECUTE FUNCTION commerce.sync_translation_search_text();
