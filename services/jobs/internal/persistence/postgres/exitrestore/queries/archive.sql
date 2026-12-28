-- name: DiscardPendingFormMail :exec
UPDATE commerce.form_submissions SET mail_state='skipped' WHERE mail_state='pending';

-- name: DropActivePaymentGrants :exec
WITH bindings AS (DELETE FROM commerce.recurring_bindings)
DELETE FROM commerce.payment_grants WHERE ended IS NULL;

-- name: QuarantinePurchases :exec
-- Restored schedules are historical. Opening the shop never re-enables
-- renewals. Keep admitted work intact for reconciliation only.
WITH suspended AS (
 UPDATE commerce.purchase_contracts SET status='paused',block_reason='restore',version=version+1,updated_at=now()
 WHERE status<>'cancelled'
), stopped AS (
 UPDATE commerce.purchase_cycles SET status='blocked',block_reason='restore',updated_at=now()
 WHERE status IN ('pending','blocked','scheduled','notified') AND admitted_at IS NULL
), suppressed AS (
 UPDATE commerce.purchase_events SET published_at=coalesce(published_at,now()),mail_done_at=now(),mail_lease_until=NULL
)
INSERT INTO commerce.purchase_settings(singleton,quarantined)
VALUES (true,true)
ON CONFLICT(singleton) DO UPDATE SET quarantined=true,charging=false,notices=false,enrolling=false,extensions=false,updated_at=now();

-- name: RecordStoreRestore :exec
INSERT INTO public.store_restore_state(job, manifest_sha256, identity_mode, report) VALUES($1,$2,$3,$4);

-- name: DeleteTargetIdentity :exec
DELETE FROM public.store_identity WHERE store_id=$1;

-- name: ArchiveHasSealedPayments :one
SELECT EXISTS(SELECT FROM commerce.payment_grants WHERE sealed IS NOT NULL);

-- name: RestoreIdentityLocked :one
SELECT store_id FROM public.store_identity FOR SHARE;

-- name: RestoreQuarantineLocked :one
SELECT quarantined FROM public.store_restore_state WHERE singleton FOR UPDATE;

-- name: ReleaseRestoreQuarantine :exec
UPDATE public.store_restore_state SET quarantined=false, opened_at=now() WHERE singleton;

-- name: EnqueueRestorePurge :exec
INSERT INTO commerce.cdn_purge_outbox DEFAULT VALUES;

-- name: NotifyRestorePurge :exec
SELECT pg_notify('merqa_cdn_purge','');

-- name: RestoreArchiveStatus :one
SELECT job, manifest_sha256, quarantined, report FROM public.store_restore_state WHERE singleton;

-- name: ArchiveMediaStorage :one
SELECT backend,state,coalesce(endpoint,'')::text AS endpoint,coalesce(region,'')::text AS region,
 coalesce(bucket,'')::text AS bucket,coalesce(public_base_url,'')::text AS public_base_url,path_style,sealed_credentials,previous
FROM public.media_storage_settings WHERE singleton;

-- name: ArchiveReviewUploads :many
SELECT source_id,review_id,id,actual_sha256,coalesce(actual_bytes,0)::bigint AS bytes,content_type
FROM commerce.review_media_uploads WHERE state='ready';

-- name: ArchiveOwnedSequences :many
SELECT format('%I.%I',ns.nspname,s.relname)::text AS sequence_name,
 format('%I.%I',nt.nspname,t.relname)::text AS relation_name,
 quote_ident(a.attname)::text AS column_name,p.seqincrement::bigint AS increment_by,
 (pos.last_value + CASE WHEN pos.is_called THEN p.seqincrement ELSE 0 END)::bigint AS next_value
FROM pg_catalog.pg_sequence p JOIN pg_catalog.pg_class s ON s.oid=p.seqrelid JOIN pg_catalog.pg_namespace ns ON ns.oid=s.relnamespace
JOIN pg_catalog.pg_depend d ON d.objid=s.oid AND d.classid='pg_class'::regclass AND d.deptype IN ('a','i')
JOIN pg_catalog.pg_class t ON t.oid=d.refobjid JOIN pg_catalog.pg_namespace nt ON nt.oid=t.relnamespace
JOIN pg_catalog.pg_attribute a ON a.attrelid=t.oid AND a.attnum=d.refobjsubid
CROSS JOIN LATERAL pg_catalog.pg_get_sequence_data(s.oid) AS pos
WHERE format('%I.%I',nt.nspname,t.relname)=ANY(@relations::text[]) ORDER BY 1;

-- name: ArchiveInsertColumns :many
SELECT format('%I.%I',n.nspname,c.relname)::text AS relation,
 string_agg(quote_ident(a.attname),',' ORDER BY a.attnum)::text AS columns
FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_class c ON c.oid=a.attrelid
JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
WHERE format('%I.%I',n.nspname,c.relname)=ANY(@relations::text[]) AND a.attnum>0 AND NOT a.attisdropped AND a.attgenerated=''
GROUP BY n.nspname,c.relname;

-- name: ArchiveTargetTables :many
SELECT schemaname::text AS schema_name,tablename::text AS table_name FROM pg_catalog.pg_tables
WHERE schemaname IN ('public','commerce')
 AND NOT (schemaname='public' AND tablename IN ('schema_migrations','river_migration','theme_storage_control'))
ORDER BY schemaname,tablename;

-- name: ClearArchiveProjection :exec
-- Only the projection for the current member has its user triggers suspended.
WITH stores AS (
 DELETE FROM public.stores WHERE @relation::text='public.stores'
), usage AS (
 DELETE FROM public.merchant_media_usage WHERE @relation::text='public.merchant_media_usage'
)
DELETE FROM public.exit_payment_facts WHERE @relation::text='public.exit_payment_facts';

-- name: RebuildPaymentRechecks :many
WITH holds AS (
 SELECT c.id,c.checkout_id,c.dispute_revision,o.fulfillment_holds,c.woo_hold_reasons,
        EXISTS (SELECT FROM jsonb_each_text(c.disputes) d WHERE d.value <> 'cleared') AS required
 FROM commerce.payment_captures c JOIN commerce.orders o ON o.id=c.woo_order_id
 WHERE c.dispute_revision>0
), work AS (
 SELECT 'refund:'||r.command_id::text AS business_key,c.checkout_id,NULL::uuid AS receipt,NULL::boolean AS required
 FROM commerce.payment_refunds r JOIN commerce.payment_captures c ON c.id=r.receipt_id
 WHERE r.state IN ('pending','confirmed')
 UNION ALL
 SELECT 'hold:'||id::text||':'||dispute_revision::text,checkout_id,id,required FROM holds
 WHERE required <> ('dispute'=ANY(coalesce(fulfillment_holds,'{}'::text[]))) OR required <> ('dispute'=ANY(coalesce(woo_hold_reasons,'{}'::text[])))
), events AS (
 SELECT work.*,gen_random_uuid() AS event FROM work
), rebuilt AS (
 INSERT INTO commerce.payment_outbox(event_id,topic,business_key,body,hold_receipt,hold_required)
 SELECT event,'payment.recheck',business_key,
        convert_to(jsonb_build_object('version',1,'id',event,'store_id',(SELECT store_id FROM public.store_identity),
           'type','payment.recheck','time',now(),'origin','platform',
           'resource',jsonb_build_object('kind','checkout','id',checkout_id))::text,'UTF8'),receipt,required
 FROM events ORDER BY business_key RETURNING business_key
)
SELECT business_key FROM rebuilt ORDER BY business_key;

-- name: ExitPaymentDispatch :many
-- Commit to the source queue and receipts in the export snapshot without
-- exporting runnable jobs. The receipt key has a single allowed consumer.
SELECT o.event_id AS event_id,sha256(convert_to(jsonb_build_array(o,r)::text,'UTF8'))::bytea AS row_digest
FROM commerce.payment_outbox o LEFT JOIN commerce.payment_outbox_receipts r USING(event_id)
WHERE sqlc.narg(after_event)::uuid IS NULL OR o.event_id>sqlc.narg(after_event)::uuid
ORDER BY o.event_id LIMIT 512;
