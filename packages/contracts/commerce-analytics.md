# Commerce analytics

> **Transitional contract.** The [standalone baseline](README.md#standalone-baseline) governs data ownership, deployment and dependencies.

The market and visitor purpose gates in [Storefront tracking consent](./storefront-consent.md) govern visitor collection on Merqa surfaces. Legacy-mode behavior is described below.

Admin `GET /api/v1/analytics/commerce?start=YYYY-MM-DD&end=YYYY-MM-DD` calls signed Bridge v2 `/admin/wc` with the `report.facts` selector. There are no report options (2026-11-25, as on Shopify): total sales always include taxes and deduct refunds, and the breakdown shows each part. Omitting both dates selects the last 30 days in the shop timezone, today included (since 2026-12-25; also used to bootstrap the date picker, whose "Last N days" presets end today too); omitting only one is invalid. `today=true` without dates selects the shop's current day (Home's default, as on Shopify); with dates it is invalid. Explicit dates are inclusive shop calendar dates, max 366 days, end no later than the shop's current day. Previous period is the immediately preceding equal number of calendar days. No GA4 request is made.

## Commerce v2 non-order read model (P5 F)

The API module reads [retained session buckets](./analytics.md#commerce-v2-anonymous-session-facts-p5-f) for one authenticated store and two explicit inclusive shop dates (1–366 days). Resolve the store's authoritative IANA timezone or WordPress fixed offset (`±HH:MM`) before the read; a missing or invalid zone is an error, not UTC. Convert each bucket instant with that zone, including both occurrences of an hour when clocks go back. Changing the reporting zone regroups the same facts. The result contains only observed days and channels, ordered by day then channel, and each day's sum of the three counters. Missing days do not establish zero traffic or a collection start date.

There is no currency, revenue, order or refund count, converted-session count, conversion rate or customer identity in this result. A checkout start is not a purchase. Do not substitute zero for pending P2/P4 order facts, use a consent interaction to infer attribution, or add these counts to a Woo session report covering the same traffic. This is an internal read seam, not a replacement response for the existing Admin route. Free and paid stores use the same authenticated Admin commerce report. Fetch live Woo order and refund facts on demand for Free and aggregate money in Go. This read does not create a persistent Free mirror or schedule background polling.

## Metric semantics

- Test gateway orders (`merqa_test` or `_merqa_test_payment=yes`) and their refunds are excluded from every order-derived aggregate, including historical customer cohorts, products, attribution, hourly/daily totals and currency validation. Stock remains actual Woo stock; visits remain actual sessions. Both posts and HPOS use authoritative Woo data. Each period also carries `test_orders` (2026-11-16): the test-gateway orders in the same statuses and creation window as its orders, counted only so the report can disclose them. A store that takes orders only through the test gateway therefore reads 0 orders and 0 % conversion while its sessions show carts and checkouts; Admin says how many test orders were left out (Analytics and Home) whenever the current period has any. A Bridge that predates the count omits it, and the Admin API leaves it absent (never `0`).
- Woo paid statuses plus `refunded` orders only; excludes drafts, pending, on-hold, failed, cancelled and trashed orders. Date attribution is **order creation**, in WordPress timezone (including DST). Refunds, including later refunds, adjust the original order-date cohort; this is not a refund-date cash-flow report. A paid order later cancelled is no longer in the cohort.
- Sales before refunds = discounted order total (includes shipping, fees and taxes). Refunds are always deducted, using actual refund totals and tax, even manual refunds without line allocation. Fully refunded orders remain counted once. AOV = sales / eligible orders, rounded to shop minor unit; null when no orders.
- Platform Markets foreign currency converts by dividing by the order's recorded `_merqa_rate`, rounding each order total and its combined refund amount in shop minor units. Same-currency amounts use rate 1. Foreign currency without a valid stored rate fails the whole report explicitly; never adds unlike currencies. Current shop currency is the reporting currency; historical store-currency changes without a recorded conversion are not supported.
- Daily totals contain every date, including zero days. Prior period is independent and aligned by day index for chart comparison. Today is a partial calendar day; prior-day comparison covers that whole day and the UI says so.
- Customers: distinct normalized billing emails (registered and guests combined); account ID fallback if no email, otherwise unknown orders explicitly counted. New = first qualifying order within period; returning = qualifying order before period. Customers first acquired in the period remain new even if they order twice. Returning rate denominator excludes unknown identities. Identity is used only inside Bridge and never returned.
- Top 50 products/variants by line sales including line tax, net of allocated line refunds. Quantity is net of refunded quantity. The commerce report returns `product_sales_total` in shop minor units across **all** these groups before the top-50 limit. The product headline and shares use this total. Shares are unavailable when it is nonpositive. Deleted products retain order-line names/IDs. Unallocated refunds, shipping and fees cannot be attributed to a product; product sums need not equal store sales.
- Low stock: current published products/variants with an actual managed stock quantity at or below product-specific or Woo default low-stock threshold, including zero/negative stock. This panel is explicitly **current**, not historical or affected by date filtering. Returns first 50 by stock then ID and total count.

## Boundary and errors

Report uses authoritative HPOS or posts/postmeta and Woo order item tables, never wc-analytics/Action Scheduler projections. Woo reads each page in a consistent read transaction and binds continuation to the dirty-journal watermark, shop configuration and date range. Customer identities stay on merchant WordPress. Go aggregates original decimal order and allocated line totals using the recorded rate. No platform DB migration, raw business-data cache or background sync. Read on demand; Admin refetches every five minutes while visible and offers Refresh. Failures are errors, not zero or stale-success results.

Bridge rejects malformed JSON/booleans/dates, inverted/oversized/future ranges with `merqa_invalid_report` (400), unknown exchange rates with `merqa_report_currency` (422), and SQL failures with `merqa_report_unavailable` (503). Signed admin scope is required. Admin maps Bridge failures through existing Woo error handling. Report DTO exported from Huma is the Admin source of truth; Bridge schema mirrors it. Money uses integer minor units, `currency` + `decimals`, `generated_at` is RFC3339 UTC and `timezone` is the shop timezone.

## Sales breakdown (Bridge 0.9.1, 2026-10-27)

`totals`, every `daily` entry and every `hourly` entry also carry Shopify's breakdown, in shop minor units, using the same cohort and conversion as `sales`:

- `discounts`: order discount total, excluding tax (HPOS `discount_total_amount`, posts `_cart_discount`).
- `shipping`: shipping charges, excluding tax (HPOS `shipping_total_amount`, posts `_order_shipping`).
- `returns`: refunds excluding refunded tax.
- `taxes`: order and shipping tax less refunded tax.
- `gross_sales`: the remainder, sales before refunds − shipping − order tax + discounts (fees are included here, as Woo has no separate product subtotal on the order).

Each part is rounded per order after conversion, so `gross_sales − discounts − returns + shipping + taxes = sales` exactly, per order, day, hour and period. Admin shows net sales = gross sales − discounts − returns. A future hour has no parts (Bridge sends `null`; the Admin API omits them). A Bridge older than 0.9.1 omits all five; the Admin API leaves them absent (never `0`) and Admin shows the report without breakdown columns.

## Single-day reports: hourly (2026-10-25)

When the range is one day (`start == end`, including `today=true`), `current` and `previous` also carry `hourly`: 24 entries `{hour, sales, orders}` for shop-local hours 0–23, attributed like `daily`. Hours after the current shop hour of the shop's current day are `null` for `sales` and `orders`, so today's line stops at now. Hours that do not exist on a DST day are absent entries with both values `null`; a repeated hour sums both occurrences. Multi-day ranges omit `hourly`. The sessions block likewise carries `hourly [{hour, sessions, cart_sessions, checkout_sessions, converted_sessions}]` from `{prefix}merqa_sessions.hour`, with the same nulls for future hours and for days before `sessions_since`.

## Sessions (2026-10-25)

The v2 report reads retained, store-scoped first-party session buckets in PostgreSQL. It returns session, cart and checkout counts by shop day, hour and channel, with coverage beginning at the earliest retained bucket. Native reports include the ten leading groups per dimension, sorted by sessions descending and key ascending. The first measured traffic day after all legacy days starts conversion coverage. Days containing legacy sessions have null conversion counts, and historical aggregates without dimensions contribute only to channels and overall traffic. A measured day with no placed sessions reports zero.

Historical Woo session report semantics:

- Top-level `sessions_since` (first shop day with counts, or `null`) and `conversions_since` (Bridge 0.9.2: first shop day converted sessions were counted, option `merqa_conversions_since`, or `null`).
- `current.sessions` and `previous.sessions`, each `null` from Bridge (absent from the Admin API) when there are no counts at all:
  - `totals {sessions, cart_sessions, checkout_sessions, converted_sessions}` and `complete`, which is true when `sessions_since` ≤ the period start;
  - `daily [{date, sessions, cart_sessions, checkout_sessions, converted_sessions}]` for every date of the period; for days before `sessions_since` the counts are `null`;
  - `channels`, `sources`, `landing_pages`, `devices`, `countries`: the top 10 `{key, sessions, cart_sessions, checkout_sessions, converted_sessions}` by sessions, then key.
- `converted_sessions` (analytics.md "Converted sessions") is capped by `sessions` at the level reported: each day, hour and breakdown group is `LEAST(SUM(converted), SUM(sessions))` for that group, so it never exceeds `sessions` anywhere. Stored rows are never capped one by one. Days and hours before the later of `sessions_since` and `conversions_since` are `null`. `totals.converted_sessions` is `LEAST(SUM(converted), SUM(sessions))` over the counted days only, and is `null` when none of the period's days were counted. Breakdown rows are integers. A Bridge older than 0.9.2 omits the field and `conversions_since`; the Admin API reports them as `null`.
- `sessions_dropped`: sessions the platform dropped undelivered within the current period. The API adds this from `session_drops`; Bridge does not know it.

Conversion rate is Shopify's: sessions that converted ÷ sessions. Admin computes it per day and per hour as `converted_sessions ÷ sessions`. Per period it is the sum of `converted_sessions` ÷ the sum of `sessions` over the period's days whose `converted_sessions` is not `null`, so a period that began before counting started leaves out the earlier days. Orders never enter it, and the Orders figure stays the full order count.
- A comparison, and conversion per breakdown row, is shown only when every day of both periods (for breakdowns, of the current period) was counted. Otherwise it reads "No comparison" or "—".
- Before counting started, conversion is a gap, never `0 %`. When the report has `sessions_since` but no `conversions_since` (a Bridge older than 0.9.2), Home, the Analytics overview and the conversion reports say "Update the Merqa Bridge plugin to count conversions", linking to the Settings connection card that shows the installed Bridge version. Sessions are never shown as `0` for days before collection started.

## Order attribution

Each period carries `attribution {model:"last_non_direct",window_days:30,attributed_orders,unknown_orders,channels,sources,campaigns}`. Breakdown rows are `{key,orders,sales}`; all amounts use the existing report expression, order creation date, paid/refunded status cohort, timezone, tax-included and refund-deducted, and recorded-rate rules. Missing snapshot is unknown. Source/campaign absent on a known touch is `(none)` (not unknown). Source/campaign lists retain top 49 by orders/key and collapse the remainder into `(other)`; channel list is complete. Each breakdown sums to the same commerce totals, even with refunds, deleted products or external order edits. Coverage = attributed_orders / total orders, null when no orders. No revenue percentage when total sales ≤0 and no channel conversion rate from incompatible session/order cohorts (session breakdowns carry their own converted sessions). Sessions and attribution are separately labelled.

GA4 traffic API and Google Analytics subpage are removed. Old `/analytics/google` UI links redirect to Analytics; old GA API routes return 404.

Source/campaign keys use `(unknown)` for missing order attribution and `(none)` for a known touch without that field; these reserved labels cannot collide with validated UTM text. Channels use `unknown`.
