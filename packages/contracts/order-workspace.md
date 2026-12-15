# Order operations workspace

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

Woo remains the sole owner of orders, payment facts, fulfillments, customer requests, tags and saved order views. The platform provides authorized orchestration and presentation only.

## Query and state

`GET /api/v1/orders/workspace` accepts page/per_page, q, payment, fulfillment, service, tag, after/before (shop-local calendar dates), archived (all/open/archived) and attention (payment; payment-attention.md). Open excludes cancelled native orders as well as archived orders, so cancelled unpaid orders never enter collection task queues. Filters combine with AND and apply before pagination/counting. Results sort by creation descending then ID descending. Draft checkout attempts are excluded; manual drafts retain their existing dedicated endpoint/view. Unknown filters fail rather than broaden results.

Payment states: unpaid, pending, paid, partially_refunded, refunded, failed. Paid/refunded facts come from native Woo payment/refund records; never infer payment from a shipment. Fulfillment states: unfulfilled, partially_fulfilled, fulfilled, not_required, unavailable. Cancelled/fully returned items do not remain actionable. Native fulfillment support missing means unavailable, not fulfilled. Service states: none, requested, approved, completed, declined, prioritizing active requests; legacy customer requests remain visible. Order lifecycle is separate: open, archived, cancelled. Archiving never changes native payment, stock or fulfillment.

Rows expose native status plus these independent dimensions, tags and version. Merchant order metadata (`_merqa_order_workspace`) stores only tags/archive intent. Reads must account for native/wp-admin/plugin edits without requiring a platform mirror or a background indexing job.

`PUT /api/v1/orders/{order_id}/workspace` saves tags (maximum 20, each 40 characters) and archived under an expected version. Changes are serialized per order. An identical desired state is idempotent, stale different writes return 409, unknown outcomes require reading current state. No payment, fulfillment, email or stock side effects.

## Bulk actions

`POST /api/v1/orders/bulk-annotations` (orders.write) changes tags and archive intent for 1–100 explicit orders, each with the `version` from the list row: `{orders:[{id, expected_version}], add:[], remove:[], archived?}`. `add`/`remove` hold at most 20 tags of 1–40 characters (trimmed); a tag cannot be in both; omitting `archived` keeps each order's archive state; the request must change something. The whole request is validated before any write (duplicate orders, invalid versions or tags fail with 422 and nothing is written). Each order is then written under its own lock with its own expected-version check, as the single-order PUT: the result keeps the order's other tags (added tags append, removed tags drop, at most 20), an already satisfied intent is an idempotent `applied`, and a different stale write is `conflict` with nothing changed. Every requested order gets exactly one outcome in request order: `applied`, `conflict`, `not_found`, `rejected` (would exceed 20 tags) or `unknown` (read the order before retrying). There is no all-or-nothing claim and no payment, fulfillment, stock, status or email side effect.

Bulk status uses the existing per-order `POST /api/v1/orders/{order_id}/status` (processing, on-hold, completed, cancelled from the list); the Admin skips orders already in the target status, runs the rest with bounded concurrency and reports each order. Woo sends its own status emails and cancelling restocks as Woo does.

`POST /api/v1/orders/packing-slips` (orders.read) takes 1–50 unique order IDs and returns `{store, slips, missing}` in one signed Bridge read: the store name, the Brand logo (`store.logo`, omitted without one; commerce-settings.md "Brand") and Woo store address (`woocommerce_store_address*`, `woocommerce_default_country` split into country and state); per order the number, creation date (GMT), shipping method, customer note, shipping and billing addresses and lines (name, shown options, SKU, net quantity = ordered − refunded; lines with nothing left are omitted). Packing slips carry no prices, as Shopify's default. IDs that are not orders are listed in `missing` in request order, never resolved by search. The Admin prints them from `/store/:id/orders/print?ids=` (one page per order, no admin chrome).

## Saved views

`GET/PUT /api/v1/orders/views` reads/replaces a bounded list (20) of named filter definitions stored in Woo. Each view has a UUID, a 60-character name and validated workspace filters; no order rows are saved. Expected-version conflict checks protect other users' edits. Same desired document is idempotent. Shared store views require orders.write to change and orders.read to use; tenant identity comes only from verified membership.

The Admin defaults to All, To fulfill, Unpaid and Customer requests. Existing Woo status/bookmark views remain reachable. Queries and pagination live in the URL; selecting a view resets paging, and unknown/failed reads do not appear as empty success. The order record edits tags/archive independently of payment and fulfillment actions. Existing partial shipment/refund behavior remains intact.

## Acceptance

Real-Woo fixtures cover paid-unfulfilled versus unpaid-fulfilled, partial shipments/refunds, pending customer requests, native external changes, combined filters before page totals, date boundaries, stale metadata/view edits, and cleanup. Route tests cover authentication, store isolation, permissions and invalid inputs; local browsers cover filtering, saving/reloading views, tags/archive, empty/error states and narrow screens.

`GET /api/v1/orders/{id}/workspace` reads the exact order annotation document and version. Missing orders return 404; it never uses search to resolve identity.

Native payment/fulfillment/tag/archive predicates and counts run in SQL before pagination, without an order-count ceiling. Service-request filtering decodes native serialized request metadata after these predicates and before pagination; when more than 10,000 candidates remain it returns 422 asking for date/search refinement. It never returns a truncated total. Virtual-only, empty, cancelled and fully refunded orders do not require shipping; missing product metadata is conservatively treated as physical.


## Fulfillment locations (2026-11-24)

The order detail groups unfulfilled items by `fulfillment_locations`, shows "Location needed" when `location_needed` is set, offers Change location for unfulfilled quantities (`inventory-operations.md` "Order locations"), creates shipments per location group and shows each shipment's location. Single-location and plan-less orders look as before.

## Withdrawal statements

See [Withdrawal from a distance contract](withdrawal.md) for the market setting, request and response fields, storage and delivery rules.

The authorized GET workspace returns `acknowledgements` for the exact Woo order when available. Each row includes id, text, ordered links, market, market_name (the market's name at placement, absent on older rows), locale, proof, required and accepted_at (UTC). The checkout-layer order receipt is read-only in the workspace. Annotation, payment and fulfillment edits cannot overwrite it. See checkout-layout.md for the acceptance rule.

## Payment decisions

See [Orders needing a payment decision](payment-attention.md). The query accepts `attention=payment` (orders with an open payment situation, before pagination and counting), rows carry `attention` (their open codes, omitted when none), and `include_payment_attention=true` on Home's to-fulfill request adds `payment_attention: {count, orders}` to the same answer.
