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
