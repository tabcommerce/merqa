DO $$
BEGIN
 IF EXISTS(SELECT FROM commerce.company_records WHERE jsonb_array_length(purchasing->'catalog_ids')>1)
 THEN RAISE EXCEPTION 'Remove additional location catalogs before downgrading'; END IF;
END $$;
DROP TRIGGER sync_company_catalogs ON commerce.company_records;
DROP FUNCTION commerce.sync_company_catalogs();
DROP TABLE commerce.company_catalog_assignments;
DROP FUNCTION commerce.company_catalog_ids(jsonb);
ALTER TABLE commerce.company_records DROP CONSTRAINT location_catalog_list;
UPDATE commerce.company_records SET purchasing=purchasing-'catalog_ids' WHERE purchasing ? 'catalog_ids';
ALTER TABLE commerce.catalogs DROP COLUMN created_at;
