DO $$
BEGIN
 IF EXISTS(SELECT FROM commerce.company_records WHERE external_id<>'' OR note<>'' OR main_contact_id IS NOT NULL OR tax_id<>'' OR billing_address<>'{}')
 THEN RAISE EXCEPTION 'Company profile data still exists'; END IF;
END $$;

CREATE OR REPLACE FUNCTION commerce.revoke_buyer() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 UPDATE commerce.company_records SET purchasing=jsonb_set(purchasing,'{buyers}',(purchasing->'buyers')-OLD.id::text),revision=revision+1
 WHERE purchasing->'buyers' ? OLD.id::text;
 RETURN OLD;
END $$;

DROP INDEX commerce.order_purchase_location;
ALTER TABLE commerce.company_records
 DROP COLUMN external_id, DROP COLUMN note, DROP COLUMN main_contact_id,
 DROP COLUMN tax_id, DROP COLUMN billing_address;
