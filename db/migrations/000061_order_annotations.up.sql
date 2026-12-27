ALTER TABLE commerce.orders
    ADD COLUMN archived boolean NOT NULL DEFAULT false,
    ADD COLUMN tags text[] NOT NULL DEFAULT '{}';
