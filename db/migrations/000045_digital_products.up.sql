-- Immutable metadata only. Bytes live outside the public asset tree.
CREATE TABLE commerce.digital_files (
 id uuid PRIMARY KEY, name text NOT NULL CHECK(length(name) BETWEEN 1 AND 180),
 bytes integer NOT NULL CHECK(bytes BETWEEN 1 AND 33554432),
 digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
 storage_state text NOT NULL DEFAULT 'ready' CHECK(storage_state IN ('staging','ready','deleting')),
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE commerce.digital_offers (
 product_id bigint NOT NULL REFERENCES commerce.products(id) ON DELETE CASCADE,
 variant_id bigint NOT NULL DEFAULT 0 CHECK(variant_id>=0),
 files uuid[] NOT NULL CHECK(cardinality(files) BETWEEN 0 AND 20),
 override_files boolean NOT NULL DEFAULT false,
 max_downloads integer NOT NULL DEFAULT 0 CHECK(max_downloads>=0),
 lifetime_days integer NOT NULL DEFAULT 0 CHECK(lifetime_days BETWEEN 0 AND 36500),
 multiple boolean NOT NULL DEFAULT false,
 acknowledgement text NOT NULL DEFAULT '' CHECK(length(acknowledgement)<=500),
 PRIMARY KEY(product_id,variant_id)
);
CREATE TABLE commerce.download_grants (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 line_id bigint NOT NULL REFERENCES commerce.order_lines(id) ON DELETE CASCADE,
 file_id uuid NOT NULL REFERENCES commerce.digital_files(id),
 max_downloads integer NOT NULL DEFAULT 0 CHECK(max_downloads>=0),
 lifetime_days integer NOT NULL DEFAULT 0,
 used integer NOT NULL DEFAULT 0 CHECK(used>=0),
 extended_until timestamptz, revoked_at timestamptz,
 accepted_text text NOT NULL DEFAULT '',
 revision bigint NOT NULL DEFAULT 1,
 UNIQUE(line_id,file_id)
);
CREATE INDEX grant_file ON commerce.download_grants(file_id);
CREATE TABLE commerce.download_events (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 grant_id uuid NOT NULL REFERENCES commerce.download_grants(id) ON DELETE CASCADE,
 file_id uuid NOT NULL REFERENCES commerce.digital_files(id),
 kind text NOT NULL CHECK(kind IN ('started','sent','failed','reset','extend','revoke','replace')),
 occurred_at timestamptz NOT NULL DEFAULT now(),
 ip text NOT NULL DEFAULT '', agent text NOT NULL DEFAULT '', transferred integer NOT NULL DEFAULT 0
);
CREATE INDEX download_history ON commerce.download_events(grant_id,occurred_at);

CREATE VIEW commerce.download_access AS
 SELECT x.*, (x.eligible AND (x.expires IS NULL OR x.expires>statement_timestamp())
 AND (x.max_downloads=0 OR x.used<x.max_downloads)) AS available
 FROM (SELECT g.*,l.order_id,l.title,l.product_id,o.customer_id,o.number,f.name,f.bytes,
 greatest(g.extended_until,o.paid_at + NULLIF(g.lifetime_days,0)*interval '1 day') AS expires,
 coalesce(o.funds_state IN ('paid','captured','partially_refunded') AND o.paid_at IS NOT NULL
 AND o.order_state NOT IN ('cancelled','failed','draft','checkout-draft')
 AND o.cancelled_at IS NULL AND g.revoked_at IS NULL
 AND o.payment_method IS DISTINCT FROM 'merqa_test'
 AND NOT ('dispute'=ANY(coalesce(o.fulfillment_holds,'{}')))
 AND coalesce(l.refunded_qty,0)<l.quantity,false) AS eligible
 FROM commerce.download_grants g JOIN commerce.order_lines l ON l.id=g.line_id
 JOIN commerce.orders o ON o.id=l.order_id JOIN commerce.digital_files f ON f.id=g.file_id) x;
