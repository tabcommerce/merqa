DO $$
BEGIN
    IF EXISTS (SELECT FROM commerce.media_cleanup WHERE review_reason<>'') THEN
        RAISE EXCEPTION 'resolve outstanding media cleanup reviews before downgrade';
    END IF;
END $$;
ALTER TABLE commerce.media_cleanup DROP COLUMN review_reason;
ALTER TABLE commerce.form_versions DROP COLUMN definition_digest;
DROP FUNCTION commerce.form_digest(text,jsonb);
