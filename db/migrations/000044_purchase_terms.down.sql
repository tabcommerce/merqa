-- Never silently remove a published translation or accepted agreement.
ALTER TABLE commerce.purchase_plan_versions ADD CHECK (terms_translations = '{}'::jsonb);
ALTER TABLE commerce.recurring_authorizations ADD CHECK (displayed_terms IS NULL OR displayed_terms = terms);
ALTER TABLE commerce.recurring_authorizations DROP COLUMN displayed_terms;
ALTER TABLE commerce.purchase_plan_versions DROP COLUMN terms_translations;
