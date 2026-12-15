# Customer operations workspace

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

Woo owns customer profiles, native consent, annotations and segment definitions. No customer or order replica is stored in PostgreSQL.

## Identity and profile writes

Customer URLs retain the existing normalized email identity; this slice does not change login email, credentials or roles. Registered profiles edit native Woo billing/shipping details and customer names. Guest profiles use a merchant-owned WordPress option keyed by email hash, without creating an account. Profile writes never change historical order names, addresses, totals or associations. Reads prefer current account/profile data over historical order addresses.

`GET/PUT /api/v1/customers/{customer_id}/profile` reads or conditionally replaces first_name, last_name, phone, billing and shipping addresses with expected_version. Version covers only the editable profile. Identical desired intent is replayable; different stale writes return 409. Inputs are bounded, country codes validated, and account roles/credentials/email are never accepted as writable fields. Authorization requires customers.read or customers.write.

Consent is read from native `merqa_subscription` records: not_subscribed, pending, subscribed, unsubscribed, with recorded timestamps. Profile changes, segment changes and tags cannot grant consent. Confirmation and unsubscribe continue through the existing storefront subscription flow. The new checkout opt-in from main reuses this flow.

## Segmentation and bulk work

`GET /api/v1/customers/workspace` accepts q, page/per_page, country, registered, consent, tag, min_orders, min_spent, last_order_before. All predicates combine with AND before counting and pagination. Monetary thresholds use store-currency decimals, not browser floating-point arithmetic. Stable order is latest_order descending, email ascending. Native data is reread on each request.

Tag filtering decodes legacy serialized annotation metadata before pagination; above 10000 candidate customers it explicitly requests narrower filters rather than returning a partial total. Other predicates run natively before SQL count/page.

`GET/PUT /api/v1/customers/segments` manages at most 20 shared named UUID filter definitions in Woo under an expected version. No membership snapshot is saved. A segment automatically reflects later orders, profile or consent changes.

`POST /api/v1/customers/bulk-tags` accepts at most 100 explicit customer identities with their annotation versions and a bounded set of tags to add/remove. Each item returns applied/conflict/not_found/rejected/unknown. Retries of an already satisfied add/remove intent are idempotent. Other tags and notes are preserved; there is no claim of an all-or-nothing batch. Single-customer annotation writes use the same conditional/version rules.

`POST /api/v1/customers/export` exports at most 100 explicit selected customers, including native consent status. CSV cells are escaped and formula-leading values are neutralized. No external contact import or campaign send occurs as an implicit export side effect. Marketing engagement will use the separately authorized Klaviyo integration and its explicit consent checks.

## Acceptance

Real Woo fixtures prove registered and guest edits, unchanged historical orders, stale-write rejection, native consent visibility without opt-in by profile edit, segment filters before totals, immediate changes after native order edits, per-item bulk conflicts and cleanup. API tests prove tenant identity and validation; pure tests cover URL/filter transitions and CSV formula neutralization. Local desktop/mobile browser acceptance covers editing, saved segments, bulk results and export.

`GET /api/v1/customers/by-review/{review_id}` (`customers.read`) answers `{id}`, the customer id of a product review's author, or 404 when the review has no author email (product-reviews.md). The Admin route `/customers/by-review/:reviewId` resolves it and replaces itself with the customer page.
