# Engine contracts

These contracts describe the interfaces shared by the server, storefront and
integrations. See the [architecture guide](../../ARCHITECTURE.md) for process
boundaries and database ownership.

## Standalone baseline

The following rules take precedence over transitional descriptions of older deployments.

1. **PostgreSQL is the only authority.** Products, variants, options, collections, customers, addresses, inventory, orders, refunds, the payment ledger, tax zones and rates, Markets, translations, themes, forms and reviews are owned by the engine's PostgreSQL. No contract may make an external system the system of record, and none may require a live WordPress or WooCommerce connection.
2. **One store, one process, one database.** Each store is its own `merqa-server` process with its own database; self-hosted and Merqa Host run the same binary. Stores never share a process or a database. The store is the instance's own: no request header, Host, body field or token selects a store. The first owner is created with `ADMIN_SETUP_TOKEN`; public sign-up then closes.
   - **Store identity.** `public.store_identity` holds the instance UUID. The template is empty. Store initialization writes the identity and initial settings in one transaction. Business rows use native keys. Wire payloads, object prefixes, payment bindings and the bundle manifest retain the persisted UUID.
3. **Nothing is gated.** No capability depends on an edition, a plan, an entitlement, a licence key or an online check. Wording such as "paid", "core edition", "plan feature", "OSS" or "Cloud" in a transitional contract has no effect: the capability is simply on.
4. **Amounts are computed by Go only.** Prices, discounts, tax, shipping and stock decisions are computed in the engine and committed with the order and the ledger in PostgreSQL transactions. No provider or object-storage call is made while a transaction, row lock or advisory lock is held.
5. **Money goes direct.** Payments use the merchant's own Stripe and PayPal credentials. The engine never collects, relays or holds funds. Payment credentials are sealed and opened only inside the payment boundary, which keeps its own least-privilege database role.
6. **The whole store is portable.** Every table of the store database is either a member of the store migration bundle or has a recorded exclusion reason ([merchant-admin.md](merchant-admin.md) "Store migration bundle"). The bundle is a logical database export, a media bundle and a manifest that carries the store's identity and what the target needs to reseal credentials with its own `SEALING_KEY`.
7. **Migration in is one-way.** The importer reads the source and never writes back; it is removed after the migration ([imports.md](imports.md)).
8. **The engine needs no official online service.** CDN, managed mail and the Merqa Host control plane are outside this repository. No contract may make them a prerequisite.
9. **Extensions.** Reviews, forms and imports run in the engine. Integrations can
   use owner-created keys, webhooks, WooCommerce REST v3 compatibility, themes
   and [external apps](external-apps.md). [Admin MCP](admin-mcp.md) exposes a
   subset of the owner API. Apps run outside the store and obtain scoped tokens
   through store-issued authorization codes and PKCE. The engine never embeds
   third-party Admin pages or executes application code.
10. **The Admin is not same-origin with the storefront.** The Admin lives on its own subdomain (`admin.<store domain>` when self-hosted, with a fallback port when only one domain is available; a dedicated Admin domain per store on Merqa Host). The storefront host mounts no Admin route, Admin API or public API, and neither sets nor accepts the Admin cookie. Theme scripts run on the storefront origin, which is why the Admin never shares it. "Same-origin" in a storefront contract means the storefront's own origin and its Storefront API, never the Admin.

Every write that changes business state carries an idempotency key and an expected version; an identical replay returns the original result and a changed intent under the same key conflicts. Interrupted writes are resolved by reconciliation against the engine's own records, never by blind retry.

## Machine-read contracts

| Path | Source | Notes |
|---|---|---|
| `openapi/admin-api.openapi.yaml` | Exported from the Go routes (`pnpm openapi:export`); never hand-edited | Admin API and client types |
| `openapi/public-admin-api.openapi.yaml` | Generated | Authorized integration API ([public-admin-api.md](public-admin-api.md)) |
| `openapi/storefront-api.openapi.yaml` | Hand-written, ahead of the implementation | The only API themes, checkout pages and account pages call. Additive within a major version |
| `openapi/custom-data.openapi.yaml` | Hand-written | Custom Data shapes |
| `openapi/response-format.md` | Hand-written | REST envelopes: `{ "data": … }`, `{ "error": … }`, cursor pagination |
| `errors/codes.json` | Hand-written | Stable error codes |
| `fixtures/` | Hand-written | Shared fixtures and test vectors |
| `verification/` | Hand-written | Change classes and gates for the plan harness |

Several Markdown contracts are parsed by tests. Keep their marked blocks and tables intact when editing:

| Contract | What is parsed | By |
|---|---|---|
| [merchant-admin.md](merchant-admin.md) | The `store-export` block: one row per store-scoped relation | `scripts/ci/check-store-export.mjs` |
| [imports.md](imports.md) | The "Sources and destinations" table, the "Mapping and outcomes" table and the reason-code sentences | `services/api` imports tests |

## Standalone contracts

| Contract | Subject |
|---|---|
| [External apps](external-apps.md) | Store-issued OAuth grants, app metadata, lifecycle, webhooks, metafields and signed catalog |
| [commerce-v2-ledger.md](commerce-v2-ledger.md) | Checkout, order and payment ledger: identity, state axes, commands, reserve → charge → settle |
| [inventory.md](inventory.md) | Inventory workspace: listing and quantity adjustment |
| [inventory-operations.md](inventory-operations.md) | Locations, balances, routing, holds, purchase orders and transfers |
| [product-editing.md](product-editing.md) | Product organization, publication, variants and collection membership |
| [order-operations.md](order-operations.md) | Order edits, payment collection, returns, exchanges, refunds and cancellation |
| [shipping.md](shipping.md) | Shipping options, rates, pricing at checkout and pickup |
| [imports.md](imports.md) | One-way, read-only migration in |
| [onboarding.md](onboarding.md) | First-run setup and the getting-started checklist |
| [merchant-admin.md](merchant-admin.md) | Batch edits, CSV, manual orders, batch fulfillment, the store migration bundle and erasure |
| [admin-host.md](admin-host.md) | Admin host split: which host answers which routes, the Admin cookies' scope and the fallback port |
| [host-sso.md](host-sso.md) | Merqa Host sign-in: the ticket the control plane signs, what the engine checks, and the `store init` flags that turn it on (off when self-hosted) |

## Transitional contracts

Some sections describe older integrations. Apply the standalone baseline above.

| Contract | Subject |
|---|---|
| [admin-content.md](admin-content.md) | Admin identity, content, SEO fields, Catalogs, tags, files, collections |
| [discounts.md](discounts.md) | Discount codes, automatic discounts, gifts, tiers, conditions |
| [catalog-price-lists.md](catalog-price-lists.md), [catalog-pricing.md](catalog-pricing.md) | Catalog price lists and quantity prices |
| [catalog-collections.md](catalog-collections.md) | Collections, source category conversion and legacy URL redirects |
| [product-options.md](product-options.md) | Product customization and cart/order identity |
| [search-discovery.md](search-discovery.md) | Search and product discovery |
| [storefront-shopping.md](storefront-shopping.md), [storefront-urls.md](storefront-urls.md), [storefront-seo.md](storefront-seo.md), [storefront-password.md](storefront-password.md), [storefront-consent.md](storefront-consent.md) | Storefront surfaces, URLs and redirects, SEO files, password, consent |
| [checkout-layout.md](checkout-layout.md), [checkout-takeover.md](checkout-takeover.md), [checkout-recovery.md](checkout-recovery.md), [checkout-health.md](checkout-health.md), [order-received-page.md](order-received-page.md) | Checkout layout file, theme checkout pages and the payment element, recovery, health, thank-you page |
| [order-workspace.md](order-workspace.md), [order-numbers.md](order-numbers.md), [payment-attention.md](payment-attention.md), [withdrawal.md](withdrawal.md) | Order workspace, order numbers, payment decisions, withdrawal |
| [customer-workspace.md](customer-workspace.md), [customer-account-pages.md](customer-account-pages.md) | Customer workspace and customer accounts |
| [commerce-settings.md](commerce-settings.md), [commerce-analytics.md](commerce-analytics.md) | Commercial configuration (tax, currency, checkout settings) and commerce reports |
| [market-inheritance.md](market-inheritance.md), [markets-automation.md](markets-automation.md) | Markets, inheritance, FX and translation transfer |
| [custom-data.md](custom-data.md), [custom-data-admin.md](custom-data-admin.md), [custom-data-storefront.md](custom-data-storefront.md), [custom-data-filters.md](custom-data-filters.md), [commerce-v2-custom-data.md](commerce-v2-custom-data.md) | Metafields and Metaobjects |
| [product-reviews.md](product-reviews.md) | Product reviews: become a built-in core feature (no Reviews app, no restricted scopes, native theme blocks) |
| [notifications.md](notifications.md), [platform-events.md](platform-events.md), [customer-events.md](customer-events.md) | Email notifications, business events, customer events |
| [analytics.md](analytics.md), [product-feeds.md](product-feeds.md), [site-performance.md](site-performance.md) | First-party analytics, product feeds, performance report |
| [merchant-media.md](merchant-media.md) | Media: becomes the native media library |
| [custom-domains.md](custom-domains.md) | Storefront domains: reduces to the instance's own hostnames. "Domains of a store" (primary domain, `store domain` command, Admin route) is current |
| [team.md](team.md), [account-recovery.md](account-recovery.md) | Team, roles and merchant account email |
| [theme-development.md](theme-development.md), [theme-catalog.md](theme-catalog.md), [theme-market-overrides.md](theme-market-overrides.md), [theme-translation-status.md](theme-translation-status.md), [section-rendering.md](section-rendering.md) | Theme CLI protocol, catalog, market overrides, translation status, section rendering |
| [test-gateway.md](test-gateway.md) | Test payment gateway |
| [payments-v2-providers.md](payments-v2-providers.md), [payments-mollie.md](payments-mollie.md) | Provider adapters: become direct merchant-key Stripe and PayPal; platform-authorized flows are removed |
| [public-admin-api.md](public-admin-api.md), [application-events.md](application-events.md) | Owner-created API credentials, the public REST API and custom webhooks: the third-party surface. They merge into one "integration" object and open every scope and topic to the owner; the WooCommerce REST API v3 compatible surface is added as a separate contract on the same credentials |
| [klaviyo-app.md](klaviyo-app.md), [shippo-labels.md](shippo-labels.md), [pickup-points.md](pickup-points.md) | Klaviyo and Shippo: become built-in integrations configured in settings, called in process; the app protocol around them is removed |
| [storefront-forms.md](storefront-forms.md) | Storefront submissions: forms become a built-in core feature on ordinary tables instead of App Data collections |

## Editing rules

Update the contract before changing a shared interface. Add new tables to the
[table inventory](../../ARCHITECTURE.md#table-inventory) and the `store-export`
block in the same change. Preserve machine-readable markers and test fixtures.
Describe any implementation gaps explicitly.
