-- One immutable snapshot per operation. Metadata edits reuse the same private object.
CREATE TABLE commerce.order_attachments (
  id uuid NOT NULL,
  order_id bigint NOT NULL REFERENCES commerce.orders(id) ON DELETE CASCADE,
  line_id bigint NOT NULL CHECK (line_id >= 0),
  line_title text NOT NULL,
  revision bigint NOT NULL CHECK (revision > 0),
  version bigint NOT NULL CHECK (version > 0),
  object_id uuid NOT NULL,
  digest text NOT NULL CHECK (digest ~ '^[a-f0-9]{64}$'),
  bytes integer NOT NULL CHECK (bytes BETWEEN 1 AND 10485760),
  filename text NOT NULL,
  mime text NOT NULL CHECK (mime IN ('application/pdf','image/png','image/jpeg')),
  name text NOT NULL CHECK (length(name) BETWEEN 1 AND 180),
  visible boolean NOT NULL,
  action text NOT NULL CHECK (action IN ('upload','edit','remove')),
  actor text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  request_id uuid PRIMARY KEY,
  fingerprint text NOT NULL,
  UNIQUE(id,revision),
  CHECK(action='edit' OR NOT visible)
);
CREATE INDEX order_attachment_history ON commerce.order_attachments(order_id,id,revision DESC);

CREATE VIEW commerce.shared_attachments WITH (security_barrier=true) AS
SELECT id,order_id,line_title,revision,version,object_id,digest,bytes,mime,name
FROM (SELECT DISTINCT ON (order_id,id) * FROM commerce.order_attachments
      ORDER BY order_id,id,revision DESC) latest
WHERE visible;
