DO $$
BEGIN
  IF EXISTS (SELECT FROM commerce.order_lines WHERE customization IS NOT NULL) THEN
    RAISE EXCEPTION 'Cannot downgrade while orders contain customer customizations';
  END IF;
END $$;
ALTER TABLE commerce.order_lines DROP COLUMN customization;
