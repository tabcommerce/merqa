# packages/contracts

Formal contracts shared by the engine's services, apps and front ends. A contract leads the code: when the two disagree, the code is migration debt (see `AGENTS.md` "规则优先级").

This directory was re-based on 2026-12-10 for the **standalone single-store engine**. The retired "multi-tenant SaaS mounted on WooCommerce" contracts are sealed on the remote branch `archive/woo-saas-v2` (tag `archive-woo-saas-2026-12-10`). The decisions and wave order behind this re-base are in the [roadmap](../../docs/plan/2026-12-10-standalone-single-store-roadmap.md); product scope is the [PRD](../../Project_W_PRD.md); system boundaries are the [architecture](../../Project_W_ARCHITECTURE.md).

## Standalone baseline

These rules bind every contract in this directory. A transitional contract (see "Contract status") still describes what the Wave 1 code does; wherever its text conflicts with a rule below, the rule wins and the text is debt to be removed in the wave listed for it.

1. **PostgreSQL is the only authority.** Products, variants, options, categories, collections, customers, addresses, inventory, orders, refunds, the payment ledger, tax zones and rates, Markets, translations, themes, forms and reviews are owned by the engine's PostgreSQL. No contract may make an external system the system of record, and none may require a live WordPress or WooCommerce connection.
2. **One store, one process, one database.** Each store is its own `merqa-server` process with its own database; self-hosted and Merqa Host run the same binary. Stores never share a process or a database. The store is the instance's own: no request header, Host, body field or token selects a store. The first owner is created with `ADMIN_SETUP_TOKEN`; public sign-up then closes.
   - **Store identity.** `public.store_identity` holds the instance UUID. The template is empty. Store initialization writes the identity and initial settings in one transaction. Business rows use native keys. Wire payloads, object prefixes, payment bindings and the bundle manifest retain the persisted UUID.
3. **Nothing is gated.** No capability depends on an edition, a plan, an entitlement, a licence key or an online check. Wording such as "paid", "core edition", "plan feature", "OSS" or "Cloud" in a transitional contract has no effect: the capability is simply on.
4. **Amounts are computed by Go only.** Prices, discounts, tax, shipping and stock decisions are computed in the engine and committed with the order and the ledger in PostgreSQL transactions. No provider or object-storage call is made while a transaction, row lock or advisory lock is held.
5. **Money goes direct.** Payments use the merchant's own Stripe and PayPal credentials. The engine never collects, relays or holds funds. Payment credentials are sealed and opened only inside the payment boundary, which keeps its own least-privilege database role.
6. **The whole store is portable.** Every table of the store database is either a member of the store migration bundle or has a recorded exclusion reason ([merchant-admin.md](merchant-admin.md) "Store migration bundle"). The bundle is a logical database export, a media bundle and a manifest that carries the store's identity and what the target needs to reseal credentials with its own `SEALING_KEY`.
7. **Migration in is one-way.** The Woo (later Shopify) importer reads the source and never writes back; it is removed after the migration ([imports.md](imports.md)).
8. **The engine needs no official online service.** CDN, managed mail and the Merqa Host control plane are outside this repository. No contract may make them a prerequisite.
9. **Extensibility follows Ghost, not an app store.** Decided 2026-12-10 ([decision record](../../docs/product/2026-12-10-ghost-form-architecture-decision.md)).
   - Reviews, Forms and Migration are built-in features of the core: ordinary modules and Admin pages on the store's own database.
   - Klaviyo and Shippo are built-in integrations: the merchant enters their own API key in settings.
   - Third parties reach a store through exactly five surfaces: per-store API keys (owner-created `mq_api_` credentials, which call the public REST API or its [Admin MCP](admin-mcp.md) tool subset), custom webhooks, the WooCommerce REST API v3 compatible interface, the theme (theme blocks included), and external apps. Storefront code injection was removed on 2026-12-11 ([record](../../docs/plan/2026-12-11-remove-code-injection.md)); tracking scripts get their own plan, in the manner of customer events and custom pixels.
   - There is no app platform and there are no Functions. The old platform catalog, publishers, centrally registered clients, the iframe App Shell, Theme App Extensions, App Data, `services/discount-app`, the CLI's `app deploy` / `app check`, and the Functions executor, Wasm runtime and ABI are all decided for removal. "First-party apps use the same protocol as third parties" is no longer a principle.
   - **[External apps](external-apps.md)** run outside the store. Each app obtains tokens through the store's own OAuth authorization server (authorization code with PKCE; the `client_id` is the HTTPS address of the app's metadata document; no central registration and no client secret), calls the public REST API with the scopes the owner granted, manages its own webhooks and keeps fields in its own `app_` metafield namespace. The app catalog returns only as a Merqa-signed static list outside this repository. Everything else in the previous bullet stays removed: nothing executes third-party code in the engine, embeds a third-party page in the Admin or hosts an app process, and the engine checks no licence or entitlement for any app (rule 3).
10. **The Admin is not same-origin with the storefront.** The Admin lives on its own subdomain (`admin.<store domain>` when self-hosted, with a fallback port when only one domain is available; a dedicated Admin domain per store on Merqa Host). The storefront host mounts no Admin route, Admin API or public API, and neither sets nor accepts the Admin cookie. Theme scripts run on the storefront origin, which is why the Admin never shares it. "Same-origin" in a storefront contract means the storefront's own origin and its Storefront API, never the Admin.
11. **Retired vocabulary.** Bridge, signed Bridge routes, runtime copy, mirror generation, verified Woo source, Edge, Host KV, region, takeover, publish/launch admission, scanner, plugin certification, edition, plan, allowance, Connect relay and ops console name things that no longer exist. A transitional contract that leans on one of them is describing debt.

Every write that changes business state carries an idempotency key and an expected version; an identical replay returns the original result and a changed intent under the same key conflicts. Interrupted writes are resolved by reconciliation against the engine's own records, never by blind retry.

## Machine-read contracts

| Path | Source | Notes |
|---|---|---|
| `openapi/admin-api.openapi.yaml` | Exported from the Go routes (`pnpm openapi:export`); never hand-edited | Admin API. `apps/admin` generates its types from it (`pnpm api:generate`) |
| `openapi/public-admin-api.openapi.yaml` | Generated | Authorized integration API ([public-admin-api.md](public-admin-api.md)) |
| `openapi/storefront-api.openapi.yaml` | Hand-written, ahead of the implementation | The only API themes, checkout pages and account pages call. Additive within a major version |
| `openapi/custom-data.openapi.yaml` | Hand-written | Custom Data shapes |
| `openapi/response-format.md` | Hand-written | REST envelopes: `{ "data": … }`, `{ "error": … }`, cursor pagination |
| `errors/codes.json` | Hand-written | Stable error codes |
| `fixtures/` | Hand-written | Shared fixtures and test vectors |
| `forms-contact-collections.json` | Hand-written | The Forms app's declared App Data collections. Removed with App Data, when forms become ordinary tables |
| `verification/` | Hand-written | Change classes and gates for the plan harness |

`openapi/ops-api.openapi.yaml` and `editions.json` belong to the retired deployment model.

Several Markdown contracts are parsed by tests. Keep their marked blocks and tables intact when editing:

| Contract | What is parsed | By |
|---|---|---|
| [merchant-admin.md](merchant-admin.md) | The `store-export` block: one row per store-scoped relation | `scripts/ci/check-store-export.mjs` |
| [imports.md](imports.md) | The "Sources and destinations" table, the "Mapping and outcomes" table and the reason-code sentences | `services/api` imports tests, `apps/migration` Go and web tests |

## Contract status

`rewritten` means the contract states the standalone target and says, in its own "Implementation status" section, what the Wave 1 code still does differently. `transitional` means the text has not been rewritten yet: it is still the working description of current behaviour, under the baseline above. The wave is when its rewrite is due, together with the code it governs.

### Rewritten for the standalone baseline (Wave 1)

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
| [admin-host.md](admin-host.md) | Admin host split (G10): which host answers which routes, the Admin cookies' scope and the fallback port |
| [host-sso.md](host-sso.md) | Merqa Host sign-in: the ticket the control plane signs, what the engine checks, and the `store init` flags that turn it on (off when self-hosted) |

### Transitional

| Contract | Subject | Rewrite |
|---|---|---|
| [admin-content.md](admin-content.md) | Admin identity, content, SEO fields, Catalogs, tags, files, collections | Wave 2 |
| [discounts.md](discounts.md) | Discount codes, automatic discounts, gifts, tiers, conditions | Wave 2 |
| [catalog-price-lists.md](catalog-price-lists.md), [catalog-pricing.md](catalog-pricing.md) | Catalog price lists and quantity prices | Wave 2 |
| [catalog-collections.md](catalog-collections.md) | Collections, source category conversion and legacy URL redirects | Wave 2, CAT |
| [product-options.md](product-options.md) | Product customization and cart/order identity | Wave 2 |
| [search-discovery.md](search-discovery.md) | Search and product discovery | Wave 2 |
| [storefront-shopping.md](storefront-shopping.md), [storefront-urls.md](storefront-urls.md), [storefront-seo.md](storefront-seo.md), [storefront-password.md](storefront-password.md), [storefront-consent.md](storefront-consent.md) | Storefront surfaces, URLs and redirects, SEO files, password, consent | Wave 2 |
| [checkout-layout.md](checkout-layout.md), [checkout-takeover.md](checkout-takeover.md), [checkout-recovery.md](checkout-recovery.md), [checkout-health.md](checkout-health.md), [order-received-page.md](order-received-page.md) | Checkout layout file, theme checkout pages and the payment element, recovery, health, thank-you page | Wave 2 |
| [order-workspace.md](order-workspace.md), [order-numbers.md](order-numbers.md), [payment-attention.md](payment-attention.md), [withdrawal.md](withdrawal.md) | Order workspace, order numbers, payment decisions, withdrawal | Wave 2 |
| [customer-workspace.md](customer-workspace.md), [customer-account-pages.md](customer-account-pages.md) | Customer workspace and customer accounts | Wave 2 |
| [commerce-settings.md](commerce-settings.md), [commerce-analytics.md](commerce-analytics.md) | Commercial configuration (tax, currency, checkout settings) and commerce reports | Wave 2 |
| [market-inheritance.md](market-inheritance.md), [markets-automation.md](markets-automation.md) | Markets, inheritance, FX and translation transfer | Wave 2 |
| [custom-data.md](custom-data.md), [custom-data-admin.md](custom-data-admin.md), [custom-data-storefront.md](custom-data-storefront.md), [custom-data-filters.md](custom-data-filters.md), [commerce-v2-custom-data.md](commerce-v2-custom-data.md) | Metafields and Metaobjects | Wave 2 |
| [product-reviews.md](product-reviews.md) | Product reviews: become a built-in core feature (no Reviews app, no restricted scopes, native theme blocks) | Wave 2, finished by G3 |
| [notifications.md](notifications.md), [platform-events.md](platform-events.md), [customer-events.md](customer-events.md) | Email notifications, business events, customer events | Wave 2 |
| [analytics.md](analytics.md), [product-feeds.md](product-feeds.md), [site-performance.md](site-performance.md) | First-party analytics, product feeds, performance report | Wave 2 |
| [merchant-media.md](merchant-media.md) | Media: becomes the native media library | Wave 2 |
| [custom-domains.md](custom-domains.md) | Storefront domains: reduces to the instance's own hostnames. "Domains of a store" (primary domain, `store domain` command, Admin route) is current | Wave 2 |
| [team.md](team.md), [account-recovery.md](account-recovery.md) | Team, roles and merchant account email | Wave 2 |
| [theme-development.md](theme-development.md), [theme-catalog.md](theme-catalog.md), [theme-market-overrides.md](theme-market-overrides.md), [theme-translation-status.md](theme-translation-status.md), [section-rendering.md](section-rendering.md) | Theme CLI protocol, catalog, market overrides, translation status, section rendering | Wave 2 |
| [test-gateway.md](test-gateway.md) | Test payment gateway | Wave 2 |
| [payments-v2-providers.md](payments-v2-providers.md), [payments-mollie.md](payments-mollie.md) | Provider adapters: become direct merchant-key Stripe and PayPal; platform-authorized flows are removed | Wave 3 |
| [public-admin-api.md](public-admin-api.md), [application-events.md](application-events.md) | Owner-created API credentials, the public REST API and custom webhooks: the third-party surface. They merge into one "integration" object and open every scope and topic to the owner; the WooCommerce REST API v3 compatible surface is added as a separate contract on the same credentials | G1, then Wave 3 |
| [klaviyo-app.md](klaviyo-app.md), [shippo-labels.md](shippo-labels.md), [pickup-points.md](pickup-points.md) | Klaviyo and Shippo: become built-in integrations configured in settings, called in process; the app protocol around them is removed | G5, G6 |
| [storefront-forms.md](storefront-forms.md) | Storefront submissions: forms become a built-in core feature on ordinary tables instead of App Data collections | Wave 2, finished by G4 |

### Retired on 2026-12-10

Deleted from `main`; readable on `archive/woo-saas-v2`. A transitional contract that still cites one of these is citing retired behaviour.

| Contract | Was | Replaced by |
|---|---|---|
| `woo-takeover.md` | Bridge gate, takeover and email ownership | Nothing: the engine is the only storefront |
| `bridge-updates.md` | Bridge plugin distribution and upgrades | Nothing |
| `scanner.md`, `plugin-compatibility-v1.json` | WordPress plugin compatibility scan and certification registry | Nothing |
| `commerce-v2-sync.md` | Woo → PostgreSQL mirror synchronization | Native master data |
| `custom-data-bridge.md` | Custom Data stored in the merchant's WordPress | [custom-data.md](custom-data.md) on PostgreSQL |
| `regions.md`, `edge.md` | Regional storefront nodes and the Edge worker | Nothing in the engine; CDN is an external front layer |
| `billing.md` | Platform subscription billing, plans and allowances | Nothing in the engine |
| `abuse-reports.md` | Abuse report intake | Nothing in the engine; AUP handling belongs to the hosting control plane |
| `payments-relay.md` | Platform Stripe Connect relay | Direct merchant-key payments |
| `ga4-reports.md` | GA4 reporting | [analytics.md](analytics.md) |

## Planned contracts

Written ahead of the implementation, by the executable plan of the wave that needs them:

| Contract | Wave | Content |
|---|---|---|
| Native catalog, customer, order and tax master data | 2 | Tables, identities, versions and invariants of the native master data |
| Integrations | G1 | One owner-managed object: a name, an `mq_api_` credential with explicit scopes, and its webhooks. Replaces the split between [public-admin-api.md](public-admin-api.md) credentials and [application-events.md](application-events.md) custom applications |
| Built-in integrations | G5, G6 | Klaviyo and Shippo as settings: sealed merchant keys, in-process events, delivery and retry |
| Store identity | `store_id` removal | The single-row identity table, the start-up identity check, where the identity value appears externally, and restore with or without a new identity |
| WooCommerce REST API v3 compatibility | 3 | The endpoint subset, authentication mapping onto owner-created API credentials, and behavioural differences, driven by what the target ERPs actually call |
| Direct PayPal adapter | 3 | Merchant-key PayPal: capture, refund, webhook verification and requery |
| Store migration bundle format | 4 | Manifest version, members, integrity and credential resealing |
| Packaging | 4 | Official image, Compose file and 1Panel application package |


## Editing rules

- Change the contract before the interface; change the document before the structure.
- A new table is added to the architecture's table inventory and to the `store-export` block in the same change.
- A contract under "Decided for removal" is only edited to keep it true to the code it still describes. When its code is removed, delete the contract and its row in the same change.
- Rewriting a transitional contract moves its row to "Rewritten", removes its status banner, and adds an "Implementation status" section if the code still lags.
- Do not restore a retired contract. If something it described is needed again, write it for the standalone baseline.
