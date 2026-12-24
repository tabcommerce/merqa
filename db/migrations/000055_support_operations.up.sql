-- These hints come from an untrusted visitor. They never confer access to
-- a product, customer or order, and are kept apart from verified references.
CREATE TABLE commerce.support_origins (
    conversation_id uuid NOT NULL,
    seq bigint NOT NULL,
    product_id bigint NOT NULL CHECK (product_id >= 0),
    variant_id bigint NOT NULL CHECK (variant_id >= 0 AND (variant_id=0 OR product_id>0)),
    market text NOT NULL CHECK (octet_length(market)<=48),
    language text NOT NULL CHECK (octet_length(language)<=48),
    PRIMARY KEY (conversation_id,seq),
    FOREIGN KEY (conversation_id,seq) REFERENCES commerce.support_messages(conversation_id,seq) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED
);
CREATE INDEX support_origin_product ON commerce.support_origins(product_id,variant_id,conversation_id) WHERE product_id>0;

-- One replaceable internal handover per conversation. A reference to the
-- oldest source message bounds the lifetime of the entire record.
CREATE TABLE commerce.support_records (
    conversation_id uuid PRIMARY KEY,
    source_seq bigint NOT NULL,
    revision bigint NOT NULL CHECK (revision>0),
    actor_kind text NOT NULL CHECK (actor_kind IN ('staff','bot')),
    actor_id uuid NOT NULL,
    client_key text NOT NULL CHECK (octet_length(client_key) BETWEEN 1 AND 96),
    digest bytea NOT NULL CHECK (octet_length(digest)=32),
    reason text NOT NULL CHECK (octet_length(reason)<=48),
    outcome text NOT NULL CHECK (octet_length(outcome)<=48),
    tags text[] NOT NULL CHECK (cardinality(tags)<=8),
    summary text NOT NULL CHECK (octet_length(summary)<=2048),
    owner text NOT NULL CHECK (octet_length(owner)<=96),
    due_at timestamptz,
    status text NOT NULL CHECK (status IN ('','open','done')),
    task text NOT NULL CHECK (octet_length(task)<=512),
    updated_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (conversation_id,source_seq) REFERENCES commerce.support_messages(conversation_id,seq) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED
);
CREATE INDEX support_due ON commerce.support_records(due_at) WHERE status='open';

-- A zero row marks a suppressed or empty day. No lookups, free text,
-- identities or conversation ids survive in these 13-month UTC snapshots.
CREATE TABLE commerce.support_daily (
    day date PRIMARY KEY,
    inquiries bigint NOT NULL CHECK (inquiries=0 OR inquiries>=5),
    replied bigint NOT NULL,
    resolved bigint NOT NULL,
    first_reply_seconds bigint NOT NULL,
    handling_seconds bigint NOT NULL
);
