-- The Admin's customers, read and written on the store's own rows. A customer is an email address: the
-- customer master row (commerce.customers) when there is one, joined with the orders placed by that
-- customer or, for guests, under that billing email. An order belongs to its customer's current email
-- when it names a customer, else to its billing email.

-- name: NativeCustomerDirectory :many
-- One page of the directory after filters, in the requested order, with the number of matches.
-- Money is in the shop currency: a paid order in another currency is divided by the order's rate, and
-- contributes nothing when the order carries no usable rate. Paid means paid_at is set.
WITH people AS (
    SELECT DISTINCT ON (lower(btrim(c.email)))
        lower(btrim(c.email)) AS email, c.id, c.first_name, c.last_name, c.phone, c.accepts_marketing, c.note, c.tags, c.version, c.created_at,
        c.default_billing_address_id, c.default_shipping_address_id,
        EXISTS (SELECT FROM customer_account_bindings b WHERE b.source_id = sqlc.arg(source_id)::uuid AND b.customer_id = c.id) AS registered
    FROM commerce.customers c
    WHERE btrim(coalesce(c.email, '')) <> ''
    ORDER BY lower(btrim(c.email)), c.id
), placed AS (
    SELECT coalesce(nullif(lower(btrim(c.email)), ''), nullif(lower(btrim(o.billing_address ->> 'email')), '')) AS email,
        o.id, o.created_at, o.paid_at, coalesce(o.total_amount, 0) AS total, coalesce(o.refunded_total, 0) AS refunded,
        CASE WHEN o.currency = sqlc.arg(currency)::text THEN 1::numeric
             WHEN o.exchange_rate ~ '^[0-9]{1,20}(\.[0-9]{1,12})?$' THEN nullif(o.exchange_rate::numeric, 0) END AS rate
    FROM commerce.orders o
    LEFT JOIN commerce.customers c ON c.id = o.customer_id
    WHERE o.order_state IS DISTINCT FROM 'checkout-draft'
), facts AS (
    SELECT p.email, count(*)::integer AS orders_count, (count(*) FILTER (WHERE p.paid_at IS NOT NULL))::integer AS paid_orders_count,
        coalesce(sum(round(p.total / p.rate, sqlc.arg(price_decimals)::integer) - round(p.refunded / p.rate, sqlc.arg(price_decimals)::integer))
                 FILTER (WHERE p.paid_at IS NOT NULL), 0)::numeric AS spent,
        max(p.created_at)::timestamptz AS last_order_at,
        ((array_agg(p.id ORDER BY p.created_at DESC, p.id DESC))[1])::bigint AS last_order_id
    FROM placed p WHERE p.email IS NOT NULL GROUP BY p.email
), tagged AS (
    -- The tag filter in the form the GIN index (customers_tags_idx) answers.
    SELECT t.id FROM commerce.customers t
    WHERE t.tags @> jsonb_build_array(sqlc.arg(tag)::text)
), directory AS (
    SELECT coalesce(p.email, f.email)::text AS email, coalesce(p.id, 0)::bigint AS customer_id, coalesce(p.registered, false)::boolean AS registered,
        p.created_at AS customer_since, coalesce(p.version, 0)::bigint AS version,
        coalesce(nullif(btrim(coalesce(p.first_name, '') || ' ' || coalesce(p.last_name, '')), ''),
                 btrim(coalesce(lo.billing_address ->> 'first_name', '') || ' ' || coalesce(lo.billing_address ->> 'last_name', '')))::text AS name,
        coalesce(nullif(p.phone, ''), lo.billing_address ->> 'phone', '')::text AS phone,
        (CASE WHEN coalesce(p.accepts_marketing, false) THEN 'subscribed' ELSE 'not_subscribed' END)::text AS consent,
        coalesce(p.note, '')::text AS note, coalesce(p.tags, '[]'::jsonb)::jsonb AS tags,
        coalesce(f.orders_count, 0)::integer AS orders_count, coalesce(f.paid_orders_count, 0)::integer AS paid_orders_count,
        round(coalesce(f.spent, 0), sqlc.arg(price_decimals)::integer)::numeric AS spent, f.last_order_at,
        (CASE WHEN ba.id IS NOT NULL THEN jsonb_build_object('first_name', coalesce(ba.first_name, ''), 'last_name', coalesce(ba.last_name, ''), 'company', coalesce(ba.company, ''),
                'address_1', coalesce(ba.address1, ''), 'address_2', coalesce(ba.address2, ''), 'city', coalesce(ba.city, ''), 'state', coalesce(ba.state, ''),
                'postcode', coalesce(ba.postcode, ''), 'country', coalesce(ba.country_code, ''))
              ELSE coalesce(lo.billing_address, '{}'::jsonb) END)::jsonb AS billing,
        (CASE WHEN sa.id IS NOT NULL THEN jsonb_build_object('first_name', coalesce(sa.first_name, ''), 'last_name', coalesce(sa.last_name, ''), 'company', coalesce(sa.company, ''),
                'address_1', coalesce(sa.address1, ''), 'address_2', coalesce(sa.address2, ''), 'city', coalesce(sa.city, ''), 'state', coalesce(sa.state, ''),
                'postcode', coalesce(sa.postcode, ''), 'country', coalesce(sa.country_code, ''))
              ELSE coalesce(lo.shipping_address, '{}'::jsonb) END)::jsonb AS shipping
    FROM people p
    FULL JOIN facts f ON f.email = p.email
    LEFT JOIN commerce.orders lo ON lo.id = f.last_order_id
    LEFT JOIN commerce.customer_addresses ba ON ba.customer_id = p.id AND ba.id = p.default_billing_address_id
    LEFT JOIN commerce.customer_addresses sa ON sa.customer_id = p.id AND sa.id = p.default_shipping_address_id
)
SELECT d.email, d.customer_id, d.registered, d.customer_since, d.version, d.name, d.phone, d.consent, d.note, d.tags, d.orders_count, d.paid_orders_count,
    d.spent::text AS total_spent, d.last_order_at, d.billing, d.shipping, count(*) OVER () AS total
FROM directory d
WHERE (NOT sqlc.arg(only_emails)::boolean OR d.email = ANY(sqlc.arg(emails)::text[]))
  AND (sqlc.arg(search)::text = '' OR position(sqlc.arg(search)::text IN lower(d.name)) > 0 OR position(sqlc.arg(search)::text IN d.email) > 0)
  AND (sqlc.arg(country)::text = '' OR upper(coalesce(d.billing ->> 'country', '')) = sqlc.arg(country)::text)
  AND (sqlc.arg(consent)::text = '' OR d.consent = sqlc.arg(consent)::text)
  AND (sqlc.arg(registered)::text = '' OR d.registered = (sqlc.arg(registered)::text = 'account'))
  AND (sqlc.arg(tag)::text = '' OR d.customer_id IN (SELECT t.id FROM tagged t))
  AND d.orders_count >= sqlc.arg(min_orders)::integer
  AND (sqlc.arg(min_spent)::text = '' OR d.spent >= sqlc.arg(min_spent)::text::numeric)
  AND (sqlc.narg(last_order_before)::timestamptz IS NULL OR d.last_order_at < sqlc.narg(last_order_before)::timestamptz)
ORDER BY
    CASE WHEN sqlc.arg(order_by)::text = 'name' AND sqlc.arg(ascending)::boolean THEN lower(d.name) END COLLATE "C" ASC,
    CASE WHEN sqlc.arg(order_by)::text = 'name' AND NOT sqlc.arg(ascending)::boolean THEN lower(d.name) END COLLATE "C" DESC,
    CASE WHEN sqlc.arg(order_by)::text = 'email' AND sqlc.arg(ascending)::boolean THEN d.email END COLLATE "C" ASC,
    CASE WHEN sqlc.arg(order_by)::text = 'email' AND NOT sqlc.arg(ascending)::boolean THEN d.email END COLLATE "C" DESC,
    CASE WHEN sqlc.arg(order_by)::text = 'orders_count' AND sqlc.arg(ascending)::boolean THEN d.orders_count END ASC,
    CASE WHEN sqlc.arg(order_by)::text = 'orders_count' AND NOT sqlc.arg(ascending)::boolean THEN d.orders_count END DESC,
    CASE WHEN sqlc.arg(order_by)::text = 'total_spent' AND sqlc.arg(ascending)::boolean THEN d.spent END ASC,
    CASE WHEN sqlc.arg(order_by)::text = 'total_spent' AND NOT sqlc.arg(ascending)::boolean THEN d.spent END DESC,
    CASE WHEN sqlc.arg(order_by)::text NOT IN ('name', 'email', 'orders_count', 'total_spent') AND sqlc.arg(ascending)::boolean THEN d.last_order_at END ASC NULLS FIRST,
    CASE WHEN sqlc.arg(order_by)::text NOT IN ('name', 'email', 'orders_count', 'total_spent') AND NOT sqlc.arg(ascending)::boolean THEN d.last_order_at END DESC NULLS LAST,
    d.email COLLATE "C" ASC
LIMIT sqlc.arg(page_size)::integer OFFSET sqlc.arg(start_at)::integer;

-- name: NativeCustomerOrders :many
-- The newest orders of one customer email, by the same ownership rule as the directory.
SELECT o.id, coalesce(o.number, '')::text AS number, coalesce(o.order_state, '')::text AS order_state, o.created_at,
    round(coalesce(o.total_amount, 0), coalesce(o.price_decimals, 2)::integer)::text AS total, coalesce(o.currency, '')::text AS currency,
    (SELECT coalesce(sum(l.quantity), 0) FROM commerce.order_lines l WHERE l.order_id = o.id)::integer AS items_count
FROM commerce.orders o
LEFT JOIN commerce.customers c ON c.id = o.customer_id
WHERE o.order_state IS DISTINCT FROM 'checkout-draft'
  AND coalesce(nullif(lower(btrim(c.email)), ''), nullif(lower(btrim(o.billing_address ->> 'email')), '')) = sqlc.arg(email)::text
ORDER BY o.created_at DESC, o.id DESC
LIMIT sqlc.arg(page_size)::integer;

-- name: LockNativeCustomers :exec
-- The lock Storefront takes before it creates a customer (LockStoreCustomers): one customer per address.
SELECT pg_advisory_xact_lock(hashtextextended('storefront-customers:' || (SELECT store_id FROM public.store_identity)::uuid::text, 0));

-- name: NativeCustomerByEmail :one
-- The customer who holds the address (customers_email_key: at most one). Called under LockNativeCustomers.
SELECT c.id FROM commerce.customers c WHERE lower(c.email) = lower(sqlc.arg(email)::text) AND c.email <> '';

-- name: LockNativeCustomerStates :many
-- What a write needs to know about each selected email, with the customer rows locked: the row (if any),
-- and, for an email without one, the name on its newest order (no order: the email names nobody).
WITH wanted AS (
    SELECT DISTINCT lower(btrim(e)) AS email FROM unnest(sqlc.arg(emails)::text[]) AS e
), held AS (
    SELECT c.id, lower(btrim(c.email)) AS email, c.version, coalesce(c.tags, '[]'::jsonb) AS tags, coalesce(c.note, '') AS note,
        coalesce(c.default_billing_address_id, 0) AS billing_id, coalesce(c.default_shipping_address_id, 0) AS shipping_id
    FROM commerce.customers c
    WHERE lower(btrim(c.email)) IN (SELECT w.email FROM wanted w)
    ORDER BY c.id FOR UPDATE
), placed AS (
    SELECT coalesce(nullif(lower(btrim(c.email)), ''), nullif(lower(btrim(o.billing_address ->> 'email')), '')) AS email, o.id, o.created_at, o.billing_address
    FROM commerce.orders o
    LEFT JOIN commerce.customers c ON c.id = o.customer_id
    WHERE o.order_state IS DISTINCT FROM 'checkout-draft' AND lower(btrim(o.billing_address ->> 'email')) IN (SELECT w.email FROM wanted w)
), newest AS (
    SELECT DISTINCT ON (p.email) p.email, p.billing_address
    FROM placed p WHERE p.email IN (SELECT w.email FROM wanted w)
    ORDER BY p.email, p.created_at DESC, p.id DESC
)
SELECT w.email::text AS email, coalesce(h.id, 0)::bigint AS customer_id, coalesce(h.version, 0)::bigint AS version,
    coalesce(h.tags, '[]'::jsonb)::jsonb AS tags, coalesce(h.note, '')::text AS note,
    coalesce(h.billing_id, 0)::bigint AS billing_id, coalesce(h.shipping_id, 0)::bigint AS shipping_id,
    (n.email IS NOT NULL)::boolean AS has_orders,
    coalesce(n.billing_address ->> 'first_name', '')::text AS first_name, coalesce(n.billing_address ->> 'last_name', '')::text AS last_name,
    coalesce(n.billing_address ->> 'phone', '')::text AS phone
FROM wanted w
LEFT JOIN LATERAL (SELECT * FROM held x WHERE x.email = w.email ORDER BY x.id LIMIT 1) h ON true
LEFT JOIN newest n ON n.email = w.email
ORDER BY w.email;

-- name: AnnotateNativeCustomers :execrows
-- Replaces note and tags of the listed customer rows. Tags arrive normalized (trimmed, de-duplicated, at
-- most 50 of at most 40 characters); lower() here is the same folding customers_tags_check verifies.
UPDATE commerce.customers c
SET tags = lower(x.tags::text)::jsonb, note = CASE WHEN x.set_note THEN x.note ELSE c.note END, version = c.version + 1, updated_at = now()
FROM jsonb_to_recordset(sqlc.arg(changes)::jsonb) AS x(id bigint, tags jsonb, note text, set_note boolean)
WHERE c.id = x.id;

-- name: CreateAnnotatedNativeCustomers :many
-- A guest gets a customer row the first time the merchant annotates them; Storefront finds it by email
-- when that person later signs in. Called under LockNativeCustomers after LockNativeCustomerStates found none.
INSERT INTO commerce.customers (email, first_name, last_name, phone, accepts_marketing, note, tags, metadata)
SELECT x.email, x.first_name, x.last_name, x.phone, false, x.note, lower(x.tags::text)::jsonb, '{}'::jsonb
FROM jsonb_to_recordset(sqlc.arg(customers)::jsonb) AS x(email text, first_name text, last_name text, phone text, note text, tags jsonb) RETURNING id;

-- name: SaveNativeCustomerProfile :execrows
UPDATE commerce.customers
SET first_name = sqlc.arg(first_name)::text, last_name = sqlc.arg(last_name)::text, phone = sqlc.arg(phone)::text,
    default_billing_address_id = sqlc.arg(billing_id)::bigint, default_shipping_address_id = sqlc.arg(shipping_id)::bigint,
    version = version + 1, updated_at = now()
WHERE id = sqlc.arg(id) AND version = sqlc.arg(expected_version)::bigint;

-- name: SaveNativeCustomerAddress :one
-- Writes the customer's default address of one kind: the existing row when address_id names it, else a new one.
WITH changed AS (
    UPDATE commerce.customer_addresses a
    SET first_name = sqlc.arg(first_name)::text, last_name = sqlc.arg(last_name)::text, company = sqlc.arg(company)::text, address1 = sqlc.arg(address1)::text,
        address2 = sqlc.arg(address2)::text, city = sqlc.arg(city)::text, state = sqlc.arg(state)::text, postcode = sqlc.arg(postcode)::text,
        country_code = sqlc.arg(country_code)::text, updated_at = now()
    WHERE a.customer_id = sqlc.arg(customer_id)::bigint AND a.id = sqlc.arg(address_id)::bigint
    RETURNING a.id
), created AS (
    INSERT INTO commerce.customer_addresses (customer_id, kind, first_name, last_name, company, address1, address2, city, state, postcode, country_code, phone)
    SELECT sqlc.arg(customer_id)::bigint, sqlc.arg(kind)::text, sqlc.arg(first_name)::text, sqlc.arg(last_name)::text, sqlc.arg(company)::text,
        sqlc.arg(address1)::text, sqlc.arg(address2)::text, sqlc.arg(city)::text, sqlc.arg(state)::text, sqlc.arg(postcode)::text, sqlc.arg(country_code)::text, ''
    WHERE NOT EXISTS (SELECT FROM changed)
    RETURNING id
)
SELECT coalesce((SELECT id FROM changed), (SELECT id FROM created))::bigint AS id;

-- name: NativeCustomerSegments :one
-- The merchant's saved customer segments, kept with the store's settings.
SELECT coalesce((SELECT s.checkout_settings -> 'customer_segments' FROM commerce.store_settings s), '[]'::jsonb)::jsonb AS segments;

-- name: SaveNativeCustomerSegments :execrows
-- Replaces the segments when they still are what the caller read (expected); no row changes otherwise.
INSERT INTO commerce.store_settings AS s (checkout_settings)
VALUES (jsonb_build_object('customer_segments', sqlc.arg(segments)::jsonb))
ON CONFLICT (singleton) DO UPDATE
SET checkout_settings = jsonb_set(coalesce(s.checkout_settings, '{}'::jsonb), '{customer_segments}', sqlc.arg(segments)::jsonb), updated_at = now()
WHERE coalesce(s.checkout_settings -> 'customer_segments', '[]'::jsonb) = sqlc.arg(expected)::jsonb;

-- name: NativeReviewCustomerEmail :one
-- The author's email of a published or pending review root of the store's own source.
SELECT r.author_email FROM commerce.review_records r
WHERE r.source_id = sqlc.arg(source_id)::uuid AND r.id = sqlc.arg(id)
  AND r.parent_id IS NULL AND r.draft_expires_at IS NULL
  AND NOT EXISTS (SELECT FROM store_exit e);

-- name: NativeCustomerName :one
-- The names on the customer row of an email; no row for a guest.
SELECT coalesce(c.first_name, '')::text AS first_name, coalesce(c.last_name, '')::text AS last_name
FROM commerce.customers c
WHERE lower(btrim(c.email)) = sqlc.arg(email)::text
ORDER BY c.id LIMIT 1;

-- name: NativeCustomerSubscription :one
SELECT coalesce(email,'')::text AS email, coalesce(accepts_marketing,false)::boolean AS subscribed
FROM commerce.customers WHERE id = @id;

-- name: PublicCustomerProfiles :many
-- Only saved profiles have a stable numeric key. Avoid aggregating the
-- entire order history to enumerate the customer master.
SELECT c.id, lower(btrim(c.email))::text AS email,
       btrim(concat_ws(' ',c.first_name,c.last_name))::text AS name,
       coalesce(c.tags,'[]')::jsonb AS tags
FROM commerce.customers c
WHERE c.id > @last_id::bigint AND position('@' IN c.email) > 0
ORDER BY c.id LIMIT @page_size::int;

-- name: PublicCustomerAddresses :many
-- Never substitute an order's addresses when a customer has none saved.
SELECT coalesce(a.kind,'')::text AS kind, coalesce(a.first_name,'')::text AS first_name,
       coalesce(a.last_name,'')::text AS last_name, coalesce(a.company,'')::text AS company,
       coalesce(a.address1,'')::text AS address1, coalesce(a.address2,'')::text AS address2,
       coalesce(a.city,'')::text AS city, coalesce(a.state,'')::text AS state,
       coalesce(a.postcode,'')::text AS postcode, upper(coalesce(a.country_code,''))::text AS country
FROM commerce.customer_addresses a
JOIN commerce.customers c ON c.id=a.customer_id
WHERE c.id = @profile_id::bigint AND lower(btrim(c.email)) = @email::text
ORDER BY a.id;
