-- The original artwork is private. Only the authenticated order download
-- reads its body. Store export retains the complete order line.
ALTER TABLE commerce.order_lines ADD COLUMN customization jsonb
    CHECK (customization IS NULL OR jsonb_typeof(customization) = 'array');
