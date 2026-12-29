ALTER TABLE commerce.company_records
 ADD COLUMN external_id text NOT NULL DEFAULT '' CHECK (length(external_id)<=100),
 ADD COLUMN note text NOT NULL DEFAULT '' CHECK (length(note)<=5000),
 ADD COLUMN main_contact_id bigint REFERENCES commerce.customers(id) DEFERRABLE INITIALLY DEFERRED,
 ADD COLUMN tax_id text NOT NULL DEFAULT '' CHECK (length(tax_id)<=100),
 ADD COLUMN billing_address jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(billing_address)='object'),
 ADD CONSTRAINT company_profile_kind CHECK (
   CASE WHEN parent_id IS NULL THEN billing_address='{}' AND tax_id=''
        ELSE main_contact_id IS NULL END);

CREATE UNIQUE INDEX company_external_id ON commerce.company_records
 ((parent_id IS NULL),lower(external_id)) WHERE external_id<>'';
CREATE INDEX company_main_contact ON commerce.company_records(main_contact_id) WHERE main_contact_id IS NOT NULL;
CREATE INDEX order_purchase_location ON commerce.orders ((business_purchase->>'location_id'))
 WHERE business_purchase ? 'location_id';

-- Both the contact link and buyer grants expire with the profile identity.
CREATE OR REPLACE FUNCTION commerce.revoke_buyer() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 UPDATE commerce.company_records SET main_contact_id=NULL,revision=revision+1 WHERE main_contact_id=OLD.id;
 UPDATE commerce.company_records SET purchasing=jsonb_set(purchasing,'{buyers}',(purchasing->'buyers')-OLD.id::text),revision=revision+1
 WHERE purchasing->'buyers' ? OLD.id::text;
 RETURN OLD;
END $$;
