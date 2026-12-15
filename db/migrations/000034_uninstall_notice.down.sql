-- previous-release: 000033_integration_kind
-- Downgrade refuses existing notice deliveries instead of losing their history.
ALTER TABLE public.app_event_deliveries DROP CONSTRAINT app_event_deliveries_topic_check,
    ADD CONSTRAINT app_event_deliveries_topic_check CHECK ((topic = ANY (ARRAY['form.submitted'::text, 'app.test'::text, 'catalog.sync_required'::text, 'product.changed'::text, 'product.deleted'::text, 'inventory.changed'::text, 'collection.changed'::text, 'collection.deleted'::text, 'discount.changed'::text, 'discount.deleted'::text, 'checkout.abandoned'::text, 'order.created'::text, 'order.paid'::text, 'order.fulfilled'::text, 'order.cancelled'::text, 'order.refunded'::text, 'subscription.changed'::text, 'product.viewed'::text, 'cart.added'::text])));
