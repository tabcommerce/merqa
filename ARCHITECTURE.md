# Merqa architecture

Merqa runs one store per instance. The same server and database model apply to self-hosted
and managed stores. Start with the [build guide](docs/self-hosting/build-from-source.md)
or the [service configuration](services/server/README.md).

## 1. Processes and origins

`merqa-server serve` assembles the API, storefront and background workers.
The default role is `all`. Separate `web` and `worker` roles can share the same store
database. A runtime lease fences competing processes. Standby instances return 503
until they acquire the lease.

| Component | Responsibility |
|---|---|
| [API](services/api/README.md) | Admin requests, integrations, authentication and writes |
| [Storefront](services/storefront/README.md) | Public pages, cart, checkout, accounts and theme data |
| [Jobs](services/jobs/README.md) | Queued work, retries, reconciliation and maintenance |
| Payment subprocess | Opens sealed provider credentials with a dedicated database role and uses merchant accounts |
| Theme renderer | Validates and renders templates from serialized input over the [renderer protocol](packages/go/themeproto/) |
| [Migrator](services/db-migrator/README.md) | Applies versioned schema changes and role grants |

The server builds independently. Running a store also requires a compatible compiled
Admin and renderer. The theme CLI runs on the developer's machine. See the
[license for binary components](LICENSE-BINARIES).

The shop serves Admin at /admin and dispatches APIs by path on the canonical origin.
The server restricts executable storefront scripts and isolates editor frames.
See the [host contract](packages/contracts/admin-host.md) for the trust boundary.

## 2. Store identity and writes

PostgreSQL owns catalog records, custom data, customers, inventory, orders, taxes,
markets, translations, themes and the financial ledger. Object storage holds media. Private download bodies live in the shared
`<ASSETS_DIR>.private/downloads` directory outside the web root. PostgreSQL
tracks file identity, integrity, ownership and limits.
`store init` writes the instance UUID to `public.store_identity`. Startup checks
`MERQA_STORE_ID` when supplied. The UUID binds export manifests, object prefixes and
payment identities. Requests cannot select another store.

Go computes totals, discounts, tax, shipping and stock changes. Use transactions for
coupled changes, expected versions for concurrent edits and idempotency keys for
retries. Resolve uncertain outcomes against durable records. Release transactions,
row locks and advisory locks before provider or object storage calls.

## 3. PostgreSQL

### Schemas and roles

The `commerce` schema holds native commerce data. Unqualified names below belong to
`public`. Grants in [db/roles](db/roles/) limit each service to its own operations.
The [database guide](db/README.md) covers migrations and rollback.

### Table inventory

Each logical table in [the schema](db/schema.sql) appears once. Attached partitions
belong to their parent. Table presence alone does not imply an active feature.
For export membership and exclusions see the [migration bundle contract](packages/contracts/merchant-admin.md).

<!-- platform-tables:start -->

| Family | Tables |
|---|---|
| Discounts | `commerce.discounts`, `commerce.discount_codes`, `commerce.discount_code_batches`, `commerce.discount_usage`, `commerce.discount_redemptions`, `commerce.order_discount_allocations` |
| Store settings and taxes | `commerce.store_settings`, `commerce.tax_rates` |
| Catalog | `commerce.products`, `commerce.product_media`, `commerce.product_options`, `commerce.product_option_values`, `commerce.variant_option_values`, `commerce.product_variants`, `commerce.product_brands`, `commerce.product_brand_links`, `commerce.product_tags`, `commerce.product_tag_links`, `commerce.collections`, `commerce.collection_products` |
| Order attachment history | `commerce.order_attachments` (private objects, customer access through a restricted view) |
| Private digital delivery | `commerce.digital_files`, `commerce.digital_product_offers`, `commerce.digital_item_offers`, `commerce.digital_product_files`, `commerce.digital_item_files`, `commerce.download_grants`, `commerce.download_events` |
| Content, media and customers | `commerce.content_entries`, `commerce.menus`, `commerce.media_files`, `commerce.media_cleanup`, `commerce.theme_media`, `commerce.store_brand_media`, `commerce.metafield_media`, `commerce.swatch_media`, `media_storage_settings`, `commerce.company_records`, `commerce.company_catalog_assignments`, `commerce.customers`, `commerce.customer_addresses` |
| Stock holds and movements | `commerce.stock_holds`, `commerce.stock_movements`, `commerce.stock_documents`, `commerce.stock_document_lines`, `commerce.inventory_operation_receipts` |
| Orders | `commerce.orders`, `commerce.order_lines`, `commerce.order_shipping_lines`, `commerce.order_discounts`, `commerce.order_fulfillment_plans`, `commerce.order_fulfillments`, `commerce.order_fulfillment_lines`, `commerce.order_returns`, `commerce.order_refunds`, `commerce.order_refund_allocations`, `commerce.order_notes`, `commerce.order_operation_receipts`, `commerce.order_return_lines`, `commerce.withdrawal_receipts` |
| Captures and refunds | `commerce.payment_captures`, `commerce.payment_refunds` |
| Cache invalidation | `commerce.cdn_purge_outbox` |
| Payment reconciliation | `commerce.payment_reconciliation_runs`, `commerce.payment_reconciliation_findings` |
| Ledger events | `commerce.payment_outbox`, `commerce.payment_outbox_receipts` |
| Search projections | `commerce.translation_search_texts` |
| Customer service | `commerce.support_conversations`, `commerce.support_messages`, `commerce.support_files`, `commerce.support_wake`, `commerce.support_settings_receipts`, `commerce.support_duty`, `commerce.support_duty_receipts`, `commerce.support_duty_tokens`, `commerce.support_waiting`, `commerce.support_origins`, `commerce.support_records`, `commerce.support_daily`, `commerce.support_capacity`, `commerce.support_capacity_receipts`, `commerce.support_usage` |
| Forms | `commerce.forms`, `commerce.form_versions`, `commerce.form_submissions` |
| Reviews | `commerce.review_records`, `commerce.review_moderation_receipts`, `commerce.review_media_uploads`, `review_settings`, `review_deliveries`, `oneclick_unsubscribes` |
| Custom data | `commerce.metaobject_definitions`, `commerce.custom_field_definitions`, `commerce.metaobject_entries`, `commerce.custom_data_commands`, `commerce.custom_reference_targets`, `commerce.custom_reference_edges`, `commerce.custom_text_index`, `commerce.native_field_definitions`, `commerce.native_metafield_documents`, `commerce.metafield_filter_values` |
| Storefront content | `commerce.conversion_receipts`, `commerce.storefront_redirect_versions`, `commerce.storefront_redirects`, `commerce.storefront_redirect_receipts`, `commerce.translation_fields` |
| Analytics | `commerce.analytics_session_buckets`, `commerce.analytics_pending_sessions`, `commerce.analytics_conversions`, `consent_daily`, `consent_minute_budget`, `session_buffer`, `session_drops` |
| Staff and identity | `users`, `sessions`, `account_codes`, `account_mail_limits`, `memberships`, `team_members`, `team_invitations`, `team_roles`, `developer_attempts`, `developer_grants`, `developer_refresh_history`, `host_sso_keys`, `host_sso_tickets` |
| Store lifecycle | `store_identity`, `store_restore_state`, `runtime_lease`, `stores`, `store_job_status`, `audit_events`, `sealing_key_directory` |
| Shipping and markets | `shipping_options`, `commerce.shipping_labels`, `shipping_provider_connections`, `store_markets` |
| Themes and fonts | `themes`, `theme_files`, `theme_blobs`, `theme_revisions`, `theme_revision_files`, `theme_revision_placements`, `theme_uploads`, `theme_upload_files`, `theme_origins`, `theme_exit_provenance`, `theme_publications`, `theme_publication_pins`, `theme_schedules`, `theme_creation_receipts`, `theme_snapshots`, `theme_content_objects`, `theme_write_limits`, `theme_gc_candidates`, `theme_storage_control`, `theme_catalog_entries`, `theme_catalog_releases`, `theme_catalog_release_files`, `starter_releases`, `starter_release_files`, `preview_sessions`, `font_families`, `font_faces` |
| Domains | `domains`, `custom_domains`, `site_verification_tags`, `storefront_challenge_nonces` |
| Marketing and Klaviyo | `marketing_subscriptions`, `klaviyo_settings`, `klaviyo_deliveries` |
| Webhooks | `application_installations`, `app_event_deliveries` |
| Integration API | `integration_tokens`, `integration_limits`, `integration_requests` |
| External apps | `external_apps`, `external_app_codes`, `external_app_directory`, `external_app_releases`, `external_app_placements`, `external_app_online_access` |
| Notifications | `notification_settings`, `notification_templates`, `notification_template_texts`, `notification_deliveries`, `email_feedback_settings`, `email_suppressions` |
| Feeds and tracking | `commerce.product_feed_id_claims`, `product_feed_reclaims`, `google_tag_containers`, `feed_id_rules`, `feed_id_reports`, `tracking_import_reports` |
| Meta conversions | `meta_conversion_settings`, `meta_conversion_deliveries`, `meta_funnel_events`, `meta_funnel_receipts`, `meta_funnel_daily` |
| Imports | `migrator_runs`, `commerce.migrator_receipts` |
| Inventory locations and balances | `commerce.stock_locations`, `commerce.stock_identities`, `commerce.stock_owners`, `commerce.stock_balances`, `commerce.stock_commands`, `commerce.stock_restock_pending` |
| Catalog prices | `commerce.sale_items`, `commerce.catalog_settings`, `commerce.catalogs`, `commerce.catalog_products`, `commerce.catalog_markets`, `commerce.catalog_exclusions`, `commerce.catalog_prices`, `commerce.catalog_price_tiers`, `commerce.catalog_price_receipts`, `commerce.price_intervals` |
| Collection publication | `commerce.collection_publications` |
| Checkout | `commerce.checkout_attempts`, `commerce.checkout_commands`, `commerce.checkout_cart_commits`, `commerce.recovery_sessions`, `commerce.recovery_generations` |
| Physical replenishment | `commerce.purchase_settings`, `commerce.purchase_plans`, `commerce.purchase_plan_versions`, `commerce.purchase_contracts`, `commerce.recurring_authorizations`, `commerce.purchase_cycles`, `commerce.purchase_events` |
| Replenishment payment boundary | `commerce.recurring_bindings`, `commerce.purchase_attempts` |
| Payment authorization | `commerce.payment_grants`, `store_payment_connections`, `exit_payment_facts` |
| Customer accounts | `customer_account_bindings`, `customer_account_sessions`, `customer_signin_codes`, `customer_signin_events` |
| Portability and erasure | `commerce.exit_archives`, `commerce.exit_archive_objects`, `commerce.privacy_erasures`, `store_exit` |
| Event processing | `event_receipts`, `event_consumptions`, `event_quarantine` |
| Checkout health | `checkout_health_counts` |
| Product feeds | `product_feed_links` |
| Media storage | `merchant_media_uploads`, `merchant_media_usage`, `merchant_media_retention` |
| Custom data usage | `commerce.extension_usage` |
| Runtime configuration | `store_gateways`, `store_runtime`, `store_scan_findings`, `store_blocked_product_counts` |
| Routing and caching | `inplace_origins`, `edge_cache_state`, `regional_nodes`, `regional_assignments`, `runtime_manifests`, `runtime_manifest_files` |
| Billing records | `billing_entitlement_observations`, `billing_lifecycle` |
| Operations records | `ops_staff`, `ops_settings`, `ops_audit_events` |

<!-- platform-tables:end -->

### Connection budget

`POSTGRES_MAX_CONNS` (API 5, Storefront 5, Jobs 4), `POSTGRES_STATEMENT_TIMEOUT` (API `60s`, Storefront `15s`, Jobs `12m`), `POSTGRES_LOCK_TIMEOUT` (`10s`), `POSTGRES_IDLE_IN_TRANSACTION_TIMEOUT` (`60s`).

These are the individual service defaults. In combined mode the core budget defaults
to 12 connections. Jobs reserves four and the API and storefront share eight.
Allow two more for payments and two for startup cleanup. The short-lived migrator
uses the pgx default of `max(4, CPU count)`. Size maintenance work separately.

## 4. Storefront and payments

The storefront resolves the market, language and published theme before collecting
page data. Templates consume that data through the renderer. The browser calls the
[storefront API](packages/contracts/openapi/storefront-api.openapi.yaml) for interactive operations.
Check prices and availability again at checkout. The [ledger contract](packages/contracts/commerce-v2-ledger.md)
defines how attempts, orders, captures and refunds relate. Payments settle directly
into the merchant's provider account.

## 5. Extensions and portability

Reviews, forms and imports run in the engine. Third parties can use owner-issued API
keys, webhooks, the WooCommerce REST v3 compatibility interface, themes or
[external apps](packages/contracts/external-apps.md). External apps run off-site.
Store authorization grants scoped access. The engine does not host app processes or
perform subscription checks. An owner may also trust a publisher for
[signed theme packages](packages/contracts/app-extensions.md). A local update
task activates verified templates atomically. Rendering uses only local text,
with a versioned asset URL for the browser. Hosted checkout accepts text only.

[Imports](packages/contracts/imports.md) read the source once without writing back.
To [move a store](docs/self-hosting/move-your-store.md), transfer its logical data,
media and manifest together. Preserve the key material needed to reseal credentials.
Keep independent [backups](docs/self-hosting/backup-and-restore.md) for recovery.

### Company profiles

Companies and their locations share stable identities in `commerce.company_records`.
A company can designate a customer as the main contact. Only explicit location
assignments authorize a company purchase. The [company directory](packages/contracts/customer-workspace.md#company-directory)
keeps administrative profile fields separate from checkout policy and order snapshots.

### Durable work and archive upgrades

Migration 93 adds commit hints and a read-only inventory eligibility function.
Jobs checks eligibility again after acquiring the order lock. A generation ID
on the transient exit archive slot identifies a verified publication. It is
excluded from store transfers with the slot. No payment grants change.
Stop older writers before migrating. An older binary cannot enforce the
publication check. For rollback restore the pre-upgrade snapshot, keep archive
downloads disabled until checked, and reconcile payments before reopening.
