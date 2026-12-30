# Order editing, payment collection, returns, exchanges, refunds and cancellation

The Admin order detail exposes `currency_scale`, the number of decimal places frozen at purchase. Use it for order balances and manual refunds, including a scale of zero. Ledger refunds use the original receipt scale.

Orders, their lines, returns, refunds and fulfillments are native master data in the engine's PostgreSQL. An operation here never treats a status change as a payment, a refund or a stock receipt: money facts belong to the ledger ([commerce-v2-ledger.md](commerce-v2-ledger.md)) and stock moves along the order's fulfillment plan ([inventory-operations.md](inventory-operations.md)). Baseline rules: [README.md](README.md) "Standalone baseline".

## Durable writes and uncertain outcomes

Every write requires `orders.write`, the order's current `expected_version` and a UUID intent `key` bound to the store, the order, the action and the canonical body.

- The operation record, its receipt and its effects commit in one PostgreSQL transaction. A completed replay returns the existing receipt without repeating effects, even after later edits. A changed intent under an existing key is refused.
- A write that only touches the engine's own tables is therefore atomic: it is applied or it is not.
- A write that also calls a payment provider or sends mail follows the ledger discipline: claim the intent, do the I/O outside the transaction, commit the result. If the outcome of that I/O is unknown, the operation stays `unknown`. Rechecking the same intent resolves it against the provider or the recorded receipt and never reruns a claimed write blindly.
- A separate, explicit acknowledgement under the current version closes an uncertain operation as reviewed, preserving its original unknown outcome and the merchant's review note. That does not claim the original intent succeeded. The UI pins the original input and key while the outcome is unknown and requires an authoritative reload before a fresh write.
- An unfinished operation blocks new conflicting writes on the same order.

## Order edits

`GET /api/v1/orders/{order_id}/operations` reads the current order version, edit eligibility, line quantities, the outstanding payment link, operational returns and exchange links.

`PUT …/lines` takes `expected_version`, a UUID intent and bounded explicit line edits.

- Existing lines keep their identity and unit values. New product or variant quantities are priced and taxed by the engine's pricing at the time of the edit.
- No supplied total, transaction reference, paid flag or stock value is accepted. Totals are recalculated by the engine and stock follows the plan.
- A quantity raised beyond available stock is refused with nothing written; lowering never refuses. This is the one stock rule every order-line writer follows ([inventory-operations.md](inventory-operations.md) "Order edits and the one stock rule").
- In-place edits are allowed for unpaid `pending` or `on_hold` orders in the store currency with no refunds, no fulfillments and no pending payment operation. Drafts continue through the draft workflow. Settled or fulfilled orders use explicit returns and replacement orders, which preserve the original financial records.
- Changing an order never marks it paid. A collectible pending or failed order exposes its payment link for **Copy checkout link**; displaying or copying it sends no email and charges nothing.

Manual order create and draft save accept `order.shipping_lines`: at most 20 entries with `method_title`, a non-negative decimal string `amount` (excluding tax) and an optional decimal string `tax` (an absolute amount). Omitting the list keeps a draft's charges on a draft edit, with their tax while the store taxes the order by the same address; when the save changes that address, the kept charges are taxed again for the new one as charges sent without a tax, a tax stated earlier included. An empty list clears them. A draft read returns the saved shipping.

## Collecting payment

A manual draft is a `draft` order created in the Admin. The draft editor offers **Send invoice**, **Collect payment › Mark as paid**, and with **Payment due later**, **Create order** (a `pending` order). Unpaid orders offer the same in their Payment card, plus **Copy checkout link**.

`POST …/mark-paid` and `POST …/invoice` take `key` and `expected_version`. No amount, transaction id, status or paid flag is accepted: the order's own total is what is recorded.

- **Mark as paid** is allowed for a manual draft, or an unpaid `pending`, `on_hold` or `failed` order, with no provider payment or refund awaiting confirmation. A draft is first promoted to `pending` under a stock reservation; when its quantities exceed available stock it stays a draft and the operation fails. Any other order is marked paid only when the stock it still needs (tracked, non-backorder lines minus what it already deducted) is free of other orders' holds; otherwise the operation fails naming the product and the available quantity, and nothing changes. Marking paid records a manual payment in the ledger for the full total, deducts stock once and moves the order on. Nothing is charged. For agreed deposits, follow the [company payment rules](company-deposits.md).
- **Send invoice** accepts one required `to` address, up to five `bcc` entries (only the store sender or the acting staff member) and an optional plain-text `custom_message` of up to 5000 characters. It keeps the billing email unchanged. The operations snapshot exposes `can_send_invoice`, `invoice_email` and, for a placed order, `payment_url`. The order needs a linked buyer or a valid billing email and an eligible payment method. Company orders requiring review, terms or a deposit use their own collection flow.
- `GET /api/v1/orders/email-sender` returns `{ready, from, staff_email}`. Preview and send require a verified mail provider. `POST …/invoice/preview` accepts an optional `custom_message`. Preview leaves the order and inventory unchanged and shows a placeholder for a draft's payment link.
- Before sending a draft, ask the merchant to confirm creation of an unpaid order and deduction of stock. The API checks the version, pricing, stock, approvals and payment terms again. It commits the transition to `pending` and the send claim together. It then sends `customer_invoice` synchronously, outside the transaction.
- A durable receipt records `saved` on provider acceptance, `failed` on rejection or `unknown` without a confirmed result. None of these outcomes undo placement. A retry with the same key and request returns the recorded outcome without another submission. Check an uncertain delivery with the provider before initiating a new send from the order. Generic background mail retries exclude manual invoices.

### Merchant-shared checkout links

Payment links, invoice preview, sending and reading stored invoice copies require `orders.write`. A draft linked to a customer also requires `customers.read` for preview and send. The storefront applies the usual buyer sign-in or guest email checks when a customer opens the link. Copying the link has no side effects.

## Order emails in the timeline

- **Record.** When the mail provider accepted a customer email about an order (the `customer_*` order templates, `customer_invoice` included), the engine adds one timeline entry "<email name> sent to <recipient>" holding `template`, `to`, `bcc`, `subject` and the rendered HTML, keyed by the event id so a repeated report writes no second entry. Staff and account emails, and skipped, failed or unknown deliveries, write no entry.
- **Read.** The order's timeline entries carry `email` (`template`, `to`, `bcc`, `subject`, no HTML). `GET /api/v1/orders/{id}/emails/{note_id}` returns the stored copy; the Admin shows it in a sandboxed frame without scripts.
- **Resend.** `POST /api/v1/orders/{id}/emails/{note_id}/resend` requires `orders.write`, a verified provider, a UUID `key` and a `recipient` of `customer` (current billing email) or `me` (the acting staff member). It sends the stored subject and HTML without the previous Bcc. Only provider acceptance returns `{to}` and writes a new private timeline entry. Check with the provider on `503 order_mail_unconfirmed`. Replaying the same request cannot send a second message. A rejected copy returns `409 order_mail_failed`. Generic background retries exclude these manual sends. For invoices, review the current order and recipient and send a new invoice instead of reusing an old payment link.

## Return lifecycle

`POST …/returns` authorizes bounded item quantities under the current version. A return has an identity, quantities, a reason and receipts. Active authorizations cannot overlap beyond the quantity remaining after refunds and other active returns. Creating or approving a return neither refunds money nor restocks inventory. Each line can supply the public `shipment_id`. If omitted, exactly one shipment must cover the requested quantity after prior returns. Otherwise authorization returns 409 `return_unavailable`. Use separate authorizations to return units from different shipments of the same order line. A linked shipment must retain its warehouse and enough units to cover its returns.

`POST …/returns/{return_id}/receive` records explicit received quantities and per-line restock decisions.

- Partial receipt keeps the return open; all authorized quantities received makes it `received`.
- Restocked and damaged units draw from the same remaining deduction at the original shipment’s warehouse. Subtract refund reservations and earlier restocked or damaged units at that location. Backorders have no deduction. If two units arrive from a warehouse with one deduction left, record one as restocked or damaged and one as other. Preserve all other warehouses’ deductions. Missing balances or an unknown source for a requested stock credit require review and roll back the entire receipt. Each received unit is counted exactly once as restocked, damaged or other. Units without an outstanding deduction, including untracked items, count as other.
- The operations snapshot exposes each line's `restockable` units (the remaining deduction for tracked stock, else 0) so the receipt dialog can say ahead of time what can go back to stock; the return line's `restocked` count records what did.
- Once a receipt has recorded an item's stock disposition, later refund restocking for that item is refused: refund the money with restock disabled. Only restocked or damaged units release deductions. A mismatch between the remaining warehouse deductions and the order line requires review. On cancellation, the store restores only outstanding deductions.
- Receipt stock, dispositions and completion commit together. Each new receipt exposes `dispositions` alongside the requested `lines`. Each result records the order line ID, the shipment ID when known, the credited warehouse’s `location_id` when restocked, and counts for `received`, `restocked`, `damaged` and `other`. Historical receipts without evidence omit the breakdown.
- Closing a return explicitly waives unreceived quantities while keeping received and restocked history. Cancellation is allowed before receipt. A return record never implies provider money moved.
- Item receipts reduce the original order's remaining shipment allowance while preserving existing fulfillment quantities for tracking edits.
- In the service workspace, an authorized or partially received return appears as approved, a received or closed one as completed, a cancelled one as declined. The task queue filters by received quantity before pagination.

**Quantity rule.** Each item allocation records how many units settled
previously received returns and how many cancelled open shipment slots. It
settles unmatched receipts first, then cancels unsent units. Any remainder
covers units already shipped and consumes their return capacity. These
decisions are permanent, including when the merchant declines to restock.
An outstanding return reserves units until receipt or waiver. An itemized
refund that would consume those units fails with 409 `return_unavailable`,
even with restocking disabled. Unallocated cash remains independent.
An itemized payment refund and shipment writes use the same order lock.
A pending or confirmed claim first matches received returns. Of the remainder,
unshipped units are reserved against shipment and shipped units against new
returns. A failed claim releases its reservation. Posting replaces it in the
same transaction, even before the ledger acknowledges the posting.
A cash adjustment with zero units leaves fulfillment unchanged.

Order details, batch previews, shipment creation, corrections and order-level
label quotes use the same remaining quantities. A tracking edit may retain
the original items. A label purchase rechecks the quoted items under the
order lock before contacting the carrier. If the items have changed, request
a fresh quote. Labels for existing shipments use those shipment lines.
Later receipts cannot undo a cancellation or be matched twice. Shipment
correction must preserve coverage for refunded shipments and active returns.
The order, workspace, shipment guards and label previews share the same
remaining quantity. Use the server's `pending_quantity` directly. Subtracting
cumulative shipments, receipts and refunds from the ordered quantity counts
overlapping units more than once. Restocking is a separate warehouse decision.

## Exchanges

`POST …/returns/{return_id}/exchange` creates one linked unpaid replacement order from reviewed product quantities, after receipt. It copies the source customer and address context and uses current prices; a source in another currency must be reviewed by the merchant, not relabelled. The source refund and the replacement's collection are separate financial actions, shown with both amounts and links. Nothing fabricates a store-credit payment or nets two provider transactions. Replacement orders ship through their own fulfillment. A replay returns the same replacement identity, never a second order.

## Item and shipping refunds

Both manual and provider refunds use the same allocation for fulfillment
and inventory. Cancel outstanding backorders before physical units. A
backorder never created a deduction, so cancelling it credits nothing.
Reserve physical cancellations in plan order. The shipped portion can
only credit deductions at the shipping warehouse, excluding active returns.
Unused credits never transfer between refunds. Credited units cannot ship or be credited
again. Units already shipped from a different warehouse remain returnable there.
A credit against shipped units consumes return capacity at its own warehouse.
Receiving a return cannot reopen a previously cancelled shipment slot.
An unallocated cash adjustment alone does not cancel quantities.

For receipt-backed orders, an amount alone is allocated to remaining item and shipping balances by largest remainder in integer minor units, then across each line’s net and tax rates. A manual refund can have an empty external reference. The confirmed order projection applies requested stock returns exactly once. Pending and failed commands leave stock untouched. If a confirmed refund cannot credit every required warehouse balance, the financial result remains final and the complete stock adjustment stays pending. The operations snapshot reports the command key with action `refund.restock` and status `review`. Until the warehouse balances are repaired, receipt and competing stock restorations return 409 `stock_unavailable`. The worker retries the stock adjustment after repair without calling the payment provider again.

The Admin refund input accepts `refund_shipping` (default false). It requests all remaining original shipping and shipping tax, allocated to the order's shipping lines, never an amount-only substitute.

- The remaining amounts are resolved under the order's refund serialization after the idempotency replay check. Quantity zero on a shipping line cannot restock products.
- Selected product and shipping allocations scale together if the entered refund amount is smaller than their sum. Shipping already refunded cannot be allocated a second time. Order-detail shipping lines expose `refunded_total` and `refunded_tax`.
- Refund lines are derived from the order's original values. Cumulative quantities, including duplicate line ids, are validated inside the refund serialization. A completed same-key request returns its receipt without another refund or restock.
- A confirmed rejection permits a fresh refund key after correction. Transport failures, server failures and unresolved claims keep the outcome uncertain and require reconciliation.
- An online refund goes through the ledger `refund-apply` command and the original payment provider. When the order was paid by a method with no API refund, the engine records an offline refund and the merchant returns the funds separately.

The stock lock rejects manual inventory changes with 409 `merqa_inventory_locked`. A money-only refund remains available. A confirmed provider refund keeps its financial posting and queues any requested stock adjustment until the lock is released. Both automatic and manual recovery respect this lock.

### Resolve a pending refund restock

Before retrying, posting or writing off stock, reconcile the command with its
original line, stock owner, location and shipment status. A posted movement,
pending reservation or saved write-off consumes a warehouse credit once.
Conflicting or ambiguous evidence leaves the adjustment pending for review.
The worker skips that order and manual resolution returns 409 `stock_unavailable` until the evidence is reconciled.

`GET …/operations` exposes the pending command’s `key` and `lines`. Each line identifies the original order line, stock owner, warehouse, quantity and whether the corresponding balance still exists.

`POST /api/v1/orders/{order_id}/refund-restocks/resolve` requires both `orders.write` and `products.write`. Send the pending key as `command_id`, a separate UUID as `key`, the order’s `expected_version`, a `decision` and a nonblank `reason` of up to 1,000 characters.

- Choose `post` after verifying all original warehouse balances. The command credits exactly the outstanding units at their original locations. A missing balance or changed deduction rolls back the entire command.
- Choose `write_off` after confirming that the units cannot be restored. This releases the outstanding deductions without creating stock or movements. The refund remains marked as unstocked.
- The decision, quantities, staff identity and reason are recorded with the operation receipt. A private note records the decision and reason. Both decisions leave the confirmed payment and refund amounts intact.
- Staff and automatic recovery share the order lock. A repeated key with the same request returns the recorded result. A changed request under that key, a stale version or a command already resolved elsewhere returns 409.

## Order customer access

Admin order details, manual drafts, manual saves and contact changes carry `customer_id` as a canonical decimal string. Use `"0"` for no profile. Numeric JSON, leading zeros and values outside the signed 64-bit range are rejected on input. The Woo v3 projection retains its numeric ID.

A manual order or draft with a nonzero `customer_id` requires `customers.read`. An order contact can have a billing email different from the linked profile’s address. The optional `customer_page_id` follows that profile and is omitted without customer read access, a linked profile or a usable profile email. The presence of a profile does not imply account sign-in.

## Cancel order

`POST /api/v1/orders/{order_id}/cancel` accepts the operations snapshot's `expected_version`, a UUID `key`, explicit booleans `restock` and `notify_customer`, an optional plain-text `reason` (at most 1000 characters) and an optional positive decimal string `refund_amount` in the order currency. It requires `orders.write` and, when an amount is supplied, `orders.refund`.

- An unpaid order can be cancelled without an amount. If the order holds money, cancellation requires a refund. Refund provider payments separately before cancelling. An offline refund can be recorded in the cancellation transaction using a positive amount in the order’s frozen precision.
- Use the current operations snapshot and its `can_cancel` flag. The service rejects stale versions and disallows cancellation when the current state prevents it.
- Request `restock` to restore outstanding deductions. Units already accounted for by return receipts stay out of that balance. Set `notify_customer` to request a customer notification. Retry the same intent with its original key.

## Order details and available actions

The operations snapshot lists allowed status transitions and indicates whether cancellation and refund are possible. Each line carries its current returnable quantity. Only shipped physical units on processing or completed orders can be authorized. Existing receipts, outstanding authorizations and refunds reduce this allowance. Return receipts dispose of stock separately from refunds. A replacement is a separate unpaid order.

`PATCH /api/v1/orders/{order_id}/contact` requires orders.write and the observed order version. It changes only the order's customer link and address snapshots. Linking another account also requires customers.read. This grants the new customer access to this order. It does not rewrite the customer's address book, recalculate totals, move funds or send email. Draft edits continue to use the manual order form.

## Order and refund write ownership

| Writer and command | Serialization and durable result | Recovery |
|---|---|---|
| Admin creates or invoices an order | The order ID and intent key bind the operation receipt. Placement and stock reservation commit before sending the invoice. | Replay the receipt and check uncertain mail independently. |
| Storefront selects a card on an invoice | Lock the order and compare its version. Commit the stable checkout ID and method before asking Payments to start. The source and creation time are unchanged. | Resume the same checkout. An invoice has no cart expiry. |
| Payments registers an attempt | Bind the checkout under a shared order lock and journal the attempt before provider I/O. | Reconcile a late capture through the payment ledger and its outbox. |
| Jobs cancels an abandoned checkout | Lock the order, then check eligibility again in a fresh statement. Commit the transition and the order.cancelled event together. | A scan skips cancelled orders and any checkout with an attempt. |
| Jobs posts a confirmed refund's pending stock | Lock the order, check the inventory lock, verify the entire command and lock original balances in owner and location order. Commit the movements, balances, deductions, pending rows, refund flag and inventory.changed event together. | Repair the original location or unlock inventory. Startup, commit hints and safety scans recheck pending work without payment I/O. |
| Admin resolves stock manually | Under the same order lock, check the version and pending command ID. Commit post or write_off with its separate intent key and decision receipt. | Replay the saved decision. A competing decision must reload. |

Only orders with explicit source `storefront`, a checkout ID, Stripe or PayPal,
pending and unpaid status, no stock deduction, no deposit and no attempt qualify
for automatic cancellation at one hour from creation. Missing or unknown sources
remain pending. Review historical cancellations against payment receipts before
taking any action. Event consumers use the committed order or inventory change
for notifications and stock projections. External calls run outside these locks.
