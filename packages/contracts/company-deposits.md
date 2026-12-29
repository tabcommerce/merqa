# Company deposits

A company order can split its total into a deposit and a balance. The order's
`business` snapshot records `deposit_percent`, `deposit_amount`, `balance_amount`
and `deposit_received`. The amounts are decimal strings in the order currency.
Changing the location's terms does not change a placed order.

## Recording an offline payment

Read `GET /api/v1/orders/{order_id}/operations` for the current version and
available actions. Send `POST /api/v1/orders/{order_id}/company-deposit` with
a UUID `key`, the `expected_version` and an `action` of `receive` or `return`.
The server uses the amounts on the order. The endpoint records a transfer the
merchant has already completed outside Merqa. It never calls a payment provider.

- `can_receive_deposit` allows a member with `orders.write` to record the deposit
  on a placed, unpaid company order. Drafts must first be placed.
- `can_return_deposit` allows a member with both `orders.write` and
  `orders.refund` to record the return of the entire deposit before settlement.
  Return a held deposit before cancelling the order.
- The order workspace displays `partially_paid` and supports the same payment
  filter while the deposit is held. The total stays unchanged. The internal
  funds state stays unpaid until the merchant
  receives the balance and confirms it with `POST …/mark-paid`. Only then
  does the order emit `order.paid`. After settlement use the regular
  [order refund operations](order-operations.md) for the full payment.

Each change updates the order version and adds a private timeline entry.
A successful command returns an order operation outcome with status `saved`.
Retry with the same key and body, or use `POST …/operations/recheck` with the
original key after an uncertain response. A different command with that key,
a stale version, or an unavailable transition returns 409. Reload the order and
its operations after each change.

## Paying by card

An automatic company order with an agreed split can use the store's selected
Stripe account. A checkout submission keeps the full `expected_total` and
confirms the deposit. On the original order's payment page, echo the displayed
`payment_part` (`deposit` or `balance`) and `amount_due` (minor units) in
`payment_data`. Both must match the current instalment. Use a new tender
for the balance even when the two amounts are equal. A previously registered
offline deposit leaves only the balance payable. A review draft cannot take
a card payment.

Both charges use the same order, with separate journal revisions, provider
references and capture receipts. A captured deposit leaves the order unpaid
and reports `awaiting_payment`. Only settlement of the balance publishes
`order.paid`. A dispute on either receipt blocks further collection. Refund
each card payment against its own original receipt using
`POST /api/v1/payment-receipts/{receipt_id}/refunds`. The deposit has no
refundable item quantities. The balance owns the units once, independently
of the money allocated to each payment.

The original buyer can pay the outstanding balance after partial or full
shipment. A payment preserves the order's existing completion date. If the
deposit was recorded offline, refund the card balance from its receipt first.
Once the entire card refund has been posted, the merchant can record the
offline deposit return with an amount-only order refund. Do not request a
gateway refund, shipping refund, item quantities or restock for the cash return.
