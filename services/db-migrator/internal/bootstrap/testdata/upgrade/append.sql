ALTER TABLE commerce.products ADD COLUMN packing_group text NOT NULL DEFAULT 'standard';
CREATE TABLE public.upgrade_product_names (id bigint PRIMARY KEY, title text NOT NULL);
INSERT INTO public.upgrade_product_names SELECT id, title FROM commerce.products;
