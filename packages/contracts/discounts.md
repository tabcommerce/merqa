# Single-store discount rules

The engine reads active rows from commerce.discounts. A code rule requires an entered code matching a row in commerce.discount_codes after lowercase normalization. The start and end instants are inclusive. An absent currency applies to every currency. An empty market_ids list applies in every market. A nonempty list must intersect the active market and its ancestors. Codes attached to the same rule qualify it once.

The JSON definition has version 1 or 2, an optional condition and a required action. A missing condition qualifies every cart. Groups have kind all or any and a nonempty children array. Leaves have kind customer_tag, product_tag, vendor, currency or variant, mode any, all or none and a nonempty values array of strings. Variant IDs use positive canonical decimal strings. Cart-level product facts are the union across paid lines. A missing snapshot must not establish eligibility by exclusion.

Actions percent, fixed, fixed_per_item and free_shipping use basis_points, amount_minor, amount_minor and no numeric parameter respectively. Basis points range from 1 through 10000. Amounts are positive integers in the quoted currency. Unknown definition fields and versions fail validation.

Composition is stored once on the rule row. Among eligible rules in an exclusive group, choose the lowest final payable total on the original cart, including its line taxes and selected delivery rate, then higher priority, then lower id. Apply remaining combinable rules by descending priority then ascending id to the remaining balances. Compare that result with each eligible standalone rule and choose the lowest final payable total, preferring the combinable result on ties. A positive cap_minor limits the total saving per rule.

Percent actions floor the aggregate integer product divided by 10000. Distribute line discounts proportionally to eligible balances using the largest remainder method, with original line index ascending for equal remainders. Every line allocation is bounded by the remaining line balance and shipping discounts by the remaining shipping charge.

## 件数动作与配送报价

金额均为当前币种的最小单位。优先级降序、规则 ID 升序决定占用顺序。可选的 `variants` 限制买侧，空列表表示全部付费行。套装按组件指定变体。相同行的件按原始行序取用；每件至多参与一次件数动作。金额优惠只使用行的剩余金额，行分摊沿用最大余数法。

| kind | 参数与示例 |
|---|---|
| bundle | `components: [{variant, quantity}]` 与整套价 `amount_minor`。A×1+B×2 每套 201，两种单价均为 100。1A+1B 无优惠，1A+2B 减 99（33、66），3A+5B 减 198。 |
| tiered | `steps: [{minimum, amount}]` 是递增件数与对应到手单价。两件起 90、四件起 75，原价均为 100 时，混变体 2/3/4 件分别减 20/30/100。低于档位不优惠，低于到手价的行不涨价。 |
| spend_get | `threshold` 为含等号的金额门槛，`basis` 取 before 或 after（此前动作扣减后的金额）。200 送 20，原价 199 不送，200 送 20，此后再按 after 判断则不足 200。赠品奖励使用 gift_variant 与 get 替代 amount_minor。 |
| gift_loop | 每 buy 件送 get 件指定 gift_variant；max_uses 为次数上限，0 表示不限。每 2 送 2、最多两次、库存 3：买 1 不送，买 2 送 2，买 6 送 3 并报告短缺 1。 |
| shipping_offer | zones 和 methods 分别匹配所选配送区和方式，两者同时满足才免所选运费。US/ground 免 80；EU/ground、US/air 各照付 80。 |

赠品使用服务端提供的变体价格与可送库存。快照末尾追加普通变体行，该动作在该行分摊全额；后续动作只检查原付费行。多个规则共享赠品库存，短缺按规则 ID 报告。

金额上限 cap_minor 对行折扣按最大余数重分配，对运费直接封顶。赠品先按上限换算整件数，再按可送库存裁减；只有库存裁减计入短缺。例如单价 70、上限 145、可送三件时发两件并全额分摊 140。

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
