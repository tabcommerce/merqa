-- name: ExitStoreName :one
SELECT name FROM stores CROSS JOIN public.store_identity i WHERE i.store_id = @expected_identity::uuid;

-- name: ExitSnapshotCutoff :one
SELECT transaction_timestamp()::timestamptz;

-- name: ExitFeedClaims :many
SELECT source_id,rule_key,claim_kind,owner_id,preferred,offer_id FROM commerce.product_feed_id_claims
WHERE (source_id,rule_key,claim_kind,owner_id)>(sqlc.arg(after_source)::uuid,sqlc.arg(after_rule)::text,sqlc.arg(after_kind)::text,sqlc.arg(after_owner)::bigint)
ORDER BY source_id,rule_key,claim_kind,owner_id LIMIT 256;

-- name: ExitConversions :many
SELECT source_id,category_id,collection_id,original_path FROM commerce.conversion_receipts
WHERE (source_id,category_id)>(sqlc.arg(after_source)::uuid,sqlc.arg(after_category)::bigint)
ORDER BY source_id,category_id LIMIT 256;

-- name: ExitFeedRules :many
SELECT base,prefix,suffix,meta_key,inherit,plugin,evidence,revision,applied_at,destination,fallback_prefix,choice,merchant_selected,imported_rule,imported_plugin
FROM feed_id_rules ORDER BY destination COLLATE "C";

-- name: ReviewExitIdentity :one
SELECT store_id FROM public.store_identity;

-- name: ArchiveBacklogCounts :one
SELECT ((SELECT count(*) FROM public.notification_deliveries WHERE state IN ('sending','pending'))
     + (SELECT count(*) FROM commerce.form_submissions WHERE mail_state='pending'))::bigint AS mail,
       (SELECT count(*) FROM public.app_event_deliveries WHERE state IN ('sending','pending','retry')) AS webhooks;

-- name: ArchiveMediaInventory :many
SELECT storage_key::text AS object_key,size_bytes::bigint AS bytes,encode(sha256,'hex')::text AS digest,coalesce(mime_type,'')::text AS mime,0::int AS kind
FROM commerce.media_files WHERE storage_key IS NOT NULL AND storage_key<>''
UNION
SELECT 'fonts/'||encode(f.sha256,'hex'),f.size::bigint,encode(f.sha256,'hex'),'font/'||f.format,1
FROM public.font_faces f JOIN public.font_families a ON a.id=f.family_id WHERE a.scope='store' AND @full_instance::boolean
UNION ALL
SELECT public_key,1::bigint,''::text,content_type,2
FROM public.merchant_media_uploads WHERE state='ready' AND @full_instance::boolean
UNION ALL
SELECT 'support/' || (sqlc.arg(store_id)::uuid)::text||'/'||f.id::text,f.size_bytes::bigint,encode(f.sha256,'hex'),f.mime,3
FROM commerce.support_files f WHERE f.expires_at> (sqlc.arg(cutoff)::timestamptz)
 AND EXISTS (SELECT FROM commerce.support_messages m WHERE m.file_id=f.id AND m.created_at> (SELECT commerce.support_cutoff(sqlc.arg(cutoff)::timestamptz)::timestamptz))
UNION ALL
SELECT 'downloads/'||id::text||'/'||digest,bytes::bigint,digest,'application/octet-stream',3
FROM commerce.digital_files WHERE storage_state='ready'
UNION ALL
SELECT 'downloads/'||object_id::text||'/'||digest,bytes::bigint,digest,'application/octet-stream',3
FROM commerce.order_attachments WHERE action='upload'
ORDER BY kind,object_key,bytes,digest,mime LIMIT 65537;
