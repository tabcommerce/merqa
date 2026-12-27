-- Run on a stopped offline copy in a read-only, repeatable-read transaction.
-- No names, addresses, tokens or provider references leave the database.
-- Compare "facts" before and after the migration. Counts in "review" require
-- separate investigation and must never be interpreted as successful repairs.
-- The two histories have mutually exclusive columns. Only static SQL is
-- selected here. XML carries one aggregate row, never the underlying URLs.
WITH media AS (
 SELECT m.* FROM XMLTABLE('/table/row' PASSING query_to_xml(
 CASE WHEN to_regclass('commerce.product_media') IS NULL THEN $legacy$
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
, unique_urls AS (
 SELECT url,min(id) AS id FROM commerce.media_files
 WHERE mime_type LIKE 'image/%' GROUP BY url HAVING count(*)=1
), resolved AS (
 SELECT i.*,coalesce(i.file_id,f.id) AS target FROM source_images i
 LEFT JOIN unique_urls f ON i.file_id IS NULL AND f.url=i.url
 WHERE i.file_id IS NOT NULL OR i.url IS NOT NULL
), first_image AS (
 -- Migration 60 appends variant-only images after the ordered product
 -- gallery and keeps only the first occurrence of each resolved file.
 SELECT DISTINCT ON (product_id,target,url) * FROM resolved WHERE product_id IS NOT NULL
 ORDER BY product_id,target,url,kind,pos,owner
), images AS (
 SELECT 'product' AS kind,product_id AS owner,
        row_number() OVER (PARTITION BY product_id ORDER BY kind,pos,owner) AS pos,url FROM first_image
 UNION ALL SELECT kind,owner,0,url FROM resolved WHERE kind<>'product'
)
SELECT (SELECT count(*) FROM source_images WHERE file_id IS NULL AND url IS NULL) AS missing,
$legacy$ ELSE $current$
WITH links(kind,owner,pos,id) AS (
 SELECT 'product',product_id,position,media_id FROM commerce.product_media
 UNION ALL SELECT 'variant',id,0,image_id FROM commerce.product_variants
 UNION ALL SELECT 'brand',id,0,image_id FROM commerce.product_brands
 UNION ALL SELECT 'collection',id,0,image_id FROM commerce.collections
 UNION ALL SELECT 'entry',id,0,image_id FROM commerce.content_entries
), images AS (
 SELECT l.*,f.url FROM links l JOIN commerce.media_files f ON f.id=l.id
)
SELECT 0 AS missing,
$current$ END || $digest$
 count(*) AS refs, encode(sha256(convert_to(coalesce(string_agg(
   jsonb_build_array(kind,owner,pos,url)::text,chr(10) ORDER BY kind,owner,pos),''),'UTF8')),'hex') AS digest
 FROM images
$digest$,false,false,'') COLUMNS missing bigint, refs bigint, digest text) m
), journal AS (
 SELECT version,dirty FROM public.schema_migrations
), structure AS (
 SELECT to_regclass('commerce.product_media') IS NOT NULL AS gallery,
        EXISTS (SELECT FROM pg_attribute WHERE attrelid='commerce.orders'::regclass
                AND attname='archived' AND NOT attisdropped) AS annotations,
        to_regclass('commerce.sale_items') IS NOT NULL AS sales,
        to_regclass('commerce.order_refund_allocations') IS NOT NULL AS allocations,
        to_regclass('commerce.stock_identities') IS NOT NULL AS inventory,
        EXISTS (SELECT FROM pg_attribute WHERE attrelid='commerce.order_lines'::regclass
                AND attname='shop_total_net_minor' AND NOT attisdropped) AS component_money,
        (SELECT count(*)=2 FROM pg_attribute WHERE attrelid='commerce.order_fulfillment_plans'::regclass
         AND attname IN ('refund_unshipped','refund_shipped') AND attnotnull
         AND atttypid='integer'::regtype AND NOT attisdropped) AS refund_warehouses,
        to_regprocedure('commerce.reserve_refund_stock(bigint,bigint,integer)') IS NOT NULL AS reserve_refund
), refund_check AS (
 -- Resolve only the tables present on this copy. No row data or inputs are
 -- interpolated, and only the affected order count crosses the XML boundary.
 SELECT x.mismatches FROM structure, XMLTABLE('/table/row' PASSING query_to_xml(
 CASE WHEN allocations THEN $current$WITH allocations AS (
 SELECT order_id,refund_id,line_id,shipping_id,quantity,net,tax,taxes_by_rate AS rates
 FROM commerce.order_refund_allocations
)
$current$ ELSE $legacy$-- Manual entries use decimals. A payment receipt uses signed line keys
-- (negative for shipping) and minor units in the original currency.
WITH allocations AS (
 SELECT r.order_id,r.id AS refund_id,l.line_id,NULL::bigint AS shipping_id,
        l.quantity,l.net,l.tax,'{}'::jsonb AS rates
 FROM commerce.order_refunds r
 CROSS JOIN LATERAL jsonb_to_recordset(CASE WHEN jsonb_typeof(r.lines)='array' THEN r.lines END)
   l(line_id bigint,quantity int,net numeric,tax numeric)
 UNION ALL
 SELECT r.order_id,r.id,NULL,s.line_id,0,s.net,s.tax,'{}'::jsonb
 FROM commerce.order_refunds r
 CROSS JOIN LATERAL jsonb_to_recordset(r.shipping_lines) s(line_id bigint,net numeric,tax numeric)
 UNION ALL
 SELECT r.order_id,r.id,CASE WHEN k::bigint>0 THEN k::bigint END,CASE WHEN k::bigint<0 THEN -k::bigint END,
        (v->>'quantity')::int,(v->>'net')::numeric/power(10::numeric,o.price_decimals),
        coalesce(t.tax,0),coalesce(t.rates,'{}')
 FROM commerce.order_refunds r JOIN commerce.orders o ON o.id=r.order_id
 CROSS JOIN LATERAL jsonb_each(CASE WHEN jsonb_typeof(r.lines)='object' THEN r.lines END) a(k,v)
 CROSS JOIN LATERAL (SELECT sum(value::numeric/power(10::numeric,o.price_decimals)) tax,
   jsonb_object_agg(key,value::numeric/power(10::numeric,o.price_decimals)) rates
   FROM jsonb_each_text(nullif(v->'taxes','null'))) t
)
$legacy$ END || $checks$, receipts AS (
 SELECT r.order_id,r.id,r.amount,r.ledger_refund_id,
        coalesce(o.price_decimals,2) AS places,c.original_lines,c.currency_scale
 FROM commerce.order_refunds r JOIN commerce.orders o ON o.id=r.order_id
 LEFT JOIN commerce.payment_refunds p ON p.command_id=r.ledger_refund_id
 LEFT JOIN commerce.payment_captures c ON c.id=p.receipt_id AND c.woo_order_id=o.id
), lines AS (
 SELECT a.*,r.ledger_refund_id,r.places,l.quantity AS sold,
        coalesce(l.total_net,s.amount) AS net_due,coalesce(l.total_tax,s.tax) AS tax_due,
        l.taxes_by_rate AS item_rates,s.taxes_by_rate AS shipping_rates,
        r.original_lines,r.currency_scale,
        coalesce(r.original_lines->a.line_id::text,r.original_lines->('shipping:'||a.shipping_id),
                 r.original_lines->('-'||a.shipping_id)) AS captured
 FROM allocations a JOIN receipts r ON r.id=a.refund_id AND r.order_id=a.order_id
 LEFT JOIN commerce.order_lines l ON l.id=a.line_id AND l.order_id=a.order_id
 LEFT JOIN commerce.order_shipping_lines s ON s.id=a.shipping_id AND s.order_id=a.order_id
), totals AS (
 SELECT l.*,
   sum(quantity) OVER line AS units,sum(net) OVER line AS refunded_net,sum(tax) OVER line AS refunded_tax
 FROM lines l WINDOW line AS (PARTITION BY order_id,line_id,shipping_id)
), invalid AS (
 -- The order and refund headers must agree, independently of allocations.
 SELECT o.id FROM commerce.orders o LEFT JOIN (
   SELECT order_id,sum(amount) AS posted FROM receipts GROUP BY order_id
 ) r ON r.order_id=o.id
 WHERE coalesce(o.refunded_total,0)<>coalesce(r.posted,0) OR o.refunded_total>o.total_amount
 UNION
 -- An offline adjustment can leave cash unallocated. It cannot assign
 -- more than the header or borrow the surplus from a different refund.
 SELECT r.order_id FROM receipts r LEFT JOIN allocations a ON a.refund_id=r.id
 GROUP BY r.order_id,r.id,r.amount,r.ledger_refund_id
 HAVING r.amount IS NULL OR r.amount<0 OR coalesce(sum(a.net+a.tax),0)>r.amount
    OR (r.ledger_refund_id IS NOT NULL AND coalesce(sum(a.net+a.tax),0)<>r.amount)
 UNION
 -- The actual captured amounts take precedence over re-rounded order tax.
 SELECT order_id FROM totals
 WHERE num_nonnulls(line_id,shipping_id)<>1 OR quantity IS NULL OR quantity<0
    OR net IS NULL OR net<0 OR tax IS NULL OR tax<0
    OR (line_id IS NOT NULL AND (sold IS NULL OR units>sold))
    OR (shipping_id IS NOT NULL AND quantity<>0)
    OR net_due IS NULL OR (tax_due IS NULL AND refunded_tax>0)
    OR CASE WHEN original_lines IS NULL THEN
       refunded_net>greatest(net_due,round(net_due,places))
       OR refunded_tax>greatest(tax_due,round(coalesce(tax_due,0),places))
       ELSE captured->>'net' IS NULL OR currency_scale IS DISTINCT FROM places
         OR refunded_net*power(10::numeric,places)>(captured->>'net')::numeric
         OR refunded_tax*power(10::numeric,places)>coalesce((
            SELECT sum(value::numeric) FROM jsonb_each_text(nullif(captured->'taxes','null'))),0)
       END
    OR (rates<>'{}' AND (SELECT sum(value::numeric) FROM jsonb_each_text(rates))<>tax)
 UNION
 -- Empty original breakdowns carry aggregate tax only. A missing allocation
 -- with several positive rates can be recovered only for the full tax.
 SELECT l.order_id FROM lines l CROSS JOIN LATERAL (
    SELECT (v->>'rate_id')::bigint AS rate,round((v->>'total')::numeric,6) AS weight
    FROM jsonb_array_elements(nullif(l.item_rates,'null')) v
    UNION ALL
    SELECT key::bigint,round(value::numeric,6) FROM jsonb_each_text(nullif(l.shipping_rates,'null'))
 ) t
 WHERE l.ledger_refund_id IS NULL AND l.tax>0 AND l.rates='{}'
 GROUP BY l.order_id,l.refund_id,l.line_id,l.shipping_id,l.tax,l.tax_due,l.places
 HAVING count(*)<>count(DISTINCT rate) OR bool_or(rate<=0 OR weight IS NULL OR weight<0)
     OR count(*) FILTER (WHERE weight>0)=0
     OR (count(*) FILTER (WHERE weight>0)>1 AND l.tax<>round(l.tax_due,l.places))
)
SELECT count(*) AS mismatches FROM invalid
$checks$,false,false,'') COLUMNS mismatches bigint) x
), posted AS (
 SELECT order_id,sum(amount) AS amount,count(*) AS receipts
 FROM commerce.order_refunds GROUP BY order_id
), by_currency AS (
 SELECT o.currency,o.price_decimals,
        count(*) AS orders,count(o.total_amount) AS priced,
        sum(o.total_amount)::text AS total,sum(o.refunded_total)::text AS refunded,
        sum(coalesce(p.receipts,0)) AS receipts,sum(coalesce(p.amount,0))::text AS posted,
        count(*) FILTER (WHERE coalesce(o.refunded_total,0)<>coalesce(p.amount,0)
                       OR o.refunded_total>o.total_amount) AS mismatches
 FROM commerce.orders o LEFT JOIN posted p ON p.order_id=o.id GROUP BY 1,2
), balances AS (
 SELECT location_id,count(*) AS owners,sum(quantity) AS units,
        sum(least(quantity,0)) AS debt FROM commerce.stock_balances GROUP BY location_id
), claims AS (
 SELECT discount_id,count(*) AS n FROM commerce.discount_redemptions WHERE status='claimed' GROUP BY 1
)
SELECT jsonb_build_object(
 'version',j.version,'dirty',j.dirty,
 'recognized',coalesce((SELECT count(*)=1 FROM journal) AND NOT j.dirty AND
     (j.version IN (59,60) OR j.version BETWEEN 71 AND 85) AND s.gallery=(j.version>=60)
     AND s.annotations=(j.version>=61) AND s.sales=(j.version>=73)
     AND s.allocations=(j.version>=76) AND s.inventory=(j.version>=82)
     AND s.component_money=(j.version>=83)
     AND s.refund_warehouses=(j.version>=85) AND s.reserve_refund=(j.version>=85),false),
 'facts',jsonb_build_object(
    'media',(SELECT jsonb_build_object('references',refs,'digest',digest) FROM media),
    'currencies',coalesce((SELECT jsonb_agg(to_jsonb(b) ORDER BY b.currency,b.price_decimals) FROM by_currency b),'[]'),
    'locations',coalesce((SELECT jsonb_agg(to_jsonb(b) ORDER BY b.location_id) FROM balances b),'[]'),
    'products',(SELECT count(*) FROM commerce.products),
    'variants',(SELECT count(*) FROM commerce.product_variants),
    'prices',(SELECT count(*) FROM commerce.catalog_prices),
    'order_lines',(SELECT count(*) FROM commerce.order_lines),
    'shipments',(SELECT count(*) FROM commerce.order_fulfillments),
    'forms',(SELECT count(*) FROM commerce.form_submissions),
    'claims',(SELECT coalesce(sum(n),0) FROM claims)),
 'review',jsonb_build_object(
    'unresolved_media',(SELECT missing FROM media),
    'refund_mismatches',(SELECT mismatches FROM refund_check),
    'unlinked_holds',(SELECT count(*) FROM commerce.stock_holds h
       WHERE NOT EXISTS (SELECT FROM commerce.stock_owners o WHERE o.owner_id=h.owner_id)),
    'discount_mismatches',(SELECT count(*) FROM commerce.discount_usage u FULL JOIN claims c USING(discount_id)
        WHERE coalesce(u.used,0)<>coalesce(c.n,0)),
    'unposted_refunds',(SELECT count(*) FROM commerce.payment_refunds WHERE state IN ('pending','confirmed')),
    'payment_backlog',(SELECT count(*) FROM commerce.payment_outbox WHERE state<>'done'))
) FROM journal j CROSS JOIN structure s;
