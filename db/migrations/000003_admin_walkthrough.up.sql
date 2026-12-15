ALTER TABLE commerce.stock_locations
    ADD COLUMN name text NOT NULL DEFAULT '',
    ADD COLUMN address_fields jsonb NOT NULL DEFAULT '{}';
UPDATE commerce.stock_locations SET name = (SELECT name FROM public.stores WHERE singleton)
WHERE location_id > 0 AND EXISTS (SELECT FROM public.stores WHERE singleton);
ALTER TABLE commerce.order_notes ADD COLUMN kind text, ADD COLUMN params jsonb;
