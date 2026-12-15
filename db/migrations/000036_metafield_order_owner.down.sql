DO $$ BEGIN
 IF EXISTS (SELECT FROM commerce.native_field_definitions WHERE owner_type='order')
 OR EXISTS (SELECT FROM commerce.native_metafield_documents WHERE owner_type='order') THEN
   RAISE EXCEPTION 'Remove order metafields before downgrading';
 END IF;
END $$;
DROP TRIGGER remove_customer_order_fields ON commerce.customers;
DROP FUNCTION commerce.remove_customer_order_fields();
DROP FUNCTION commerce.erase_customer_order_fields(uuid,bigint);
DROP TRIGGER anonymize_order_metafields ON commerce.orders;
DROP TRIGGER remove_order_metafields ON commerce.orders;
ALTER TABLE commerce.native_field_definitions
 DROP CONSTRAINT private_order_fields,
 DROP CONSTRAINT native_field_definitions_owner_type_check,
 ADD CONSTRAINT native_field_definitions_owner_type_check CHECK (owner_type IN ('shop','page','article','product','variant','customer'));
ALTER TABLE commerce.native_metafield_documents
 DROP CONSTRAINT native_metafield_documents_owner_type_check,
 ADD CONSTRAINT native_metafield_documents_owner_type_check CHECK (owner_type IN ('shop','page','article','product','variant','customer'));
