-- previous-release: 86c9c159ce596808336c650eb13e5f8fca99329e
-- A clear leaves a revision. An old create must not succeed after create/clear.
ALTER TABLE commerce.catalog_prices DROP CONSTRAINT catalog_prices_check,
 ADD COLUMN price_version uuid NOT NULL DEFAULT gen_random_uuid();

CREATE TABLE commerce.catalog_price_receipts (
 request_key uuid PRIMARY KEY,
 intent bytea NOT NULL CHECK (octet_length(intent)=32),
 response jsonb NOT NULL CHECK (jsonb_typeof(response)='object')
);
