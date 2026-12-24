DO $$
BEGIN
 IF EXISTS (SELECT FROM commerce.support_conversations) OR EXISTS (SELECT FROM commerce.support_files)
    OR EXISTS (SELECT FROM commerce.support_wake) THEN
   RAISE EXCEPTION 'Downgrade refuses existing support data';
 END IF;
END
$$;
DROP TRIGGER revoke_support_wake ON public.integration_tokens;
DROP FUNCTION commerce.revoke_support_wake();
DROP TRIGGER signal_support_wake ON commerce.support_conversations;
DROP FUNCTION commerce.signal_support_wake();
DROP TABLE commerce.support_wake, commerce.support_messages, commerce.support_conversations, commerce.support_files;
ALTER TABLE public.integration_tokens DROP CONSTRAINT integration_tokens_scopes_check,
    ADD CONSTRAINT integration_tokens_scopes_check CHECK ((((cardinality(scopes) >= 1) AND (cardinality(scopes) <= 24)) AND (scopes <@ ARRAY['products.read'::text, 'products.write'::text, 'inventory.read'::text, 'inventory.write'::text, 'collections.read'::text, 'collections.write'::text, 'discounts.read'::text, 'discounts.write'::text, 'markets.read'::text, 'orders.read'::text, 'orders.write'::text, 'shipments.write'::text, 'recoveries.read'::text, 'recoveries.write'::text, 'reviews.read'::text, 'reviews.write'::text, 'reviews.settings'::text, 'forms.read'::text, 'subscriptions.read'::text, 'customers.read'::text, 'customers.write'::text, 'purchase_contracts.read'::text])));

ALTER TABLE commerce.store_settings DROP COLUMN support_enabled;
