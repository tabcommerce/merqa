-- name: RebindArchiveMedia :exec
WITH prefixes AS (
 SELECT 'media/'|| sqlc.arg(old_id)::uuid::text||'/' AS old_media, 'media/'|| sqlc.arg(new_id)::uuid::text||'/' AS new_media,
        'stores/'|| sqlc.arg(old_id)::uuid::text||'/' AS old_upload,'stores/'|| sqlc.arg(new_id)::uuid::text||'/' AS new_upload
), media AS (
 UPDATE commerce.media_files m SET
 url=CASE WHEN right(m.url,length(m.storage_key)+1)='/'||m.storage_key THEN left(m.url,length(m.url)-length(m.storage_key))||p.new_media||substr(m.storage_key,length(p.old_media)+1) ELSE m.url END,
 preview_url=CASE WHEN right(m.preview_url,length(m.storage_key)+1)='/'||m.storage_key THEN left(m.preview_url,length(m.preview_url)-length(m.storage_key))||p.new_media||substr(m.storage_key,length(p.old_media)+1) ELSE m.preview_url END,
 storage_key=p.new_media||substr(m.storage_key,length(p.old_media)+1)
 FROM prefixes p WHERE starts_with(m.storage_key,p.old_media)
)
UPDATE public.merchant_media_uploads u SET public_key=p.new_upload||substr(u.public_key,length(p.old_upload)+1)
FROM prefixes p WHERE starts_with(u.public_key,p.old_upload);

-- name: RebindArchivePaymentSources :exec
WITH hashes AS (
 SELECT encode(sha256(convert_to('native:'|| sqlc.arg(old_id)::uuid::text,'UTF8')),'hex') AS old_source,
        encode(sha256(convert_to('native:'|| sqlc.arg(new_id)::uuid::text,'UTF8')),'hex') AS new_source
), attempts AS (
 UPDATE commerce.checkout_attempts t SET source=h.new_source FROM hashes h WHERE t.source=h.old_source
), captures AS (
 UPDATE commerce.payment_captures t SET source=h.new_source FROM hashes h WHERE t.source=h.old_source
), grants AS (
 UPDATE commerce.payment_grants t SET source=h.new_source FROM hashes h WHERE t.source=h.old_source
)
UPDATE commerce.orders t SET source=h.new_source FROM hashes h WHERE t.source=h.old_source;

-- name: RebindArchiveReviewSources :exec
WITH uploads AS (UPDATE commerce.review_media_uploads AS t SET source_id = sqlc.arg(new_id)::uuid WHERE t.source_id = sqlc.arg(old_id)::uuid),
 receipts AS (UPDATE commerce.review_moderation_receipts AS t SET source_id = sqlc.arg(new_id) WHERE t.source_id = sqlc.arg(old_id))
UPDATE commerce.review_records AS t SET source_id = sqlc.arg(new_id) WHERE t.source_id = sqlc.arg(old_id);

-- name: RebindArchiveRedirectSources :exec
WITH receipts AS (UPDATE commerce.storefront_redirect_receipts AS t SET source_id = sqlc.arg(new_id)::uuid WHERE t.source_id = sqlc.arg(old_id)::uuid),
 redirects AS (UPDATE commerce.storefront_redirects AS t SET source_id = sqlc.arg(new_id) WHERE t.source_id = sqlc.arg(old_id))
UPDATE commerce.storefront_redirect_versions AS t SET source_id = sqlc.arg(new_id) WHERE t.source_id = sqlc.arg(old_id);

-- name: RebindArchiveAccountSources :exec
WITH sessions AS (UPDATE public.customer_account_sessions AS t SET source_id = sqlc.arg(new_id)::uuid WHERE t.source_id = sqlc.arg(old_id)::uuid)
UPDATE public.customer_account_bindings AS t SET source_id = sqlc.arg(new_id) WHERE t.source_id = sqlc.arg(old_id);

-- name: RebindArchiveNativeSources :exec
WITH attempts AS (
 UPDATE commerce.checkout_attempts SET origin_installation = sqlc.arg(new_id)::uuid WHERE woo_site IS NULL AND origin_installation = sqlc.arg(old_id)::uuid
), privacy AS (
 UPDATE commerce.privacy_erasures SET
 customer_source_id=CASE WHEN customer_source_id = sqlc.arg(old_id) THEN sqlc.arg(new_id) ELSE customer_source_id END,
 review_source=CASE WHEN review_source = sqlc.arg(old_id) THEN sqlc.arg(new_id) ELSE review_source END
 WHERE customer_source_id = sqlc.arg(old_id) OR review_source = sqlc.arg(old_id)
), feeds AS (UPDATE public.product_feed_links SET published_source_id = sqlc.arg(new_id) WHERE published_source_id = sqlc.arg(old_id)),
 documents AS (UPDATE commerce.native_metafield_documents AS t SET source_id = sqlc.arg(new_id) WHERE t.source_id = sqlc.arg(old_id)),
 carts AS (UPDATE commerce.checkout_cart_commits AS t SET source_id = sqlc.arg(new_id) WHERE t.source_id = sqlc.arg(old_id)),
 generations AS (UPDATE commerce.recovery_generations AS t SET source_id = sqlc.arg(new_id) WHERE t.source_id = sqlc.arg(old_id)),
 sessions AS (UPDATE commerce.recovery_sessions AS t SET source_id = sqlc.arg(new_id) WHERE t.source_id = sqlc.arg(old_id)),
 conversions AS (UPDATE commerce.conversion_receipts AS t SET source_id = sqlc.arg(new_id) WHERE t.source_id = sqlc.arg(old_id)),
 claims AS (UPDATE commerce.product_feed_id_claims AS t SET source_id = sqlc.arg(new_id) WHERE t.source_id = sqlc.arg(old_id)),
 codes AS (UPDATE public.customer_signin_codes AS t SET source_id = sqlc.arg(new_id) WHERE t.source_id = sqlc.arg(old_id)),
 events AS (UPDATE public.customer_signin_events AS t SET source_id = sqlc.arg(new_id) WHERE t.source_id = sqlc.arg(old_id))
UPDATE commerce.translation_fields AS t SET source_id = sqlc.arg(new_id) WHERE t.source_id = sqlc.arg(old_id);

-- name: RetireArchiveAuthorizations :exec
WITH grants AS (
 UPDATE commerce.payment_grants SET ended='owner_revoked',sealed=NULL,enrollment_pending=false,renewal_claimed_until=NULL,
 checkout_selection='disabled',checkout_publishable_key='' WHERE ended IS NULL
), connections AS (
 UPDATE public.store_payment_connections SET status='disconnected',provider_account_id=NULL,charges_enabled=false,bound_at=NULL,
 state_hash=NULL,session_hash=NULL,initiated_by=NULL,state_expires_at=NULL,updated_at=clock_timestamp()
), invitations AS (
 UPDATE public.team_invitations SET revoked_at=clock_timestamp() WHERE accepted_at IS NULL AND revoked_at IS NULL
), apps AS (
 UPDATE public.external_apps SET state='uninstalled',uninstalled_at=now(),purge_at=now()+interval '30 days',
 family_hash=NULL,refresh_hash=NULL,previous_refresh_hash=NULL,confirmed=false,rotated_at=NULL,revision=revision+1
 WHERE state='installed'
), codes_removed AS (
 DELETE FROM public.external_app_codes
), tokens AS (
 UPDATE public.integration_tokens SET revoked_at=clock_timestamp(),revision=revision+1 WHERE revoked_at IS NULL
), developer AS (
 UPDATE public.developer_grants SET revoked=true WHERE NOT revoked
), attempts AS (
 UPDATE public.developer_attempts SET state='denied' WHERE state IN ('pending','approved')
)
UPDATE public.application_installations SET desired_state='removed',config=NULL,revision=revision+1,updated_at=clock_timestamp()
WHERE desired_state<>'removed';

-- name: CancelArchiveDeliveries :exec
UPDATE public.app_event_deliveries SET state='cancelled',reason='grant_changed',finished_at=clock_timestamp(),
 lease_until=NULL,updated_at=clock_timestamp() WHERE state IN ('pending','sending','retry');

-- name: ReplaceArchiveIdentity :exec
UPDATE public.store_identity SET store_id=$1 WHERE singleton;
