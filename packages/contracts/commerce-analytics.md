# Commerce analytics

The market and visitor purpose gates in [Storefront tracking consent](./storefront-consent.md) govern visitor collection on Merqa surfaces.

Admin `GET /api/v1/analytics/commerce?start=YYYY-MM-DD&end=YYYY-MM-DD` requires `analytics.read` and reads the store’s PostgreSQL data. There are no report options (2026-11-25, as on Shopify): total sales always include taxes and deduct refunds, and the breakdown shows each part. Omitting both dates selects the last 30 days in the shop timezone, today included (since 2026-12-25; also used to bootstrap the date picker, whose "Last N days" presets end today too); omitting only one is invalid. `today=true` without dates selects the shop's current day (Home's default, as on Shopify); with dates it is invalid. Explicit dates are inclusive shop calendar dates, max 366 days, end no later than the shop's current day. Previous period is the immediately preceding equal number of calendar days. No GA4 request is made.

## Commerce v2 non-order read model (P5 F)

The API module reads [retained session buckets](./analytics.md#commerce-v2-anonymous-session-facts-p5-f) for one authenticated store and two explicit inclusive shop dates (1–366 days). Resolve the store's authoritative IANA timezone or fixed offset (`±HH:MM`) before the read; a missing or invalid zone is an error, not UTC. Convert each bucket instant with that zone, including both occurrences of an hour when clocks go back. Changing the reporting zone regroups the same facts. The result contains only observed days and channels, ordered by day then channel, and each day's sum of the three counters. Missing days do not establish zero traffic or a collection start date.

The session query reports traffic separately. A checkout start records activity. Only the order records establish the corresponding sales and refunds.

## Metric semantics

- Count eligible orders and refunds for every payment method, including simulated payments. Sales totals describe order activity and can differ from settled funds.
- Sales include processing, completed and refunded orders. The shop-local order creation date determines the sales cohort, including across daylight saving changes. Later refunds adjust the original cohort. A paid order later cancelled leaves the sales cohort.
- Each period's optional `refunds_by_date` lists posted refunds by shop-local date, independently of the order's date and current status. Each row contains `date`, `currency`, `decimals`, `unknown_basis`, `amount` in minor units and `count` of refund receipts. Rows are ordered by the first four fields and appear only for groups with receipts. Each receipt counts once, including any unallocated amount. Replays add no receipt. This series is for reconciliation and never reduces sales a second time.
- Use the posting time on `commerce.order_refunds` and the order's frozen accounting currency, precision and rate. Sum the stored accounting amount of each receipt posted that day. Each receipt already includes the change in the rounded cumulative refund for its order, including earlier postings outside the report interval. Missing accounting evidence keeps the original tender and precision in a separate `unknown_basis=true` group.
- Sales before refunds = discounted order total (includes shipping, fees and taxes). Refunds are always deducted, using actual refund totals and tax, even manual refunds without line allocation. Fully refunded orders remain counted once. AOV divides sales by the number of eligible orders in the reporting unit, rounded to the shop minor unit. It is null when no order has that unit. Use the server's `average_order_value` for period totals, days, hours and attribution rows. Dividing by the full count would include orders whose money is reported separately.
- Each order freezes its accounting currency, precision and exact number of transaction units per accounting unit. Order totals, product net amounts, shipping, discounts, taxes and refund components use the [accounting values saved at posting](./commerce-v2-ledger.md). The accounting unit and the sale's original rate survive later currency changes.
- Totals, daily and hourly money, average order value and the product ranking include only orders matching the current accounting currency and precision. Each period's optional `currency_groups` reports the other units separately as `currency`, `decimals`, `orders`, `sales`, `refunds` and `unknown_basis`. A group with `unknown_basis=true` preserves original transaction amounts when historical accounting evidence is absent. Period, daily, hourly, attribution and customer counts cover all eligible orders regardless of currency. Group counts are subsets of those counts. Do not add them to the main count.
- Daily totals contain every date, including zero days. Prior period is independent and aligned by day index for chart comparison. Today is a partial calendar day; prior-day comparison covers that whole day and the UI says so.
- The customer cohort uses the profile linked to the order, including guest purchases. The first qualifying order determines the acquisition date. A shopper acquired before the period is returning. Orders that lack a link after erasure or import count as unknown even when they still carry billing details.
- Top 50 products/variants by line sales including line tax, net of allocated line refunds. Quantity is net of refunded quantity. The commerce report returns `product_sales_total` in shop minor units across **all** these groups before the top-50 limit. The product headline and shares use this total. Shares are unavailable when it is nonpositive. Deleted products retain order-line names/IDs. Unallocated refunds, shipping and fees cannot be attributed to a product; product sums need not equal store sales.
- Low stock: current published products/variants with an actual managed stock quantity at or below product-specific or shop default low-stock threshold, including zero/negative stock. This panel is explicitly **current**, not historical or affected by date filtering. Returns first 50 by stock then ID and total count.

## Boundary and errors

The report reads orders, posted refund receipts and their allocations in one repeatable-read snapshot. The order creation date determines the period for net sales, including later refunds. A refund's posting timestamp remains on the refund receipt for reconciliation. Unknown accounting bases appear separately without blocking the report. Money uses integer minor units, `currency` and `decimals`. `generated_at` is RFC3339 UTC and `timezone` is the shop timezone.

## Sales breakdown

The report uses the posting snapshots in shop minor units. The discount and shipping components exclude tax. Returns exclude refunded tax. Taxes include shipping tax and deduct refunded tax. Gross sales equal sales before refunds less shipping and tax plus discounts.

For each period, day and measured hour, `gross_sales − discounts − returns + shipping + taxes = sales`. Admin shows net sales as gross sales less discounts and returns. A future hour has no sales breakdown.

## Single-day reports: hourly (2026-10-25)

When the range is one day (`start == end`, including `today=true`), `current` and `previous` also carry `hourly`: 24 entries `{hour, sales, orders}` for shop-local hours 0–23, attributed like `daily`. Hours after the current shop hour of the shop's current day are `null` for `sales` and `orders`, so today's line stops at now. Hours that do not exist on a DST day are absent entries with both values `null`; a repeated hour sums both occurrences. Multi-day ranges omit `hourly`. The sessions block likewise carries `hourly [{hour, sessions, cart_sessions, checkout_sessions, converted_sessions}]` from `{prefix}merqa_sessions.hour`, with the same nulls for future hours and for days before `sessions_since`.

## Sessions (2026-10-25)

The v2 report reads retained, store-scoped first-party session buckets in PostgreSQL. It returns session, cart and checkout counts by shop day, hour and channel, with coverage beginning at the earliest retained bucket. Native reports include the ten leading groups per dimension, sorted by sessions descending and key ascending. The first measured traffic day after all legacy days starts conversion coverage. Days containing legacy sessions have null conversion counts, and historical aggregates without dimensions contribute only to channels and overall traffic. A measured day with no placed sessions reports zero.

For a date with no conversion coverage, keep the conversion count and rate unavailable. When all dates have coverage, divide the total converted sessions by the total sessions. A period with zero sessions has no conversion rate.

## Order attribution

Each period carries `attribution {model:"last_non_direct",window_days:30,attributed_orders,unknown_orders,channels,sources,campaigns}`. Breakdown rows are `{key,orders,sales}`; all amounts use the existing report expression, order creation date, paid/refunded status cohort, timezone, tax-included and refund-deducted, and recorded-rate rules. Missing snapshot is unknown. Source/campaign absent on a known touch is `(none)` (not unknown). Source/campaign lists retain top 49 by orders/key and collapse the remainder into `(other)`; channel list is complete. Each breakdown sums to the same commerce totals, even with refunds, deleted products or external order edits. Coverage = attributed_orders / total orders, null when no orders. No revenue percentage when total sales ≤0 and no channel conversion rate from incompatible session/order cohorts (session breakdowns carry their own converted sessions). Sessions and attribution are separately labelled.

GA4 traffic API and Google Analytics subpage are removed. Old `/analytics/google` UI links redirect to Analytics; old GA API routes return 404.

Source/campaign keys use `(unknown)` for missing order attribution and `(none)` for a known touch without that field; these reserved labels cannot collide with validated UTM text. Channels use `unknown`.
