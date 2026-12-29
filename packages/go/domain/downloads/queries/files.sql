-- name: Snapshot :exec
INSERT INTO commerce.download_grants(line_id,file_id,max_downloads,lifetime_days,accepted_text)
SELECT l.id,f.file_id,d.max_downloads,d.lifetime_days,@accepted_text::text
FROM commerce.order_lines l
JOIN commerce.digital_delivery d ON d.product_id=l.product_id AND d.variant_id=coalesce(l.variant_id,0)
CROSS JOIN LATERAL unnest(d.files) f(file_id)
WHERE l.order_id= @purchase::bigint
ON CONFLICT DO NOTHING;

-- name: List :many
SELECT a.id, a.name, a.bytes, a.max_downloads, a.used, a.expires::timestamptz AS expires,
 a.available::boolean AS available, a.eligible::boolean AS eligible,
 coalesce(a.title,'')::text AS title,coalesce(nullif(a.number,''),o.id::text)::text AS number,
 a.revision, (a.revoked_at IS NOT NULL)::boolean AS revoked,
 CASE
  WHEN o.funds_state='refunded' THEN 'refunded'
  WHEN o.order_state IN ('failed','cancelled') THEN o.order_state
  WHEN o.paid_at IS NULL AND o.funds_state='unpaid' THEN
   CASE WHEN o.checkout_id IS NOT NULL AND o.payment_method IN ('merqa_stripe','merqa_paypal')
         AND commerce.checkout_session_payment(o.checkout_id,'')#>>'{original,funds}' IN ('processing','requires_action','captured')
         AND commerce.checkout_session_payment(o.checkout_id,'')#>>'{original,projection}' IS DISTINCT FROM 'deposit_received'
        THEN 'pending' ELSE 'unpaid' END
  ELSE '' END::text AS payment_status
FROM commerce.download_access a JOIN commerce.orders o ON o.id=a.order_id
WHERE (@purchase::bigint>0 AND a.order_id= @purchase)
 OR (@buyer::bigint>0 AND o.customer_id= @buyer)
 OR (@address::text<>'' AND lower(btrim(o.billing_address->>'email'))= @address)
ORDER BY o.created_at DESC,a.line_id,a.name,a.id LIMIT 500;

-- name: LockGrant :one
SELECT g.id FROM commerce.download_grants g
JOIN commerce.order_lines l ON l.id=g.line_id JOIN commerce.orders o ON o.id=l.order_id
WHERE g.id=$1 FOR UPDATE OF g FOR SHARE OF o,l;

-- name: ReleaseFailedKey :exec
-- Preserve the audit entry when a browser retries its interrupted request.
UPDATE commerce.download_events SET id=gen_random_uuid()
WHERE id= @attempt AND grant_id= @grant_id AND kind='failed';

-- name: Incomplete :one
SELECT EXISTS(SELECT FROM commerce.digital_assignments d WHERE d.product_id= @product::bigint AND cardinality(d.files)=0
 AND (d.override_files OR NOT EXISTS(SELECT FROM commerce.digital_assignments base
 WHERE base.product_id=d.product_id AND base.variant_id=0 AND cardinality(base.files)>0)));

-- name: Reserve :one
WITH target AS (
 SELECT a.id,a.file_id,a.name,a.bytes, f.digest,
 EXISTS(SELECT FROM commerce.download_events e WHERE e.id= @attempt::uuid AND e.grant_id=a.id
 AND e.file_id=a.file_id AND e.kind='sent'
 AND e.occurred_at>statement_timestamp()-interval '5 minutes') AS retry,
 a.available
 FROM commerce.download_access a JOIN commerce.digital_files f ON f.id=a.file_id
 WHERE a.id= @grant_id AND a.eligible AND (a.expires IS NULL OR a.expires>statement_timestamp())
), started AS (
 INSERT INTO commerce.download_events(id,grant_id,file_id,kind,ip,agent)
 SELECT @attempt,id,file_id,'started',@peer::text,@agent::text FROM target WHERE available AND NOT retry
 ON CONFLICT DO NOTHING RETURNING grant_id
), counted AS (
 UPDATE commerce.download_grants SET used=used+1 WHERE id IN (SELECT grant_id FROM started) RETURNING id
)
SELECT name,bytes,file_id,digest,retry FROM target WHERE retry OR id IN (SELECT id FROM counted);

-- name: Finish :exec
WITH finished AS (
 UPDATE commerce.download_events SET kind=CASE WHEN @complete::boolean THEN 'sent' ELSE 'failed' END,transferred= @n::integer
 WHERE commerce.download_events.id= @attempt AND kind='started' RETURNING grant_id,occurred_at
)
UPDATE commerce.download_grants g SET used=greatest(used-1,0) FROM finished f
WHERE NOT @complete AND g.id=f.grant_id AND NOT EXISTS
 (SELECT FROM commerce.download_events e WHERE e.grant_id=g.id AND e.kind='reset' AND e.occurred_at>=f.occurred_at);

-- name: CreateFile :exec
INSERT INTO commerce.digital_files(id,name,bytes,digest,storage_state) VALUES($1,$2,$3,$4,'staging') ON CONFLICT DO NOTHING;

-- name: Existing :one
SELECT name,bytes,digest,storage_state FROM commerce.digital_files WHERE id=$1;

-- name: CommitFile :execrows
UPDATE commerce.digital_files SET storage_state='ready' WHERE id=$1 AND digest=$2 AND storage_state IN ('staging','ready');

-- name: Offers :one
SELECT coalesce(jsonb_agg(jsonb_build_object('variant_id',d.variant_id,'override_files',d.override_files,'max_downloads',d.max_downloads,'lifetime_days',d.lifetime_days,'multiple',d.multiple,'acknowledgement',d.acknowledgement,
'files',coalesce((SELECT jsonb_agg(jsonb_build_object('id',f.id,'name',f.name,'bytes',f.bytes) ORDER BY array_position(d.files,f.id))
FROM commerce.digital_files f WHERE f.id=ANY(d.files)),'[]'::jsonb)) ORDER BY d.variant_id),'[]'::jsonb)::jsonb
FROM commerce.digital_assignments d WHERE d.product_id= @product::bigint;

-- name: ClearOffers :exec
WITH removed AS (
 DELETE FROM commerce.digital_item_offers o USING commerce.sale_items s
 WHERE o.sale_item_id=s.id AND s.product_id= @product::bigint
)
DELETE FROM commerce.digital_product_offers p WHERE p.product_id= @product;

-- name: SaveOffers :one
WITH incoming AS (
 SELECT (value->>'variant_id')::bigint AS variant_id,value->'files' AS files,
 (value->>'override_files')::boolean AS override_files,(value->>'max_downloads')::integer AS max_downloads,
 (value->>'lifetime_days')::integer AS lifetime_days,(value->>'multiple')::boolean AS multiple,
 value->>'acknowledgement' AS acknowledgement
 FROM jsonb_array_elements(@offers::jsonb)
), valid AS (
 SELECT d.*,s.id AS sale_item_id FROM incoming d
 LEFT JOIN commerce.sale_items s ON s.product_id= @product::bigint AND s.variant_id=d.variant_id
 WHERE (d.variant_id=0 OR s.id IS NOT NULL) AND NOT EXISTS (
  SELECT FROM jsonb_array_elements(nullif(d.files,'null'::jsonb)) a(obj)
  LEFT JOIN commerce.digital_files f ON f.id=(a.obj->>'id')::uuid AND f.storage_state='ready'
  WHERE f.id IS NULL
 )
), defaults AS (
 INSERT INTO commerce.digital_product_offers(product_id,override_files,max_downloads,lifetime_days,multiple,acknowledgement)
 SELECT @product,override_files,max_downloads,lifetime_days,multiple,acknowledgement FROM valid WHERE variant_id=0
 RETURNING product_id
), overrides AS (
 INSERT INTO commerce.digital_item_offers(sale_item_id,variant_id,override_files,max_downloads,lifetime_days,multiple,acknowledgement)
 SELECT sale_item_id,variant_id,override_files,max_downloads,lifetime_days,multiple,acknowledgement FROM valid WHERE variant_id>0
 RETURNING sale_item_id
), product_files AS (
 INSERT INTO commerce.digital_product_files(product_id,position,file_id)
 SELECT @product,a.ord,(a.obj->>'id')::uuid FROM valid d
 CROSS JOIN LATERAL jsonb_array_elements(nullif(d.files,'null'::jsonb)) WITH ORDINALITY a(obj,ord)
 WHERE d.variant_id=0
), item_files AS (
 INSERT INTO commerce.digital_item_files(sale_item_id,position,file_id)
 SELECT d.sale_item_id,a.ord,(a.obj->>'id')::uuid FROM valid d
 CROSS JOIN LATERAL jsonb_array_elements(nullif(d.files,'null'::jsonb)) WITH ORDINALITY a(obj,ord)
 WHERE d.variant_id>0
)
SELECT ((SELECT count(*) FROM defaults)+(SELECT count(*) FROM overrides))::bigint;

-- name: ReplaceHistory :exec
WITH moved AS (
 UPDATE commerce.download_grants g SET file_id= @replacement::uuid,revision=g.revision+1
 FROM commerce.order_lines l WHERE l.id=g.line_id AND l.product_id= @product AND g.file_id= @original
 AND EXISTS(SELECT FROM commerce.digital_assignments d WHERE d.product_id= @product AND @replacement=ANY(d.files))
 RETURNING g.id,g.file_id)
INSERT INTO commerce.download_events(grant_id,file_id,kind) SELECT id,file_id,'replace' FROM moved;

-- name: History :many
SELECT e.id,e.grant_id,e.file_id,f.name,e.kind,e.occurred_at,e.ip,e.agent,e.transferred
FROM commerce.download_events e JOIN commerce.download_access a ON a.id=e.grant_id
JOIN commerce.digital_files f ON f.id=e.file_id WHERE a.order_id= @purchase
 AND (@cursor_id::uuid='00000000-0000-0000-0000-000000000000' OR
 (e.occurred_at,e.id)<(SELECT c.occurred_at,c.id FROM commerce.download_events c
 JOIN commerce.download_access x ON x.id=c.grant_id WHERE c.id= @cursor_id AND x.order_id= @purchase))
ORDER BY e.occurred_at DESC,e.id DESC LIMIT 101;

-- name: Manage :execrows
WITH changed AS (
 UPDATE commerce.download_grants g SET revision=g.revision+1,
 used=CASE WHEN @action::text='reset' THEN 0 ELSE g.used END,
 revoked_at=CASE WHEN @action='revoke' THEN now() ELSE g.revoked_at END,
 extended_until=CASE WHEN @action='extend' THEN greatest(a.expires,now())+interval '30 days' ELSE g.extended_until END
 FROM commerce.download_access a WHERE a.id=g.id AND g.id= @grant_id AND a.order_id= @purchase
 AND g.revision= @revision AND g.revoked_at IS NULL AND (@action<>'extend' OR a.expires IS NOT NULL)
 RETURNING g.id,g.file_id)
INSERT INTO commerce.download_events(grant_id,file_id,kind) SELECT id,file_id,@action FROM changed;

-- name: CanResend :one
SELECT EXISTS(SELECT FROM commerce.download_access a WHERE a.id=$1 AND a.order_id=$2 AND a.available);

-- name: HasPurchases :one
SELECT EXISTS(SELECT FROM commerce.download_access a JOIN commerce.orders o ON o.id=a.order_id
 WHERE o.paid_at IS NOT NULL AND ((@buyer::bigint>0 AND o.customer_id= @buyer) OR (@purchase::bigint>0 AND o.id= @purchase)));

-- name: OffersDownloads :one
SELECT EXISTS(SELECT FROM commerce.digital_assignments d JOIN commerce.products p ON p.id=d.product_id
 WHERE p.status='active' AND p.online_store AND cardinality(d.files)>0)
 OR EXISTS(SELECT FROM commerce.download_grants);
