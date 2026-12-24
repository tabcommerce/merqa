-- Re-evaluate the private sample gate for both listing and reserving a file.
-- Launching the shop or selecting a provider retires all simulated access.
CREATE OR REPLACE VIEW commerce.download_access AS
 SELECT x.*, (x.eligible AND (x.expires IS NULL OR x.expires>statement_timestamp())
 AND (x.max_downloads=0 OR x.used<x.max_downloads)) AS available
 FROM (SELECT g.*,l.order_id,l.title,l.product_id,o.customer_id,o.number,f.name,f.bytes,
 greatest(g.extended_until,o.paid_at + NULLIF(g.lifetime_days,0)*interval '1 day') AS expires,
 coalesce(o.funds_state IN ('paid','captured','partially_refunded') AND o.paid_at IS NOT NULL
 AND o.order_state NOT IN ('cancelled','failed','draft','checkout-draft')
 AND o.cancelled_at IS NULL AND g.revoked_at IS NULL
 AND (o.payment_method IS DISTINCT FROM 'merqa_test' OR EXISTS (
   SELECT FROM public.stores WHERE samples_installed AND password_enabled AND sample_payment
 ))
 AND NOT ('dispute'=ANY(coalesce(o.fulfillment_holds,'{}')))
 AND coalesce(l.refunded_qty,0)<l.quantity,false) AS eligible
 FROM commerce.download_grants g JOIN commerce.order_lines l ON l.id=g.line_id
 JOIN commerce.orders o ON o.id=l.order_id JOIN commerce.digital_files f ON f.id=g.file_id) x;
