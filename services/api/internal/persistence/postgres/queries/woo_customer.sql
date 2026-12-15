-- name: ImportWooCustomer :one
WITH changed AS (
 UPDATE commerce.customers SET email = @email::text, first_name = @first_name::text,last_name = @last_name::text,
 phone = @phone::text,
 -- A customer who registered here before the import reached them keeps the consent they gave here and
 -- the day they joined; the source's values are for customers the import created.
 accepts_marketing = CASE WHEN @adopted::bool THEN accepts_marketing ELSE @marketing::bool END,
 created_at = CASE WHEN @adopted::bool THEN created_at ELSE @registered::timestamptz END,updated_at=now(),version=version+1
 WHERE id = @target_id::bigint RETURNING id,default_billing_address_id,default_shipping_address_id
), created AS (
 INSERT INTO commerce.customers(email,first_name,last_name,phone,accepts_marketing,created_at)
 SELECT @email::text,@first_name::text,@last_name::text,@phone::text,@marketing::bool,@registered::timestamptz WHERE @target_id::bigint=0
 RETURNING id,default_billing_address_id,default_shipping_address_id
)
SELECT id,coalesce(default_billing_address_id,0)::bigint AS billing_id,coalesce(default_shipping_address_id,0)::bigint AS shipping_id FROM changed
UNION ALL SELECT id,0,0 FROM created;

-- name: SetImportedAddressPhone :exec
UPDATE commerce.customer_addresses SET phone = @phone::text WHERE customer_id = @customer_id AND id = @address_id;

-- name: SetImportedDefaultAddresses :exec
UPDATE commerce.customers SET default_billing_address_id=nullif(@billing_id::bigint,0),default_shipping_address_id=nullif(@shipping_id::bigint,0)
WHERE id = @customer_id;
