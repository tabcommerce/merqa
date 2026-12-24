-- Keep delivery evidence and subscriptions intact on downgrade.
DO $$ BEGIN
 IF EXISTS (SELECT FROM public.application_installations WHERE 'support.alert'=ANY(topics) AND desired_state<>'removed')
    OR EXISTS (SELECT FROM public.app_event_deliveries WHERE topic='support.alert') THEN
   RAISE EXCEPTION 'support alerts are subscribed or retained; keep the current schema';
 END IF;
END $$;
ALTER TABLE public.app_event_deliveries DROP CONSTRAINT app_event_deliveries_topic_check,
    ADD CONSTRAINT app_event_deliveries_topic_check CHECK ((topic = ANY (ARRAY['form.submitted'::text, 'app.test'::text, 'app.uninstalled'::text, 'catalog.sync_required'::text, 'product.changed'::text, 'product.deleted'::text, 'inventory.changed'::text, 'collection.changed'::text, 'collection.deleted'::text, 'discount.changed'::text, 'discount.deleted'::text, 'checkout.abandoned'::text, 'order.created'::text, 'order.paid'::text, 'order.fulfilled'::text, 'order.cancelled'::text, 'order.refunded'::text, 'subscription.changed'::text, 'product.viewed'::text, 'cart.added'::text, 'purchase_contract.activated'::text, 'purchase_contract.renewed'::text, 'purchase_contract.attention'::text, 'purchase_contract.skipped'::text, 'purchase_contract.paused'::text, 'purchase_contract.cancelled'::text])));
