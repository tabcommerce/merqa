ALTER TABLE commerce.product_variants
    ALTER COLUMN manage_stock DROP NOT NULL,
    ALTER COLUMN manage_stock DROP DEFAULT;

ALTER TABLE commerce.products
    ALTER COLUMN manage_stock DROP NOT NULL,
    ALTER COLUMN manage_stock DROP DEFAULT;
