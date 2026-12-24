DROP TRIGGER delete_linked_support ON public.external_apps;
DROP TRIGGER close_linked_support ON public.external_apps;
DROP FUNCTION commerce.close_linked_support();
DELETE FROM commerce.support_settings_receipts WHERE installation_id IS NOT NULL;
ALTER TABLE commerce.support_settings_receipts DROP COLUMN installation_id;
ALTER TABLE commerce.store_settings DROP COLUMN support_installation_id;
