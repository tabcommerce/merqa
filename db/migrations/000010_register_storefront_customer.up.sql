-- Registration can claim guest orders only for the new customer's address.
-- Keep UPDATE(customer_id) on the orders table outside the storefront role.
CREATE FUNCTION commerce.register_storefront_customer(address text) RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE customer bigint;
BEGIN
    INSERT INTO commerce.customers(email, first_name, last_name, phone, accepts_marketing, tags, metadata)
    VALUES (address, '', '', '', false, '[]', '{}') RETURNING id INTO customer;
    UPDATE commerce.orders SET customer_id=customer, version=version+1, updated_at=now()
    WHERE customer_id IS NULL AND lower(billing_address->>'email')=lower(address);
    RETURN customer;
END
$$;
REVOKE ALL ON FUNCTION commerce.register_storefront_customer(text) FROM PUBLIC;
