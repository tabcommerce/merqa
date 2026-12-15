-- previous-release: d9638bafb9bb8d8f0cc2fff9d84e9bed885ef280
-- That release creates products and variants without always naming manage_stock,
-- which the default below covers; its other writers store true or false.
--
-- A product or variant always says whether it tracks its own stock. Rows
-- written before this could leave manage_stock NULL (products created through
-- the API without a quantity, variants added one at a time). Every reader took
-- NULL as false: such an item did not track stock, and it still does not.
UPDATE commerce.product_variants SET manage_stock = false WHERE manage_stock IS NULL;

UPDATE commerce.products SET manage_stock = false WHERE manage_stock IS NULL;

ALTER TABLE commerce.products
    ALTER COLUMN manage_stock SET DEFAULT false,
    ALTER COLUMN manage_stock SET NOT NULL;

ALTER TABLE commerce.product_variants
    ALTER COLUMN manage_stock SET DEFAULT false,
    ALTER COLUMN manage_stock SET NOT NULL;
