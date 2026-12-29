-- The owner or reference target must be a row of the store's own masters: a page or an article in
-- commerce.content_entries, a product, a variant, a customer. A category is not a collection.
-- name: KnownNativeCustomIdentities :many
WITH wanted AS (SELECT (x.val->>'kind')::text AS kind,(x.val->>'id')::bigint AS id FROM jsonb_array_elements(@identities::jsonb) AS x(val))
SELECT w.kind,w.id,coalesce(mo.definition_id,0)::bigint AS definition_id FROM wanted w
LEFT JOIN commerce.metaobject_entries mo ON w.kind='metaobject' AND mo.id=w.id AND mo.deleted_at IS NULL
WHERE (w.kind='shop' AND w.id=0)
 OR (w.kind IN ('page','article','blog') AND EXISTS (SELECT FROM commerce.content_entries e WHERE e.id=w.id AND e.kind=w.kind))
 OR (w.kind='product' AND EXISTS (SELECT FROM commerce.products p WHERE p.id=w.id))
 OR (w.kind='variant' AND EXISTS (SELECT FROM commerce.product_variants v WHERE v.id=w.id))
 OR (w.kind='collection' AND EXISTS (SELECT FROM commerce.collections c WHERE c.id=w.id))
 OR (w.kind='location' AND w.id>0 AND EXISTS (SELECT FROM commerce.stock_locations l WHERE l.location_id=w.id))
 OR (w.kind='transfer' AND EXISTS (SELECT FROM commerce.stock_documents t WHERE t.id=w.id AND t.kind='transfer'))
 OR (w.kind='file' AND EXISTS (SELECT FROM commerce.media_files m WHERE m.id=w.id))
 OR (w.kind='order' AND EXISTS (SELECT FROM commerce.orders o WHERE o.id=w.id AND o.order_state IS DISTINCT FROM 'checkout-draft'))
 OR (w.kind='draft_order' AND EXISTS (SELECT FROM commerce.orders o WHERE o.id=w.id AND o.order_state='checkout-draft'))
 OR (w.kind='company' AND EXISTS (SELECT FROM commerce.company_records c WHERE c.id=w.id AND c.parent_id IS NULL))
 OR (w.kind='company_location' AND EXISTS (SELECT FROM commerce.company_records c WHERE c.id=w.id AND c.parent_id IS NOT NULL))
 OR (w.kind='metaobject' AND mo.id IS NOT NULL)
 OR (w.kind IN ('image','video') AND EXISTS (SELECT FROM commerce.media_files m WHERE m.id=w.id AND split_part(m.mime_type,'/',1)=w.kind))
 OR (w.kind='customer' AND EXISTS (SELECT FROM commerce.customers c WHERE c.id=w.id));

-- name: CreateNativeCustomField :one
INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read,filterable,position,targets,choices,copy_to_order)
SELECT @owner_type,@namespace,@key,@name,@value_type,@is_list,@public_read,@filterable,sqlc.narg(ordinal)::integer,@targets::bigint[],@choices::text[],@copy_to_order::boolean WHERE
 (SELECT count(*) FROM commerce.native_field_definitions f WHERE f.external_app_id IS NULL AND f.owner_type = @owner_type)<100 RETURNING id;

-- name: NativeCustomFields :many
SELECT f.id,f.targets,f.choices,f.owner_type,f.namespace,f.key,f.name,f.value_type,f.is_list,f.created_at,f.external_app_id,
 (f.merchant_editable AND a.state='installed')::boolean AS editable, (a.purge_at IS NOT NULL AND a.purge_at<=now())::boolean AS expired
 FROM commerce.native_field_definitions f LEFT JOIN external_apps a ON a.id=f.external_app_id WHERE f.owner_type=$1 ORDER BY f.id;

-- name: NativeCustomField :one
SELECT id,owner_type,namespace,key,name,value_type,is_list,created_at,public_read,filterable FROM commerce.native_field_definitions WHERE id=$1 AND external_app_id IS NULL;

-- name: UpdateNativeFieldSettings :one
UPDATE commerce.native_field_definitions SET public_read = @public_read,filterable = @filterable,position=CASE WHEN @set_position::boolean THEN sqlc.narg(ordinal)::integer ELSE position END,revision=revision+1,updated_at=now()
WHERE external_app_id IS NULL AND id = @id AND owner_type IN ('customer','product','variant') AND revision = @revision RETURNING id,revision;

-- name: MetafieldMarketVersion :one
SELECT version FROM public.store_markets WHERE markets @> jsonb_build_array(jsonb_build_object('id',@market_key::text));

-- name: NativeCustomDocument :one
SELECT id,owner_type,owner_id,revision,values_json,created_at,updated_at FROM commerce.native_metafield_documents
WHERE source_id=sqlc.arg(source_id) AND owner_type=sqlc.arg(owner_type) AND
 CASE WHEN sqlc.arg(owner_type)::text='market' THEN owner_key=sqlc.arg(owner_id)::text
      ELSE owner_id=CAST(sqlc.arg(owner_id)::text AS bigint) END;

-- name: CreateNativeCustomDocument :one
INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,owner_key,values_json)
 VALUES(sqlc.arg(source_id),sqlc.arg(owner_type),CASE WHEN sqlc.arg(owner_type)::text<>'market' THEN CAST(sqlc.arg(owner_id)::text AS bigint) END,
 CASE WHEN sqlc.arg(owner_type)::text='market' THEN sqlc.arg(owner_id)::text END,sqlc.arg(values_json)) RETURNING id,revision;

-- name: SaveNativeCustomDocument :one
UPDATE commerce.native_metafield_documents SET values_json=$3,updated_at=now(),revision=revision+1 WHERE id=$1 AND revision=$2 AND source_id=$4 RETURNING id,revision;

-- name: LockAppNamespace :one
SELECT metafield_namespace,scopes FROM external_apps WHERE id=$1 AND token_id=$2 AND state='installed'
 AND credential_state='active' AND metafield_namespace IS NOT NULL FOR SHARE;

-- name: AppFields :many
SELECT owner_type,key,name,value_type,is_list,merchant_editable,revision FROM commerce.native_field_definitions
WHERE external_app_id=$1 ORDER BY id;

-- name: CreateAppField :one
INSERT INTO commerce.native_field_definitions(external_app_id,namespace,owner_type,key,name,value_type,is_list,merchant_editable)
VALUES(@installation::uuid,@namespace,@owner_type,@key,@name,@value_type,@is_list,@merchant_editable)
ON CONFLICT DO NOTHING RETURNING revision;

-- name: UpdateAppField :one
UPDATE commerce.native_field_definitions SET name= @name,merchant_editable= @merchant_editable,revision=revision+1,updated_at=now()
WHERE external_app_id= @installation::uuid AND owner_type= @owner_type AND key= @key AND revision= @revision
AND value_type= @value_type AND is_list= @is_list RETURNING revision;

-- name: DeleteAppField :one
DELETE FROM commerce.native_field_definitions WHERE external_app_id= @installation::uuid
AND owner_type= @owner_type AND key= @key AND revision= @revision RETURNING namespace;

-- name: ClearAppValues :one
WITH changed AS (
 UPDATE commerce.native_metafield_documents d SET values_json=CASE WHEN (d.values_json-> @ns::text)- @field::text='{}'::jsonb
 THEN d.values_json- @ns::text ELSE d.values_json #- ARRAY[@ns::text,@field::text] END,revision=d.revision+1,updated_at=now()
 WHERE d.owner_type= @owner_type AND d.values_json-> @ns::text ? @field::text
 RETURNING commerce.custom_values_bytes(old.values_json)-commerce.custom_values_bytes(new.values_json) AS delta
) SELECT coalesce(sum(delta),0)::bigint AS credit FROM changed;

-- name: NativeTargetDefinitions :one
SELECT count(*) FROM commerce.metaobject_definitions WHERE id=ANY(@ids::bigint[]);

-- name: NativeUniqueIDConflicts :many
WITH wanted AS (SELECT jsonb_object_keys(@candidates::jsonb)::text AS path)
SELECT DISTINCT w.path::text AS path FROM wanted w
JOIN commerce.native_metafield_documents d ON d.owner_type= @owner_type AND d.id<> @except_id::bigint
 AND d.values_json #>> string_to_array(w.path,'.') = (@candidates::jsonb ->> w.path)
ORDER BY path;

-- name: ListCompanyRecords :many
-- Keep contact names consistent with the customer directory, including guests.
WITH contacts AS NOT MATERIALIZED (
 SELECT u.id,u.email,coalesce(nullif(trim(concat_ws(' ',u.first_name,u.last_name)),''),
   (SELECT trim(concat_ws(' ',o.billing_address->>'first_name',o.billing_address->>'last_name'))
    FROM commerce.orders o WHERE o.customer_id=u.id AND o.order_state IS DISTINCT FROM 'checkout-draft'
    ORDER BY o.created_at DESC,o.id DESC LIMIT 1),'') AS display_name
 FROM commerce.customers u
)
SELECT c.id,c.name,c.purchasing,c.external_id,c.note,c.tax_id,c.billing_address,
 coalesce(c.parent_id,0)::bigint AS parent,c.revision,
 coalesce(m.id::text,'')::text AS main_contact_id,
 coalesce(m.display_name,'')::text AS main_contact_name,
 coalesce(m.email,'')::text AS main_contact_email,
 coalesce(buyers.names,'{}')::jsonb AS buyer_names,coalesce(buyers.emails,'{}')::jsonb AS buyer_emails,
 (SELECT count(*) FROM commerce.company_records l WHERE l.parent_id=c.id)::bigint AS location_count,
 CASE WHEN c.parent_id IS NOT NULL THEN buyers.total ELSE (
   SELECT count(*) FROM (
     SELECT c.main_contact_id::text WHERE c.main_contact_id IS NOT NULL
     UNION
     SELECT jsonb_object_keys(l.purchasing->'buyers') FROM commerce.company_records l WHERE l.parent_id=c.id
   ) contacts
 ) END::bigint AS contact_count,
 EXISTS (
   SELECT FROM commerce.company_records l
   CROSS JOIN LATERAL jsonb_each_text(l.purchasing->'buyers') a(buyer_id,permission)
   JOIN commerce.customers b ON b.id=a.buyer_id::bigint
   WHERE ((c.parent_id IS NULL AND l.parent_id=c.id) OR (c.parent_id IS NOT NULL AND l.id=c.id))
     AND a.permission IN ('ordering','admin') AND b.email<>''
 )::boolean AS ordering_approved
FROM commerce.company_records c
LEFT JOIN contacts m ON m.id=c.main_contact_id
CROSS JOIN LATERAL (
 SELECT jsonb_object_agg(k.id,b.display_name) AS names,
        jsonb_object_agg(k.id,b.email) AS emails,count(*) AS total
 FROM jsonb_object_keys(c.purchasing->'buyers') k(id)
 JOIN contacts b ON b.id=k.id::bigint
) buyers
WHERE (@buyer::text='0' OR c.purchasing->'buyers' ? @buyer::text)
 AND ((@only_id::bigint>0 AND c.id= @only_id) OR
   (@only_id=0 AND (@buyer<>'0' OR coalesce(c.parent_id,0)= @parent::bigint) AND c.id> @after_id::bigint
    AND strpos(lower(concat_ws(' ',c.name,c.external_id,m.display_name,m.email)),lower(@query::text))>0))
ORDER BY c.id LIMIT 51;

-- name: CompanyOrderSummaries :many
-- Use the location saved on the order, regardless of current buyer grants.
-- A paid order without comparable shop money makes the whole sum unknown.
WITH purchases AS (
 SELECT c.id,o.id AS order_id,o.order_state,
        o.paid_at IS NOT NULL AND o.order_state IS DISTINCT FROM 'checkout-draft' AS paid,
        CASE WHEN o.shop_currency= @currency::text AND o.shop_price_decimals= @price_decimals::integer
                  AND (o.shop_refunded_minor IS NOT NULL OR coalesce(o.refunded_total,0)=0)
             THEN o.shop_total_minor::numeric-coalesce(o.shop_refunded_minor,0) END AS net_minor
 FROM commerce.company_records c
 LEFT JOIN commerce.company_records l
   ON (c.parent_id IS NULL AND l.parent_id=c.id) OR (c.parent_id IS NOT NULL AND l.id=c.id)
 LEFT JOIN commerce.orders o ON o.business_purchase ? 'location_id' AND o.business_purchase->>'location_id'=l.id::text
 WHERE c.id=ANY(@ids::bigint[])
)
SELECT p.id,
 count(p.order_id) FILTER (WHERE p.order_state IS DISTINCT FROM 'checkout-draft')::bigint AS total_orders,
 count(p.order_id) FILTER (WHERE p.order_state='checkout-draft')::bigint AS draft_orders,
 CASE WHEN bool_or(p.paid AND p.net_minor IS NULL) THEN ''
      ELSE coalesce(round(sum(p.net_minor) FILTER (WHERE p.paid) / power(10::numeric, @price_decimals::integer),
                          @price_decimals::integer)::text,'0')
 END::text AS total_sales
FROM purchases p GROUP BY p.id ORDER BY p.id;

-- name: CreateCompanyRecord :one
INSERT INTO commerce.company_records(parent_id,name,purchasing,external_id,note,main_contact_id,tax_id,billing_address)
SELECT nullif(@parent::bigint,0),@name::text,coalesce(sqlc.narg(purchasing)::jsonb,'{}'),
 @external_id::text,@note::text,nullif(@contact::bigint,0),@tax_id::text,coalesce(sqlc.narg(billing)::jsonb,'{}')
WHERE @parent=0 OR EXISTS(SELECT FROM commerce.company_records WHERE id= @parent AND parent_id IS NULL)
RETURNING id,revision;

-- name: UpdateCompanyRecord :one
UPDATE commerce.company_records SET name= @name,purchasing=coalesce(sqlc.narg(purchasing)::jsonb,purchasing),
 external_id=coalesce(sqlc.narg(external_id)::text,external_id),note=coalesce(sqlc.narg(note)::text,note),
 main_contact_id=nullif(coalesce(sqlc.narg(contact)::bigint,main_contact_id),0),
 tax_id=coalesce(sqlc.narg(tax_id)::text,tax_id),billing_address=coalesce(sqlc.narg(billing)::jsonb,billing_address),
 revision=revision+1
WHERE id= @id AND coalesce(parent_id,0)= @parent::bigint AND revision= @revision RETURNING id,revision;

-- Lock before looking for orders, so a placement holding FOR SHARE is
-- visible in the next statement's snapshot. Lock the target alias as well:
-- PostgreSQL must recheck its revision if a contact was revoked while we waited.
-- name: LockCompanyForDeletion :many
SELECT c.id,c.name FROM commerce.company_records c
JOIN commerce.company_records target ON (c.id=target.id OR c.parent_id=target.id)
WHERE target.id= @id AND target.revision= @revision AND coalesce(target.parent_id,0)= @parent::bigint
ORDER BY c.id FOR UPDATE OF target,c;

-- name: CompanyHasOrders :one
SELECT EXISTS(SELECT FROM commerce.orders o
 WHERE o.business_purchase ? 'location_id' AND o.business_purchase->>'location_id'=ANY(@ids::text[])) AS present;

-- name: DeleteCompanyRecords :exec
DELETE FROM commerce.company_records WHERE id=ANY(@ids::bigint[]);

-- name: PairOrderFields :one
WITH original AS (
 SELECT src.* FROM commerce.native_field_definitions src WHERE src.id= @id AND external_app_id IS NULL AND owner_type IN ('draft_order','order')
), paired AS (
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,targets,choices,copy_to_order)
 SELECT CASE WHEN f.owner_type='order' THEN 'draft_order' ELSE 'order' END,f.namespace,f.key,f.name,f.value_type,f.is_list,f.targets,f.choices,true
 FROM original f WHERE @enabled::boolean AND
 (SELECT count(*) FROM commerce.native_field_definitions d WHERE d.owner_type IN ('order','draft_order') AND d.owner_type<>f.owner_type AND d.external_app_id IS NULL)<100
 ON CONFLICT DO NOTHING RETURNING id
), changed AS (
 UPDATE commerce.native_field_definitions d SET copy_to_order= @enabled,revision=d.revision+1,updated_at=now()
 FROM original f WHERE d.owner_type IN ('draft_order','order') AND d.id<>f.id AND d.external_app_id IS NULL
 AND (d.namespace,d.key,d.value_type,d.is_list,d.targets,d.choices)=(f.namespace,f.key,f.value_type,f.is_list,f.targets,f.choices)
 RETURNING d.id
)
SELECT EXISTS(SELECT FROM paired) OR EXISTS(SELECT FROM changed) AS matched;

-- name: SetOrderCopy :one
UPDATE commerce.native_field_definitions SET copy_to_order= @enabled::boolean,revision=revision+1,updated_at=now()
WHERE id= @id AND revision= @revision AND owner_type IN ('order','draft_order') AND external_app_id IS NULL RETURNING id,revision;

-- name: CheckCompanyBuyers :one
SELECT count(*) FROM (SELECT id FROM commerce.customers WHERE id=ANY(@ids::bigint[]) AND email<>'' ORDER BY id FOR SHARE) buyers;

-- name: BusinessLocation :one
SELECT c.name AS company,l.name AS location,l.purchasing,l.revision,l.billing_address FROM commerce.company_records l
 JOIN commerce.company_records c ON c.id=l.parent_id
 WHERE l.id= @location_id AND l.purchasing->'buyers'->>sqlc.arg(buyer)::text IN ('ordering','admin') FOR SHARE OF l;

-- name: CompanyVATProfile :one
SELECT purchasing,tax_id FROM commerce.company_records
WHERE id= @id::bigint AND parent_id= @parent::bigint AND revision= @revision::bigint;
