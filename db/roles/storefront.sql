-- Least privilege for the Storefront's database role (audit R8 PLT-11).
-- Apply with psql -v schema=public -v role=pw_storefront -f this-file, after creating a fresh LOGIN
-- role with its own password and no other memberships, ownership or SUPERUSER, CREATEDB, CREATEROLE,
-- REPLICATION or BYPASSRLS attributes; or name the role in the migrator's DB_ROLES
-- (storefront=pw_storefront): db-migrator up then re-applies this file after every migration.
-- The Storefront renders merchant Liquid for the public internet. With this role a compromised
-- process reads only what serving a storefront needs (no merchant accounts, sessions, Bridge admin keys,
-- OAuth tokens, billing, Ops, audit or app client secrets) and writes only its own event receipts,
-- traffic counters, challenge nonces, platform events, one-click unsubscribe requests, and what a
-- shopper does: carts, customer accounts, orders with their stock and buyer reviews. It owns nothing and runs no DDL.
-- services/storefront/internal/persistence/postgres/role_test.go checks every Storefront query
-- against these grants. The triggers its writes fire are SECURITY DEFINER, so it needs no trigger rights.
GRANT EXECUTE ON FUNCTION commerce.register_storefront_customer(text) TO :"role";
GRANT USAGE ON SCHEMA :"schema" TO :"role";

GRANT SELECT ON
  :"schema".domains, :"schema".stores, :"schema".store_exit, :"schema".edge_cache_state,
  :"schema".themes, :"schema".theme_files, :"schema".theme_blobs, :"schema".theme_revisions,
  :"schema".theme_revision_files, :"schema".theme_content_objects, :"schema".theme_storage_control,
  :"schema".preview_sessions, :"schema".font_families, :"schema".font_faces, :"schema".inplace_origins
  TO :"role";
-- Never the Bridge admin key, outbound secret or API copy of the storefront secret, the Google refresh token or the review admin key.
GRANT SELECT(container_id) ON :"schema".google_tag_containers TO :"role";

GRANT SELECT(storefront_key) ON :"schema".review_settings TO :"role";
-- Never app client secrets or grant refresh hashes.
-- Intake's app-event check: never application_installations (its config is a sealed callback URL and
-- signing secret) or billing tables, only the views of migration 118 that show what the check needs.
GRANT SELECT ON :"schema".app_event_applications
  TO :"role";

GRANT SELECT, INSERT ON :"schema".event_receipts TO :"role";
GRANT SELECT, INSERT, UPDATE ON :"schema".session_buffer TO :"role";
-- UPDATE only because claiming nonces with FOR UPDATE SKIP LOCKED requires it.
GRANT SELECT, INSERT, DELETE, UPDATE(expires_at) ON :"schema".storefront_challenge_nonces TO :"role";
GRANT INSERT ON :"schema".watermill_platform_events TO :"role";
GRANT USAGE ON SEQUENCE :"schema".watermill_platform_events_offset_seq TO :"role";

GRANT SELECT(enabled) ON :"schema".meta_conversion_settings TO :"role";
GRANT SELECT, INSERT, UPDATE ON :"schema".consent_daily, :"schema".consent_minute_budget TO :"role";
GRANT SELECT ON :"schema".meta_funnel_intake TO :"role";
GRANT SELECT(event_id,visitor,priority,created_at,lease), INSERT(event_id,visitor,priority,payload,expires_at), DELETE ON :"schema".meta_funnel_events TO :"role";
GRANT SELECT, INSERT, UPDATE(n) ON :"schema".checkout_health_counts TO :"role";
-- One-click unsubscribes (notifications.md): insert the sealed credential only (never its state or timestamps);
-- read back only what the duplicate check and the per-store cap need, never the credential. Jobs' public keys.
GRANT INSERT(kind,token_hash,sealed) ON :"schema".oneclick_unsubscribes TO :"role";
GRANT SELECT(kind,token_hash,state) ON :"schema".oneclick_unsubscribes TO :"role";
GRANT SELECT ON :"schema".sealing_key_directory TO :"role";
GRANT SELECT ON :"schema".meta_funnel_receipts TO :"role";

GRANT SELECT(name,content) ON :"schema".site_verification_tags TO :"role";

GRANT SELECT(order_id,template,accepted_at,test) ON :"schema".notification_deliveries TO :"role";

GRANT USAGE ON SCHEMA commerce TO :"role";
GRANT SELECT ON commerce.catalog_settings TO :"role";
GRANT SELECT ON commerce.sale_items, commerce.sale_inventory TO :"role";
GRANT SELECT ON commerce.catalog_prices TO :"role";
GRANT SELECT(version,markets,fx) ON :"schema".store_markets TO :"role";
GRANT SELECT(id,market_id,position,title,free_over,rates,delivery,carriers,enabled) ON :"schema".shipping_options TO :"role";
GRANT SELECT(location_id,active,fulfills_online,rank,pickup_enabled,country_code) ON commerce.stock_locations TO :"role";
GRANT SELECT(owner_id,version,location_unverified) ON commerce.stock_owners TO :"role";
-- Stock leaves a location only through the conditional decrement of an order transaction, and returns
-- when the order is cancelled; every change is written to the movement ledger, which is never read back.
GRANT SELECT(owner_id,location_id,quantity), UPDATE(quantity) ON commerce.stock_balances TO :"role";
GRANT SELECT ON commerce.stock_holds TO :"role";
GRANT INSERT(owner_id,location_id,before_balance,after_balance,owner_total,delta,reason,reference_kind,reference_id) ON commerce.stock_movements TO :"role";
GRANT SELECT ON commerce.review_public_records, commerce.review_public_media TO :"role";
GRANT SELECT, INSERT ON :"schema".customer_signin_events TO :"role";
GRANT SELECT, INSERT, UPDATE(code_hash,customer_id,issued_at,attempts_left) ON :"schema".customer_signin_codes TO :"role";
GRANT SELECT, INSERT, UPDATE(wishlist) ON :"schema".customer_account_bindings TO :"role";
GRANT SELECT, INSERT, DELETE ON :"schema".customer_account_sessions TO :"role";
GRANT SELECT ON commerce.conversion_receipts TO :"role";
GRANT SELECT(source_id,id,source_path,kind,resource_id,target) ON commerce.storefront_redirects TO :"role";
GRANT SELECT(source_id,object_type,object_id,market_id,locale,field,value,revision) ON commerce.translation_fields TO :"role";
GRANT SELECT(product_id,market_id,locale,title_lower,summary_lower,sku_lower) ON commerce.translation_search_texts TO :"role";
GRANT SELECT ON commerce.option_swatches TO :"role";
GRANT SELECT ON commerce.public_metaobjects, commerce.public_metaobject_types, commerce.public_metaobject_fields TO :"role";
GRANT SELECT ON commerce.public_metaobject_edges TO :"role";
GRANT EXECUTE ON FUNCTION commerce.public_metaobject_page(text,text,bigint,boolean,boolean,text,integer),
  commerce.public_metaobject_count(text,text) TO :"role";
GRANT EXECUTE ON FUNCTION commerce.public_metaobject_single_references(text,bigint[],text[]),
  commerce.public_metaobject_reference_stamps(text,text[]) TO :"role";

-- The store's own commerce master: the catalog, content, navigation and settings a storefront shows are
-- read only.
GRANT SELECT ON commerce.store_settings, commerce.products, commerce.product_variants, commerce.product_media, commerce.product_options, commerce.product_option_values, commerce.variant_option_values,
  commerce.product_tags, commerce.product_tag_links,
  commerce.product_brands, commerce.product_brand_links, commerce.collections, commerce.collection_products,
  commerce.content_entries, commerce.menus, commerce.media_files, commerce.tax_rates, commerce.discounts, commerce.discount_codes TO :"role";
GRANT SELECT ON :"schema".store_gateways TO :"role";
-- A shopper's cart, the customer who signs in and the order a checkout places are the Storefront's own
-- writes. An order row is inserted once and afterwards only numbered, cancelled or given its payment
-- method; its lines, shipping lines, discounts, fulfillment plan and events are inserted with it, and a
-- cancellation releases what its lines deducted. Fulfillments and refunds are the merchant's and are
-- read only. A customer changes their own name, email, marketing choice and default addresses; the
-- merchant's note, tags (which discounts match) and metadata are never the Storefront's to update, nor
-- are an order's money, funds state or addresses.
GRANT SELECT, INSERT, UPDATE, DELETE ON commerce.checkout_cart_commits TO :"role";
-- Subject IDs are generated by PostgreSQL, never chosen by a checkout.
REVOKE INSERT ON commerce.customers FROM :"role";
GRANT SELECT, INSERT(email,first_name,last_name,phone,accepts_marketing,tags,metadata),
  UPDATE(first_name,last_name,email,accepts_marketing,default_billing_address_id,default_shipping_address_id,version,updated_at)
  ON commerce.customers TO :"role";
GRANT SELECT, INSERT,
  UPDATE(first_name,last_name,company,address1,address2,city,state,postcode,country_code,phone,updated_at)
  ON commerce.customer_addresses TO :"role";
GRANT SELECT, INSERT,
  UPDATE(number,checkout_id,order_state,stock_state,payment_method,payment_method_title,cancelled_at,version,updated_at)
  ON commerce.orders TO :"role";
GRANT SELECT, INSERT, UPDATE(deducted_qty) ON commerce.order_lines TO :"role";
GRANT SELECT, INSERT ON commerce.order_shipping_lines, commerce.order_discounts, commerce.order_fulfillment_plans,
  commerce.order_notes TO :"role";
GRANT SELECT ON commerce.order_fulfillment_lines, commerce.order_fulfillments, commerce.order_refunds, commerce.order_refund_allocations, commerce.order_line_sales TO :"role";
-- The conversion context of a consenting purchase: inserted once with the order, for Jobs to read and
-- deliver. The Storefront never reads a receipt back, changes one or sets its digest or review note.
GRANT INSERT(order_id,intent_key,action,status,response) ON commerce.order_operation_receipts TO :"role";
-- A provider payment of the store's own checkout: the methods the merchant selected for it, and the
-- payment attempt of one cart's order. The Storefront reads both through these functions only; it has no
-- grant on the payment tables.
GRANT EXECUTE ON FUNCTION commerce.checkout_public_tenders(), commerce.checkout_session_payment(uuid,text) TO :"role";
-- A buyer's review of a purchased product; it returns to moderation whenever it is rewritten.
GRANT SELECT, INSERT, UPDATE(rating,body,status,version,draft_expires_at) ON commerce.review_records TO :"role";
-- Fields whose definition the merchant opened to the storefront: a signed-in customer's own fields in the
-- account center, and product and variant fields on catalog pages. Only the columns those reads need.
GRANT SELECT(id,owner_type,namespace,key,name,value_type,is_list,public_read,filterable,position) ON commerce.native_field_definitions TO :"role";
GRANT SELECT(owner_type,owner_id,values_json) ON commerce.native_metafield_documents TO :"role";

GRANT SELECT(store_id) ON :"schema".store_identity TO :"role";

GRANT SELECT(backend, state, public_base_url) ON :"schema".media_storage_settings TO :"role";

GRANT SELECT(id,handle,title,fields,success_message,status,revision) ON commerce.forms TO :"role";
GRANT EXECUTE ON FUNCTION commerce.submit_form(bigint,bigint,jsonb,text,text,text), commerce.form_receipt(bigint,bigint,jsonb,text,text) TO :"role";

GRANT SELECT(status,created_at,last_error) ON commerce.cdn_purge_outbox TO :"role";
GRANT SELECT, INSERT, UPDATE, DELETE ON :"schema".marketing_subscriptions TO :"role";
GRANT USAGE ON SEQUENCE :"schema".marketing_subscriptions_id_seq TO :"role";
-- Producer transactions may enqueue but cannot inspect credentials or activity.
GRANT SELECT(enabled) ON :"schema".klaviyo_settings TO :"role";
GRANT INSERT(event_id,customer_id,subscription_id,kind,payload), SELECT(event_id) ON :"schema".klaviyo_deliveries TO :"role";
GRANT EXECUTE ON FUNCTION commerce.publish_native_order(text,bigint,uuid,timestamptz,text) TO :"role";

GRANT SELECT, INSERT(discount_id), UPDATE(used) ON commerce.discount_usage TO :"role";
GRANT SELECT, INSERT(discount_id, code_id, order_id, subject_id) ON commerce.discount_redemptions TO :"role";
GRANT INSERT(order_line_id, discount_id, amount_minor, occupied_quantity, is_gift) ON commerce.order_discount_allocations TO :"role";

GRANT SELECT, INSERT, UPDATE ON :"schema".runtime_lease TO :"role";
GRANT EXECUTE ON FUNCTION :"schema".retire_runtime_sessions(text,text,bigint) TO :"role";
GRANT SELECT(quarantined) ON :"schema".store_restore_state TO :"role";

GRANT SELECT(id,request_key,intent,received_at,order_id), INSERT(request_key,intent,statement,locale,market,order_id,matched,customer_event,merchant_event) ON commerce.withdrawal_receipts TO :"role";
GRANT USAGE ON SEQUENCE commerce.withdrawal_receipts_id_seq TO :"role";

GRANT EXECUTE ON FUNCTION commerce.media_image(bigint), commerce.product_images(bigint), commerce.product_cover_url(bigint) TO :"role";
GRANT EXECUTE ON FUNCTION commerce.option_value_names(bigint),commerce.variant_selected_options(bigint) TO :"role";
GRANT SELECT ON commerce.metafield_filter_values TO :"role";

GRANT EXECUTE ON FUNCTION commerce.reauthorize_purchase(uuid,bigint) TO :"role";
GRANT SELECT, UPDATE(updated_at) ON commerce.purchase_settings, commerce.purchase_plans TO :"role";
GRANT SELECT ON commerce.purchase_plan_versions TO :"role";
GRANT SELECT, INSERT, UPDATE(status,version,block_reason,weeks,next_due_at,address,authorization_version,anchor_date,updated_at)
 ON commerce.purchase_contracts TO :"role";
GRANT SELECT, INSERT(contract_id,version,terms,displayed_terms,locale,unit_cap,shipping_cap,total_cap), UPDATE(revoked_at)
 ON commerce.recurring_authorizations TO :"role";
GRANT SELECT, INSERT(contract_id,cycle,due_at,contract_version,authorization_version,status,quote,order_id,checkout_id,block_reason),
 UPDATE(status,block_reason,updated_at) ON commerce.purchase_cycles TO :"role";
GRANT INSERT(id,contract_id,version,cycle,kind,actor,reason) ON commerce.purchase_events TO :"role";

GRANT SELECT, INSERT, UPDATE(mode,needs_reply,resolved,version,last_at) ON commerce.support_conversations TO :"role";
GRANT SELECT, INSERT ON commerce.support_messages TO :"role";
GRANT SELECT, INSERT, UPDATE(expires_at) ON commerce.support_files TO :"role";
GRANT DELETE ON commerce.support_conversations TO :"role";
GRANT SELECT ON :"schema".active_app_extensions TO :"role";
GRANT SELECT(slot,published) ON :"schema".external_app_placements TO :"role";
GRANT SELECT ON commerce.digital_assignments, commerce.digital_delivery, commerce.digital_files, commerce.download_access TO :"role";
GRANT SELECT, INSERT, UPDATE(used) ON commerce.download_grants TO :"role";
GRANT SELECT, INSERT, UPDATE(id,kind,transferred) ON commerce.download_events TO :"role";
GRANT SELECT ON commerce.shared_attachments TO :"role";

GRANT INSERT ON commerce.support_origins TO :"role";
GRANT SELECT, INSERT, UPDATE(uploaded_bytes) ON commerce.support_usage TO :"role";
GRANT SELECT ON commerce.support_capacity TO :"role";
GRANT EXECUTE ON FUNCTION commerce.support_cutoff(timestamptz), commerce.support_bigrams(text) TO :"role";
GRANT INSERT ON commerce.analytics_pending_sessions TO :"role";
GRANT SELECT ON commerce.company_records TO :"role";
GRANT EXECUTE ON FUNCTION commerce.check_purchase_location(bigint,bigint,bigint) TO :"role";

GRANT EXECUTE ON FUNCTION commerce.shipment_items(uuid), commerce.online_stock(bigint,bigint) TO :"role";

GRANT SELECT ON commerce.catalogs, commerce.catalog_markets, commerce.catalog_products, commerce.catalog_exclusions, commerce.catalog_price_tiers TO :"role";
GRANT SELECT ON commerce.catalog_price_values TO :"role";

GRANT EXECUTE ON FUNCTION commerce.company_card_part(bigint) TO :"role";
