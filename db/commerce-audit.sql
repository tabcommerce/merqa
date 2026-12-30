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
        (SELECT count(*) FROM pg_attribute WHERE attrelid=to_regclass('commerce.company_records')
         AND attname IN ('external_id','note','main_contact_id','tax_id','billing_address')
         AND NOT attisdropped) AS company_fields,
        to_regclass('commerce.company_catalog_assignments') IS NOT NULL AS company_catalogs,
        to_regprocedure('commerce.restock_ready(bigint,uuid)') IS NOT NULL
          AND to_regprocedure('commerce.publish_job_changes(text,bigint[])') IS NOT NULL
          AND (SELECT count(*) FROM pg_attribute WHERE attrelid=to_regclass('commerce.exit_archives')
            AND attname IN ('verified_generation','build_format') AND NOT attisdropped)=2 AS durable_work,
        to_regprocedure('commerce.company_card_part(bigint)') IS NOT NULL AS company_card,
        EXISTS (SELECT FROM pg_attribute WHERE attrelid=to_regclass('commerce.catalogs')
                AND attname='created_at' AND NOT attisdropped) AS catalog_creation,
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
        to_regprocedure('commerce.reserve_refund_stock(bigint,bigint,integer)') IS NOT NULL AS reserve_refund,
        to_regprocedure('commerce.refund_unit_split(bigint,bigint,integer)') IS NOT NULL AS refund_split,
        to_regclass('commerce.order_line_shipping') IS NOT NULL AS shipping_capacity,
        to_regprocedure('commerce.valid_restock_sources(bigint)') IS NOT NULL AS restock_guard,
        EXISTS (SELECT FROM pg_trigger WHERE tgrelid='commerce.payment_refunds'::regclass
                AND tgname='lock_refund_fulfillment' AND tgenabled IN ('O','A')) AS refund_fence,
        to_regclass('commerce.order_line_fulfillment') IS NOT NULL AS fulfillment,
        (SELECT count(*)=2 FROM pg_attribute WHERE attrelid=to_regclass('commerce.order_refund_allocations')
         AND attname IN ('cancelled_qty','matched_return_qty') AND attnotnull
         AND atttypid='integer'::regtype AND NOT attisdropped) AS refund_actions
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
$legacy$ END ||
 CASE WHEN component_money THEN $frozen$-- Migration 83 freezes differences of cumulative conversions in posting
-- order. Receipts round per order, allocations per item or shipping line.
-- Never add the independently rounded shop amounts to check the receipt.
, frozen_tax AS (
 SELECT order_id,tax_amount AS tax,shop_tax_minor,
        sum(tax_amount) OVER (PARTITION BY order_id ORDER BY id) AS cumulative
 FROM commerce.order_refunds
 UNION ALL
 SELECT order_id,tax,shop_tax_minor,
        sum(tax) OVER (PARTITION BY order_id,line_id,shipping_id ORDER BY id)
 FROM commerce.order_refund_allocations
), frozen_invalid AS (
 SELECT f.order_id FROM frozen_tax f JOIN commerce.orders o ON o.id=f.order_id
 WHERE f.shop_tax_minor IS DISTINCT FROM
       commerce.shop_minor(f.cumulative,o.shop_price_decimals,o.exchange_rate)
       -commerce.shop_minor(f.cumulative-f.tax,o.shop_price_decimals,o.exchange_rate)
)
$frozen$ ELSE $unfrozen$, frozen_invalid AS (SELECT NULL::bigint AS order_id WHERE false)
$unfrozen$ END || CASE WHEN fulfillment AND refund_actions THEN $sources$, refund_scope AS NOT MATERIALIZED (SELECT id AS order_id FROM commerce.orders)
-- A payment command identifies a money posting, not a stock decision.
-- Only posted credits or source-linked pending and written-off units can
-- consume the cancellation or shipment allowance of that exact refund.
, restock_requests AS (
 SELECT order_id,response->>'Command' AS command,
        count(*)=1 AND bool_and(status IN ('prepared','completed') AND response->'Restock'='true'::jsonb) AS requested,
        (array_agg(response->'Lines'))[1] AS items
 FROM commerce.order_operation_receipts JOIN refund_scope USING(order_id) WHERE action='order.refund.request'
 GROUP BY order_id,response->>'Command'
), reservations AS (
 SELECT order_id,command_id::text AS command,line_id::text AS item,
        owner_id::text AS owner,location_id::text AS location,quantity::numeric AS qty,false AS written_off
 FROM commerce.stock_restock_pending JOIN refund_scope USING(order_id)
 UNION ALL
 -- Keep malformed receipts in the review set instead of failing a cast
 -- or dropping the row when the evidence array is missing.
 SELECT r.order_id,r.response->>'command_id',l->>'line_id',l->>'owner_id',l->>'location_id',
        CASE WHEN r.status='saved' AND jsonb_typeof(l->'quantity')='number' THEN (l->>'quantity')::numeric END,true
 FROM commerce.order_operation_receipts r JOIN refund_scope USING(order_id) LEFT JOIN LATERAL jsonb_array_elements(
    CASE WHEN jsonb_typeof(r.response->'lines')='array' THEN r.response->'lines' END
 ) l ON true
 WHERE r.action='order.operation' AND r.response->>'action'='refund-restock'
   AND r.response->>'decision'='write_off'
), reservation_lines AS (
 SELECT s.*,r.id AS refund_id,a.line_id,
        count(*) OVER (PARTITION BY s.order_id,s.command,s.item,s.owner,s.location) AS copies
 FROM reservations s LEFT JOIN commerce.order_refunds r
   ON r.order_id=s.order_id AND r.ledger_refund_id::text=s.command AND r.restocked IS FALSE
 LEFT JOIN commerce.order_refund_allocations a
   ON a.order_id=s.order_id AND a.refund_id=r.id AND a.line_id::text=s.item AND a.quantity>0
), deferred_stock AS (
 SELECT order_id,refund_id,line_id,sum(qty) AS qty
 FROM reservation_lines GROUP BY order_id,refund_id,line_id
), source_lines AS (
 SELECT a.order_id,a.refund_id,a.line_id,a.cancelled_qty AS unsent,
        a.quantity-a.matched_return_qty-a.cancelled_qty AS sent,
        CASE WHEN r.restocked THEN a.quantity-a.matched_return_qty
             ELSE 0 END AS posted,d.qty AS reserved,
        -- Verify each stock claim before pooling quantities. Older requests
        -- can omit Lines; the payment and order lines are checked separately.
        r.ledger_refund_id IS NOT NULL AND (r.restocked OR d.qty IS NOT NULL) AND
          (i.requested IS NOT TRUE OR (i.items IS NOT NULL AND NOT i.items @>
            jsonb_build_array(jsonb_build_object('LineID',a.line_id,'Quantity',a.quantity)))) AS unauthorized
 FROM commerce.order_refund_allocations a JOIN refund_scope USING(order_id) JOIN commerce.order_refunds r
   ON (r.order_id,r.id)=(a.order_id,a.refund_id)
 LEFT JOIN restock_requests i ON i.order_id=r.order_id AND i.command=r.ledger_refund_id::text
 LEFT JOIN deferred_stock d ON (d.order_id,d.refund_id,d.line_id)=(a.order_id,a.refund_id,a.line_id)
 WHERE a.quantity>0
), warehouses AS (
 SELECT p.order_id,p.line_id,p.owner_id::text AS owner,p.location_id::text AS location,
        sum(p.refund_unshipped) AS unsent,sum(p.refund_shipped) AS sent
 FROM commerce.order_fulfillment_plans p JOIN refund_scope USING(order_id)
 WHERE p.refund_unshipped>0 OR p.refund_shipped>0
 GROUP BY p.order_id,p.line_id,p.owner_id,p.location_id
), warehouse_ledger AS (
 -- Posted movements identify a balance, not a refund line. Deduct each
 -- exactly once across every sale line sharing the same balance.
 SELECT order_id,owner,location,unsent+sent AS units FROM warehouses
 UNION ALL
 SELECT order_id,owner,location,-qty FROM reservation_lines
 UNION ALL
 SELECT o.order_id,m.owner_id::text,m.location_id::text,CASE WHEN m.delta>0 THEN -m.delta::bigint END
 FROM commerce.stock_movements m JOIN refund_scope o ON o.order_id::text=m.reference_id
 WHERE m.reference_kind='order' AND m.reason='order_refunded'
), source_budget AS (
 SELECT order_id,line_id,sum(least(posted,unsent)) AS unsent,sum(least(posted,sent)) AS sent
 FROM source_lines GROUP BY order_id,line_id
), line_credits AS (
 SELECT order_id,line_id,sum(unsent) AS unsent,sum(sent) AS sent
 FROM warehouses GROUP BY order_id,line_id
), claim_limits AS (
 -- Each command/location pair can use only a type present on BOTH
 -- the original allocation and its own warehouse plan.
 SELECT s.order_id,s.refund_id,s.line_id,s.owner,s.location,s.qty,
        a.unsent AS cancelled,a.sent AS shipped,w.unsent,w.sent,
        least(s.qty,a.unsent,w.unsent) AS max_unsent,least(s.qty,a.sent,w.sent) AS max_sent
 FROM reservation_lines s JOIN source_lines a USING(order_id,refund_id,line_id)
 JOIN warehouses w USING(order_id,line_id,owner,location)
), claims AS (
 -- Bound each claim by what the other claims could cover at most.
 -- Ambiguous splits need review, never a guess at a physical source.
 SELECT c.*,
        greatest(0,qty-max_sent,
          sum(qty-max_unsent) OVER cmd-shipped+max_unsent,
          sum(qty-max_unsent) OVER loc-c.sent+max_unsent,
          l.unsent-b.unsent-sum(max_unsent) OVER item+max_unsent) AS take_unsent,
        greatest(0,qty-max_unsent,
          sum(qty-max_sent) OVER cmd-cancelled+max_sent,
          sum(qty-max_sent) OVER loc-c.unsent+max_sent,
          l.sent-b.sent-sum(max_sent) OVER item+max_sent) AS take_sent
 FROM claim_limits c JOIN source_budget b USING(order_id,line_id)
 JOIN line_credits l USING(order_id,line_id)
 WINDOW cmd AS (PARTITION BY order_id,line_id,refund_id),
        loc AS (PARTITION BY order_id,line_id,owner,location),
        item AS (PARTITION BY order_id,line_id)
), source_invalid AS (
 SELECT order_id FROM warehouse_ledger GROUP BY order_id,owner,location
 HAVING sum(units)<>0 OR count(units)<>count(*)
 UNION
 SELECT s.order_id FROM reservation_lines s
 WHERE s.line_id IS NULL OR s.qty IS NULL OR s.qty<=0 OR trunc(s.qty)<>s.qty OR s.copies<>1
   OR NOT EXISTS (SELECT FROM warehouses w WHERE w.order_id=s.order_id AND w.line_id=s.line_id
     AND w.owner=s.owner AND w.location=s.location)
 UNION
 SELECT order_id FROM claims GROUP BY order_id,line_id,refund_id
 HAVING bool_or(take_unsent+take_sent<>qty) OR sum(take_unsent)>max(cancelled) OR sum(take_sent)>max(shipped)
 UNION
 SELECT order_id FROM claims GROUP BY order_id,line_id,owner,location
 HAVING sum(take_unsent)>max(unsent) OR sum(take_sent)>max(sent)
 UNION
 SELECT order_id FROM reservation_lines GROUP BY order_id,command
 HAVING bool_or(written_off)<>bool_and(written_off)
 UNION
 -- A price or shipping adjustment has no physical line to credit.
 SELECT r.order_id FROM commerce.order_refunds r JOIN refund_scope USING(order_id)
 WHERE r.ledger_refund_id IS NOT NULL AND r.restocked AND NOT EXISTS (
   SELECT FROM commerce.order_refund_allocations a
   WHERE (a.order_id,a.refund_id)=(r.order_id,r.id) AND a.quantity>0
 )
 UNION
 SELECT order_id FROM source_lines WHERE unauthorized OR reserved>unsent+sent
 UNION
 -- A movement can only consume credit from a refunded line.
 SELECT l.order_id FROM line_credits l LEFT JOIN source_budget b USING(order_id,line_id)
 LEFT JOIN (
   SELECT order_id,line_id,sum(take_unsent) AS unsent,sum(take_sent) AS sent
   FROM claims GROUP BY order_id,line_id
 ) d USING(order_id,line_id)
 WHERE l.unsent>coalesce(b.unsent,0)+coalesce(d.unsent,0)
    OR l.sent>coalesce(b.sent,0)+coalesce(d.sent,0)
 UNION
 SELECT x.order_id FROM source_budget x JOIN commerce.order_line_fulfillment u USING(order_id,line_id)
 CROSS JOIN LATERAL (
   SELECT coalesce(sum(b.authorized_qty-b.received_qty),0) AS outstanding
   FROM commerce.order_return_lines b JOIN commerce.order_returns r ON (r.order_id,r.id)=(b.order_id,b.return_id)
   WHERE b.order_id=x.order_id AND b.line_id=x.line_id AND r.status IN ('authorized','partial')
 ) a
 WHERE u.cancelled_qty+greatest(u.shipped_qty,u.received_qty)>u.quantity
    OR u.matched_return_qty>u.received_qty
    OR u.shipped_refund_qty+u.received_qty+a.outstanding>greatest(u.shipped_qty,u.received_qty)
)
$sources$ ELSE $nosources$, source_invalid AS (SELECT NULL::bigint AS order_id WHERE false)
$nosources$ END || $checks$-- Use the exact receipt, including its currency and original minor units.
-- A projected command has exactly one order posting and vice versa.
, projected AS (
 SELECT p.command_id,p.woo_refund_id,p.amount_minor,p.lines,p.refund_reference,
        c.woo_order_id,c.checkout_id,c.payment_reference,c.currency,c.currency_scale,
        c.captured_minor,c.original_lines,c.id AS receipt_id,
        CASE WHEN (SELECT version FROM public.schema_migrations)>=92 THEN
           (SELECT a.frozen_quote#>>'{Quote,payment_part}' FROM commerce.checkout_attempts a
            WHERE (a.checkout_id,a.quote_revision,a.attempt_id)=(c.checkout_id,c.quote_revision,c.attempt_id))
        END AS part
 FROM commerce.payment_refunds p LEFT JOIN commerce.payment_captures c ON c.id=p.receipt_id
 WHERE p.state='projected'
), receipts AS (
 SELECT r.order_id,r.id,r.amount,r.tax_amount,r.ledger_refund_id,
        coalesce(o.price_decimals,2) AS places,CASE WHEN p.part IS NOT NULL THEN p.receipt_id END AS instalment,p.original_lines,p.currency_scale
 FROM commerce.order_refunds r JOIN commerce.orders o ON o.id=r.order_id
 LEFT JOIN projected p ON p.command_id=r.ledger_refund_id
), lines AS (
 SELECT a.*,r.ledger_refund_id,r.places,l.quantity AS sold,
        coalesce(l.total_net,s.amount) AS net_due,coalesce(l.total_tax,s.tax) AS tax_due,
        l.taxes_by_rate AS item_rates,s.taxes_by_rate AS shipping_rates,
        r.original_lines,r.currency_scale,r.instalment,
        coalesce(r.original_lines->a.line_id::text,r.original_lines->('shipping:'||a.shipping_id),
                 r.original_lines->('-'||a.shipping_id)) AS captured
 FROM allocations a JOIN receipts r ON r.id=a.refund_id AND r.order_id=a.order_id
 LEFT JOIN commerce.order_lines l ON l.id=a.line_id AND l.order_id=a.order_id
 LEFT JOIN commerce.order_shipping_lines s ON s.id=a.shipping_id AND s.order_id=a.order_id
), totals AS (
 SELECT l.*,
   sum(quantity) OVER (PARTITION BY order_id,line_id,shipping_id) AS sold_units,
   sum(quantity) OVER line AS units,sum(net) OVER line AS refunded_net,sum(tax) OVER line AS refunded_tax
 FROM lines l WINDOW line AS (PARTITION BY order_id,line_id,shipping_id,instalment)
), payment_items AS (
 -- The historical format uses negative shipping keys. Missing taxes and
 -- an empty tax map both mean no tax. Preserve every other component.
 SELECT p.command_id,p.woo_order_id,
        CASE WHEN (SELECT version FROM public.schema_migrations)<76
             THEN regexp_replace(e.key,'^-','shipping:') ELSE e.key END AS item,
        e.value->'quantity' AS quantity,e.value->'net' AS net,
        coalesce(nullif(e.value->'taxes','null'),'{}') AS rates
 FROM projected p CROSS JOIN LATERAL jsonb_each(p.lines) e
), order_items AS (
 SELECT ledger_refund_id,order_id,coalesce(line_id::text,'shipping:'||shipping_id) AS item,
        to_jsonb(quantity) AS quantity,to_jsonb(net*power(10::numeric,places)) AS net,
        coalesce((SELECT jsonb_object_agg(key,value::numeric*power(10::numeric,places))
                  FROM jsonb_each_text(rates)),'{}') AS rates
 FROM lines WHERE ledger_refund_id IS NOT NULL
), tax_basis AS (
 -- Preserve the exact captured cents. For offline sales, apportion the
 -- rounded line tax by six-place weights as orderTaxShares does. Use one
 -- basis per original line, regardless of the number of partial refunds.
 SELECT DISTINCT order_id,line_id,shipping_id,instalment,places,tax_due,item_rates,shipping_rates,captured
 FROM lines WHERE tax>0 OR rates<>'{}'
), weights AS (
 SELECT b.order_id,b.line_id,b.shipping_id,b.instalment,t.rate,t.weight,
        CASE WHEN b.captured IS NULL THEN round(b.tax_due*power(10::numeric,b.places)) END AS units,
        sum(t.weight) OVER source AS basis,
        count(*) OVER (PARTITION BY b.order_id,b.line_id,b.shipping_id,b.instalment,t.rate) AS copies
 FROM tax_basis b CROSS JOIN LATERAL (
   SELECT (v->>'rate_id')::bigint AS rate,round((v->>'total')::numeric,6) AS weight
   FROM jsonb_array_elements(nullif(b.item_rates,'null')) v WHERE b.captured IS NULL
   UNION ALL
   SELECT key::bigint,round(value::numeric,6) FROM jsonb_each_text(nullif(b.shipping_rates,'null'))
   WHERE b.captured IS NULL
   UNION ALL
   SELECT key::bigint,value::numeric FROM jsonb_each_text(nullif(b.captured->'taxes','null'))
 ) t WINDOW source AS (PARTITION BY b.order_id,b.line_id,b.shipping_id,b.instalment)
), ranked AS (
 SELECT *,div(units*weight,nullif(basis,0)) AS whole,
        row_number() OVER (PARTITION BY order_id,line_id,shipping_id,instalment
         ORDER BY mod(units*weight,nullif(basis,0)) DESC,rate) AS priority
 FROM weights
), limits AS (
 SELECT *,CASE WHEN units IS NULL THEN weight
        ELSE whole+CASE WHEN priority<=units-sum(whole) OVER (PARTITION BY order_id,line_id,shipping_id,instalment)
                        THEN 1 ELSE 0 END END AS ceiling
 FROM ranked
), posted_rates AS (
 SELECT l.order_id,l.line_id,l.shipping_id,l.instalment,t.key,l.places,
        min(t.value::numeric) AS smallest,sum(t.value::numeric) AS used
 FROM lines l CROSS JOIN LATERAL jsonb_each_text(l.rates) t
 GROUP BY l.order_id,l.line_id,l.shipping_id,l.instalment,t.key,l.places
), invalid AS (
 SELECT order_id FROM source_invalid
 UNION
 SELECT order_id FROM frozen_invalid
 UNION
 -- Check both directions. An orphan must not disappear in an inner join.
 SELECT coalesce(r.order_id,p.woo_order_id) FROM projected p
 FULL JOIN (SELECT * FROM commerce.order_refunds WHERE ledger_refund_id IS NOT NULL) r
 ON r.ledger_refund_id=p.command_id
 LEFT JOIN commerce.orders o ON o.id=r.order_id
 WHERE r.id IS NULL OR p.command_id IS NULL OR p.original_lines IS NULL
    OR (r.order_id,r.id,o.checkout_id::text,
        CASE WHEN p.part='deposit' THEN to_jsonb(o)#>>'{business_purchase,deposit_reference}' ELSE o.provider_reference END,o.currency,o.price_decimals)
        IS DISTINCT FROM
       (p.woo_order_id,p.woo_refund_id,p.checkout_id,p.payment_reference,p.currency,p.currency_scale)
    OR (r.provider_reference IS NOT NULL AND r.provider_reference IS DISTINCT FROM p.refund_reference)
    OR r.amount*power(10::numeric,o.price_decimals) IS DISTINCT FROM p.amount_minor
    OR CASE WHEN p.part IS NULL THEN o.total_amount*power(10::numeric,o.price_decimals) IS DISTINCT FROM p.captured_minor
            ELSE p.part NOT IN ('deposit','balance')
              OR to_jsonb(o)#>>'{business_purchase,deposit_received}' IS DISTINCT FROM 'true'
              OR ((to_jsonb(o)->'business_purchase'->>(p.part||'_amount'))::numeric*power(10::numeric,o.price_decimals)) IS DISTINCT FROM p.captured_minor
              OR (to_jsonb(o)#>>'{business_purchase,deposit_amount}')::numeric+
                 (to_jsonb(o)#>>'{business_purchase,balance_amount}')::numeric IS DISTINCT FROM o.total_amount
       END
 UNION
 SELECT coalesce(a.order_id,p.woo_order_id) FROM payment_items p FULL JOIN order_items a
 ON (p.command_id,p.item)=(a.ledger_refund_id,a.item)
 WHERE a.item IS NULL OR p.item IS NULL OR
       (p.quantity,p.net,p.rates) IS DISTINCT FROM (a.quantity,a.net,a.rates)
 UNION
 SELECT order_id FROM limits
 WHERE rate IS NULL OR rate<=0 OR weight IS NULL OR weight<0 OR copies<>1
    OR (units>0 AND basis=0)
 UNION
 SELECT r.order_id FROM posted_rates r LEFT JOIN limits t
 ON t.order_id=r.order_id AND t.instalment IS NOT DISTINCT FROM r.instalment AND t.line_id IS NOT DISTINCT FROM r.line_id
 AND t.shipping_id IS NOT DISTINCT FROM r.shipping_id AND t.rate::text=r.key
 WHERE t.ceiling IS NULL OR r.smallest<0 OR round(r.used*power(10::numeric,r.places))>t.ceiling
 UNION
 -- The order and refund headers must agree, independently of allocations.
 SELECT o.id FROM commerce.orders o LEFT JOIN (
   SELECT order_id,sum(amount) AS posted FROM receipts GROUP BY order_id
 ) r ON r.order_id=o.id
 WHERE coalesce(o.refunded_total,0)<>coalesce(r.posted,0) OR o.refunded_total>o.total_amount
 UNION
 -- An offline adjustment can leave cash unallocated. It cannot assign
 -- more than the header or borrow the surplus from a different refund.
 SELECT r.order_id FROM receipts r LEFT JOIN allocations a ON a.refund_id=r.id
 GROUP BY r.order_id,r.id,r.amount,r.tax_amount,r.ledger_refund_id
 HAVING r.amount IS NULL OR r.amount<0 OR coalesce(sum(a.net+a.tax),0)>r.amount
    OR (r.ledger_refund_id IS NOT NULL AND coalesce(sum(a.net+a.tax),0)<>r.amount)
    -- Cash may be unallocated, tax may not. Keep the full decimal precision.
    -- Before 76 the payment projector omitted the header tax. Its original
    -- receipt (checked above) supplies that number during conversion.
    OR (coalesce(r.tax_amount,0)<>coalesce(sum(a.tax),0)
        AND NOT (r.tax_amount IS NULL AND r.ledger_refund_id IS NOT NULL
                 AND (SELECT version FROM public.schema_migrations)<76))
 UNION
 -- The actual captured amounts take precedence over re-rounded order tax.
 SELECT order_id FROM totals
 WHERE num_nonnulls(line_id,shipping_id)<>1 OR quantity IS NULL OR quantity<0
    OR net IS NULL OR net<0 OR tax IS NULL OR tax<0
    OR (line_id IS NOT NULL AND (sold IS NULL OR sold_units>sold))
    OR (shipping_id IS NOT NULL AND quantity<>0)
    OR net_due IS NULL OR (tax_due IS NULL AND refunded_tax>0)
    OR CASE WHEN original_lines IS NULL THEN
       refunded_net>greatest(net_due,round(net_due,places))
       OR refunded_tax>greatest(tax_due,round(coalesce(tax_due,0),places))
       ELSE captured->>'net' IS NULL OR currency_scale IS DISTINCT FROM places
         OR units>coalesce((captured->>'quantity')::bigint,0)
         OR refunded_net*power(10::numeric,places)>(captured->>'net')::numeric
         OR refunded_tax*power(10::numeric,places)>coalesce((
            SELECT sum(value::numeric) FROM jsonb_each_text(nullif(captured->'taxes','null'))),0)
       END
    OR (rates<>'{}' AND ((SELECT sum(value::numeric) FROM jsonb_each_text(rates)) IS DISTINCT FROM tax
       OR EXISTS (SELECT FROM jsonb_each_text(rates) WHERE value IS NULL)))
 UNION
 -- Only migration 84 can reconstruct missing manual rates. An original
 -- aggregate without a rate breakdown stays aggregate-only.
 SELECT l.order_id FROM lines l JOIN limits t ON t.order_id=l.order_id AND t.instalment IS NOT DISTINCT FROM l.instalment
 AND t.line_id IS NOT DISTINCT FROM l.line_id AND t.shipping_id IS NOT DISTINCT FROM l.shipping_id
 WHERE l.ledger_refund_id IS NULL AND l.tax>0 AND l.rates='{}'
 GROUP BY l.order_id,l.refund_id,l.line_id,l.shipping_id,l.tax,l.tax_due,l.places
 HAVING (SELECT version FROM public.schema_migrations)>=84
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
     (j.version IN (59,60) OR j.version BETWEEN 71 AND 93) AND s.gallery=(j.version>=60)
     AND s.durable_work=(j.version>=93)
     AND s.company_card=(j.version>=92) AND s.company_catalogs=(j.version>=91) AND s.catalog_creation=(j.version>=91)
     AND s.company_fields=CASE WHEN j.version>=90 THEN 5 ELSE 0 END
     AND s.annotations=(j.version>=61) AND s.sales=(j.version>=73)
     AND s.allocations=(j.version>=76) AND s.inventory=(j.version>=82)
     AND s.component_money=(j.version>=83)
     AND s.refund_warehouses=(j.version>=85) AND s.reserve_refund=(j.version>=85)
     AND s.shipping_capacity=(j.version>=88) AND s.restock_guard=(j.version>=88) AND s.refund_fence=(j.version>=88)
     AND s.refund_split=(j.version>=87) AND s.fulfillment=(j.version>=86) AND s.refund_actions=(j.version>=86),false),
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
