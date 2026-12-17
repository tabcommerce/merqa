-- Never discard authority or in-flight evidence during rollback.
DO $$ BEGIN
 IF EXISTS (SELECT FROM commerce.purchase_contracts) THEN
   RAISE EXCEPTION 'purchase contracts exist; retain this schema and reconcile payments';
 END IF;
END $$;
DROP TRIGGER suppress_purchase_notice ON public.email_suppressions;
DROP FUNCTION commerce.suppress_purchase_notice();
DROP TRIGGER purchase_privacy ON commerce.privacy_erasures;
DROP FUNCTION commerce.reauthorize_purchase(uuid,bigint);
DROP TABLE commerce.purchase_attempts,commerce.recurring_bindings,commerce.purchase_events,commerce.purchase_cycles,
 commerce.recurring_authorizations,commerce.purchase_contracts,commerce.purchase_plan_versions,commerce.purchase_plans,commerce.purchase_settings;
DROP FUNCTION commerce.guard_purchase_history(),commerce.purchase_privacy();
ALTER TABLE public.app_event_deliveries DROP CONSTRAINT app_event_deliveries_topic_check,
    ADD CONSTRAINT app_event_deliveries_topic_check CHECK ((topic = ANY (ARRAY['form.submitted'::text, 'app.test'::text, 'app.uninstalled'::text, 'catalog.sync_required'::text, 'product.changed'::text, 'product.deleted'::text, 'inventory.changed'::text, 'collection.changed'::text, 'collection.deleted'::text, 'discount.changed'::text, 'discount.deleted'::text, 'checkout.abandoned'::text, 'order.created'::text, 'order.paid'::text, 'order.fulfilled'::text, 'order.cancelled'::text, 'order.refunded'::text, 'subscription.changed'::text, 'product.viewed'::text, 'cart.added'::text])));
ALTER TABLE public.integration_tokens DROP CONSTRAINT integration_tokens_scopes_check,
    ADD CONSTRAINT integration_tokens_scopes_check CHECK ((((cardinality(scopes) >= 1) AND (cardinality(scopes) <= 24)) AND (scopes <@ ARRAY['products.read'::text, 'products.write'::text, 'inventory.read'::text, 'inventory.write'::text, 'collections.read'::text, 'collections.write'::text, 'discounts.read'::text, 'discounts.write'::text, 'markets.read'::text, 'orders.read'::text, 'orders.write'::text, 'shipments.write'::text, 'recoveries.read'::text, 'recoveries.write'::text, 'reviews.read'::text, 'reviews.write'::text, 'reviews.settings'::text, 'forms.read'::text, 'subscriptions.read'::text, 'customers.read'::text, 'customers.write'::text])));
