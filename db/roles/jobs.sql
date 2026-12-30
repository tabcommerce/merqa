-- Least privilege for the Jobs worker's database role (audit R8 PLT-11, R8-PLT-11-API-JOBS-ROLES).
-- Apply with psql -v schema=public -v role=pw_jobs -f this-file, after creating a fresh LOGIN role
-- with its own password and no other memberships, ownership or SUPERUSER, CREATEDB, CREATEROLE,
-- REPLICATION or BYPASSRLS attributes. The Jobs commands (theme-storage, bridge-controls) use the
-- same role. Or name the role in the migrator's DB_ROLES (jobs=pw_jobs): db-migrator up then makes
-- the role's privileges exactly this file after every migration, which a live database needs,
-- because grants name tables and columns and a new one is refused until it is here.
-- Jobs sweeps every store (Bridge calls, billing, regional publication, retention), so it reads and
-- writes many tables. What the role takes away: ownership and DDL (no CREATE, ALTER, DROP or
-- TRUNCATE; migrations run as the owner through db-migrator); accounts' password hashes, sessions,
-- Ops staff and their sessions, team records, account codes, payment and OAuth connections
-- and integration request receipts; and the credential hashes of app clients, app grants,
-- integration tokens, developer grants and authorization codes. It still opens the Bridge keys, the
-- sealed Google, review, notification and Ops settings it needs to do its sweeps.
-- services/jobs/internal/persistence/postgres/role_test.go checks every Jobs query, the triggers its
-- writes fire, River and the event log against these grants.
GRANT SELECT ON :"schema".app_event_applications TO :"role";
GRANT USAGE ON SCHEMA :"schema" TO :"role";

GRANT SELECT, DELETE ON
  :"schema".theme_creation_receipts, :"schema".theme_revisions
  TO :"role";
GRANT SELECT, INSERT, DELETE ON
  :"schema".event_consumptions,
  :"schema".theme_gc_candidates,
  :"schema".theme_publications
  TO :"role";
GRANT SELECT, INSERT, UPDATE, DELETE ON
  :"schema".app_event_deliveries, :"schema".audit_events, :"schema".event_quarantine,
  :"schema".notification_deliveries, :"schema".preview_sessions, :"schema".review_deliveries, :"schema".runtime_manifests,
  :"schema".session_drops, :"schema".theme_blobs, :"schema".theme_content_objects
  TO :"role";
GRANT SELECT, INSERT, UPDATE ON
  :"schema".billing_entitlement_observations,
  :"schema".billing_lifecycle,
  :"schema".edge_cache_state,
  :"schema".merchant_media_retention,
  :"schema".merchant_media_usage,
  :"schema".store_job_status,
  :"schema".store_runtime,
  :"schema".theme_publication_pins,
  :"schema".theme_snapshots
  TO :"role";
GRANT SELECT, INSERT ON
  :"schema".ops_audit_events, :"schema".runtime_manifest_files
  TO :"role";
GRANT SELECT, UPDATE, DELETE ON
  :"schema".merchant_media_uploads,
  :"schema".oneclick_unsubscribes, :"schema".session_buffer, :"schema".theme_uploads
  TO :"role";
-- Jobs publishes its sealing public keys for the central Storefront (notifications.md "One-click unsubscribe").
GRANT SELECT, INSERT, UPDATE ON :"schema".sealing_key_directory TO :"role";
GRANT SELECT, UPDATE ON
  :"schema".regional_assignments,
  :"schema".store_markets,
  :"schema".theme_schedules,
  :"schema".theme_storage_control
  TO :"role";
GRANT SELECT ON
  :"schema".application_installations,
  :"schema".review_settings, :"schema".store_exit, :"schema".stores, :"schema".themes
  TO :"role";
GRANT SELECT ON
  :"schema".domains,
  :"schema".email_feedback_settings,
  :"schema".email_suppressions,
  :"schema".font_faces,
  :"schema".font_families,
  :"schema".feed_id_rules,
  :"schema".google_tag_containers,
  :"schema".inplace_origins,
  :"schema".memberships,
  :"schema".notification_template_texts,
  :"schema".notification_settings,
  :"schema".notification_templates,
  :"schema".ops_settings,
  :"schema".regional_nodes,
  :"schema".shipping_options,
  :"schema".starter_release_files,
  :"schema".theme_body_references,
  :"schema".theme_catalog_release_files,
  :"schema".theme_catalog_releases,
  :"schema".theme_exit_provenance,
  :"schema".theme_files,
  :"schema".theme_origins,
  :"schema".theme_revision_files,
  :"schema".theme_upload_files
  TO :"role";

-- Retention can read receipt keys and age; the body hash belongs to intake.
GRANT SELECT(event_id,received_at), DELETE ON :"schema".event_receipts TO :"role";
-- Expired Merqa Host ticket ids (host-sso.md); the control plane's key is not Jobs' to read.
GRANT SELECT(jti,expires_at), DELETE ON :"schema".host_sso_tickets TO :"role";
-- Who owns a store, for billing mail: never a password hash or sign-in counters.
GRANT SELECT(id,email,name) ON :"schema".users TO :"role";
-- App installations are reconciled and ended here; client secrets and refresh hashes stay with the API.
-- Pruning expired CLI sign-ins: the keys and expiry, never the access or refresh hashes.
GRANT SELECT(id,revoked,expires_at), DELETE ON :"schema".developer_grants TO :"role";
GRANT SELECT(device_hash,expires_at), DELETE ON :"schema".developer_attempts TO :"role";

-- Updates only of the columns Jobs maintains: it cannot rename or un-suspend a store, change its
-- storefront password text, rewrite or re-version a theme, or repoint a connection's site URL.
-- Locking rows FOR UPDATE needs one of these columns, not the whole table.
GRANT UPDATE(billing_paused,password_enabled,password_token) ON :"schema".stores TO :"role";
GRANT UPDATE(role,updated_at) ON :"schema".themes TO :"role";
GRANT UPDATE(scan_page) ON :"schema".review_settings TO :"role";
-- A promoted key rotation keeps the store's in-place origin pin valid (PromoteConnectionRotation).
GRANT UPDATE(connection_updated_at) ON :"schema".inplace_origins TO :"role";
-- Its trigger re-marks the host's domain row (SET kind=kind), whose trigger upserts the edge host record.
GRANT UPDATE(kind) ON :"schema".domains TO :"role";

GRANT UPDATE(phase,completed_at,last_error) ON :"schema".store_exit TO :"role";
GRANT UPDATE(warning_at,warning_event_id,desired_state,config,revision,updated_at) ON :"schema".application_installations TO :"role";

-- Trigger bodies run with the caller's rights: Jobs' writes to stores, themes,
-- review_settings and the regional tables mark edge_cache_state and
-- regional_assignments.
GRANT USAGE ON SEQUENCE :"schema".regional_config_revision_seq TO :"role";

-- River: Jobs runs the client (leader election, fetching, completing, retries, maintenance).
-- MAINTAIN because River's leader reindexes river_job's indexes daily (REINDEX INDEX CONCURRENTLY);
-- dropping an index left by a reindex cancelled during shutdown still needs the owner.
GRANT SELECT, INSERT, UPDATE, DELETE, MAINTAIN ON :"schema".river_job TO :"role";
GRANT SELECT, INSERT, UPDATE, DELETE ON :"schema".river_leader, :"schema".river_queue TO :"role";
GRANT USAGE ON SEQUENCE :"schema".river_job_id_seq TO :"role";

-- The event log admits only narrow projections of committed changes.
GRANT EXECUTE ON FUNCTION commerce.publish_job_changes(text,bigint[]) TO :"role";
GRANT SELECT, DELETE ON :"schema".watermill_platform_events TO :"role";
GRANT SELECT, INSERT, UPDATE ON :"schema".watermill_offsets_platform_events TO :"role";

GRANT SELECT, UPDATE(state,last_error) ON :"schema".meta_conversion_settings TO :"role";
GRANT SELECT, INSERT(event_id,order_id,event_time,state,last_error),
  UPDATE(state,last_error,attempts,updated_at), DELETE ON :"schema".meta_conversion_deliveries TO :"role";

GRANT SELECT, UPDATE(attempts,due_at,lease), DELETE ON :"schema".meta_funnel_events TO :"role";
GRANT SELECT, INSERT, UPDATE(sent), DELETE ON :"schema".meta_funnel_daily TO :"role";
GRANT SELECT, INSERT, UPDATE(n), DELETE ON :"schema".checkout_health_counts TO :"role";

GRANT SELECT, INSERT, DELETE ON :"schema".meta_funnel_receipts TO :"role";

-- Jobs claims and settles authorized comparisons, and prunes the expired diagnostics.

GRANT SELECT(id,destination,market_id,language,object_id,published_key,published_source_id,file_hash,file_size,generated_at,validated_at),
  UPDATE(object_id,published_key,published_source_id,file_hash,file_size,source_site,items,generated_at,validated_at,error_code)
  ON :"schema".product_feed_links TO :"role";

GRANT SELECT(id,name,content) ON :"schema".site_verification_tags TO :"role";

-- Billing reclaims only provider metadata. The proof and the original reservation time belong to the API.
GRANT SELECT(host,phase,provider_id,check_revision,checking_until,reclaiming),
 UPDATE(phase,provider_id,provider_status,ssl_status,records,last_error,checked_at,check_revision,checking_until,reclaiming) ON :"schema".custom_domains TO :"role";
GRANT DELETE, UPDATE(is_primary) ON :"schema".domains TO :"role";

GRANT SELECT, DELETE ON :"schema".expired_unverified_signups TO :"role";

GRANT SELECT, INSERT(object_id,file_hash,attempted_at), UPDATE(ticket,attempted_at), DELETE
  ON :"schema".product_feed_reclaims TO :"role";

GRANT USAGE ON SCHEMA commerce TO :"role";
GRANT SELECT(location_id,rank,active,fulfills_online,pickup_enabled,country_code,name,address_fields) ON commerce.stock_locations TO :"role";
GRANT SELECT ON commerce.stock_identities, commerce.inventory_operation_receipts TO :"role";
GRANT SELECT, INSERT(owner_id,location_id,before_balance,after_balance,owner_total,delta,reason,reference_kind,reference_id) ON commerce.stock_movements TO :"role";
GRANT SELECT(owner_id,version,location_unverified,inventory_id) ON commerce.stock_owners TO :"role";
-- The native checkout relay deducts a paid order's units; it never creates or deletes a balance.
GRANT SELECT(owner_id,location_id,quantity), UPDATE(quantity) ON commerce.stock_balances TO :"role";
GRANT SELECT(command_id,owner_id,location_id,expected_version,expected_stock,delta,digest,state,inventory_id) ON commerce.stock_commands TO :"role";
GRANT SELECT, UPDATE (generated, status, failure, updated_at) ON commerce.discount_code_batches TO :"role";
GRANT INSERT ON commerce.discount_codes TO :"role";
GRANT USAGE ON SEQUENCE commerce.discount_codes_id_seq TO :"role";
GRANT SELECT ON commerce.discounts, commerce.discount_codes TO :"role";
GRANT SELECT(version) ON commerce.catalog_settings TO :"role";
GRANT SELECT ON commerce.sale_items, commerce.sale_inventory TO :"role";
GRANT SELECT(catalog_id,sale_item_id,price_minor,compare_at_minor,price_version) ON commerce.catalog_prices TO :"role";
GRANT SELECT(term_id,published,revision) ON commerce.collection_publications TO :"role";
GRANT SELECT(concrete_id,market,currency,scale,starts_at,ends_at,tax_basis,unit_minor) ON commerce.price_intervals TO :"role";
GRANT SELECT(provider,live,status,provider_account_id,charges_enabled,bound_at,updated_at) ON :"schema".store_payment_connections TO :"role";
GRANT SELECT(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,provider_order,payment_reference,currency,captured_minor,original_lines,recorded_at,woo_order_id,disputes,currency_scale) ON commerce.payment_capture_history TO :"role";
GRANT SELECT(id,receipt_id,actor_id,amount_minor,prior_refunded,lines,kind,state,refund_reference,woo_refund_id,created_at) ON commerce.payment_refund_history TO :"role";
GRANT SELECT ON :"schema".exit_payment_facts TO :"role";
GRANT INSERT ON commerce.price_intervals TO :"role";
GRANT SELECT(event_id,digest,topic,body,created_at,state,due_at,job_id,last_turn,recheck_resolved,recheck_attempts), UPDATE(state,due_at,job_id,last_turn,wake_hash,recheck_attempts)
  ON commerce.payment_outbox TO :"role";
GRANT SELECT(event_id,consumer,digest), INSERT(event_id,consumer,digest)
  ON commerce.payment_outbox_receipts TO :"role";
GRANT SELECT ON commerce.jobs_payment_refund_history, commerce.payment_refund_work, commerce.payment_hold_work TO :"role";
GRANT SELECT(epoch,drained) ON commerce.payment_drain_status TO :"role";
-- Beyond the projection columns, a privacy erasure blanks a subject's review into an expired private draft.
GRANT SELECT, INSERT, UPDATE(version,purchase_binding,import_key,status,rating,body,title,author,author_email,verified,draft_expires_at), DELETE ON commerce.review_records TO :"role";
GRANT SELECT, UPDATE(state,lease_token,lease_until,attempts,retry_at,actual_bytes,actual_sha256,approved_version,gc_after,staging_cleaned,output_cleaned), DELETE ON commerce.review_media_uploads TO :"role";
GRANT DELETE, SELECT(attempted_at) ON :"schema".customer_signin_events TO :"role";
-- A privacy erasure names an account by Woo source and customer ID and a checkout recovery by its email.
-- It deletes whole rows and never reads an address, code, session or token hash.
GRANT DELETE, SELECT(source_id,customer_id,issued_at) ON :"schema".customer_signin_codes TO :"role";
GRANT DELETE, SELECT(expires_at) ON :"schema".customer_account_sessions TO :"role";
GRANT SELECT, DELETE ON :"schema".customer_account_bindings TO :"role";
GRANT SELECT(source_id,id,email,lines,state,version,created_at,mutated_at,expires_at), DELETE ON commerce.recovery_generations TO :"role";
GRANT SELECT ON commerce.conversion_receipts, commerce.storefront_redirect_versions, commerce.storefront_redirects, commerce.translation_fields TO :"role";
GRANT SELECT(day,market,shown,accepted,rejected) ON :"schema".consent_daily TO :"role";
GRANT SELECT, INSERT, UPDATE(sessions,cart_sessions,checkout_sessions) ON commerce.analytics_session_buckets TO :"role";
GRANT SELECT, INSERT, DELETE ON commerce.product_feed_id_claims TO :"role";
-- Claim only the sealed letter. Storefront alone issues codes, spends guesses and charges intake.
GRANT SELECT(source_id,review_id,operation_key,fingerprint,result), DELETE ON commerce.review_moderation_receipts TO :"role";
-- Removing a migration installation clears its disposable run through the revocation trigger.
GRANT SELECT, INSERT(singleton), UPDATE(used_rows,used_bytes) ON commerce.extension_usage TO :"role";
GRANT SELECT(id,type,name,storefront_access,revision,created_at,updated_at) ON commerce.metaobject_definitions TO :"role";
GRANT SELECT(id,definition_id,key,name,value_type,public,required,is_list,filterable,created_at) ON commerce.custom_field_definitions TO :"role";
GRANT SELECT(id,definition_id,handle,status,values_json,revision,deleted_at,created_at,updated_at) ON commerce.metaobject_entries TO :"role";
GRANT SELECT ON commerce.company_records TO :"role";
GRANT SELECT(copy_to_order,targets,choices,id,owner_type,namespace,key,name,value_type,is_list,external_app_id,merchant_editable,created_at,filterable,position,public_read,revision,updated_at) ON commerce.native_field_definitions TO :"role";
GRANT SELECT(id,source_id,owner_type,owner_id,owner_key,values_json,revision,created_at,updated_at) ON commerce.native_metafield_documents TO :"role";
GRANT SELECT(field_id,target_definition_id) ON commerce.custom_reference_targets TO :"role";
GRANT SELECT(operation,idempotency_key,request_digest,result_id,result_revision,expires_at,result_json) ON commerce.custom_data_commands TO :"role";
-- The privacy worker can only erase an exact customer document and its patch receipts.
GRANT EXECUTE ON FUNCTION commerce.erase_customer_custom_data(uuid,bigint) TO :"role";
GRANT SELECT, INSERT(request_id,state,reason), UPDATE(state,reason,generation,verified_generation,build_format,lease_until,attempts,retry_at,manifest_sha256,archive_bytes,archive_files,ready_at,expires_at) ON commerce.exit_archives TO :"role";
GRANT SELECT, INSERT, UPDATE(gc_after), DELETE ON commerce.exit_archive_objects TO :"role";
-- Jobs carries out erasure requests; only the API's owner routes create them.
GRANT SELECT, UPDATE(state,email,customer_source_id,customer_id,review_source,review_after,lease_token,lease_until,attempts,retry_at,scanned_at,completed_at) ON commerce.privacy_erasures TO :"role";
GRANT SELECT(checkout_id,quote_revision,attempt_id,source,generation,origin_installation,frozen_quote,inventory_identity,location_phase,consent_subject,consent_version,consent_purpose,consent_granted,cart_change_id,abandon_at,abandoned_at,provider,mode,merchant,connection_generation,provider_ref,woo_order_id,order_version,funds,stock,projection,eligibility,version,created_at,woo_site,woo_signer) ON commerce.checkout_attempts TO :"role";
GRANT SELECT(checkout_id,quote_revision,attempt_id,operation,expected_version,actor,actor_id,reason,expected_holds,expected_order_version,original_receipt,state,created_at,completed_at,command_id,lease_until,native_permit_hash,native_claimed), UPDATE(native_claimed) ON commerce.checkout_commands TO :"role";

GRANT SELECT(source_id,checkout_id,revision,generation,change_id,selection,quote_digest,quote,quote_expires,changed_at,abandon_at,recovery_id,announced_change,announced_consent,announced_at,preference_at,consent_version,marketing,consent_expires) ON commerce.checkout_cart_commits TO :"role";
GRANT EXECUTE ON FUNCTION commerce.publish_checkout_abandonment() TO :"role";
GRANT SELECT ON commerce.checkout_marketing_facts TO :"role";
GRANT SELECT(completion_due,completion_claim,native_completed_at),UPDATE(completion_due,completion_claim) ON commerce.checkout_attempts TO :"role";
GRANT EXECUTE ON FUNCTION commerce.checkout_fulfillment_source(uuid),commerce.record_checkout_fulfillment(uuid,jsonb,timestamptz) TO :"role";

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
  commerce.stock_documents,
  commerce.stock_document_lines,
  commerce.orders,
  commerce.order_lines,
  commerce.order_shipping_lines,
  commerce.order_discounts,
  commerce.order_fulfillment_plans,
  commerce.stock_restock_pending,
  commerce.order_returns,
  commerce.order_refunds,
  commerce.order_notes,
  commerce.order_operation_receipts,
  commerce.order_return_lines TO :"role";

GRANT SELECT ON commerce.order_fulfillments, commerce.order_fulfillment_lines TO :"role";
-- Online checkout replaces holds. Only offline restore sets original UUIDs
-- and creation times. Store export reads the reservation facts as Jobs.
GRANT SELECT, INSERT(order_id,checkout_id,owner_id,location_id,quantity,expires_at), DELETE ON commerce.stock_holds TO :"role";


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

GRANT SELECT, UPDATE(state, copy_cursor, previous) ON :"schema".media_storage_settings TO :"role";

GRANT SELECT ON commerce.forms, commerce.form_versions TO :"role";
GRANT SELECT, UPDATE(mail_state) ON commerce.form_submissions TO :"role";

GRANT SELECT ON commerce.shipping_labels, :"schema".shipping_provider_connections TO :"role";
GRANT UPDATE(status, provider_shipment_id, tracking_number, failure, receipt, updated_at) ON commerce.shipping_labels TO :"role";

GRANT SELECT, UPDATE(status,attempts,next_attempt_at,last_error), DELETE ON commerce.cdn_purge_outbox TO :"role";
GRANT SELECT ON :"schema".klaviyo_settings TO :"role";
GRANT SELECT, INSERT, UPDATE, DELETE ON :"schema".klaviyo_deliveries TO :"role";

GRANT SELECT(id,email,customer_id,confirmed_at,requested_at,unsubscribe_digest) ON :"schema".marketing_subscriptions TO :"role";
-- Lock a confirmed identity in the transaction that admits its visitor event.
GRANT UPDATE(customer_id) ON :"schema".marketing_subscriptions TO :"role";
GRANT SELECT ON commerce.migrator_receipts TO :"role";
GRANT EXECUTE ON FUNCTION commerce.publish_settled_checkout(bigint) TO :"role";

GRANT SELECT ON commerce.discount_usage, commerce.discount_redemptions, commerce.order_discount_allocations TO :"role";
GRANT UPDATE(refunded_minor) ON commerce.order_discount_allocations TO :"role";

GRANT SELECT, INSERT, UPDATE ON :"schema".runtime_lease TO :"role";
GRANT EXECUTE ON FUNCTION :"schema".retire_runtime_sessions(text,text,bigint) TO :"role";
GRANT SELECT, UPDATE(mail_pending) ON commerce.payment_reconciliation_findings TO :"role";
GRANT SELECT(version, dirty) ON :"schema".schema_migrations TO :"role";
GRANT SELECT(quarantined) ON :"schema".store_restore_state TO :"role";
GRANT SELECT ON commerce.withdrawal_receipts TO :"role";

GRANT EXECUTE ON FUNCTION commerce.media_image(bigint), commerce.product_images(bigint), commerce.product_cover_url(bigint) TO :"role";
GRANT EXECUTE ON FUNCTION commerce.option_value_names(bigint),commerce.variant_selected_options(bigint) TO :"role";
GRANT SELECT(id,state,token_id,client_id,metadata,purge_at,metafield_namespace,credential_state,scopes) ON :"schema".external_apps TO :"role";
GRANT EXECUTE ON FUNCTION commerce.purge_app_fields() TO :"role";
GRANT EXECUTE ON FUNCTION commerce.erase_customer_order_fields(uuid,bigint) TO :"role";
GRANT EXECUTE ON FUNCTION commerce.erase_guest_order_fields(uuid,uuid) TO :"role";

GRANT SELECT, UPDATE(updated_at) ON commerce.purchase_settings, commerce.purchase_plans TO :"role";
GRANT SELECT ON commerce.purchase_plan_versions, commerce.recurring_authorizations TO :"role";
GRANT SELECT, UPDATE(status,version,block_reason,next_due_at,updated_at) ON commerce.purchase_contracts TO :"role";
GRANT SELECT, INSERT(contract_id,cycle,due_at,contract_version,authorization_version,status,notice_quote,notice_at,notice_receipt,notice_deadline,quote,intent,order_id,checkout_id,block_reason,lease_id,lease_until,next_check_at),
 UPDATE(status,notice_quote,notice_at,notice_receipt,notice_deadline,quote,intent,order_id,checkout_id,block_reason,lease_id,lease_until,next_check_at,updated_at) ON commerce.purchase_cycles TO :"role";
GRANT SELECT, INSERT(id,contract_id,version,cycle,kind,actor,reason), UPDATE(published_at,mail_done_at,mail_lease_until) ON commerce.purchase_events TO :"role";
GRANT EXECUTE ON FUNCTION commerce.checkout_session_payment(uuid,text),commerce.publish_native_order(text,bigint,uuid,timestamptz,text) TO :"role";

GRANT SELECT, DELETE ON commerce.support_conversations, commerce.support_messages TO :"role";
GRANT SELECT, DELETE, UPDATE(retry_at) ON commerce.support_files TO :"role";
GRANT SELECT, UPDATE, DELETE ON commerce.support_wake TO :"role";
GRANT SELECT(id,scopes,revoked_at,deleted_at,expires_at,kind,user_id,revision) ON :"schema".integration_tokens TO :"role";
GRANT SELECT ON :"schema".theme_revision_placements, :"schema".external_app_placements, :"schema".external_app_releases TO :"role";
GRANT SELECT ON commerce.digital_product_offers, commerce.digital_item_offers, commerce.digital_product_files, commerce.digital_item_files TO :"role";
GRANT SELECT ON commerce.digital_assignments, commerce.digital_delivery, commerce.digital_files, commerce.download_access, commerce.download_grants, commerce.download_events TO :"role";
GRANT DELETE ON commerce.digital_files TO :"role";
GRANT UPDATE(kind,ip,agent) ON commerce.download_events TO :"role";
GRANT UPDATE(used) ON commerce.download_grants TO :"role";
-- Renewals freeze the same file assignments as orders placed at checkout.
GRANT INSERT(line_id,file_id,max_downloads,lifetime_days,accepted_text) ON commerce.download_grants TO :"role";
GRANT UPDATE(storage_state) ON commerce.digital_files TO :"role";
GRANT SELECT ON commerce.order_attachments TO :"role";

GRANT SELECT ON commerce.support_origins, commerce.support_records, commerce.support_duty TO :"role";
GRANT SELECT, UPDATE ON commerce.support_waiting, commerce.support_duty_tokens TO :"role";
GRANT SELECT, INSERT, DELETE ON commerce.support_daily TO :"role";
GRANT SELECT, INSERT, UPDATE, DELETE ON commerce.support_usage TO :"role";
GRANT SELECT ON commerce.support_capacity TO :"role";
GRANT EXECUTE ON FUNCTION commerce.support_cutoff(timestamptz), commerce.support_bigrams(text) TO :"role";
GRANT SELECT(started_at), DELETE ON commerce.analytics_pending_sessions, commerce.analytics_conversions TO :"role";

GRANT SELECT ON commerce.catalog_price_receipts TO :"role";

GRANT EXECUTE ON FUNCTION commerce.shipment_items(uuid), commerce.online_stock(bigint,bigint) TO :"role";
GRANT EXECUTE ON FUNCTION commerce.restock_ready(bigint,uuid) TO :"role";
GRANT EXECUTE ON FUNCTION commerce.valid_restock_sources(bigint) TO :"role";
GRANT EXECUTE ON FUNCTION commerce.refund_unit_split(bigint,bigint,integer) TO :"role";
GRANT EXECUTE ON FUNCTION commerce.reserve_refund_stock(bigint,bigint,integer) TO :"role";

GRANT SELECT(event_id,version_conflict) ON commerce.refund_review TO :"role";
-- Only offline restore may provide the original fulfillment partition.
GRANT SELECT, INSERT(order_id,refund_id,line_id,shipping_id,quantity,net,tax,taxes_by_rate)
 ON commerce.order_refund_allocations TO :"role";
GRANT SELECT ON commerce.order_line_sales, commerce.order_line_fulfillment, commerce.order_shipping_sales TO :"role";

GRANT SELECT, INSERT, UPDATE, DELETE ON commerce.media_cleanup TO :"role";

GRANT SELECT ON commerce.catalogs, commerce.catalog_markets, commerce.catalog_products, commerce.catalog_exclusions, commerce.catalog_price_tiers TO :"role";
GRANT SELECT ON commerce.catalog_price_values TO :"role";

GRANT EXECUTE ON FUNCTION commerce.company_card_part(bigint) TO :"role";
