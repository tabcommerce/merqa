ALTER TABLE commerce.product_variants
    DROP CONSTRAINT product_variants_stock_status_check,
    ALTER COLUMN stock_status DROP NOT NULL,
    ALTER COLUMN stock_status DROP DEFAULT;

ALTER TABLE commerce.products
    DROP CONSTRAINT products_stock_status_check,
    ALTER COLUMN stock_status DROP NOT NULL,
    ALTER COLUMN stock_status DROP DEFAULT;
