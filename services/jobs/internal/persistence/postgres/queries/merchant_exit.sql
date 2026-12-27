-- name: ListPendingStoreExits :many
SELECT i.store_id FROM public.store_identity i CROSS JOIN store_exit e WHERE e.phase='pending';

-- name: LockExitingStore :one
SELECT i.store_id FROM stores s CROSS JOIN public.store_identity i WHERE i.store_id=$1 FOR NO KEY UPDATE OF s;

-- name: PendingStoreExit :one
SELECT e.phase, NOT EXISTS(SELECT FROM edge_cache_state WHERE generation<>purged_generation OR followup_at IS NOT NULL) AS edge_ready
FROM store_exit e;

-- name: RecordStoreExitError :exec
UPDATE store_exit SET last_error=$1 WHERE phase='pending';

-- name: CompleteStoreExit :exec
WITH completed AS (
 UPDATE store_exit SET phase='disconnected',completed_at=now(),last_error='' WHERE phase='pending' RETURNING singleton
), buffered AS (
 DELETE FROM session_buffer WHERE EXISTS (SELECT FROM completed)
), dropped AS (
 DELETE FROM session_drops WHERE EXISTS (SELECT FROM completed)
)
INSERT INTO audit_events(action,resource_type,resource_id,changes,outcome)
SELECT 'store.disconnected','store',i.store_id::text,'{"after":{"phase":"disconnected"}}','succeeded' FROM completed CROSS JOIN public.store_identity i;

-- name: ExitTrackingSettings :many
SELECT settings.kind::text, settings.name::text, settings.value::text, settings.id::uuid, settings.funnel_events::text[] FROM (
  SELECT 'container'::text AS kind, ''::text AS name, g.container_id AS value,
         '00000000-0000-0000-0000-000000000000'::uuid AS id, NULL::text[] AS funnel_events
  FROM google_tag_containers g
  UNION ALL
  SELECT 'meta', '', m.pixel_id, '00000000-0000-0000-0000-000000000000'::uuid, m.funnel_events
  FROM meta_conversion_settings m
  UNION ALL
  SELECT 'verification', v.name, v.content, v.id, NULL::text[]
  FROM site_verification_tags v
) settings ORDER BY settings.kind COLLATE "C", settings.id;

-- name: ExitNativeCommercePage :many
SELECT page.row_key::jsonb AS row_key, page.fact::jsonb AS fact FROM (
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) - 'support_installation_id' AS fact
    FROM commerce.store_settings t
    WHERE @section::text = 'store_settings'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.tax_rates t
    WHERE @section::text = 'tax_rates'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.products t
    WHERE @section::text = 'products'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.product_id,t.media_id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.product_media t WHERE @section::text='product_media'
      AND (@after_key::jsonb IS NULL OR (t.product_id,t.media_id)>((@after_key::jsonb->>0)::bigint,(@after_key::jsonb->>1)::bigint))
    ORDER BY t.product_id,t.media_id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.product_options t
    WHERE @section::text = 'product_options'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.product_option_values t
    WHERE @section::text = 'product_option_values'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key,
        jsonb_build_object('id',t.id,'product_id',t.product_id,'title',t.title,'sku',t.sku,
            'regular_price',t.regular_price,'sale_price',t.sale_price,'manage_stock',t.manage_stock,
            'stock_status',t.stock_status,'backorders',t.backorders,'virtual',t.virtual,'weight',t.weight,
            'length',t.length,'width',t.width,'height',t.height,'image_id',t.image_id,
            'position',t.position,'version',t.version,'created_at',t.created_at,'updated_at',t.updated_at,
            'status',t.status,'metadata',t.metadata) AS fact
    FROM commerce.product_variants t
    WHERE @section::text = 'product_variants'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.product_brands t
    WHERE @section::text = 'product_brands'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.variant_id, t.option_id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.variant_option_values t
    WHERE @section::text = 'variant_option_values'
      AND (@after_key::jsonb IS NULL OR (t.variant_id, t.option_id) > ((@after_key::jsonb->>0)::bigint, (@after_key::jsonb->>1)::bigint))
    ORDER BY t.variant_id, t.option_id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.product_id, t.brand_id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.product_brand_links t
    WHERE @section::text = 'product_brand_links'
      AND (@after_key::jsonb IS NULL OR (t.product_id, t.brand_id) > ((@after_key::jsonb->>0)::bigint, (@after_key::jsonb->>1)::bigint))
    ORDER BY t.product_id, t.brand_id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.product_tags t
    WHERE @section::text = 'product_tags'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.product_id, t.tag_id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.product_tag_links t
    WHERE @section::text = 'product_tag_links'
      AND (@after_key::jsonb IS NULL OR (t.product_id, t.tag_id) > ((@after_key::jsonb->>0)::bigint, (@after_key::jsonb->>1)::bigint))
    ORDER BY t.product_id, t.tag_id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.collections t
    WHERE @section::text = 'collections'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.collection_id, t.product_id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.collection_products t
    WHERE @section::text = 'collection_products'
      AND (@after_key::jsonb IS NULL OR (t.collection_id, t.product_id) > ((@after_key::jsonb->>0)::bigint, (@after_key::jsonb->>1)::bigint))
    ORDER BY t.collection_id, t.product_id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.content_entries t
    WHERE @section::text = 'content_entries'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.menus t
    WHERE @section::text = 'menus'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.media_files t
    WHERE @section::text = 'media_files'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.customers t
    WHERE @section::text = 'customers'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.customer_addresses t
    WHERE @section::text = 'customer_addresses'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.stock_movements t
    WHERE @section::text = 'stock_movements'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.stock_documents t
    WHERE @section::text = 'stock_documents'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.document_id, t.owner_id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.stock_document_lines t
    WHERE @section::text = 'stock_document_lines'
      AND (@after_key::jsonb IS NULL OR (t.document_id, t.owner_id) > ((@after_key::jsonb->>0)::bigint, (@after_key::jsonb->>1)::bigint))
    ORDER BY t.document_id, t.owner_id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.orders t
    WHERE @section::text = 'orders'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    -- Keep original absolute deadlines, including reservations that expired
    -- between capture and re-export. Checkout links are IDs, never sessions.
    SELECT jsonb_build_array(t.id) AS row_key, jsonb_build_object(
      'id',t.id,'order_id',t.order_id,'checkout_id',t.checkout_id,'owner_id',t.owner_id,
      'location_id',t.location_id,'quantity',t.quantity,'expires_at',t.expires_at,'created_at',t.created_at) AS fact
    FROM commerce.stock_holds t
    WHERE @section::text='stock_holds' AND (t.expires_at IS NULL OR t.expires_at>sqlc.arg(cutoff)::timestamptz)
      AND (@after_key::jsonb IS NULL OR t.id>(@after_key::jsonb->>0)::uuid)
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.order_lines t
    WHERE @section::text = 'order_lines'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.order_shipping_lines t
    WHERE @section::text = 'order_shipping_lines'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.order_discounts t
    WHERE @section::text = 'order_discounts'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.order_id, t.position) AS row_key, to_jsonb(t) AS fact
    FROM commerce.order_fulfillment_plans t
    WHERE @section::text = 'order_fulfillment_plans'
      AND (@after_key::jsonb IS NULL OR (t.order_id, t.position) > ((@after_key::jsonb->>0)::bigint, (@after_key::jsonb->>1)::integer))
    ORDER BY t.order_id, t.position LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.order_fulfillments t
    WHERE @section::text = 'order_fulfillments'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::uuid))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.fulfillment_id,t.line_id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.order_fulfillment_lines t
    WHERE @section::text = 'order_fulfillment_lines'
      AND (@after_key::jsonb IS NULL OR (t.fulfillment_id,t.line_id) > ((@after_key::jsonb->>0)::uuid,(@after_key::jsonb->>1)::bigint))
    ORDER BY t.fulfillment_id,t.line_id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.stock_restock_pending t
    WHERE @section::text = 'stock_restock_pending'
      AND (@after_key::jsonb IS NULL OR t.id > (@after_key::jsonb->>0)::uuid)
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.order_returns t
    WHERE @section::text = 'order_returns'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::uuid))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.order_refunds t
    WHERE @section::text = 'order_refunds'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.order_refund_allocations t
    WHERE @section::text = 'order_refund_allocations'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.order_notes t
    WHERE @section::text = 'order_notes'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.withdrawal_receipts t
    WHERE @section::text = 'withdrawal_receipts'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.return_id, t.line_id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.order_return_lines t
    WHERE @section::text = 'order_return_lines'
      AND (@after_key::jsonb IS NULL OR (t.return_id, t.line_id) > ((@after_key::jsonb->>0)::uuid, (@after_key::jsonb->>1)::bigint))
    ORDER BY t.return_id, t.line_id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.purchase_plans t
    WHERE @section::text = 'purchase_plans'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::uuid))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.plan_id, t.version) AS row_key, to_jsonb(t) AS fact
    FROM commerce.purchase_plan_versions t
    WHERE @section::text = 'purchase_plan_versions'
      AND (@after_key::jsonb IS NULL OR (t.plan_id, t.version) > ((@after_key::jsonb->>0)::uuid, (@after_key::jsonb->>1)::bigint))
    ORDER BY t.plan_id, t.version LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.purchase_contracts t
    WHERE @section::text = 'purchase_contracts'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::uuid))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.contract_id, t.version) AS row_key, to_jsonb(t) AS fact
    FROM commerce.recurring_authorizations t
    WHERE @section::text = 'recurring_authorizations'
      AND (@after_key::jsonb IS NULL OR (t.contract_id, t.version) > ((@after_key::jsonb->>0)::uuid, (@after_key::jsonb->>1)::bigint))
    ORDER BY t.contract_id, t.version LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.contract_id, t.cycle) AS row_key, to_jsonb(t) - ARRAY['intent','lease_id','lease_until','next_check_at','notice_receipt']::text[] AS fact
    FROM commerce.purchase_cycles t
    WHERE @section::text = 'purchase_cycles'
      AND (@after_key::jsonb IS NULL OR (t.contract_id, t.cycle) > ((@after_key::jsonb->>0)::uuid, (@after_key::jsonb->>1)::integer))
    ORDER BY t.contract_id, t.cycle LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.request_id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.order_attachments t WHERE @section::text = 'order_attachments'
      AND (@after_key::jsonb IS NULL OR t.request_id > ((@after_key::jsonb->>0)::uuid))
    ORDER BY t.request_id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.digital_files t WHERE t.storage_state='ready' AND @section::text = 'digital_files'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::uuid))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.product_id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.digital_product_offers t WHERE @section::text = 'digital_product_offers'
      AND (@after_key::jsonb IS NULL OR (t.product_id) > ((@after_key::jsonb->>0)::bigint))
    ORDER BY t.product_id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.sale_item_id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.digital_item_offers t WHERE @section::text = 'digital_item_offers'
      AND (@after_key::jsonb IS NULL OR (t.sale_item_id) > ((@after_key::jsonb->>0)::uuid))
    ORDER BY t.sale_item_id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.product_id, t.position) AS row_key, to_jsonb(t) - 'storage_state' AS fact
    FROM commerce.digital_product_files t WHERE @section::text = 'digital_product_files'
      AND (@after_key::jsonb IS NULL OR (t.product_id, t.position) > ((@after_key::jsonb->>0)::bigint, (@after_key::jsonb->>1)::integer))
    ORDER BY t.product_id, t.position LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.sale_item_id, t.position) AS row_key, to_jsonb(t) - 'storage_state' AS fact
    FROM commerce.digital_item_files t WHERE @section::text = 'digital_item_files'
      AND (@after_key::jsonb IS NULL OR (t.sale_item_id, t.position) > ((@after_key::jsonb->>0)::uuid, (@after_key::jsonb->>1)::integer))
    ORDER BY t.sale_item_id, t.position LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.download_grants t WHERE @section::text = 'download_grants'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::uuid))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) AS fact
    FROM commerce.download_events t WHERE @section::text = 'download_events'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::uuid))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(t.id) AS row_key, to_jsonb(t) - ARRAY['mail_done_at','mail_lease_until']::text[] AS fact
    FROM commerce.purchase_events t
    WHERE @section::text = 'purchase_events'
      AND (@after_key::jsonb IS NULL OR (t.id) > ((@after_key::jsonb->>0)::uuid))
    ORDER BY t.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(c.id), to_jsonb(c) - ARRAY['visitor_hash','last_seq']::text[]
    FROM commerce.support_conversations c
    WHERE @section::text = 'support_conversations' AND c.last_at > (SELECT commerce.support_cutoff(sqlc.arg(cutoff)::timestamptz)::timestamptz)
      AND (@after_key::jsonb IS NULL OR c.id > (@after_key::jsonb->>0)::uuid)
    ORDER BY c.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(f.id), to_jsonb(f) - 'retry_at'
    FROM commerce.support_files f
    WHERE @section::text = 'support_files' AND f.expires_at > (sqlc.arg(cutoff)::timestamptz)
      AND EXISTS (SELECT FROM commerce.support_messages m WHERE m.file_id=f.id AND m.created_at> (SELECT commerce.support_cutoff(sqlc.arg(cutoff)::timestamptz)::timestamptz))
      AND (@after_key::jsonb IS NULL OR f.id > (@after_key::jsonb->>0)::uuid)
    ORDER BY f.id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(m.conversation_id,m.seq), to_jsonb(m) || jsonb_build_object('file_id',f.id)
    FROM commerce.support_messages m LEFT JOIN commerce.support_files f ON f.id=m.file_id AND f.expires_at> (sqlc.arg(cutoff)::timestamptz)
    WHERE @section::text = 'support_messages' AND m.created_at> (SELECT commerce.support_cutoff(sqlc.arg(cutoff)::timestamptz)::timestamptz)
      AND (@after_key::jsonb IS NULL OR (m.conversation_id,m.seq)>((@after_key::jsonb->>0)::uuid,(@after_key::jsonb->>1)::bigint))
    ORDER BY m.conversation_id,m.seq LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(x.conversation_id,x.seq), to_jsonb(x)
    FROM commerce.support_origins x JOIN commerce.support_messages m ON m.conversation_id=x.conversation_id AND m.seq=x.seq
    WHERE @section::text='support_origins' AND m.created_at>(SELECT commerce.support_cutoff(sqlc.arg(cutoff)::timestamptz)::timestamptz)
      AND (@after_key::jsonb IS NULL OR (x.conversation_id,x.seq)>((@after_key::jsonb->>0)::uuid,(@after_key::jsonb->>1)::bigint))
    ORDER BY x.conversation_id,x.seq LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(x.conversation_id), to_jsonb(x)
    FROM commerce.support_records x JOIN commerce.support_messages m ON m.conversation_id=x.conversation_id AND m.seq=x.source_seq
    WHERE @section::text='support_records' AND m.created_at>(SELECT commerce.support_cutoff(sqlc.arg(cutoff)::timestamptz)::timestamptz)
      AND (@after_key::jsonb IS NULL OR (x.conversation_id)>((@after_key::jsonb->>0)::uuid))
    ORDER BY x.conversation_id LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(x.day), to_jsonb(x)
    FROM commerce.support_daily x
    WHERE @section::text='support_daily' AND x.day >= (sqlc.arg(cutoff)::timestamptz AT TIME ZONE 'UTC')::date - 395
      AND (@after_key::jsonb IS NULL OR (x.day)>((@after_key::jsonb->>0)::date))
    ORDER BY x.day LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(x.singleton), to_jsonb(x)
    FROM commerce.support_capacity x
    WHERE @section::text='support_capacity' AND x.version>0
      AND (@after_key::jsonb IS NULL OR (x.singleton)>((@after_key::jsonb->>0)::boolean))
    ORDER BY x.singleton LIMIT 256
)
UNION ALL
(
    SELECT jsonb_build_array(x.singleton), to_jsonb(x)
    FROM commerce.support_duty x
    WHERE @section::text='support_duty' AND x.version>0
      AND (@after_key::jsonb IS NULL OR (x.singleton)>((@after_key::jsonb->>0)::boolean))
    ORDER BY x.singleton LIMIT 256
)
) page ORDER BY page.row_key;
