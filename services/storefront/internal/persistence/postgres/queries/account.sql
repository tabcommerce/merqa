-- Customer accounts on the native customer master. Sign-in codes, sessions and wishlists live beside it;
-- source_id is the store's own id for every row the storefront writes.

-- name: CustomerVisibleMetafields :one
-- The customer's own text fields whose definition the merchant opened to the storefront.
SELECT COALESCE(jsonb_agg(jsonb_build_object('namespace', f.namespace, 'key', f.key, 'name', f.name, 'type', f.value_type,
                                             'value', d.values_json -> f.namespace -> f.key) ORDER BY f.namespace, f.key), '[]'::jsonb)::jsonb AS fields
FROM commerce.native_metafield_documents d
JOIN commerce.native_field_definitions f ON f.owner_type = d.owner_type
WHERE d.owner_type = 'customer' AND d.owner_id = sqlc.arg(customer_id)::bigint AND f.public_read
  AND jsonb_typeof(d.values_json -> f.namespace -> f.key) = 'string';

-- name: LockStoreCustomers :exec
SELECT pg_advisory_xact_lock(hashtextextended('storefront-customers:' || i.store_id::text, 0)) FROM store_identity i;

-- name: CustomerByEmail :one
SELECT c.id, COALESCE(c.email, '')::text AS email, COALESCE(c.first_name, '')::text AS first_name, COALESCE(c.last_name, '')::text AS last_name,
       COALESCE(c.phone, '')::text AS phone
FROM commerce.customers c
WHERE lower(c.email) = lower(sqlc.arg(email)::text)
ORDER BY c.id LIMIT 1;

-- name: CustomerByID :one
SELECT c.id, COALESCE(c.email, '')::text AS email, COALESCE(c.first_name, '')::text AS first_name, COALESCE(c.last_name, '')::text AS last_name,
       COALESCE(c.phone, '')::text AS phone, COALESCE(c.default_billing_address_id, 0)::bigint AS default_billing_address_id,
       COALESCE(c.default_shipping_address_id, 0)::bigint AS default_shipping_address_id
FROM commerce.customers c
WHERE c.id = sqlc.arg(id);

-- name: CreateCustomer :one
-- Called under LockStoreCustomers, after CustomerByEmail found nobody: one customer per address.
SELECT commerce.register_storefront_customer(@email::text)::bigint;

-- name: UpdateCustomerProfile :execrows
UPDATE commerce.customers
SET first_name = sqlc.arg(first_name)::text, last_name = sqlc.arg(last_name)::text, updated_at = now(), version = version + 1
WHERE id = sqlc.arg(id);

-- name: UpdateCustomerEmail :execrows
-- Refused (no row) while another customer of the store already uses the address.
UPDATE commerce.customers c
SET email = sqlc.arg(email)::text, accepts_marketing=false, updated_at = now(), version = version + 1
WHERE c.id = sqlc.arg(id)
  AND NOT EXISTS (SELECT FROM commerce.customers o WHERE o.id <> sqlc.arg(id) AND lower(o.email) = lower(sqlc.arg(email)::text));

-- name: SetCustomerMarketing :execrows
UPDATE commerce.customers SET accepts_marketing = sqlc.arg(accepts)::boolean, updated_at = now(), version = version + 1
WHERE id = sqlc.arg(id);

-- name: CustomerDefaultAddresses :many
-- The customer's default billing and shipping addresses, whichever exist.
SELECT (CASE WHEN a.id = c.default_billing_address_id THEN 'billing' ELSE 'shipping' END)::text AS kind,
       a.id, COALESCE(a.first_name, '')::text AS first_name, COALESCE(a.last_name, '')::text AS last_name, COALESCE(a.company, '')::text AS company,
       COALESCE(a.address1, '')::text AS address1, COALESCE(a.address2, '')::text AS address2, COALESCE(a.city, '')::text AS city,
       COALESCE(a.state, '')::text AS state, COALESCE(a.postcode, '')::text AS postcode, COALESCE(a.country_code, '')::text AS country_code,
       COALESCE(a.phone, '')::text AS phone
FROM commerce.customers c
JOIN commerce.customer_addresses a ON a.customer_id = c.id AND a.id IN (c.default_billing_address_id, c.default_shipping_address_id)
WHERE c.id = sqlc.arg(customer_id)
ORDER BY a.id;

-- name: UpdateCustomerAddress :execrows
UPDATE commerce.customer_addresses
SET first_name = sqlc.arg(first_name)::text, last_name = sqlc.arg(last_name)::text, company = sqlc.arg(company)::text, address1 = sqlc.arg(address1)::text,
    address2 = sqlc.arg(address2)::text, city = sqlc.arg(city)::text, state = sqlc.arg(state)::text, postcode = sqlc.arg(postcode)::text,
    country_code = sqlc.arg(country_code)::text, phone = sqlc.arg(phone)::text, updated_at = now()
WHERE customer_id = sqlc.arg(customer_id) AND id = sqlc.arg(id);

-- name: CreateCustomerAddress :one
INSERT INTO commerce.customer_addresses(customer_id, kind, first_name, last_name, company, address1, address2, city, state, postcode, country_code, phone)
VALUES (sqlc.arg(customer_id), sqlc.arg(kind)::text, sqlc.arg(first_name)::text, sqlc.arg(last_name)::text, sqlc.arg(company)::text,
        sqlc.arg(address1)::text, sqlc.arg(address2)::text, sqlc.arg(city)::text, sqlc.arg(state)::text, sqlc.arg(postcode)::text, sqlc.arg(country_code)::text, sqlc.arg(phone)::text)
RETURNING id;

-- name: SetCustomerDefaultAddress :exec
UPDATE commerce.customers
SET default_billing_address_id = CASE WHEN sqlc.arg(kind)::text = 'billing' THEN sqlc.arg(address_id)::bigint ELSE default_billing_address_id END,
    default_shipping_address_id = CASE WHEN sqlc.arg(kind)::text = 'shipping' THEN sqlc.arg(address_id)::bigint ELSE default_shipping_address_id END,
    updated_at = now(), version = version + 1
WHERE id = sqlc.arg(customer_id);

-- name: LockCustomerSignins :exec
SELECT pg_advisory_xact_lock(hashtextextended('customer-signin:', 0));

-- name: AdmitCustomerSignin :execrows
INSERT INTO customer_signin_events(source_id,issued,attempted_at,address_hash,network_hash)
SELECT sqlc.arg(source_id)::uuid, sqlc.arg(issued)::boolean, sqlc.arg(attempted_at)::timestamp with time zone, sqlc.arg(address_hash)::bytea, sqlc.arg(network_hash)::bytea
FROM customer_signin_events e WHERE e.issued = sqlc.arg(issued) AND e.attempted_at > sqlc.arg(attempted_at)::timestamp with time zone - interval '1 hour'
HAVING count(*) < CASE WHEN sqlc.arg(issued) THEN 500 ELSE 2000 END
 AND count(*) FILTER (WHERE e.network_hash = sqlc.arg(network_hash)) < CASE WHEN sqlc.arg(issued) THEN 10 ELSE 20 END
 AND (NOT sqlc.arg(issued) OR (count(*) FILTER (WHERE e.address_hash = sqlc.arg(address_hash) AND e.source_id = sqlc.arg(source_id)) < 5
 AND count(*) FILTER (WHERE e.address_hash = sqlc.arg(address_hash) AND e.source_id = sqlc.arg(source_id) AND e.attempted_at > sqlc.arg(attempted_at)::timestamp with time zone - interval '1 minute') = 0));

-- name: SaveCustomerSigninCode :execrows
INSERT INTO customer_signin_codes(source_id,address_hash,code_hash,customer_id,issued_at,attempts_left)
VALUES (@source_id,@address_hash,@code_hash,@customer_id,@issued_at,5)
ON CONFLICT (source_id,address_hash) DO UPDATE SET code_hash=excluded.code_hash,customer_id=excluded.customer_id,issued_at=excluded.issued_at,attempts_left=5
WHERE customer_signin_codes.issued_at < excluded.issued_at;

-- name: UseCustomerSigninCode :one
UPDATE customer_signin_codes SET attempts_left=CASE WHEN code_hash = sqlc.arg(code_hash)::bytea THEN 0 ELSE attempts_left-1 END
WHERE source_id = sqlc.arg(source_id) AND address_hash = sqlc.arg(address_hash) AND attempts_left>0
 AND issued_at > sqlc.arg(cutoff)::timestamp with time zone
RETURNING customer_id,code_hash;

-- name: BindCustomerAccount :exec
INSERT INTO customer_account_bindings(source_id,customer_id) VALUES(@source_id,@customer_id)
ON CONFLICT DO NOTHING;

-- name: CreateCustomerAccountSession :exec
INSERT INTO customer_account_sessions(source_id,customer_id,session_hash,address_hash,expires_at)
VALUES(@source_id,@customer_id,@session_hash,@address_hash,@expires_at);

-- name: ReadCustomerAccountSession :one
SELECT customer_id,address_hash FROM customer_account_sessions WHERE source_id = @source_id AND session_hash = @session_hash AND expires_at > sqlc.arg(at)::timestamp with time zone;

-- name: EndCustomerAccountSession :execrows
DELETE FROM customer_account_sessions WHERE source_id = @source_id AND session_hash = @session_hash;

-- name: RevokeCustomerAccountSessions :exec
DELETE FROM customer_account_sessions WHERE source_id = @source_id AND customer_id = @customer_id;

-- name: LockCustomerWishlist :one
SELECT b.wishlist FROM customer_account_bindings b
JOIN customer_account_sessions s USING(source_id,customer_id)
WHERE b.source_id = sqlc.arg(source_id) AND b.customer_id = sqlc.arg(customer_id)
 AND s.session_hash = sqlc.arg(session_hash) AND s.expires_at > sqlc.arg(at)::timestamp with time zone
FOR UPDATE OF b;

-- name: SaveCustomerWishlist :exec
UPDATE customer_account_bindings SET wishlist = sqlc.arg(wishlist)::bigint[]
WHERE source_id = sqlc.arg(source_id) AND customer_id = sqlc.arg(customer_id);

-- name: AccountRegistrationEnabled :one
WITH RECURSIVE markets AS (
 SELECT m FROM store_markets, jsonb_array_elements(markets) AS m
), lineage(m, path) AS (
 SELECT m, ARRAY[m->>'id'] FROM markets WHERE m->>'id' = @market::text
 UNION ALL
 SELECT parent.m, path || (parent.m->>'id') FROM lineage JOIN markets parent ON parent.m->>'id'=lineage.m->>'parent_id'
 WHERE NOT (parent.m->>'id'=ANY(path))
)
SELECT coalesce((SELECT m #>> '{commerce,checkout,values,registration_account}' FROM lineage
 WHERE m #>> '{commerce,checkout,source}'='custom' AND m #>> '{commerce,checkout,values,registration_account}' IS NOT NULL
 ORDER BY cardinality(path) LIMIT 1), (SELECT checkout_settings #>> '{checkout,registration_account}' FROM commerce.store_settings),'no')='yes' AS allowed;
