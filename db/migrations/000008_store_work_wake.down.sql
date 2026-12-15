DROP TRIGGER store_work ON commerce.payment_outbox;
DROP TRIGGER store_work ON commerce.payment_reconciliation_findings;
DROP TRIGGER store_work ON public.app_event_deliveries;
DROP TRIGGER store_work ON public.theme_schedules;
DROP TRIGGER store_work ON public.theme_snapshots;
DROP TRIGGER store_work ON public.merchant_media_uploads;
DROP TRIGGER store_work ON commerce.review_media_uploads;
DROP TRIGGER store_work ON public.meta_funnel_events;
-- River and Watermill own their tables and install their triggers after migration.
DROP TRIGGER IF EXISTS store_sweep_finished ON public.river_job;
DROP TRIGGER IF EXISTS store_work ON public.river_job;
DROP TRIGGER IF EXISTS store_work ON public.watermill_platform_events;
DROP FUNCTION public.install_store_work_triggers();
DROP FUNCTION public.hint_store_work();
