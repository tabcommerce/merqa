-- Units sold are read by product, whenever a product is read by ID.
CREATE INDEX order_lines_product ON commerce.order_lines (product_id);
