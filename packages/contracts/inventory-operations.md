# Inventory operations

Locations, balances, order routing, holds, purchase orders and transfers. The engine's PostgreSQL is the only stock authority: a stock owner's quantity **is** the sum of its location balances, and every change is a recorded command in one database transaction. There is no second quantity to reconcile against. Baseline rules: [README.md](README.md) "Standalone baseline". The single-item listing and adjustment are in [inventory.md](inventory.md); how a purchase reserves and deducts is in [commerce-v2-ledger.md](commerce-v2-ledger.md).

## Stock owners, locations and balances

- **Stock owner.** A simple product, a variable product tracking one shared quantity, or a variant tracking its own. A variant that inherits shared stock uses its parent as owner. Untracked and unsupported stock is never silently converted into a tracked owner.
- **Identity.** Each active stock owner has an immutable inventory UUID. The sale item’s tracking policy resolves to its own or its parent’s owner through `commerce.sale_inventory`. A tracked item awaiting its first balance has an owner number and zero available units. An untracked item has no assigned owner. Turning off tracking detaches the offer from the pool. Deleting the owning product or variant retires the UUID and removes its balances. Reusing a public product or variant number creates a separate lifetime. Previous count commands, adjustment receipts and movements never transfer to the new owner. Shared variation writes also bind the concrete sale item’s UUID.
- **Location.** A named location has a stable id, `name`, `country_code`, `state`, `city`, `postcode`, `address`, `phone`, `fulfills_online` (default true), `rank` (a unique order among active locations), `active` and a version. A location in US, CA or AU needs `state`. Location addresses are merchant-owned metadata; the Shippo capability uses them as the label sender.
- **Unassigned.** Location `0` is the explicit balance for stock whose physical location is not known: quantities adjusted without a location ([inventory.md](inventory.md)), imported during migration, or written through an interface that has no location (the ERP-compatible API). It can become negative, which is a debt the merchant reconciles with a count. Unassigned is immutable and cannot be archived.
- **Balance.** One integer per `(stock owner, location)`. Named-location balances are never negative. The owner's total is the sum of all balances, including Unassigned; it is derived, not stored separately.

Deactivating (archiving) a location requires zero balances, no outstanding document involving it and no shipping rate that ships from it; it turns the location's pickup off. An inactive location can be activated again and is ranked last. `POST /api/v1/inventory-operations/locations/rank {ids, expected_version}` takes a complete permutation of the active named locations.

## Movements

Every change to a balance is a movement in the ledger, recording before and after balances, the owner total, the reason and the document or request id.

- **Allocation** moves a positive quantity between Unassigned and a named location; the owner total does not change.
- **Count** sets one location's balance to a reviewed physical count and changes the owner total by the delta. A count uses the reviewed stock version; a concurrent change causes a conflict.
- **Order** movements deduct and restore along the order's fulfillment plan (below).
- **Reassign** moves planned stock between locations for an order; the owner total does not change.

Imported opening quantities are recorded as one opening movement per owner. Completed movements, document lines and command receipts survive product deletion. An active hold, an outstanding order deduction, a pending refund restock, an unresolved stock command or an open purchase or transfer with outstanding units blocks deletion and disabling stock tracking.

Every write respects the inventory read-only setting. **Holds floor:** allocation, count and transfer dispatch refuse with 409 `below_holds` when they would leave a named location below its active holds. Editing a product or variant also returns 409 `below_holds` if changing stock management would consume stock held by an active checkout.

## Order routing

`plan(lines, destination, forced_location?)` takes lines `{key, product_id, owner_id, quantity, backorders}` and returns `{shipments: [{location_id, lines: [{key, owner_id, quantity, backorder}]}], location_needed, hash}`.

The locations an order can ship from come from the shipping options of the destination's shipping sources ([shipping.md](shipping.md)): the union of the locations named by their enabled rates, or every location when one of them names none. A destination with no shipping source is routed like an order without a destination: every active location that fulfills online orders.

Rules:

1. Candidates are active, `fulfills_online` locations in that set, ordered by `rank`. Available stock is the balance minus the holds of other orders.
2. If a candidate can fill every line, pick the first such candidate.
3. Otherwise repeatedly pick the candidate covering the most remaining units (ties go to rank) and allocate up to its availability, until no candidate covers anything.
4. The remainder goes to Unassigned, last.
5. For lines that allow backorders, the shortfall goes to the first candidate with `backorder: true`.
6. A forced location must fill every line from its own stock, or the plan is refused.
7. A store with no named locations, or one active location, yields a single shipment.

## Holds

A hold records its order or checkout, inventory owner, optional location, quantity and optional expiry. An unassigned hold reduces the shared online pool. Checkout reservation, renewal and settlement check each named location and the entire pool under the same ordered balance locks. Only the current order’s own holds are excluded. A location that stops fulfilling online orders cannot supply a later payment.

Stock and reservation writes enqueue cache invalidation in the same transaction on hosted stores. Public catalog pages expire by the earliest live reservation deadline in their snapshot, including the stale response window.

- Reserving an order computes the plan and locks the balance rows in ascending owner order. If a location's balance minus other holds is short, the reservation is refused. If the plan's price for the chosen shipping rate differs from the quoted price, it is refused with 409 `merqa_shipping_changed` before the order is placed; the shopper reselects shipping and retries.
- A storefront checkout holds stock for the store's configured hold minutes ("Hold checkout stock"). An order the merchant creates (Create order, exchange replacement) holds its stock until it is paid, cancelled, failed or deleted; edits and re-reservations keep that horizon. An unpaid order the merchant no longer wants must be cancelled to free its stock.
- An attempt's expiry alone does not release a hold while money may be moving ([commerce-v2-ledger.md](commerce-v2-ledger.md) "Reserve → Charge → Settle").

## Fulfillment plan

An order's plan is a list of `{item_id, owner_id, location_id, quantity, backorder}`, written at reservation and finalized when stock is deducted.

- Deducting, cancelling and refund restocks move balances along the plan, including Unassigned debt.
- An order created without a plan (through the ERP-compatible API or an import of an open order) is routed when its stock is deducted if it has a shipping address. Otherwise it deducts from Unassigned and is flagged `location_needed`.
- The plan also places the order's shippable untracked lines, routed the same way. Virtual untracked lines stay out.

**Availability.** For each active named location that fulfills online orders, subtract its active holds and clamp the result to zero. Sum those amounts once per stock owner, subtract unassigned holds and any negative Unassigned balance, then clamp the total to zero. A hold with no expiry remains active. Positive Unassigned stock must be allocated before it contributes to online availability. Variants sharing their parent’s stock draw from this one pool. A backorder policy may allow a sale even when no units are immediately available.

## Order locations

**Change location.** `POST /api/v1/orders/{order_id}/locations` (`orders.write`) takes `{moves: [{item_id, from_location_id, to_location_id, quantity}], expected_version, idempotency_key}`.

- The order-location `version` covers the order's plan, its fulfillments and the balances involved.
- Only unfulfilled planned quantity at `from_location_id` can move: planned there minus quantities already shipped from it.
- `to_location_id` must be an active named location whose available stock covers the non-backorder quantity.
- Before the order's stock is deducted the move transfers holds. After, it books a `reassign` movement: credit the source (or Unassigned), debit the target, owner total unchanged, order reference recorded. Backorder quantities move only in the plan.
- `location_needed` is cleared when no non-backorder planned quantity remains on Unassigned; the change is recorded on the order timeline.
- Refused for cancelled, refunded or completed orders, fulfilled quantity, unknown lines, stale versions and changed-intent replays.

**Shipment location.** A fulfillment may carry `location_id`. When it is omitted and every remaining unfulfilled item sits at one location, that location is implied. Items must fit the unfulfilled planned quantity at the location; otherwise the request gets 422 `location_mismatch`, or `location_required` when items span locations. An order without a plan needs and stores no location.

Order details, shipment creation and shipment corrections use the same quantities. Subtract unshipped stock credits and existing shipments at their assigned locations. Allocate the line's remaining unfulfilled quantity to physical stock across all locations before allocating any to backorders. A backorder can ship only from its assigned warehouse. It carries no stock deduction to restore on return. A correction can reuse its original quantities only at the original location. Only locations with positive remaining quantities count when inferring the location of a new shipment.

**Order read.** `fulfillment_locations` lists `[{location_id (0 = Unassigned), name, address fields, lines: [{item_id, quantity, unfulfilled, backorder}]}]` in plan order. Shipments include `location_id`.

## Order edits and the one stock rule

When an order's line quantities change after routing, stock follows the plan. Every writer of order lines behaves the same: the Admin in-place edit, draft finalisation, the public API and the ERP-compatible API.

- Removing a line or lowering its quantity returns stock to the locations that line was planned at: Unassigned and backorder parts first, then named locations in reverse plan order. The plan shrinks to match. Lines whose stock was never deducted release their holds the same way.
- Adding a line or raising its quantity routes the added quantity with the rules above (without a shipping address it goes to Unassigned with `location_needed`). The plan grows, and the stock is deducted at that location, or held if the order's stock is not deducted yet.
- Every path takes the stock locks of the order's lines, its plan and the products named in the edit before anything is written, and keeps them until the plan has followed. A busy lock refuses the edit with 409 `merqa_stock_busy` and nothing written.
- **One stock rule.** For each tracked stock owner that does not allow backorders and whose quantity on the order rises, the new quantity must fit the owner's stock, plus what this order already deducted, minus other orders' holds. The quantity before the write counts as 0 when the order is new or a draft. A pending order with a pickup location must still be fillable there. Otherwise the write is refused with nothing written: 409 `insufficient_stock` (`merqa_location_cannot_fill` for pickup). Lowering a quantity never refuses, even when another line on the order is already short. Writes that leave the order a draft, products that allow backorders and untracked products are not checked. A merchant who wants to sell beyond stock turns on backorders or stops tracking stock for that product.
- Fulfilled quantity is never edited.

## Purchase orders and transfers

A document contains up to 50 distinct tracked stock owners, positive integer quantities, location ids, supplier or reference and an expected date.

- **Purchase orders** move `draft` → `ordered` → `partially_received` → `received`. Cancelling a draft, ordered or partially received PO closes only outstanding quantities; stock already received remains. Receiving takes per-line incremental quantities bounded by the outstanding amounts and credits the destination balance.
- **Transfers** move `draft` → `in_transit` → `partially_received` → `received`. Dispatch requires enough source balance after holds and removes the dispatched stock from the source while it is in transit. Receiving credits the destination. A draft can be cancelled. After dispatch, a reviewed "return outstanding stock" operation credits only the remaining in-transit quantity back to the source; received quantities stay, and the document ends as `returned`. No automatic timeout pretends a physical shipment was received or returned.

All stock lines, document progress, movements and the applied receipt commit in one transaction. Stock owners are locked in stable numeric order. A failure rolls back stock and bookkeeping together; no partial receipt or duplicate quantity is accepted.

Receiving reconciles only the explicitly requested positive receipt lines; returning a transfer reconciles only its still-outstanding positive quantities. Completed historical lines remain readable after a product is deleted and do not block other lines. A missing product on a line the transition actually affects still rejects the whole transition.

## Mutation identity and interrupted responses

- The client first prepares a random request UUID for a specific action and target and receives a five-minute deadline. It keeps only request, action and target metadata in a browser journal, never quantities or supplier content.
- Applying the prepared request binds a canonical intent hash. An exact replay returns the original receipt; a changed intent conflicts. Request identity, the action and any stock or document writes commit together.
- Reconciliation distinguishes prepared/running, applied, failed and expired. A live lock prevents an interrupted operation from being pronounced absent. Once the deadline has passed and no writer holds the lock, expiry is terminal and a late application is refused, so a delayed request cannot write after the UI has cleared it.
- An applied receipt returns the resource id so a refreshed page can read the result. An unknown response never generates a fresh mutation automatically.

## Admin surfaces and permissions

Inventory links to per-item locations and history, location management, purchase orders and transfers. Product and SKU search selects stock owners; users do not enter raw ids. Document detail shows ordered, dispatched, received and outstanding quantities and only the applicable transitions. Stock returns require explicit physical confirmation. Forms expose version conflicts and interrupted-operation recovery; read-only roles and the inventory lock disable writes.

The Admin routes are under `/api/v1/inventory-operations/*` (locations, stock and history, allocate, count, documents and their transitions, request prepare and reconcile). Reads require `products.read`, operational writes `products.write`, and location administration `settings.manage`.

Consult [the error catalog](errors/codes.json) for registered codes. Audits include only action, resource and request ID. Omit supplier, address and body contents.

## Opening stock

Opening stock entered on the product form goes to the first ranked active online fulfillment location, including the opening balances of individually tracked variants. With no named location the engine creates the store's first location. Negative opening quantities remain Unassigned debt. The upgrade moves positive Unassigned balances when the store has exactly one named location. In a store with several locations the inventory detail offers the merchant allocation.
