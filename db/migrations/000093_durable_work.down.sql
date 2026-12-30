-- previous-release: b8b07741c08773f5b84a85a36710bc23eda1d950
DROP TRIGGER store_work ON commerce.stock_restock_pending;
DROP TRIGGER store_work ON commerce.stock_balances;
DROP TRIGGER store_work ON commerce.store_settings;
DROP TRIGGER store_work ON commerce.exit_archives;
DROP TRIGGER store_work ON commerce.privacy_erasures;
DROP TRIGGER store_work ON public.product_feed_links;
DROP TRIGGER store_work ON public.product_feed_reclaims;
DROP TRIGGER store_work ON public.oneclick_unsubscribes;
ALTER TABLE commerce.exit_archives DROP COLUMN verified_generation, DROP COLUMN build_format;
DROP FUNCTION commerce.publish_job_changes(text,bigint[]);
DROP FUNCTION commerce.restock_ready(bigint,uuid);
