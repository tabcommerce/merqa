WITH refs(kind,owner,product_id,pos,img) AS (
 SELECT 'product',p.id,p.id,i.pos,i.img FROM commerce.products p
 CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(images)='array' THEN images END)
 WITH ORDINALITY i(img,pos)
 UNION ALL SELECT 'invalid',id,NULL,NULL,NULL FROM commerce.products
 WHERE images IS NOT NULL AND jsonb_typeof(images)<>'array'
 UNION ALL SELECT 'variant',id,product_id,position,image FROM commerce.product_variants WHERE image IS NOT NULL
 UNION ALL SELECT 'brand',id,NULL,NULL,image FROM commerce.product_brands WHERE image IS NOT NULL
 UNION ALL SELECT 'collection',id,NULL,NULL,image FROM commerce.collections WHERE image IS NOT NULL
 UNION ALL SELECT 'entry',id,NULL,NULL,image FROM commerce.content_entries WHERE image IS NOT NULL
), source_images AS (
 SELECT r.*, f.id AS file_id, CASE WHEN f.id IS NOT NULL THEN f.url
   WHEN jsonb_typeof(link)='string' AND link#>>'{}' ~ '[^[:space:]]' THEN link#>>'{}' END AS url
 FROM refs r
 CROSS JOIN LATERAL (SELECT CASE WHEN jsonb_typeof(img)='object' THEN img->>'id' ELSE img#>>'{}' END AS raw_id,
   CASE WHEN nullif(img->>'src','') IS NULL THEN img->'url' ELSE img->'src' END AS link) v
 LEFT JOIN commerce.media_files f ON f.id=CASE WHEN pg_input_is_valid(raw_id,'bigint') THEN raw_id::bigint END
)
