-- Translations are published with a plan version. Updating them never
-- rewrites the offer a customer accepted.
ALTER TABLE commerce.purchase_plan_versions
    ADD COLUMN terms_translations jsonb NOT NULL DEFAULT '{}'
    CHECK (jsonb_typeof(terms_translations) = 'object');

-- A NULL is an existing authorization for the original, untranslated text.
ALTER TABLE commerce.recurring_authorizations
    ADD COLUMN displayed_terms text CHECK (btrim(displayed_terms) <> '');
