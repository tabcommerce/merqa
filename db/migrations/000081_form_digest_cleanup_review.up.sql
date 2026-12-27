-- previous-release: 86c9c159ce596808336c650eb13e5f8fca99329e
-- The definition has no translated variants. Locale belongs to the answer.
-- Hash only the frozen, shopper-visible question set, never recipient emails.
CREATE FUNCTION commerce.form_digest(title text,fields jsonb) RETURNS text
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE SET search_path=pg_catalog,pg_temp AS $$
    SELECT encode(sha256(convert_to(jsonb_build_array(title,fields)::text,'UTF8')),'hex')
$$;
REVOKE ALL ON FUNCTION commerce.form_digest(text,jsonb) FROM PUBLIC;
ALTER TABLE commerce.form_versions ADD COLUMN definition_digest text
    GENERATED ALWAYS AS (CASE WHEN revision=0 THEN '' ELSE commerce.form_digest(title,fields) END) STORED NOT NULL;

-- Keep the reservation until an operator either confirms retention or
-- requeues the same generation on its original backend. The last lease
-- token identifies one particular review, including across repeated failures.
ALTER TABLE commerce.media_cleanup ADD COLUMN review_reason text NOT NULL DEFAULT ''
    CHECK (review_reason IN ('','storage_changed','retry_exhausted'));
CREATE INDEX media_cleanup_review ON commerce.media_cleanup(generation) WHERE review_reason<>'';
