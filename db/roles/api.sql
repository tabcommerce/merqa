-- Least privilege for the API's database role (audit R8 PLT-11, R8-PLT-11-API-JOBS-ROLES).
-- Apply with psql -v schema=public -v role=pw_api -f this-file, after creating a fresh LOGIN role
-- with its own password and no other memberships, ownership or SUPERUSER, CREATEDB, CREATEROLE,
-- REPLICATION or BYPASSRLS attributes; or name the role in the migrator's DB_ROLES (api=pw_api):
-- db-migrator up then makes the role's privileges exactly this file after every migration, which a
-- live database needs, because grants name tables and a new table is refused until it is here.
-- The API owns the merchant-facing platform data (accounts, stores, themes, apps, billing, Ops), so
-- it reads and writes most tables. What the role takes away is ownership and DDL (no CREATE, ALTER,
-- DROP, TRUNCATE, REINDEX or role changes; migrations run as the owner through db-migrator), the
-- tables only Storefront or Jobs use (event receipts, challenge nonces, session counters, regional
-- manifests, event consumption and quarantine, billing observations) and River's queue machinery
-- beyond inserting a job.
-- services/api/internal/persistence/postgres/role_test.go checks every API query, the triggers the
-- API's writes fire and the sequences it advances against these grants.
GRANT USAGE ON SCHEMA :"schema" TO :"role";

GRANT SELECT, DELETE ON
  :"schema".theme_gc_candidates
  TO :"role";
-- Merqa Host sign-in (host-sso.md): the API reads the control plane's key, which only `store init`
-- (the owner's connection) writes, and records each ticket id once. Jobs deletes the expired ids.
GRANT SELECT ON :"schema".host_sso_keys TO :"role";
GRANT SELECT(jti), INSERT ON :"schema".host_sso_tickets TO :"role";
GRANT SELECT, INSERT, DELETE ON
  :"schema".ops_audit_events,
  :"schema".sessions,
  :"schema".store_exit,
  :"schema".theme_blobs
  TO :"role";
GRANT SELECT, INSERT, UPDATE, DELETE ON
  :"schema".email_feedback_settings,
  :"schema".email_suppressions,
  :"schema".notification_template_texts,
  :"schema".account_codes,
  :"schema".application_installations,
  :"schema".custom_domains,
  :"schema".developer_attempts,
  :"schema".domains,
  :"schema".integration_requests,
  :"schema".external_apps,
  :"schema".external_app_codes,
  :"schema".integration_tokens,
  :"schema".memberships,
  :"schema".ops_settings,
  :"schema".ops_staff,
  :"schema".preview_sessions,
  :"schema".shipping_options,
  :"schema".stores,
  :"schema".team_members,
  :"schema".team_roles,
  :"schema".theme_files,
  :"schema".theme_publication_pins,
  :"schema".themes,
  :"schema".users
  TO :"role";
GRANT SELECT, INSERT, UPDATE ON
  :"schema".external_app_directory,
  :"schema".account_mail_limits,
  :"schema".app_event_deliveries,
  :"schema".billing_lifecycle,
  :"schema".developer_grants,
  :"schema".edge_cache_state,
  :"schema".font_families,
  :"schema".feed_id_reports,
  :"schema".feed_id_rules,
  :"schema".google_tag_containers,
  :"schema".inplace_origins,
  :"schema".integration_limits,
  :"schema".merchant_media_uploads,
  :"schema".merchant_media_usage,
  :"schema".notification_deliveries,
  :"schema".notification_settings,
  :"schema".notification_templates,
  :"schema".regional_assignments,
  :"schema".regional_nodes,
  :"schema".review_deliveries,
  :"schema".review_settings,
  :"schema".store_gateways,
  :"schema".store_markets,
  :"schema".store_scan_findings,
  :"schema".store_payment_connections,
  :"schema".store_runtime,
  :"schema".team_invitations,
  :"schema".theme_catalog_entries,
  :"schema".theme_content_objects,
  :"schema".theme_write_limits,
  :"schema".theme_schedules,
  :"schema".theme_snapshots,
  :"schema".theme_upload_files,
  :"schema".theme_uploads,
  :"schema".tracking_import_reports
  TO :"role";
GRANT SELECT, INSERT ON
  :"schema".audit_events, :"schema".developer_refresh_history, :"schema".font_faces,
  :"schema".starter_release_files, :"schema".starter_releases, :"schema".theme_catalog_release_files,
  :"schema".theme_catalog_releases, :"schema".theme_creation_receipts, :"schema".theme_origins,
  :"schema".theme_revision_placements, :"schema".theme_publications, :"schema".theme_revision_files, :"schema".theme_revisions
  TO :"role";
GRANT SELECT, INSERT, UPDATE, DELETE ON :"schema".store_blocked_product_counts TO :"role";

GRANT SELECT ON
  :"schema".merchant_media_retention,
  :"schema".session_drops,
  :"schema".store_job_status,
  :"schema".theme_storage_control
  TO :"role";
-- Trigger bodies run with the caller's rights: writes to stores, domains, themes,
-- inplace_origins and the font tables mark edge_cache_state and
-- regional_assignments (covered above). The theme storage fences read theme_storage_control
-- FOR SHARE, which needs UPDATE on one column: singleton, which its check keeps true.
GRANT UPDATE(singleton) ON :"schema".theme_storage_control TO :"role";
-- The Ops console's quarantined events (docs/plan/2026-11-27-app-endpoint-limit-quarantine-replay.md):
-- it reads them, marks a row when it queues its replay, and reads the event log to tell whether the
-- message is still there (identities only, platform-events.md). Jobs writes both.
GRANT SELECT, UPDATE(replay_queued_at) ON :"schema".event_quarantine TO :"role";
GRANT SELECT ON :"schema".app_event_applications TO :"role";
GRANT SELECT ON :"schema".watermill_platform_events TO :"role";
-- Recording an order's first payment in the Admin completes the conversion context checkout left
-- pending and publishes order.conversion in that same transaction (jobs README "Native Meta Purchase
-- delivery"): append only, never changed or deleted here.
GRANT INSERT ON :"schema".watermill_platform_events TO :"role";
GRANT USAGE ON SEQUENCE :"schema".watermill_platform_events_offset_seq TO :"role";

GRANT USAGE ON SEQUENCE :"schema".membership_revision, :"schema".team_member_revision,
  :"schema".team_role_revision, :"schema".regional_config_revision_seq
  TO :"role";

-- River: the API only inserts jobs (notification e-mails, operators' event replays); Jobs works them. River's insert ends in
-- ON CONFLICT (unique_key) DO UPDATE SET kind = river_job.kind, a no-op that needs UPDATE(kind).
GRANT SELECT, INSERT, UPDATE(kind) ON :"schema".river_job TO :"role";
GRANT USAGE ON SEQUENCE :"schema".river_job_id_seq TO :"role";

GRANT SELECT, INSERT, UPDATE, DELETE ON :"schema".meta_conversion_settings TO :"role";
GRANT SELECT(state,event_time), UPDATE(state,last_error,updated_at) ON :"schema".meta_conversion_deliveries TO :"role";

GRANT SELECT ON :"schema".consent_daily TO :"role";
GRANT SELECT(priority), DELETE ON :"schema".meta_funnel_events TO :"role";
GRANT SELECT ON :"schema".meta_funnel_daily TO :"role";
GRANT SELECT, INSERT, UPDATE(n) ON :"schema".checkout_health_counts TO :"role";

-- The merchant route reserves a comparison and reads only the newest result.

GRANT SELECT, INSERT(destination,market_id,language,token_hash,sealed_token),
  UPDATE(token_hash,sealed_token,last_fetched_at,fetched_by), DELETE ON :"schema".product_feed_links TO :"role";

GRANT SELECT, INSERT, DELETE ON :"schema".site_verification_tags TO :"role";

-- The link-removal trigger records the detached version.
GRANT INSERT(object_id,file_hash), SELECT(object_id,file_hash), UPDATE(ticket)
  ON :"schema".product_feed_reclaims TO :"role";

GRANT USAGE ON SCHEMA commerce TO :"role";
GRANT SELECT ON commerce.payment_capture_history, commerce.payment_refund_history, commerce.payment_receipt_pairings, commerce.checkout_review_context, commerce.checkout_recovery_suppressions, commerce.checkout_recovery_entries, commerce.payment_grant_status TO :"role";
GRANT SELECT ON commerce.translation_search_texts TO :"role";

GRANT SELECT, INSERT(singleton), UPDATE(version) ON commerce.catalog_settings TO :"role";
GRANT SELECT ON commerce.sale_items, commerce.sale_inventory TO :"role";
GRANT SELECT, INSERT, UPDATE(price_minor,compare_at_minor,price_version), DELETE ON commerce.catalog_prices TO :"role";
GRANT SELECT, INSERT, UPDATE(revision,published) ON commerce.collection_publications TO :"role";

GRANT SELECT, INSERT(location_id,rank,active,pickup_enabled,name,address_fields,country_code,fulfills_online), UPDATE(name,address_fields,rank,active,pickup_enabled,country_code,fulfills_online) ON commerce.stock_locations TO :"role";
GRANT SELECT, INSERT ON commerce.discount_code_batches TO :"role";
GRANT USAGE ON SEQUENCE commerce.discount_code_batches_id_seq TO :"role";
GRANT USAGE ON SEQUENCE commerce.discounts_id_seq, commerce.discount_codes_id_seq TO :"role";
GRANT SELECT, INSERT, UPDATE, DELETE ON commerce.discounts, commerce.discount_codes TO :"role";
GRANT SELECT, INSERT(owner_id), UPDATE(version,location_unverified) ON commerce.stock_owners TO :"role";
GRANT SELECT, INSERT(owner_id,location_id,quantity), UPDATE(quantity) ON commerce.stock_balances TO :"role";
GRANT SELECT, INSERT(request_id,action,target_id,status,expires_at,inventory_id), UPDATE(status,intent_digest,resource_id,updated_at) ON commerce.inventory_operation_receipts TO :"role";
GRANT SELECT, INSERT(owner_id,location_id,before_balance,after_balance,owner_total,delta,reason,reference_kind,reference_id,inventory_id,owner_title) ON commerce.stock_movements TO :"role";
GRANT SELECT, DELETE ON commerce.stock_restock_pending TO :"role";
GRANT SELECT, INSERT(command_id,owner_id,location_id,expected_version,expected_stock,delta,digest,state), UPDATE(state) ON commerce.stock_commands TO :"role";
GRANT SELECT, INSERT, UPDATE(body,title,rating,status,version,purchase_binding,draft_expires_at,author,author_email,verified,created_at) ON commerce.review_records TO :"role";
-- Developer theme data (themedata_native.sql) reads approved reviews through the public projection, which
-- shortens a verified buyer's name; it never reads the private columns of review_records for it.
GRANT SELECT ON commerce.review_public_records TO :"role";
GRANT SELECT, INSERT ON commerce.review_moderation_receipts TO :"role";
-- A review invitation sent by hand honours a buyer's opt-out: which unsubscribe tokens were used, never the
-- sealed request.
GRANT SELECT(kind,token_hash,state) ON :"schema".oneclick_unsubscribes TO :"role";
GRANT SELECT, INSERT, UPDATE(state,approved_version,staging_cleaned,lease_token,lease_until) ON commerce.review_media_uploads TO :"role";
GRANT SELECT, INSERT, UPDATE(revision,mutated_at), DELETE ON commerce.recovery_sessions TO :"role";
GRANT SELECT(source_id,id,session_hash,state,version,mutated_at,expires_at,token_hash,token_until,attempt_id,lease_until), INSERT, UPDATE(email,lines,mutated_at,version,state,token_hash,token_until,attempt_id,lease_until), DELETE ON commerce.recovery_generations TO :"role";
GRANT SELECT, INSERT ON commerce.conversion_receipts TO :"role";
GRANT SELECT, INSERT, UPDATE(revision,last_id) ON commerce.storefront_redirect_versions TO :"role";
GRANT SELECT, INSERT, UPDATE(source_path,target,kind,resource_id), DELETE ON commerce.storefront_redirects TO :"role";
GRANT SELECT, INSERT, DELETE ON commerce.storefront_redirect_receipts TO :"role";
GRANT SELECT, INSERT, UPDATE(value,source_digest,revision), DELETE ON commerce.translation_fields TO :"role";
GRANT SELECT ON commerce.analytics_session_buckets TO :"role";
GRANT SELECT, INSERT, UPDATE(state,cursor,error_class,revision,source_id,source_plugin,source_url,sealed_key,updated_at), DELETE ON :"schema".migrator_runs TO :"role";
GRANT SELECT, INSERT(singleton), UPDATE(used_rows,used_bytes) ON commerce.extension_usage TO :"role";
GRANT SELECT, INSERT, UPDATE(revision,updated_at,storefront_access,name) ON commerce.metaobject_definitions TO :"role";
GRANT SELECT, INSERT ON commerce.custom_field_definitions TO :"role";
GRANT EXECUTE ON FUNCTION commerce.recompute_collection_members(bigint[],bigint,uuid) TO :"role";
GRANT EXECUTE ON FUNCTION commerce.recompute_collection_members(bigint[],bigint[],uuid) TO :"role";
GRANT SELECT, INSERT, DELETE, UPDATE(copy_to_order,name,merchant_editable,external_app_id,filterable,position,public_read,revision,updated_at) ON commerce.native_field_definitions TO :"role";
GRANT USAGE ON SEQUENCE commerce.custom_field_definitions_id_seq TO :"role";
GRANT SELECT, INSERT, UPDATE(revision,values_json,updated_at) ON commerce.native_metafield_documents TO :"role";
GRANT SELECT, INSERT, UPDATE(status,handle,values_json,revision,deleted_at,updated_at) ON commerce.metaobject_entries TO :"role";
GRANT SELECT, INSERT, DELETE, UPDATE(result_id,result_revision,result_json) ON commerce.custom_data_commands TO :"role";
GRANT SELECT, INSERT ON commerce.custom_reference_targets TO :"role";
GRANT SELECT, INSERT, DELETE ON commerce.custom_reference_edges, commerce.custom_text_index TO :"role";
-- Developer page data (CLI preview) builds the storefront's Custom Data graph from the same public projection.
GRANT SELECT ON commerce.public_metaobjects, commerce.public_metaobject_edges, commerce.public_metaobject_fields TO :"role";
GRANT SELECT, INSERT(request_id,requested_by,state), UPDATE(build_format,request_id,requested_by,requested_at,state,reason,generation,lease_until,attempts,retry_at,manifest_sha256,archive_bytes,archive_files,ready_at,expires_at) ON commerce.exit_archives TO :"role";
GRANT SELECT(generation,name,bytes,sha256) ON commerce.exit_archive_objects TO :"role";
-- The API accepts an owner's erasure request and reads its progress; Jobs alone advances it.
GRANT SELECT, INSERT(requested_by,email,customer_source_id,customer_id) ON commerce.privacy_erasures TO :"role";
-- The Admin's customer list tells a customer who has signed in from a guest: it reads which customers
-- have an account binding, never the wishlist.
GRANT SELECT(source_id,customer_id) ON :"schema".customer_account_bindings TO :"role";

GRANT SELECT, INSERT, UPDATE, DELETE ON
  commerce.store_settings,
  commerce.tax_rates,
  commerce.products,
  commerce.product_options, commerce.product_option_values, commerce.variant_option_values,
  commerce.product_variants, commerce.product_media,
  commerce.product_brands,
  commerce.product_brand_links,
  commerce.product_tags,
  commerce.product_tag_links,
  commerce.collections,
  commerce.collection_products,
  commerce.content_entries,
  commerce.menus,
  commerce.media_files,
  commerce.customers,
  commerce.customer_addresses,
  commerce.stock_holds,
  commerce.stock_documents,
  commerce.stock_document_lines,
  commerce.orders,
  commerce.order_lines,
  commerce.order_shipping_lines,
  commerce.order_discounts,
  commerce.order_fulfillment_plans,
  commerce.order_returns,
  commerce.order_refunds,
  commerce.order_notes,
  commerce.order_operation_receipts,
  commerce.order_return_lines TO :"role";

-- Fulfillment facts are append-only. Only the header's tracking and
-- reversal state may change during normal operation.
GRANT SELECT, INSERT ON commerce.order_fulfillment_lines TO :"role";
GRANT SELECT, INSERT, UPDATE(status,tracking_company,tracking_number,tracking_url,notify_customer,updated_at)
    ON commerce.order_fulfillments TO :"role";


GRANT USAGE ON SEQUENCE
  commerce.store_settings_id_seq,
  commerce.tax_rates_id_seq,
  commerce.products_id_seq,
  commerce.product_options_id_seq, commerce.product_option_values_id_seq,
  commerce.product_variants_id_seq,
  commerce.product_brands_id_seq,
  commerce.product_tags_id_seq,
  commerce.collections_id_seq,
  commerce.content_entries_id_seq,
  commerce.menus_id_seq,
  commerce.media_files_id_seq,
  commerce.customers_id_seq,
  commerce.customer_addresses_id_seq,
  commerce.stock_movements_id_seq,
  commerce.stock_documents_id_seq,
  commerce.orders_id_seq,
  commerce.order_lines_id_seq,
  commerce.order_shipping_lines_id_seq,
  commerce.order_discounts_id_seq,
  commerce.order_refunds_id_seq,
  commerce.order_refund_allocations_id_seq,
  commerce.order_notes_id_seq TO :"role";

GRANT SELECT(store_id) ON :"schema".store_identity TO :"role";

GRANT SELECT, INSERT, UPDATE ON :"schema".media_storage_settings TO :"role";

GRANT SELECT, INSERT, UPDATE, DELETE ON commerce.forms TO :"role";
GRANT SELECT ON commerce.theme_media TO :"role";
GRANT EXECUTE ON FUNCTION commerce.resolve_theme_media(bytea) TO :"role";
GRANT SELECT ON commerce.form_submissions, commerce.form_versions, commerce.swatch_media, commerce.metafield_media, commerce.store_brand_media TO :"role";
GRANT SELECT, INSERT, UPDATE, DELETE ON commerce.media_cleanup TO :"role";
GRANT USAGE ON SEQUENCE commerce.forms_id_seq TO :"role";

GRANT SELECT, INSERT, UPDATE, DELETE ON commerce.shipping_labels, :"schema".shipping_provider_connections TO :"role";
GRANT USAGE ON SEQUENCE commerce.shipping_labels_id_seq TO :"role";

-- An explicit content purge may request only the shop scope; revision, ID,
-- scheduling, and outcome remain database- and Jobs-owned.
GRANT INSERT(scope) ON commerce.cdn_purge_outbox TO :"role";
GRANT SELECT, INSERT, UPDATE, DELETE ON :"schema".klaviyo_settings TO :"role";
GRANT SELECT ON :"schema".klaviyo_deliveries TO :"role";

GRANT SELECT(id,email,customer_id,confirmed_at) ON :"schema".marketing_subscriptions TO :"role";
GRANT INSERT(event_id,customer_id,subscription_id,kind,payload) ON :"schema".klaviyo_deliveries TO :"role";
GRANT SELECT, INSERT, UPDATE(run_id,target_id,content_digest,updated_at) ON commerce.migrator_receipts TO :"role";
GRANT EXECUTE ON FUNCTION commerce.publish_native_order(text,bigint,uuid,timestamptz,text) TO :"role";

GRANT SELECT ON commerce.discount_usage, commerce.discount_redemptions, commerce.order_discount_allocations TO :"role";
GRANT UPDATE(refunded_minor) ON commerce.order_discount_allocations TO :"role";

GRANT SELECT, INSERT, UPDATE ON :"schema".runtime_lease TO :"role";
GRANT EXECUTE ON FUNCTION :"schema".retire_runtime_sessions(text,text,bigint) TO :"role";
GRANT SELECT ON commerce.payment_reconciliation_runs, commerce.payment_reconciliation_findings TO :"role";
GRANT UPDATE(status) ON commerce.payment_reconciliation_findings TO :"role";
GRANT EXECUTE ON FUNCTION commerce.checkout_public_tenders() TO :"role";
GRANT EXECUTE ON FUNCTION commerce.request_payment_reconciliation() TO :"role";
GRANT SELECT(version, dirty) ON :"schema".schema_migrations TO :"role";
GRANT SELECT(quarantined) ON :"schema".store_restore_state TO :"role";
GRANT SELECT, UPDATE(handled_at,handled_by,order_id) ON commerce.withdrawal_receipts TO :"role";

GRANT EXECUTE ON FUNCTION commerce.media_image(bigint), commerce.product_images(bigint), commerce.product_cover_url(bigint) TO :"role";
GRANT EXECUTE ON FUNCTION commerce.option_value_names(bigint),commerce.variant_selected_options(bigint) TO :"role";
GRANT EXECUTE ON FUNCTION commerce.replace_product_options(bigint,jsonb),commerce.rebuild_metafield_filter_values(bigint,text,bigint) TO :"role";
GRANT SELECT, INSERT, DELETE ON commerce.metafield_filter_values TO :"role";
GRANT EXECUTE ON FUNCTION commerce.purge_app_fields() TO :"role";

GRANT SELECT, UPDATE(enrolling,notices,charging,extensions,updated_at) ON commerce.purchase_settings TO :"role";
GRANT SELECT, INSERT, UPDATE(current_version,enrolling,frozen,updated_at) ON commerce.purchase_plans TO :"role";
GRANT SELECT, INSERT ON commerce.purchase_plan_versions TO :"role";
GRANT SELECT(id,customer_id,plan_id,plan_version,quantity,timezone,anchor_date,local_time,weeks,next_due_at,status,version,block_reason,authorization_version,created_at,updated_at),
 UPDATE(status,version,block_reason,next_due_at,updated_at) ON commerce.purchase_contracts TO :"role";
GRANT SELECT(contract_id,cycle,due_at,contract_version,authorization_version,status,notice_quote,notice_at,notice_deadline,quote,order_id,checkout_id,block_reason,admitted_at,next_check_at,created_at,updated_at),
 UPDATE(status,block_reason,next_check_at,updated_at) ON commerce.purchase_cycles TO :"role";
GRANT SELECT, INSERT(id,contract_id,version,cycle,kind,actor,reason) ON commerce.purchase_events TO :"role";

GRANT SELECT, INSERT, UPDATE(mode,needs_reply,resolved,version,last_at) ON commerce.support_conversations TO :"role";
GRANT SELECT, INSERT ON commerce.support_messages TO :"role";
GRANT SELECT, INSERT, UPDATE(expires_at) ON commerce.support_files TO :"role";
GRANT SELECT, INSERT, UPDATE, DELETE ON commerce.support_wake TO :"role";
GRANT SELECT, INSERT ON commerce.support_settings_receipts TO :"role";
GRANT SELECT, INSERT, UPDATE ON :"schema".external_app_placements, :"schema".external_app_releases TO :"role";
GRANT SELECT ON :"schema".active_app_extensions TO :"role";
GRANT DELETE ON :"schema".external_app_releases TO :"role";
GRANT SELECT, INSERT, DELETE ON :"schema".external_app_online_access TO :"role";
GRANT UPDATE(expires_at) ON :"schema".external_app_online_access TO :"role";
GRANT SELECT, INSERT ON commerce.digital_files, commerce.download_events TO :"role";
GRANT SELECT, INSERT, DELETE ON commerce.digital_product_offers, commerce.digital_item_offers, commerce.digital_product_files, commerce.digital_item_files TO :"role";
GRANT SELECT ON commerce.digital_assignments, commerce.digital_delivery TO :"role";
GRANT SELECT, INSERT, UPDATE ON commerce.download_grants TO :"role";
GRANT SELECT ON commerce.download_access TO :"role";
GRANT UPDATE(storage_state) ON commerce.digital_files TO :"role";
GRANT SELECT, INSERT ON commerce.order_attachments TO :"role";
GRANT SELECT ON commerce.disputed_orders TO :"role";

GRANT SELECT ON commerce.support_origins, commerce.support_daily, commerce.support_waiting TO :"role";
GRANT SELECT, INSERT, UPDATE ON commerce.support_records, commerce.support_duty_tokens TO :"role";
GRANT SELECT, UPDATE ON commerce.support_duty TO :"role";
GRANT SELECT, INSERT ON commerce.support_capacity_receipts, commerce.support_duty_receipts TO :"role";
GRANT SELECT, INSERT, UPDATE(uploaded_bytes) ON commerce.support_usage TO :"role";
GRANT UPDATE ON commerce.support_capacity TO :"role";
GRANT SELECT ON commerce.support_capacity TO :"role";
GRANT EXECUTE ON FUNCTION commerce.support_cutoff(timestamptz), commerce.support_bigrams(text) TO :"role";

GRANT SELECT, INSERT, DELETE, UPDATE(name,purchasing,revision,external_id,note,main_contact_id,tax_id,billing_address) ON commerce.company_records TO :"role";
GRANT USAGE ON SEQUENCE commerce.company_records_id_seq TO :"role";

GRANT SELECT, INSERT ON commerce.catalog_price_receipts TO :"role";

GRANT EXECUTE ON FUNCTION commerce.stock_committed(bigint) TO :"role";

GRANT EXECUTE ON FUNCTION commerce.shipment_items(uuid), commerce.online_stock(bigint,bigint) TO :"role";
GRANT EXECUTE ON FUNCTION commerce.valid_restock_sources(bigint) TO :"role";
GRANT EXECUTE ON FUNCTION commerce.refund_unit_split(bigint,bigint,integer) TO :"role";
GRANT EXECUTE ON FUNCTION commerce.reserve_refund_stock(bigint,bigint,integer) TO :"role";

GRANT SELECT(id,review_state) ON commerce.refund_review TO :"role";
-- Only offline restore may provide the original fulfillment partition.
GRANT SELECT, INSERT(order_id,refund_id,line_id,shipping_id,quantity,net,tax,taxes_by_rate)
 ON commerce.order_refund_allocations TO :"role";
GRANT SELECT ON commerce.order_line_sales, commerce.order_line_fulfillment, commerce.order_line_shipping, commerce.order_shipping_sales TO :"role";

GRANT SELECT, INSERT, UPDATE, DELETE ON commerce.catalogs, commerce.catalog_markets, commerce.catalog_products, commerce.catalog_exclusions, commerce.catalog_price_tiers TO :"role";
GRANT SELECT ON commerce.catalog_price_values TO :"role";
GRANT SELECT ON commerce.company_catalog_assignments TO :"role";
GRANT EXECUTE ON FUNCTION commerce.company_catalog_ids(jsonb) TO :"role";
GRANT EXECUTE ON FUNCTION commerce.replace_catalogs(jsonb) TO :"role";
