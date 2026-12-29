-- Before this migration only display order was recorded. Freeze that order
-- for existing catalogs so reordering the editor never changes a price tie.
ALTER TABLE commerce.catalogs ADD COLUMN created_at timestamptz;
UPDATE commerce.catalogs SET created_at=statement_timestamp()-(101-position)*interval '1 microsecond';
ALTER TABLE commerce.catalogs ALTER COLUMN created_at SET DEFAULT clock_timestamp(),
 ALTER COLUMN created_at SET NOT NULL;

CREATE FUNCTION commerce.company_catalog_ids(purchasing jsonb) RETURNS text[]
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE SET search_path TO pg_catalog,pg_temp AS $$
 SELECT CASE WHEN purchasing ? 'catalog_ids' THEN ARRAY(SELECT jsonb_array_elements_text(purchasing->'catalog_ids'))
             WHEN nullif(purchasing->>'catalog','') IS NOT NULL THEN ARRAY[purchasing->>'catalog']
             ELSE '{}'::text[] END
$$;

ALTER TABLE commerce.company_records ADD CONSTRAINT location_catalog_list CHECK (
 NOT purchasing ? 'catalog_ids' OR (
  jsonb_typeof(purchasing->'catalog_ids')='array' AND jsonb_array_length(purchasing->'catalog_ids')<=25
  AND purchasing_catalog IS NOT DISTINCT FROM (purchasing->'catalog_ids'->>0)));

-- This projection is maintained exclusively by the policy writer trigger.
-- Restores can load locations before catalogs in the same transaction.
CREATE TABLE commerce.company_catalog_assignments (
 location_id bigint NOT NULL REFERENCES commerce.company_records(id) ON DELETE CASCADE,
 catalog_id text NOT NULL CONSTRAINT location_catalog REFERENCES commerce.catalogs(catalog_id)
  DEFERRABLE INITIALLY DEFERRED,
 PRIMARY KEY(location_id,catalog_id)
);
CREATE INDEX catalog_locations ON commerce.company_catalog_assignments(catalog_id,location_id);
INSERT INTO commerce.company_catalog_assignments(location_id,catalog_id)
 SELECT id,unnest(commerce.company_catalog_ids(purchasing)) FROM commerce.company_records WHERE parent_id IS NOT NULL;

CREATE FUNCTION commerce.sync_company_catalogs() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE ids text[] := commerce.company_catalog_ids(NEW.purchasing);
BEGIN
 IF TG_OP='UPDATE' AND commerce.company_catalog_ids(OLD.purchasing)=ids THEN RETURN NEW; END IF;
 DELETE FROM commerce.company_catalog_assignments WHERE location_id=NEW.id;
 INSERT INTO commerce.company_catalog_assignments(location_id,catalog_id) SELECT NEW.id,unnest(ids);
 RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.sync_company_catalogs() FROM PUBLIC;
CREATE TRIGGER sync_company_catalogs AFTER INSERT OR UPDATE OF purchasing ON commerce.company_records
 FOR EACH ROW WHEN (NEW.parent_id IS NOT NULL) EXECUTE FUNCTION commerce.sync_company_catalogs();
