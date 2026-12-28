# Checkout, order and payment ledger

The engine's PostgreSQL is the only authority for a purchase: its frozen quote, its order, its stock and its money facts. There is no second system to project into and none to reconcile against, other than the payment provider for funds. This contract replaces the Woo-era draft, which split a purchase between the platform ledger and a native Woo order; the file name is kept so existing references resolve. Baseline rules: [README.md](README.md) "Standalone baseline".

## Identity and recovery

- The engine owns `(store_id, checkout_id)`, an immutable `quote_revision` and an increasing `attempt_id`. The store is the instance's own; a shopper, a request header or a body field never selects it.
- Every write carries those purchase bindings plus a store-unique `command_id`, an `intent_digest` and an `expected_version` (zero for creation). The digest binds the operation, checkout, revision, attempt and all semantic input, not a transport nonce or timestamp.
- Under purchase serialization an existing command is checked first: an identical completed replay returns its recorded result, even if the version has since advanced; a different intent under the same `command_id` conflicts. A new command with a stale version is refused without writing.
- A response identifies the checkout, revision, attempt, version and order. A mutation also identifies the command and its outcome.
- **No external I/O inside a transaction.** While a PostgreSQL transaction is open, or a row or advisory lock is held, never call the payment provider or object storage. Claim the intent in a short transaction, do the I/O outside, then compare the version and commit the result in another short transaction. Reconciliation resumes an interrupted intent.

## Four independent axes

A purchase has four state axes. They move independently; none is inferred from another.

| Axis | Values and allowed movement |
|---|---|
| `funds` | `unpaid` → `requires_action` / `processing` → `captured` or `failed`; immediate confirmation may skip intermediate states. Verified cancellation → `cancelled`. A late authoritative capture is reconciled even after local expiry. Only confirmed refunds move `captured` to `partially_refunded` / `refunded`. Funds are never inferred from the order axis. |
| `stock` | `none` → `reserved` → `deducted`, or `reserved` → `released`; renewal remains `reserved`. A failed accepted payment restores deducted stock exactly once. If a capture arrives without stock, record `stock_shortfall` until the merchant resolves it; never fabricate a reservation. |
| `order` | `absent` → `draft` → `pending` → `on_hold` (an asynchronous payment was accepted) or `paid`; `on_hold` → `paid` or `failed`; an expired unpaid order may become `cancelled`. Later lifecycle states (fulfilled, completed, refunded) follow [order-operations.md](order-operations.md). |
| `fulfillment_eligibility` | `shipping_blocked` until payment and stock permit shipping and the hold set is empty; then `eligible`. Adding any hold blocks again. Removing one hold cannot clear another. |

Display is a projection of all four axes and is never a write input:

- "Awaiting payment" for `pending` + `unpaid`.
- "Awaiting confirmation" for an accepted asynchronous payment (`on_hold`).
- "Ready to fulfill" only when `fulfillment_eligibility` is `eligible`.
- `captured + stock_shortfall + shipping_blocked` is shown as **paid, cannot ship**: the merchant replenishes or refunds. The engine never refunds automatically.

## What only the ledger may change

For an order created by checkout, only ledger commands may change its payment method, provider reference, paid time, totals, line items, order-axis state or existence. Every other writer (Admin, the public API, the ERP-compatible API, apps) is refused, without writing, when it attempts any of these:

- Setting a field outside the order's writable allowlist. The allowlist is customer note and order notes; address corrections go through the explicit order-edit flow in [order-operations.md](order-operations.md). A request that sets a field not on the allowlist is refused whole.
- Deleting a ledger-managed order, whatever its axes. Batch requests cannot carry such a write past the per-order check.
- Recording a fulfillment while `fulfillment_eligibility` is `shipping_blocked`. Eligibility is re-read at write time: an order that is no longer paid, whose stock is not deducted, or that has a recorded refund covering the items, blocks the shipment even if it was eligible earlier.
- Issuing a refund that does not go through `refund-apply` below.

Stock quantities change only through the inventory commands of [inventory-operations.md](inventory-operations.md). A product or variant write never sets a quantity, never silently initializes a tracked quantity to zero, and never changes a parent on behalf of a variant that inherits its stock.

## Order money and refund allocations

A checkout freezes the order currency and precision, shop currency and precision, exact market rate and accounting total in shop minor units. The rate expresses transaction units per shop unit at order creation. Manual orders use shop money at a rate of one. Draft replacement refreshes the snapshot. Rates must be positive decimals. Conversion rounds half up at the target precision. Historical records with no evidence of the accounting currency keep that side unknown.

Migration 89 recovers the original unit for native manual orders and checkouts without a market. For named checkout markets it requires evidence valid at order creation from the primary market document or the shop settings effective since then. Only an explicit unit rate and a valid original currency and precision qualify. A rate of one alone cannot identify the accounting currency. The migration fills the order, components and cumulative refund postings together and preserves existing snapshots and transaction amounts.

Each component inherits its accounting unit through its original order. The checkout market quote or the manual order's unit rate supplies the frozen conversion. A component write stores the original amount and the corresponding `shop_*_minor` integer in the same row and transaction. The order stores subtotal, discount, shipping, tax, total and refunded amounts. Product lines retain unit price and net and tax amounts before and after discounts. Shipping and discount rows retain their amounts and taxes. Discount allocations use transaction minor units as input, so conversion accounts for both scales. An absent source amount or missing accounting basis yields SQL `NULL`. A missing value cannot be inferred from current store settings.

For a posted refund, round the cumulative amount including this posting and subtract the rounded amount before it. Apply this rule to the order's gross refund and tax and separately to each original product or shipping line's net and tax. The order lock serializes postings. A backdated receipt keeps its place in posting order. An existing refund can record a later stock decision without changing its money. The refund header governs cash totals. Independently rounded component sums may differ by minor units, so determine any unallocated money in the original transaction currency before conversion.

Whole-store restore loads orders before their components and refund headers before allocations. The same conversion and posting triggers run during restore. The final in-transaction export must reproduce every member digest, including the original and accounting amounts, before the restored store becomes visible.

A payment claim uses the original positive product line ID as a decimal key and `shipping:<id>` for a delivery charge. A confirmed command posts at most one refund header. The original provider, mode and merchant account scope each external refund reference across all receipts, including after credential rotation. Manual and payment refunds write `commerce.order_refund_allocations` against the original order and product or shipping line. Each allocation records quantity, net, tax and the available original tax rate breakdown. The difference between the header amount and all allocated net and tax is unallocated money. It returns no physical units. A zero-price item can return units with zero money.

For a selected quantity, first round its share of the remaining gross balance half up. Split the requested cash across those shares by largest remainder, then split each share across remaining net and each remaining tax rate. Ties favor the lower original line ID, product before shipping, then net before ascending tax rate IDs. Both manual and provider returns subtract the amounts already posted to each rate. For a payment receipt, the frozen original line amounts govern each net and tax balance. Rounding the high-precision line tax again can differ from the sum actually captured across rates. The same captured amounts determine when a fully refunded download loses access. A prepared provider refund carries the individual product and shipping allocations. Under the capture lock the payment process checks the exact split against the receipt balance and rejects any mismatch.

The two sales views sum the posted allocations. Order readers, fulfillment, downloads, discount attribution and analytics use these sums. The Woo REST v3 list and detail retain the original sale currency and amounts. The original payment evidence stays within the payments role. Replaying a posted confirmation returns the stored receipt and preserves the first allocation, note and stock decision.

## Commands

Refund history shows a separate `review_state` when a recheck is quarantined. An unresolved refund at the recheck limit (1,000 turns, respecting provider-directed waits) enters `review`. A confirmed refund with a conflicting order version and no durable posting witness enters `confirmed_review`. Operators verify the original provider result or repair the order linkage before redriving the same event. A confirmed receipt permits posting or verifying an existing posting only. Redrive clears the retry count and retains the original command, reference and dispatch fence.

All mutations serialize the commands of one purchase before touching its resources. When stock is involved, lock **all distinct stock owners in ascending numeric order** (resolving parent-managed stock to the parent first), check every acquisition, and release on failure. No provider call and no object-storage call is made inside a stock lock.

| Command | Input → result | Effects, conflicts and interrupted work |
|---|---|---|
| `prepare` | Mode create / replace / renew, the frozen quote (items, shipping, taxes by rate, discounts, currency, exchange rate), fingerprint, expiry → order, revision, reserved owners and lease | Create the complete `draft` order first; for replacement require revision + 1, for renewal bind the existing revision. Under short stock locks verify the stored inputs and availability and establish the stock and discount-usage holds. Promote to `pending` after the locks are released. A price or stock conflict never authorizes a charge. Recovery finds a draft, a held-but-not-promoted order or an interrupted replacement and releases abandoned holds only after checking payment. |
| `status` | `checkout_id` or `command_id` → revision, attempt, version, order, command progress, axes and hold set | A read of authoritative records. Explicit not-found; never creates on read. Used after a timeout. |
| `release` | Targeted revision and attempt → released / already released | After cancellation is confirmed, clear only this expired or superseded reservation and its discount-usage hold. It applies to an unpaid `draft`, `pending` or already `cancelled` order, and to the `on_hold` order of an accepted asynchronous payment the provider later confirmed cancelled: cancel it and restore its deduction exactly once. An order in one of those states that carries a recorded receipt is a contradiction and is refused for review. Any other state, a paid order included, is refused before anything is written and without adding a hold; the refusal is recorded against the command, replays as the same refusal and leaves the purchase unclaimed at its version. |
| `settle` | Verified outcome and provider reference bound to the attempt → outcome and updated axes | `accepted`: move the order to `on_hold`, deduct stock once, block shipping. `paid`: under purchase serialization re-read the current rows, then mark paid; never deduct twice. Immediately before deducting, under the short ascending stock locks, re-prove that this order still holds its own unexpired reservation covering every line beside other live holds; otherwise answer `stock_shortfall` and do not deduct. |
| `fulfillment-hold` | Add or remove one reason (`dispute`, `unconfirmed_transfer`, `stock_shortfall`, `manual_review`) → the complete remaining reason set | Update only that reason under order serialization; a replay does not alter the set. Eligibility is decided from the full set. |
| `refund-apply` | Provider-confirmed refund reference (or an external accounting reference), amount, original line ids, quantities, net amounts and tax amounts by original rate → refund id | Serialize by purchase and deduplicate by refund identity first. The refund is capped at the order's recorded receipts minus prior refunds in the order currency, not at the order's face value. The ledger records it in the same transaction as the outbox fact; funds move only through the provider call made outside the transaction. |
| `state` | A bounded list of checkout ids → per-checkout axes, holds and version, or not-found | Batch read for reconciliation. A missing checkout is a per-item result; silence never implies a cancellation or a payment. |

## Reserve → Charge → Settle

1. **cancel-before-release.** Ask the provider to cancel first. Already paid → settle. Unknown or unreachable → keep the claim and reconcile; do not release.
2. **no mid-payment expiry.** An attempt's expiry alone never releases a reservation. `processing` and an accepted asynchronous payment are money already moving: keep the hold (or the `on_hold` deduction) until the terminal webhook or requery. An attempt still in `requires_action` at its expiry, including a PayPal order the buyer has not approved or approved but not captured, is abandoned: ask the provider to cancel before renewing the hold again, so a renewal that keeps failing cannot postpone it. Only a confirmed cancellation releases; a payment that beat the cancel settles as paid; while the answer is unknown, keep renewing the hold and ask again. If the provider answers that the attempt is still open and cannot be cancelled yet, the buyer can still pay: a renewal that is due then goes first, once, and the cancel is asked again after it.
3. **PayPal pre-capture hold renew.** Before a server-side capture, recheck and renew the reservation. A failed renewal cannot authorize a capture.

### Late capture after release

The direct payment service has no provider callback. For a released, cancelled or failed attempt with an original provider reference, order and usable original grant, servicing schedules authenticated reads after one minute, one hour, 24 hours and seven days from the release receipt. The safety sweep picks up due reads when the shop is idle. A successful read covers all elapsed checkpoints. The automatic scan looks back eight days, so a prolonged outage or a later discrepancy requires separate reconciliation. A buyer retry cannot request this check. A lost reply keeps the original read command. No read authorizes a charge, a wallet capture or a second release.

A confirmed late capture records its receipt and runs the normal settlement projection. An already cancelled order stays blocked for review. When inventory and discount quota are both unavailable, preserve both holds and the payment reference. A provider approval alone cannot reopen a cancelled wallet.

## Price and inventory gate

- The frozen quote is the source of every order amount. It preserves each line's net amount and its taxes by rate **before and after** discounts, at the precision the pricing engine computes in, before any rounding of a cart bucket. The selected delivery, the summed tax and the payable are each stored as computed; rounding a line or adding displayed lines never reconstructs them.
- Each applied discount is stored with its identity and its independent discount and discount-tax amounts. The exchange rate used is stored as the exact rate string read when the quote was issued.
- A ledger that cannot represent a quote refuses it. It never redistributes a difference.
- The stock gate is the engine's own location balances and holds ([inventory-operations.md](inventory-operations.md)). There is no external stock quantity to compare against.

## Money facts and events

- Captures, refunds, disputes and their receipts are recorded by the payment boundary, which connects with its own least-privilege database role and is the only place payment credentials are opened.
- Each financial change and its event fact are committed in one transaction (the outbox). Background work only dispatches and confirms facts that already exist; it never decides a funds outcome.
- A webhook is verified, then the provider is queried for the authoritative state before anything is recorded. A notification's body is never trusted as the funds state.
- Payments use the merchant's own Stripe and PayPal credentials. There is no platform account, no relay and no application fee.

## Security invariants

| Invariant | Statement |
|---|---|
| Store binding | Every ledger row and command is bound to the instance's store; no request input selects or overrides it. |
| Intent binding | A command id is bound to one intent digest for its lifetime. A changed intent conflicts; it never overwrites. |
| No shopper authority | Nothing a shopper or a webhook sends is unmarshalled into the server-side binding of amount, currency, merchant account or attempt. Those are loaded from the engine's own records. |
| Credential isolation | Payment credentials are sealed; only the payment boundary can open them. They never enter a log, an event, an export or the migration bundle in clear. |
| No lock across I/O | No provider or storage call is made while a database transaction or lock is held. |
| Exactly-once effects | Stock deduction, stock restoration, capture recording and refund recording each happen at most once per command, proven by the recorded receipt rather than by retry suppression. |
