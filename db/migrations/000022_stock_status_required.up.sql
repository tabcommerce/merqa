-- previous-release: 0cdb593a94ba3eb28a53681dca96b35a664f39bd
-- That release creates products and variants without naming stock_status, which the
-- default below covers, and its other writers store one of the three statuses.
--
-- A product or variant always says whether it can be bought. Rows written
-- before this left stock_status NULL (products created through the API) or
-- carried whatever text an import source had; the feed job and anything else
-- that reads the column raw could not use them.
--
-- An item that tracks its own stock gets the status its quantity gives it,
-- the same rule every later stock change applies. An item that does not track
-- stock was read as in stock everywhere, so it stays in stock.
UPDATE commerce.product_variants v SET stock_status = CASE
    WHEN NOT coalesce(v.manage_stock, false) THEN 'instock'
    WHEN coalesce((SELECT sum(b.quantity) FROM commerce.stock_balances b WHERE b.owner_id = v.id), 0) > 0 THEN 'instock'
    WHEN v.backorders IN ('yes', 'notify') THEN 'onbackorder'
    ELSE 'outofstock' END
WHERE v.stock_status IS NULL OR v.stock_status NOT IN ('instock', 'outofstock', 'onbackorder');

UPDATE commerce.products p SET stock_status = CASE
    WHEN NOT coalesce(p.manage_stock, false) THEN 'instock'
    WHEN coalesce((SELECT sum(b.quantity) FROM commerce.stock_balances b WHERE b.owner_id = p.id), 0) > 0 THEN 'instock'
    WHEN p.backorders IN ('yes', 'notify') THEN 'onbackorder'
    ELSE 'outofstock' END
WHERE p.stock_status IS NULL OR p.stock_status NOT IN ('instock', 'outofstock', 'onbackorder');

ALTER TABLE commerce.products
    ALTER COLUMN stock_status SET DEFAULT 'instock',
    ALTER COLUMN stock_status SET NOT NULL,
    ADD CONSTRAINT products_stock_status_check CHECK (stock_status IN ('instock', 'outofstock', 'onbackorder'));

ALTER TABLE commerce.product_variants
    ALTER COLUMN stock_status SET DEFAULT 'instock',
    ALTER COLUMN stock_status SET NOT NULL,
    ADD CONSTRAINT product_variants_stock_status_check CHECK (stock_status IN ('instock', 'outofstock', 'onbackorder'));
