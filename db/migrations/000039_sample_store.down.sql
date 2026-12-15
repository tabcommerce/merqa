DROP TRIGGER close_sample_on_selection ON commerce.payment_grants;
DROP TRIGGER close_sample_on_launch ON public.stores;
DROP FUNCTION public.close_sample_payment();
ALTER TABLE public.stores DROP COLUMN sample_payment, DROP COLUMN samples_installed;
