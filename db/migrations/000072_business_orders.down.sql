DROP FUNCTION commerce.check_purchase_location(bigint,bigint,bigint);
DO $$ BEGIN
 IF EXISTS(SELECT FROM commerce.orders WHERE business_purchase<>'{}') OR EXISTS(SELECT FROM commerce.company_records WHERE purchasing<>'{}')
 OR EXISTS(SELECT FROM commerce.native_field_definitions WHERE copy_to_order) THEN RAISE EXCEPTION 'Business orders or configured locations or field mappings still exist'; END IF;
END $$;
DROP TRIGGER revoke_changed_buyer ON commerce.customers;
DROP TRIGGER revoke_buyer ON commerce.customers;
DROP FUNCTION commerce.revoke_buyer();
DROP TRIGGER convert_draft_fields ON commerce.orders;
DROP FUNCTION commerce.convert_draft_fields();
ALTER TABLE commerce.orders DROP COLUMN business_purchase;
ALTER TABLE commerce.company_records DROP COLUMN purchasing;
ALTER TABLE commerce.native_field_definitions DROP COLUMN copy_to_order;
