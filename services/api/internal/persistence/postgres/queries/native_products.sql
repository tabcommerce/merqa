-- name: LockInventoryProduct :one
SELECT coalesce(manage_stock,false)::boolean AS managed, coalesce(backorders,'no')::text AS backorders,coalesce(stock_status,'instock')::text AS status,version,product_kind
FROM commerce.products WHERE id=$1 FOR UPDATE;

-- name: LockInventoryVariant :one
SELECT coalesce(manage_stock,false)::boolean AS managed, coalesce(backorders,'no')::text AS backorders,coalesce(stock_status,'instock')::text AS status,version
FROM commerce.product_variants WHERE product_id=$1 AND id=$2 FOR UPDATE;

-- name: InitializeUnassignedLocation :exec
INSERT INTO commerce.stock_locations(location_id,rank,active,pickup_enabled)
VALUES (0,0,true,false) ON CONFLICT (location_id) DO NOTHING;

-- name: DefaultProductLocation :one
SELECT location_id FROM commerce.stock_locations WHERE location_id>0
ORDER BY active DESC, fulfills_online DESC, rank, location_id LIMIT 1;

-- name: TouchNativeStockOwner :exec
INSERT INTO commerce.stock_owners(owner_id)
VALUES($1) ON CONFLICT (owner_id) DO UPDATE SET version=gen_random_uuid();

-- name: ReadNativeStockTotal :one
SELECT coalesce(sum(quantity),0)::bigint FROM commerce.stock_balances
WHERE owner_id=$1;

-- name: AdjustProductBalance :one
INSERT INTO commerce.stock_balances AS b(owner_id,location_id,quantity)
VALUES (@owner_id::bigint,@location_id::bigint,@delta::bigint)
ON CONFLICT (owner_id,location_id) DO UPDATE SET quantity=b.quantity + excluded.quantity
RETURNING quantity;

-- name: RecordProductAdjustment :exec
INSERT INTO commerce.stock_movements(owner_id,location_id,before_balance,after_balance,owner_total,delta,reason,reference_kind)
VALUES(sqlc.arg(owner_id)::bigint,@location_id::bigint,sqlc.arg(before_qty)::int,sqlc.arg(after_qty)::int,sqlc.arg(total)::int,sqlc.arg(delta)::int,'adjustment','admin');

-- name: SetNativeProductStockStatus :exec
UPDATE commerce.products SET stock_status=sqlc.arg(status)::text,version=version+1,updated_at=now() WHERE id=$1;

-- name: SetNativeVariantStockStatus :exec
UPDATE commerce.product_variants SET stock_status=sqlc.arg(status)::text,version=version+1,updated_at=now() WHERE id=$1;

-- name: NativeInventoryLocked :one
SELECT EXISTS (SELECT FROM commerce.store_settings WHERE inventory_locked) AS locked;

-- name: ListNativeInventory :one
WITH owners AS (
    SELECT p.id, p.id AS product_id, 0::bigint AS variation_id, p.title AS name, '' AS variant, p.sku,
        commerce.product_cover_url(p.id) AS image_url, CASE p.product_kind WHEN 'variable' THEN 'shared' ELSE 'simple' END AS kind,
        coalesce(p.manage_stock,false) AS manage_stock, coalesce(p.stock_status,'instock') AS stock_status, p.backorders, p.low_stock_threshold
    FROM commerce.products p WHERE (p.product_kind='simple' OR p.manage_stock)
    UNION ALL
    SELECT v.id,p.id,v.id,p.title,v.title,v.sku,coalesce(commerce.media_image(v.image_id)->>'src',commerce.product_cover_url(p.id)),'variation',
        coalesce(v.manage_stock,false),coalesce(v.stock_status,'instock'),v.backorders,p.low_stock_threshold
    FROM commerce.product_variants v JOIN commerce.products p ON p.id=v.product_id
    WHERE (v.manage_stock OR NOT coalesce(p.manage_stock,false))
), quantities AS (
    SELECT b.owner_id,sum(CASE WHEN @location_id::bigint=-1 OR b.location_id = @location_id THEN b.quantity ELSE 0 END)::bigint AS quantity FROM commerce.stock_balances b

    GROUP BY b.owner_id
), items AS (
    SELECT o.id,o.product_id,o.variation_id,o.name,o.variant,o.sku,o.image_url,o.kind,o.manage_stock,
        CASE WHEN NOT o.manage_stock OR q.quantity IS NULL THEN o.stock_status
             WHEN q.quantity>0 THEN 'instock'
             WHEN o.backorders IN ('yes','notify') THEN 'onbackorder'
             ELSE 'outofstock' END AS stock_status,
        CASE WHEN o.manage_stock THEN q.quantity END AS quantity,
        coalesce(o.low_stock_threshold,(SELECT s.low_stock_threshold FROM commerce.store_settings s),2) AS low_stock_threshold
    FROM owners o LEFT JOIN quantities q ON q.owner_id=o.id
    WHERE strpos(lower(concat_ws(' ',o.name,o.variant,o.sku)),lower(@search::text))>0
       OR (o.kind='shared' AND EXISTS (SELECT FROM commerce.product_variants child
           WHERE child.product_id=o.product_id AND NOT coalesce(child.manage_stock,false)
             AND strpos(lower(concat_ws(' ',child.sku,child.title)),lower(@search::text))>0))
), filtered AS (
    SELECT * FROM items WHERE CASE @view::text
        WHEN 'tracked' THEN manage_stock WHEN 'untracked' THEN NOT manage_stock
        WHEN 'low' THEN quantity>0 AND quantity<=low_stock_threshold WHEN 'outofstock' THEN stock_status='outofstock'
        ELSE true END
), page AS (
    SELECT f.*, row_number() OVER (ORDER BY
        CASE WHEN @sort::text='quantity_asc' THEN quantity END ASC NULLS LAST,
        CASE WHEN @sort='quantity_desc' THEN quantity END DESC NULLS LAST,
        CASE WHEN @sort='sku_asc' THEN lower(sku) END,
        CASE WHEN @sort='title_desc' THEN lower(name) END DESC,
        CASE WHEN @sort='title_asc' THEN lower(name) END ASC,id) AS pos
    FROM filtered f ORDER BY pos LIMIT @page_size::int OFFSET @page_offset::bigint
)
SELECT (SELECT count(*) FROM filtered) AS total,coalesce(jsonb_agg(to_jsonb(page)-'pos' ORDER BY pos),'[]'::jsonb)::jsonb AS items FROM page;

-- name: ValidSwatchImages :one
SELECT NOT EXISTS (
 SELECT FROM unnest(@ids::bigint[]) AS image(id)
 WHERE NOT EXISTS (SELECT FROM commerce.media_files m WHERE m.id=image.id AND m.mime_type LIKE 'image/%')
)::boolean AS valid;

-- name: LockMediaImage :one
SELECT id FROM commerce.media_files WHERE id = @image_id AND mime_type LIKE 'image/%' FOR KEY SHARE;

-- name: ReadNativeVariations :one
SELECT coalesce((SELECT jsonb_agg(jsonb_build_object(
    'id',v.id,'status',v.status,'sku',v.sku,'regular_price',trim_scale(v.regular_price)::text,
    'sale_price',trim_scale(v.sale_price)::text,'price',trim_scale(coalesce(v.sale_price,v.regular_price))::text,
    'manage_stock',coalesce(v.manage_stock,false),'stock_managed_by_parent',NOT coalesce(v.manage_stock,false) AND coalesce(p.manage_stock,false),
    'stock_status',coalesce(v.stock_status,'instock'),'backorders',coalesce(v.backorders,'no'),'virtual',coalesce(v.virtual,false),
    'weight',trim_scale(v.weight)::text,'dimensions',jsonb_build_object('length',trim_scale(v.length)::text,'width',trim_scale(v.width)::text,'height',trim_scale(v.height)::text),
    'selected_options',(SELECT coalesce(jsonb_agg(jsonb_build_object(
        'option_id',o.id,'name',o.name,'value_id',x.id,'value',x.name) ORDER BY o.position,o.id),'[]')
        FROM commerce.variant_option_values sel JOIN commerce.product_options o ON o.id=sel.option_id
        JOIN commerce.product_option_values x ON x.id=sel.option_value_id WHERE sel.variant_id=v.id),
    'image',commerce.media_image(v.image_id),'date_modified',v.updated_at,
    'stock_quantity',CASE WHEN v.manage_stock THEN (SELECT sum(b.quantity) FROM commerce.stock_balances b
        WHERE b.owner_id=v.id) END,
    'unit_measurement',v.metadata->'unit_measurement','delivery_periods',v.metadata->'delivery_periods'
) ORDER BY v.position NULLS LAST,v.id)
FROM commerce.product_variants v WHERE v.product_id=p.id
  AND (coalesce(cardinality(@variant_ids::bigint[]),0)=0 OR v.id = ANY(@variant_ids::bigint[]))), '[]'::jsonb)::jsonb AS items, jsonb_build_object('unit_measurement',p.metadata->'unit_measurement','delivery_periods',p.metadata->'delivery_periods')::jsonb AS parent_defaults
FROM commerce.products p WHERE p.id = @product_id;

-- name: LockNativeCatalogProduct :one
SELECT product_kind,version FROM commerce.products WHERE id = @product_id FOR UPDATE;

-- name: InsertNativeVariant :one
WITH choices AS (
    SELECT unnest(@value_ids::bigint[]) AS value_id
), options AS (
    SELECT o.id,o.name,o.position,x.name AS value,x.id AS value_id FROM commerce.product_options o
    JOIN commerce.product_option_values x ON x.option_id=o.id JOIN choices c ON c.value_id=x.id
    WHERE o.product_id = @product_id
), selected AS (
    SELECT jsonb_agg(jsonb_build_object('name',name,'value',value) ORDER BY position NULLS LAST,id) AS attrs,
        string_agg(value,' / ' ORDER BY position NULLS LAST,id) AS title
    FROM options HAVING count(*)>0 AND count(*)=count(DISTINCT id) AND count(*)=(SELECT count(*) FROM choices)
        AND count(*)=(SELECT count(*) FROM commerce.product_options o WHERE o.product_id = @product_id) AND count(*)<=3
), inserted AS (
INSERT INTO commerce.product_variants(product_id,title,sku,regular_price,sale_price,manage_stock)
SELECT @product_id,s.title,@sku::text,nullif(@regular_price::text,'')::numeric,nullif(@sale_price::text,'')::numeric,false
FROM selected s WHERE (SELECT count(*) FROM commerce.product_variants v WHERE v.product_id = @product_id)<2048 AND NOT EXISTS (SELECT FROM commerce.product_variants v WHERE ((v.product_id = @product_id AND commerce.variant_selected_options(v.id)=s.attrs)
      OR (@sku::text<>'' AND lower(v.sku)=lower(@sku))))
AND NOT EXISTS (SELECT FROM commerce.products p WHERE @sku::text<>'' AND lower(p.sku)=lower(@sku))
RETURNING id
), links AS (
 INSERT INTO commerce.variant_option_values SELECT i.id,o.id,o.value_id FROM inserted i CROSS JOIN options o
)
SELECT id FROM inserted;

-- name: AdvanceNativeProductVersion :execrows
UPDATE commerce.products SET version=version+1,updated_at=now() WHERE id = @product_id AND version = @expected_version;

-- name: ApplyNativeVariantChanges :one
WITH patches AS (
    SELECT data, (data->>'id')::bigint AS id, ord,
        row_number() OVER (PARTITION BY lower(data->>'sku') ORDER BY ord) AS sku_order
    FROM jsonb_array_elements(@updates::jsonb) WITH ORDINALITY AS x(data,ord)
), eligible AS (
    SELECT v.id,v.version,x.data FROM commerce.product_variants v JOIN patches x ON x.id=v.id
    WHERE v.product_id = @product_id
      AND (coalesce(x.data->>'sku','')='' OR (x.sku_order=1 AND NOT EXISTS (
          SELECT FROM commerce.products p WHERE lower(p.sku)=lower(x.data->>'sku')
          UNION ALL SELECT FROM commerce.product_variants other WHERE other.id<>v.id AND lower(other.sku)=lower(x.data->>'sku')
)))
      AND (coalesce((x.data->>'image_id')::bigint,0)=0 OR EXISTS (
          SELECT FROM commerce.product_media pm WHERE pm.product_id=v.product_id AND pm.media_id=(x.data->>'image_id')::bigint))
), saved AS (
    UPDATE commerce.product_variants v SET
        sku=coalesce(data->>'sku',v.sku),status=coalesce(data->>'status',v.status),
        regular_price=CASE WHEN data ? 'regular_price' THEN nullif(data->>'regular_price','')::numeric ELSE v.regular_price END,
        sale_price=CASE WHEN data ? 'sale_price' THEN nullif(data->>'sale_price','')::numeric ELSE v.sale_price END,
        manage_stock=coalesce((data->>'manage_stock')::boolean,v.manage_stock),
        stock_status=coalesce(data->>'stock_status',v.stock_status),virtual=coalesce((data->>'virtual')::boolean,v.virtual),
        backorders=coalesce(data->>'backorders',v.backorders),
        weight=CASE WHEN data ? 'weight' THEN nullif(data->>'weight','')::numeric ELSE v.weight END,
        length=CASE WHEN data ? 'dimensions' THEN nullif(data#>>'{dimensions,length}','')::numeric ELSE v.length END,
        width=CASE WHEN data ? 'dimensions' THEN nullif(data#>>'{dimensions,width}','')::numeric ELSE v.width END,
        height=CASE WHEN data ? 'dimensions' THEN nullif(data#>>'{dimensions,height}','')::numeric ELSE v.height END,
        image_id=CASE WHEN data ? 'image_id' THEN nullif((data->>'image_id')::bigint,0) ELSE v.image_id END,
        metadata=CASE WHEN data ? 'unit_measurement' THEN v.metadata - 'unit_measurement' ELSE v.metadata END
            || CASE WHEN data->'unit_measurement'<>'{}'::jsonb THEN jsonb_build_object('unit_measurement',data->'unit_measurement') ELSE '{}' END
            || CASE WHEN data ? 'delivery_periods' THEN jsonb_build_object('delivery_periods',data->'delivery_periods') ELSE '{}' END,
        version=v.version+1,updated_at=now()
    FROM eligible e WHERE v.product_id = @product_id AND v.id=e.id AND v.version=e.version
    RETURNING v.id
), removed AS (
    DELETE FROM commerce.product_variants v WHERE v.product_id = @product_id AND v.id = ANY(@delete_ids::bigint[])
      AND NOT EXISTS (SELECT FROM commerce.stock_holds h WHERE h.owner_id=v.id AND (h.expires_at IS NULL OR h.expires_at>now()))
    RETURNING v.id
), balances AS (
    DELETE FROM commerce.stock_owners o WHERE o.owner_id IN (SELECT id FROM removed)
)
SELECT coalesce((SELECT array_agg(id) FROM saved),'{}'::bigint[])::bigint[] AS saved_ids,
    coalesce((SELECT array_agg(id) FROM removed),'{}'::bigint[])::bigint[] AS deleted_ids;

-- name: ReadAdminProducts :one
WITH candidates AS (
    SELECT p.*, CASE WHEN p.status='active' THEN CASE WHEN coalesce(p.online_store,true) THEN 'publish' ELSE 'private' END
                     ELSE coalesce(p.metadata->>'admin_status','draft') END AS admin_status
    FROM commerce.products p WHERE (@id::bigint=0 OR p.id = @id)
      AND (@lifecycle::text='' OR p.status = @lifecycle)
      AND (@vendor::text='' OR p.vendor = @vendor)
      AND (@product_type::text='' OR p.product_type = @product_type)
      AND (NOT @limit_ids::boolean OR p.id=ANY(@include_ids::bigint[]))
      AND NOT (p.id=ANY(coalesce(@exclude_ids::bigint[],'{}'::bigint[])))
      AND strpos(lower(concat_ws(' ',p.title,p.sku)),lower(@search::text))>0
      AND (@brand_id::bigint=0 OR EXISTS (SELECT FROM commerce.product_brand_links l WHERE l.product_id=p.id AND l.brand_id = @brand_id))
      AND (@tag_id::bigint=0 OR EXISTS (SELECT FROM commerce.product_tag_links l WHERE l.product_id=p.id AND l.tag_id = @tag_id))
      AND (@collection_id::bigint=0 OR EXISTS (SELECT FROM commerce.collection_products l WHERE l.product_id=p.id AND l.collection_id = @collection_id))
), owners AS (
    -- Only list summaries use derived availability. Never write aggregates back via the product editor.
    -- Sibling variants drawing on the parent share one balance.
    SELECT DISTINCT p.id AS product_id,
        CASE WHEN v.manage_stock THEN v.id WHEN p.manage_stock THEN p.id END AS owner_id,
        CASE WHEN v.manage_stock OR p.manage_stock THEN NULL ELSE coalesce(v.stock_status,p.stock_status,'instock') END AS untracked,
        CASE WHEN v.manage_stock THEN v.backorders WHEN p.manage_stock THEN p.backorders END AS policy
    FROM candidates p JOIN commerce.product_variants v ON v.product_id=p.id AND v.status='publish'
    WHERE @list_summary::boolean AND p.product_kind='variable'
    UNION ALL
    SELECT p.id,p.id,NULL,p.backorders FROM candidates p
    WHERE @list_summary AND p.product_kind='simple' AND p.manage_stock
), available AS (
    SELECT o.*, CASE WHEN o.owner_id IS NOT NULL THEN greatest(0,
        coalesce((SELECT sum(greatest(0,b.quantity-coalesce((SELECT sum(h.quantity)
                      FROM commerce.stock_holds h WHERE h.owner_id=b.owner_id AND h.location_id=b.location_id
                        AND (h.expires_at IS NULL OR h.expires_at>now())),0)))
                  FROM commerce.stock_balances b JOIN commerce.stock_locations l USING(location_id)
                  WHERE b.owner_id=o.owner_id AND l.location_id>0 AND l.active AND l.fulfills_online),0)
        - coalesce((SELECT sum(h.quantity) FROM commerce.stock_holds h WHERE h.owner_id=o.owner_id AND coalesce(h.location_id,0)=0
                    AND (h.expires_at IS NULL OR h.expires_at>now())),0)) END AS qty
    FROM owners o
), summaries AS (
    SELECT product_id, CASE WHEN bool_or(qty>0 OR untracked='instock') THEN 'instock'
        WHEN bool_or(policy IN ('yes','notify') OR untracked='onbackorder') THEN 'onbackorder' ELSE 'outofstock' END AS availability,
        CASE WHEN bool_and(qty IS NOT NULL OR untracked='outofstock') THEN coalesce(sum(qty),0) END AS units_available
    FROM available GROUP BY product_id
), eligible AS (
    SELECT p.*,CASE WHEN @list_summary AND (p.product_kind='variable' OR p.manage_stock) THEN coalesce(v.availability,'outofstock')
        ELSE coalesce(p.stock_status,'instock') END AS availability, v.units_available
    FROM candidates p LEFT JOIN summaries v ON p.id=v.product_id
), filtered AS (
    SELECT * FROM eligible WHERE (@admin_status::text IN ('','any') OR admin_status = @admin_status)
      AND (@stock_status::text='' OR availability = @stock_status)
), page AS (
    SELECT p.*,row_number() OVER (ORDER BY CASE WHEN @sort::text='title_asc' THEN lower(title) END,
        CASE WHEN @sort='title_desc' THEN lower(title) END DESC,CASE WHEN @sort='oldest' THEN created_at END,
        CASE WHEN @sort NOT IN ('oldest','title_asc','title_desc') THEN created_at END DESC,id) AS pos
    FROM filtered p ORDER BY pos LIMIT @page_size::int OFFSET @page_offset::bigint
), sold AS (
    -- Units sold as the sales report counts them: eligible orders, less what was refunded.
    -- Only products read by ID carry them; a list row has no such field.
    SELECT l.product_id,sum(coalesce(l.quantity,0)-coalesce(l.refunded_qty,0)) AS units
    FROM commerce.order_lines l JOIN commerce.orders o ON o.id=l.order_id
    WHERE (@id<>0 OR @limit_ids) AND l.product_id IN (SELECT id FROM page)
      AND o.order_state IN ('processing','completed','refunded')
    GROUP BY l.product_id
), items AS (
    SELECT p.pos, to_jsonb(p) || jsonb_build_object(
        'name',title,'type',product_kind,'status',admin_status,'editable',true,'permalink','/products/'||slug,
        'publication',jsonb_build_object('status',status,'online_store',coalesce(online_store,true)),
        'category',metadata->>'category','catalog_visibility',coalesce(metadata->>'catalog_visibility','visible'),
        'regular_price',trim_scale(regular_price)::text,'sale_price',trim_scale(sale_price)::text,
        'price',trim_scale(CASE WHEN product_kind='variable' THEN (SELECT min(least(v.sale_price,v.regular_price)) FROM commerce.product_variants v WHERE v.product_id=p.id AND v.status='publish') ELSE coalesce(sale_price,regular_price) END)::text,
        'stock_quantity',CASE WHEN @list_summary THEN units_available WHEN manage_stock THEN (SELECT sum(b.quantity) FROM commerce.stock_balances b WHERE b.owner_id=p.id) END,
        'stock_status',availability,'backorders',coalesce(backorders,'no'),'tax_status',coalesce(tax_status,'taxable'),
        'weight',trim_scale(weight)::text,'dimensions',jsonb_build_object('length',trim_scale(length)::text,'width',trim_scale(width)::text,'height',trim_scale(height)::text),
        'images',gallery.images,'image',gallery.images->0,
        'options',coalesce((SELECT jsonb_agg(jsonb_build_object('id',o.id,'name',o.name,'position',o.position,
            'values',coalesce((SELECT jsonb_agg(jsonb_build_object('id',x.id,'name',x.name,'metaobject_id',x.metaobject_id::text,'has_variants',
                EXISTS(SELECT FROM commerce.variant_option_values sel WHERE sel.option_value_id=x.id))
                ORDER BY x.position,x.id) FROM commerce.product_option_values x WHERE x.option_id=o.id),'[]'))
            ORDER BY o.position,o.id) FROM commerce.product_options o WHERE o.product_id=p.id),'[]'),
        'total_sales',coalesce((SELECT s.units FROM sold s WHERE s.product_id=p.id),0),
        'date_created',created_at,'date_modified',updated_at,
        'variation_ids',coalesce((SELECT jsonb_agg(v.id ORDER BY v.position,v.id) FROM commerce.product_variants v WHERE v.product_id=p.id),'[]'::jsonb),
        'variations_count',(SELECT count(*) FROM commerce.product_variants v WHERE v.product_id=p.id),
        'unit_measurement',metadata->'unit_measurement','delivery_periods',metadata->'delivery_periods','customization_fields',metadata->'customization_fields',
        'brands',coalesce((SELECT jsonb_agg(jsonb_build_object('id',t.id,'name',t.name) ORDER BY t.name,t.id) FROM commerce.product_brand_links l JOIN commerce.product_brands t ON t.id=l.brand_id WHERE l.product_id=p.id),'[]'::jsonb),
        'tags',coalesce((SELECT jsonb_agg(jsonb_build_object('id',t.id,'name',t.name) ORDER BY t.name,t.id) FROM commerce.product_tag_links l JOIN commerce.product_tags t ON t.id=l.tag_id WHERE l.product_id=p.id),'[]'::jsonb)
) AS item FROM page p CROSS JOIN LATERAL (SELECT commerce.product_images(p.id) AS images OFFSET 0) gallery
)
SELECT (SELECT count(*) FROM filtered) AS total,coalesce(jsonb_agg(item ORDER BY pos),'[]'::jsonb)::jsonb AS items FROM items;

-- name: ProductSlugsFrom :many
-- The handles a generated one would collide with: base and base-<anything>. A generated base carries only
-- letters, digits and dashes, so LIKE needs no escaping.
SELECT slug FROM commerce.products WHERE slug = @base::text OR slug LIKE @base::text || '-%';

-- name: CreateNativeProduct :one
INSERT INTO commerce.products(title,slug,product_kind,status) VALUES(@title,@slug,@kind,'draft') RETURNING id;

-- name: WriteNativeProduct :execrows
WITH proposed AS (
    SELECT (jsonb_populate_record(p,@fields::jsonb)).*, p.metadata AS old_metadata
    FROM commerce.products p WHERE p.id = @product_id
)
UPDATE commerce.products p SET
    title=f.title, slug=f.slug, status=f.status, online_store=f.online_store, product_kind=f.product_kind,
    description=f.description,short_description=f.short_description,sku=f.sku,regular_price=f.regular_price,sale_price=f.sale_price,
    manage_stock=f.manage_stock,stock_status=f.stock_status,backorders=f.backorders,virtual=f.virtual,featured=f.featured,
    weight=f.weight,length=f.length,width=f.width,height=f.height,tax_status=f.tax_status,
    vendor=f.vendor,product_type=f.product_type,seo_title=f.seo_title,seo_description=f.seo_description,template_suffix=f.template_suffix,
    metadata=coalesce(f.old_metadata,'{}'::jsonb) || @extra::jsonb,
    published_at=CASE WHEN f.status='active' AND f.online_store THEN coalesce(p.published_at,now()) ELSE p.published_at END,
    version=p.version + @increment::bigint,updated_at=now()
FROM proposed f WHERE p.id=f.id AND p.version = @expected_version;

-- name: ReplaceProductMedia :one
-- Retain existing links on reorder so the variant foreign key stays intact.
-- A count mismatch rolls the entire product write back (unknown or duplicate ID).
WITH selected AS MATERIALIZED (
    SELECT f.id,chosen.pos::int AS pos FROM unnest(@ids::bigint[]) WITH ORDINALITY AS chosen(id,pos)
    JOIN commerce.media_files f ON f.id=chosen.id WHERE f.mime_type LIKE 'image/%' FOR KEY SHARE OF f
), gallery AS (
    SELECT id,min(pos) AS pos FROM selected GROUP BY id
), removed AS (
    DELETE FROM commerce.product_media m WHERE m.product_id = @product_id
    AND NOT EXISTS (SELECT FROM gallery g WHERE g.id=m.media_id)
), linked AS (
    INSERT INTO commerce.product_media(product_id,media_id,position)
    SELECT @product_id,g.id,g.pos FROM gallery g
    ON CONFLICT(product_id,media_id) DO UPDATE SET position=excluded.position
    WHERE product_media.position<>excluded.position
)
SELECT count(*) FROM gallery;

-- name: CountSelectedBrands :one
SELECT count(*) FROM commerce.product_brands WHERE id=ANY(@ids::bigint[]);

-- name: DeleteUnselectedProductBrands :exec
DELETE FROM commerce.product_brand_links WHERE product_id = @product_id AND NOT(brand_id=ANY(@keep::bigint[]));

-- name: SelectProductBrands :exec
INSERT INTO commerce.product_brand_links(product_id,brand_id)
SELECT @product_id,id FROM unnest(@ids::bigint[]) AS t(id) ON CONFLICT DO NOTHING;

-- name: SelectProductTags :exec
WITH names AS (
    SELECT DISTINCT ON (lower(trim(name))) trim(name) AS name FROM unnest(@names::text[]) AS t(name) WHERE trim(name)<>''
), missing AS (
    SELECT n.name,coalesce(nullif(trim(both '-' FROM regexp_replace(lower(n.name),'[^[:alnum:]]+','-','g')),''),'tag') AS base
    FROM names n WHERE NOT EXISTS (SELECT FROM commerce.product_tags t WHERE lower(t.name)=lower(n.name))
), created AS (
    -- A previous rename can leave the handle taken. Distinct names in this
    -- request can also normalize to the same handle.
    INSERT INTO commerce.product_tags(name,slug)
    SELECT m.name,CASE WHEN row_number() OVER (PARTITION BY m.base ORDER BY m.name)>1
            OR EXISTS (SELECT FROM commerce.product_tags t WHERE t.slug=m.base)
        THEN left(m.base,163)||'-'||gen_random_uuid()::text ELSE m.base END
    FROM missing m RETURNING id
), chosen AS (
    SELECT t.id FROM commerce.product_tags t JOIN names n ON lower(n.name)=lower(t.name)
    UNION ALL SELECT id FROM created
), removed AS (
    DELETE FROM commerce.product_tag_links l WHERE l.product_id = @product_id AND l.tag_id NOT IN(SELECT id FROM chosen)
)
INSERT INTO commerce.product_tag_links(product_id,tag_id) SELECT @product_id,id FROM chosen ON CONFLICT DO NOTHING;

-- name: StageProductOptions :exec
-- Free case-insensitive unique names before a swap. The caller has validated
-- ownership and rejected removal of any selected value under the product lock.
WITH removed AS (
    DELETE FROM commerce.product_options o WHERE o.product_id = @product_id AND NOT (o.id=ANY(@keep::bigint[]))
), retained AS (
    UPDATE commerce.product_options o SET name=gen_random_uuid()::text
    WHERE o.product_id = @product_id AND o.id=ANY(@keep::bigint[]) RETURNING o.id
), dropped AS (
    DELETE FROM commerce.product_option_values x WHERE x.option_id IN (SELECT id FROM retained)
    AND NOT (x.id=ANY(@keep_values::bigint[]))
)
UPDATE commerce.product_option_values x SET name=gen_random_uuid()::text
WHERE x.option_id IN (SELECT id FROM retained) AND x.id=ANY(@keep_values::bigint[]);

-- name: SaveProductOptions :many
-- Save all positions before resolving the value lists. Return only newly
-- allocated IDs, which need a default selection on every existing variant.
WITH axes AS (
    SELECT (a->>'id')::bigint AS id,a->>'name' AS label,(a->>'position')::integer AS ordinal
    FROM jsonb_array_elements(@options::jsonb) a
), changed AS (
    UPDATE commerce.product_options o SET name=a.label,position=a.ordinal
    FROM axes a WHERE o.product_id = @product_id AND o.id=a.id
)
INSERT INTO commerce.product_options(product_id,name,position)
SELECT @product_id,label,ordinal FROM axes WHERE id IS NULL RETURNING id;

-- name: LockOptionMetaobjects :many
SELECT id FROM commerce.metaobject_entries
WHERE id = ANY(@ids::bigint[]) AND status='active' AND deleted_at IS NULL
ORDER BY id FOR SHARE;

-- name: SaveProductOptionValues :exec
-- Positions are unique within this validated replacement.
WITH items AS (
    SELECT o.id AS option_id,(v->>'id')::bigint AS value_id,v->>'name' AS label,pos::integer AS ordinal,
        v->>'metaobject_id' AS link
    FROM jsonb_array_elements(@options::jsonb) a
    JOIN commerce.product_options o ON o.product_id = @product_id AND o.position=(a->>'position')::integer
    CROSS JOIN LATERAL jsonb_array_elements(a->'values') WITH ORDINALITY AS j(v,pos)
), changed AS (
    UPDATE commerce.product_option_values x SET name=i.label,position=i.ordinal,
        metaobject_id=CASE WHEN i.link IS NULL THEN x.metaobject_id ELSE nullif(i.link,'')::bigint END FROM items i
    WHERE x.option_id=i.option_id AND x.id=i.value_id
)
INSERT INTO commerce.product_option_values(option_id,name,position,metaobject_id)
SELECT option_id,label,ordinal,nullif(link,'')::bigint FROM items WHERE value_id IS NULL;

-- name: SelectNewOptionDefaults :exec
-- Extend all existing combinations under the product lock. Only new axes
-- receive defaults, so reordering or renaming retained values never reselects them.
WITH defaults AS (
    SELECT DISTINCT ON (o.id) o.id AS option_id, x.id AS value_id
    FROM commerce.product_options o JOIN commerce.product_option_values x ON x.option_id=o.id
    WHERE o.product_id = @product_id AND o.id=ANY(@option_ids::bigint[])
    ORDER BY o.id,x.position,x.id
)
INSERT INTO commerce.variant_option_values(variant_id,option_id,option_value_id)
SELECT v.id,d.option_id,d.value_id
FROM commerce.product_variants v CROSS JOIN defaults d WHERE v.product_id = @product_id;

-- name: RefreshVariantTitles :exec
UPDATE commerce.product_variants v SET title=t.label
FROM (SELECT s.variant_id,string_agg(x.name,' / ' ORDER BY o.position,o.id) AS label
    FROM commerce.product_options o JOIN commerce.variant_option_values s ON s.option_id=o.id
    JOIN commerce.product_option_values x ON x.id=s.option_value_id
    WHERE o.product_id = @product_id GROUP BY s.variant_id) t
WHERE v.id=t.variant_id AND v.product_id = @product_id AND v.title IS DISTINCT FROM t.label;

-- name: SetVariantSelections :execrows
WITH choices AS (
    SELECT unnest(@variant_ids::bigint[]) AS variant_id,unnest(@value_ids::bigint[]) AS value_id
)
UPDATE commerce.variant_option_values s SET option_value_id=x.id
FROM choices c JOIN commerce.product_option_values x ON x.id=c.value_id
JOIN commerce.product_options o ON o.id=x.option_id
WHERE o.product_id = @product_id AND s.variant_id=c.variant_id AND s.option_id=x.option_id;

-- name: DeleteNativeProduct :one
WITH family AS MATERIALIZED (
    SELECT p.id FROM commerce.products p WHERE p.id = @product_id
    UNION ALL SELECT v.id FROM commerce.product_variants v WHERE v.product_id = @product_id
), allowed AS (
    SELECT NOT EXISTS(SELECT FROM commerce.stock_holds h WHERE h.owner_id IN(SELECT id FROM family)
        AND (h.expires_at IS NULL OR h.expires_at>now())) AS ok
), owners AS (
    DELETE FROM commerce.stock_owners o WHERE o.owner_id IN (SELECT id FROM family) AND (SELECT ok FROM allowed)
), deleted AS (
    DELETE FROM commerce.products p WHERE p.id = @product_id AND p.version = @expected_version AND (SELECT ok FROM allowed) RETURNING p.id
)
SELECT ARRAY(SELECT f.id FROM family f WHERE f.id <> d.id)::bigint[] AS variants FROM deleted d;

-- name: CreateProductVariants :many
WITH items AS (
    SELECT data,pos::int FROM jsonb_array_elements(@rows::jsonb) WITH ORDINALITY AS x(data,pos)
), candidates AS (
    SELECT i.*,attrs.selected,attrs.title FROM items i
    CROSS JOIN LATERAL (
        SELECT jsonb_agg(x.id ORDER BY o.position,o.id) AS selected,
               string_agg(x.name,' / ' ORDER BY o.position,o.id) AS title
        FROM jsonb_array_elements(i.data->'selected_options') v
        JOIN commerce.product_option_values x ON x.id=(v->>'value_id')::bigint
        JOIN commerce.product_options o ON o.id=x.option_id AND o.product_id = @product_id
        HAVING count(*)>0 AND count(*)=count(DISTINCT o.id) AND count(*)=jsonb_array_length(i.data->'selected_options')
           AND count(*)=(SELECT count(*) FROM commerce.product_options opt WHERE opt.product_id = @product_id) AND count(*)<=3
) attrs
    WHERE coalesce((data->>'image_id')::bigint,0)=0 OR EXISTS(
        SELECT FROM commerce.product_media pm WHERE pm.product_id = @product_id AND pm.media_id=(i.data->>'image_id')::bigint)
), inserted AS (
    INSERT INTO commerce.product_variants(product_id,title,position,sku,regular_price,sale_price,manage_stock,stock_status,image_id)
    SELECT @product_id,title,pos,data->>'sku',nullif(data->>'regular_price','')::numeric,nullif(data->>'sale_price','')::numeric,
           data ? 'stock_quantity', CASE WHEN (data->>'stock_quantity')::int<=0 THEN 'outofstock' ELSE 'instock' END,
           nullif((data->>'image_id')::bigint,0)
    FROM candidates c WHERE (SELECT count(*) FROM commerce.product_variants v WHERE v.product_id = @product_id)+(SELECT count(*) FROM candidates)<=2048 AND NOT EXISTS (SELECT FROM candidates other WHERE c.selected=other.selected AND other.pos<c.pos) RETURNING id,position
), links AS (
    INSERT INTO commerce.variant_option_values
    SELECT i.id,x.option_id,x.id FROM inserted i JOIN candidates c ON c.pos=i.position
    CROSS JOIN LATERAL jsonb_array_elements_text(c.selected) a
    JOIN commerce.product_option_values x ON x.id=a::bigint
), opened AS (
    SELECT i.id,(c.data->>'stock_quantity')::int AS quantity FROM inserted i JOIN candidates c ON c.pos=i.position WHERE c.data ? 'stock_quantity'
), owners AS (
    INSERT INTO commerce.stock_owners(owner_id) SELECT id FROM opened RETURNING owner_id
), balances AS (
    INSERT INTO commerce.stock_balances(owner_id,location_id,quantity)
    SELECT o.id,CASE WHEN o.quantity<0 THEN 0 ELSE @location_id::bigint END,o.quantity FROM opened o JOIN owners s ON s.owner_id=o.id
), movements AS (
    INSERT INTO commerce.stock_movements(owner_id,location_id,before_balance,after_balance,owner_total,delta,reason,reference_kind)
    SELECT id,CASE WHEN quantity<0 THEN 0 ELSE @location_id::bigint END,0,quantity,quantity,quantity,'opening','admin' FROM opened
)
SELECT i.id, (o.id IS NOT NULL)::boolean AS stocked FROM inserted i LEFT JOIN opened o ON o.id=i.id;

-- name: LockNativeCatalogWrites :exec
SELECT pg_advisory_xact_lock(hashtextextended('catalog:'||(SELECT store_id FROM public.store_identity)::uuid::text,0));

-- name: HasCatalogSKUConflict :one
SELECT EXISTS (
    SELECT FROM commerce.products p WHERE p.id <> @except_id::bigint AND lower(p.sku)=ANY(@skus::text[])
    UNION ALL SELECT FROM commerce.product_variants v WHERE lower(v.sku)=ANY(@skus::text[])
) AS conflict;

-- name: ListProductCollectionMemberships :many
SELECT c.id,coalesce(c.title,'')::text AS title,c.version,c.mode FROM commerce.collection_products l
JOIN commerce.collections c ON c.id=l.collection_id
WHERE l.product_id = @product_id ORDER BY lower(c.title),c.id;

-- name: LockProductCollectionMemberships :one
SELECT c.title,c.mode,c.version,c.sources,
    ARRAY(SELECT l.product_id FROM commerce.collection_products l WHERE l.collection_id=c.id ORDER BY l.position,l.product_id)::bigint[] AS members
FROM commerce.collections c WHERE c.id = @collection_id FOR UPDATE;

-- name: SaveManualCollectionSources :execrows
UPDATE commerce.collections SET sources = @sources::jsonb,version=version+1,updated_at=now()
WHERE id = @collection_id AND version = @version;

-- name: ReadTagSuggestions :many
SELECT t.id,coalesce(t.name,'')::text AS name,count(l.product_id) AS count FROM commerce.product_tags t LEFT JOIN commerce.product_tag_links l
ON l.tag_id=t.id  GROUP BY t.id,t.name ORDER BY count(l.product_id) DESC,lower(t.name),t.id LIMIT 100;

-- name: ReadStockStateQuantities :one
SELECT coalesce(sum(b.quantity),0)::bigint AS total, count(*) AS balances,
 (SELECT coalesce(sum(h.quantity),0)::bigint FROM commerce.stock_holds h WHERE h.owner_id = @owner_id::bigint AND (h.expires_at IS NULL OR h.expires_at>now())) AS reserved
FROM commerce.stock_balances b WHERE b.owner_id = @owner_id;

-- name: ChangeProductStockMode :execrows
UPDATE commerce.products SET manage_stock = @managed::bool,stock_status = @status::text,version=version+1,updated_at=now()
WHERE id = @product_id AND version = @version;

-- name: ChangeVariantStockMode :execrows
UPDATE commerce.product_variants SET manage_stock = @managed::bool,stock_status = @status::text,version=version+1,updated_at=now()
WHERE product_id = @product_id AND id = @variant_id AND version = @version;

-- name: ReadFamilyStockStatus :one
SELECT CASE WHEN bool_or(coalesce(stock_status,'instock')='instock') THEN 'instock'
            WHEN bool_or(stock_status='onbackorder') THEN 'onbackorder' ELSE 'outofstock' END::text AS status
FROM commerce.product_variants WHERE product_id = @product_id AND status='publish';

-- name: ReadDiscoveryOptions :one
SELECT coalesce((SELECT s.checkout_settings->'discovery' FROM commerce.store_settings s),'{}')::jsonb AS config,
 ARRAY(SELECT DISTINCT ON (lower(o.name)) o.name FROM commerce.product_options o ORDER BY lower(o.name),o.id)::text[] AS options,
 coalesce((SELECT jsonb_agg(jsonb_build_object(
   'kind','metafield','key','metafield:'||d.owner_type||':'||d.namespace||'.'||d.key,'default_label',d.name,
   'type',CASE WHEN d.value_type IN ('number_integer','number_decimal') THEN 'number' ELSE 'text' END,
   'ready',d.public_read AND d.filterable,
   'status',CASE WHEN NOT d.public_read THEN 'private' WHEN d.filterable THEN 'ready' ELSE 'disabled' END
 ) ORDER BY d.position NULLS LAST,d.id) FROM commerce.native_field_definitions d
 WHERE d.external_app_id IS NULL AND d.owner_type IN ('product','variant') AND d.value_type IN ('single_line_text_field','number_integer','number_decimal','boolean')),'[]')::jsonb AS metafields,
 coalesce((SELECT m.markets FROM store_markets m),'[]')::jsonb AS markets;

-- name: WriteDiscoveryOptions :exec
INSERT INTO commerce.store_settings AS s(checkout_settings) VALUES(jsonb_build_object('discovery',@config::jsonb))
ON CONFLICT(singleton) DO UPDATE SET checkout_settings=jsonb_set(coalesce(s.checkout_settings,'{}'::jsonb),'{discovery}',@config),version=s.version+1,updated_at=now();

-- name: ReadDiscoveryReport :one
SELECT coalesce(jsonb_agg(r ORDER BY (r->>'last_seen')::bigint DESC),'[]')::jsonb AS rows
FROM commerce.store_settings s CROSS JOIN LATERAL jsonb_array_elements(s.checkout_settings#>'{discovery_observations,rows}') r
WHERE r->>'day' BETWEEN to_char(current_date-29,'YYYY-MM-DD') AND to_char(current_date,'YYYY-MM-DD');

-- name: ReadProductRecommendations :one
SELECT coalesce(metadata->'recommendations','{}'::jsonb)::jsonb AS recommendations FROM commerce.products WHERE id = @product_id;

-- name: WriteProductRecommendations :execrows
UPDATE commerce.products SET metadata=jsonb_set(coalesce(metadata,'{}'::jsonb),'{recommendations}',@recommendations::jsonb),version=version+1,updated_at=now()
WHERE id = @product_id AND version = @version;

-- name: ListProductRecommendations :one
WITH items AS (
 SELECT id,title,CASE status WHEN 'active' THEN CASE WHEN coalesce(online_store,true) THEN 'publish' ELSE 'private' END ELSE 'draft' END AS status,
 commerce.product_cover_url(id) AS image,coalesce(metadata#>>'{recommendations,related_mode}','automatic') AS related_mode,
 coalesce(jsonb_array_length(metadata#>'{recommendations,related_ids}'),0) AS related_count,
 coalesce(jsonb_array_length(metadata#>'{recommendations,complementary_ids}'),0) AS complementary_count
 FROM commerce.products WHERE strpos(lower(concat_ws(' ',title,sku)),lower(@search::text))>0
), page AS (
 SELECT * FROM items ORDER BY lower(title),id LIMIT @page_size::int OFFSET @page_offset::bigint
)
SELECT (SELECT count(*) FROM items) AS total,coalesce(jsonb_agg(to_jsonb(page) ORDER BY lower(title),id),'[]')::jsonb AS items FROM page;

-- name: RemoveDeletedProductFromCollectionSources :many
WITH revised AS (
    SELECT c.id, jsonb_agg(
        (src || jsonb_build_object('product_ids',coalesce((
            SELECT jsonb_agg(value ORDER BY pos) FROM jsonb_array_elements(nullif(src->'product_ids','null')) WITH ORDINALITY AS p(value,pos)
            WHERE value<>to_jsonb(@product_id::bigint)
),'[]'::jsonb),'excluded_product_ids',coalesce((
            SELECT jsonb_agg(value ORDER BY pos) FROM jsonb_array_elements(nullif(src->'excluded_product_ids','null')) WITH ORDINALITY AS p(value,pos)
            WHERE value<>to_jsonb(@product_id::bigint)
),'[]'::jsonb))) ORDER BY n) AS sources
    FROM commerce.collections c CROSS JOIN LATERAL jsonb_array_elements(nullif(c.sources,'null')) WITH ORDINALITY AS source(src,n)
     GROUP BY c.id
    HAVING bool_or(src->'product_ids' @> to_jsonb(@product_id::bigint) OR src->'excluded_product_ids' @> to_jsonb(@product_id::bigint))
)
UPDATE commerce.collections c SET sources=r.sources,version=c.version+1,updated_at=now() FROM revised r
WHERE c.id=r.id RETURNING c.id;

-- name: CollectionHandles :many
SELECT slug::text FROM commerce.collections WHERE slug IS NOT NULL;

-- name: CreateConvertedCollection :one
-- A converted source category is an ordinary manual collection with explicit selections.
INSERT INTO commerce.collections(title,slug,description,image_id,mode,storefront_visible,sort_order,sources,seo_title,seo_description)
VALUES (@title::text,@slug::text,@description::text,nullif(@image_id::bigint,0),'manual',true,'title_asc',@sources::jsonb,
    nullif(@seo_title::text,''),nullif(@seo_description::text,'')) RETURNING id;

-- name: ProductCollectionProjection :many
-- The collections of each product, for an interface that still shows a categories field.
SELECT l.product_id,c.id,coalesce(c.title,'')::text AS name,coalesce(c.slug,'')::text AS slug
FROM commerce.collection_products l JOIN commerce.collections c ON c.id=l.collection_id
WHERE l.product_id=ANY(@product_ids::bigint[]) ORDER BY l.product_id,c.id;

-- name: ClearProductBalances :exec
WITH balances AS MATERIALIZED (
    SELECT owner_id, location_id, quantity FROM commerce.stock_balances
    WHERE owner_id = @owner_id::bigint AND quantity <> 0 FOR UPDATE
), cleared AS (
    UPDATE commerce.stock_balances b SET quantity=0 FROM balances old
    WHERE b.owner_id=old.owner_id AND b.location_id=old.location_id
    RETURNING old.owner_id, old.location_id, old.quantity
)
INSERT INTO commerce.stock_movements(owner_id, location_id, before_balance, after_balance, owner_total, delta, reason, reference_kind)
SELECT owner_id, location_id, quantity, 0, 0, -quantity, 'adjustment','admin' FROM cleared;

-- name: StandardColorDefinition :one
SELECT id FROM commerce.metaobject_definitions WHERE type='merqa_color' FOR SHARE;

-- name: AddStandardColors :many
INSERT INTO commerce.metaobject_entries(definition_id,handle,status,values_json)
SELECT @definition_id, c.key, 'active', c.value
FROM jsonb_each(@colors::jsonb) c
ON CONFLICT (definition_id,handle) DO NOTHING
RETURNING values_json;

-- name: StandardColorEntries :many
SELECT id,handle FROM commerce.metaobject_entries
WHERE definition_id = @definition_id AND handle=ANY(@handles::text[]) AND status='active' AND deleted_at IS NULL FOR SHARE;
