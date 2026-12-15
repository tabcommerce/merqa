-- A hint carries no tenant data, job arguments or payment authority. Local
-- producers observe the notice at commit; split workers receive NOTIFY.
CREATE FUNCTION public.hint_store_work() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
 IF current_setting('merqa.local_work_hint', true) = 'on' THEN
   RAISE INFO USING ERRCODE = 'MQ001', MESSAGE = 'store work';
 END IF;
 -- Also wake a running River producer. A second insert in the same queue
 -- can otherwise fall inside its client-side notification cooldown.
 IF TG_ARGV[0] = 'river' THEN
   IF NEW.state = 'available' THEN
     -- Match the River client's queue payload so PostgreSQL coalesces both hints at commit.
     PERFORM pg_notify('public.river_insert',jsonb_build_object('queue',NEW.queue)::text);
   END IF;
 END IF;
 PERFORM pg_notify('merqa_store_work', '');
 RETURN NULL;
END $$;
CREATE TRIGGER store_work AFTER INSERT ON commerce.payment_outbox FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT ON commerce.payment_reconciliation_findings FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT ON public.app_event_deliveries FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT ON public.theme_schedules FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT ON public.theme_snapshots FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT ON public.merchant_media_uploads FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT ON commerce.review_media_uploads FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT ON public.meta_funnel_events FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();

-- Upgrades already have the library tables. On a clean install the migrator
-- calls this again immediately after River and Watermill create them.
CREATE FUNCTION public.install_store_work_triggers() RETURNS void
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
 IF to_regclass('public.river_job') IS NOT NULL THEN
   CREATE OR REPLACE TRIGGER store_work AFTER INSERT ON public.river_job
     FOR EACH ROW EXECUTE FUNCTION public.hint_store_work('river');
   CREATE OR REPLACE TRIGGER store_sweep_finished AFTER UPDATE OF state ON public.river_job
     FOR EACH ROW WHEN (OLD.state = 'running' AND NEW.state <> OLD.state AND NEW.kind IN ('periodic_sweep','payment_outbox'))
     EXECUTE FUNCTION public.hint_store_work();
 END IF;
 IF to_regclass('public.watermill_platform_events') IS NOT NULL THEN
   CREATE OR REPLACE TRIGGER store_work AFTER INSERT ON public.watermill_platform_events
     FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
 END IF;
END $$;
REVOKE ALL ON FUNCTION public.install_store_work_triggers() FROM PUBLIC;
SELECT public.install_store_work_triggers();
