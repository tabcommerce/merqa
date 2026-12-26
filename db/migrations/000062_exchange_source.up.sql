-- A replacement is created for exactly one return. Ordinary orders need no index entry.
CREATE UNIQUE INDEX order_returns_replacement ON commerce.order_returns (replacement_order_id)
WHERE replacement_order_id IS NOT NULL;
