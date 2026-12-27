-- old_images is the transaction-local mapping produced by shared media.
-- Unresolved references have no trustworthy replacement.
UPDATE public.schema_migrations SET version=72
WHERE version=71 AND NOT dirty
 AND to_regprocedure('commerce.product_images(bigint)') IS NOT NULL
 AND NOT EXISTS (
   SELECT FROM pg_temp.old_images i
   WHERE i.media_id IS NULL OR
     (i.product_id IS NOT NULL AND NOT EXISTS (
       SELECT FROM commerce.product_media m
       WHERE m.product_id=i.product_id AND m.media_id=i.media_id
     ))
 )
