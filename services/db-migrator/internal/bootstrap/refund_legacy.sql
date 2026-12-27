-- Manual entries use decimals. A payment receipt uses signed line keys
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
