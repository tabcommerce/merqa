# Single-store discount rules

The engine reads active rows from commerce.discounts. A code rule requires an entered code matching a row in commerce.discount_codes after lowercase normalization. The start and end instants are inclusive. An absent currency applies to every currency. An empty market_ids list applies in every market. A nonempty list must intersect the active market and its ancestors. Codes attached to the same rule qualify it once.

The JSON definition has version 1 or 2, an optional condition and a required action. A missing condition qualifies every cart. Groups have kind all or any and a nonempty children array. Leaves have kind customer_tag, product_tag, vendor, currency or variant, mode any, all or none and a nonempty values array of strings. Variant IDs use positive canonical decimal strings. Cart-level product facts are the union across paid lines. A missing snapshot must not establish eligibility by exclusion.

Actions percent, fixed, fixed_per_item and free_shipping use basis_points, amount_minor, amount_minor and no numeric parameter respectively. Basis points range from 1 through 10000. Amounts are positive integers in the quoted currency. Unknown definition fields and versions fail validation.

Composition is stored once on the rule row. Among eligible rules in an exclusive group, choose the lowest final payable total on the original cart, including its line taxes and selected delivery rate, then higher priority, then lower id. Apply remaining combinable rules by descending priority then ascending id to the remaining balances. Compare that result with each eligible standalone rule and choose the lowest final payable total, preferring the combinable result on ties. A positive cap_minor limits the total saving per rule.

Percent actions floor the aggregate integer product divided by 10000. Distribute line discounts proportionally to eligible balances using the largest remainder method, with original line index ascending for equal remainders. Every line allocation is bounded by the remaining line balance and shipping discounts by the remaining shipping charge.

## Quantity actions and delivery quotes

Use minor units. Assign units in priority order, breaking ties by ascending rule ID
and then original line order. Each unit participates in at most one quantity action.
An empty `variants` list admits all paid lines. For counted items, IDs share
the catalog sequence. A product ID includes all its variants or the simple
product itself. A variant ID includes only that variant. A line matching
both is counted once. Explicit product lookups also resolve published
variant IDs to their parent name, variant title and SKU. Bundles specify their component
variants. Monetary actions apply to remaining balances only.

| Kind | Parameters and examples |
|---|---|
| `bundle` | `components: [{variant, quantity}]` and bundle `amount_minor`. At 100 per item, A + 2B for 201 saves 99 (33 and 66). A + B saves zero. 3A + 5B saves 198. |
| `tiered` | Increasing `steps: [{minimum, amount}]` set unit prices. At 100 each with tiers 2 at 90 and 4 at 75, quantities 2/3/4 save 20/30/100. Never raise a lower price. |
| `spend_get` | Inclusive `threshold` with `basis` of `before` or `after` prior discounts. Saving 20 on 200 leaves 180 for the next after test. Gifts use `gift_variant` and `get` instead of `amount_minor`. |
| `gift_loop` | Every `buy` units earns `get` of `gift_variant`. Zero `max_uses` means unlimited. Buy two, get two twice with three in stock yields three gifts and one shortage on six purchases. |
| `shipping_offer` | Both `zones` and `methods` must match. A US ground offer waives 80 for US ground only. |

Append gifts at server prices and allocate their full value to the originating
action. Later rules inspect original paid lines and share remaining gift stock.
Reallocate capped line discounts by largest remainder and cap shipping directly.
Apply `cap_minor` to whole gift units before inventory. Only inventory cuts count
as shortages by rule ID. At 70 each, a cap of 145 allows two gifts worth 140.

### Version 2 definitions

Version 1 accepts the original four action kinds. Version 2 accepts them and the following actions. In each example the paid cart has variant 1 × 1 and variant 2 × 2, at 100 each. The selected delivery is US/ground at 80. Gift variant 9 costs 70 and has one unit available.

| Definition | Line allocations | Shipping allocation |
|---|---|---|
| `{"version":2,"action":{"kind":"bundle","components":[{"variant":1,"quantity":1},{"variant":2,"quantity":2}],"amount_minor":201}}` | 33, 66 | 0 |
| `{"version":2,"action":{"kind":"tiered","steps":[{"minimum":2,"amount":90},{"minimum":4,"amount":75}]}}` | 10, 20 | 0 |
| `{"version":2,"action":{"kind":"spend_get","threshold":300,"basis":"before","amount_minor":20}}` | 7, 13 | 0 |
| `{"version":2,"action":{"kind":"gift_loop","gift_variant":9,"buy":2,"get":1}}` | 0, 0, 70 | 0 |
| `{"version":2,"action":{"kind":"shipping_offer","zones":["US"],"methods":["ground"]}}` | 0, 0 | 80 |
| `{"version":2,"action":{"kind":"buy_get","buy":1,"get":1,"basis_points":10000}}` | 100, 0 | 0 |

Trial quotes compare final payable on each candidate’s own expanded snapshot. A fully discounted gift contributes zero merchandise payable. Checkout supplies the tax and delivery callback. Simulation without a callback uses the supplied line bases and delivery charge. Both paths use the same selected allocations and quantity occupation. In a payable tie an actual gift may win over an empty basket of offers.
## CEL eligibility

A null expression skips this predicate. A present expression must pass
`expr.Validate(source string) expr.Validation` on save. D4 exposes the same
JSON result for editor validation: `valid` (boolean), `estimated_cost`
(unsigned integer, zero when unavailable), and `errors` (an array of
`{line, column, message}`). Lines and Unicode character columns start at one.
Source-wide diagnostics point to (1,1).

The result type must be bool. The snapshot variables are cart (subtotal_minor,
currency, lines), customer (logged_in, tags, order_count, total_spent_minor),
market (string identifier), and now (timestamp supplied by the quote). Each
line has product_id, variant_id, tags, vendor, quantity, unit_price_minor.
Identifiers and minor amounts on a line are integers. An unavailable variable
is omitted. Supply only complete facts for an object. Unknown tag lists differ
from known empty lists.

Source is limited to 4096 UTF-8 bytes. Input lists and strings are limited to
256 entries and 256 bytes respectively. Maximum estimated CEL cost is 20000,
runtime cost is 1000, and the evaluation deadline is 10 ms. Failed or late
evaluation skips the rule. A process-local LRU retains up to 128 successful
compilations indexed by SHA-256 of exact source.
