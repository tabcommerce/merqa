# Replenishment experiments

These offline tools cannot authorize purchases. They do not install a worker, add
a checkout source or modify the permission model. A reminder or expression of
interest conveys no authority to store a payment method or renew an order.

## Stripe test account

The explicit sandbox test uses the card adapter's pinned API version and a
restricted test key for an expected account. It creates a synthetic customer,
saves a card with the initial payment, changes it via SetupIntent and exercises
off-session confirmation and an authentication challenge. Each payment is a
separate manual-confirmation intent. Only authenticated reads of the original
object count as evidence. Reject mismatched customer, method, environment,
attempt or amount. Never retry a confirmation on an uncertain response.

The sandbox creates test objects and simulated transactions. Use a dedicated
sandbox. Supply MERQA_STRIPE_TEST_ACCOUNT and MERQA_STRIPE_TEST_KEY through the
test process environment only. Run from the checkout root with GOFLAGS=-trimpath.

```sh
go test ./packages/go/platform/payments -run '^TestStripeReplenishmentSandbox$' -count=1 -v -args -replenishment-sandbox
```

A missing permission stops the probe at the affected operation. Success does
not enable any shop setting. The normal test suite uses local HTTP fixtures.

## Offline shadow schedule

Run the [sample](../../services/jobs/cmd/replenishment-shadow/testdata/two-cycles.json)
with synthetic inputs only. The command reads one JSON document from stdin.
It has no store connection, delivery transport, payment provider or order writer.

```sh
go run ./services/jobs/cmd/replenishment-shadow < services/jobs/cmd/replenishment-shadow/testdata/two-cycles.json
```

Choose one of the following explicitly.

* `once` quotes a single purchase.
* `interest` shows the ordinary and proposed replenishment prices. It schedules nothing.
* `reminder` models one optional reminder. A permitted channel and explicit
  opt-in are required. Opening it uses a fresh ordinary offer.
* `shadow` models an isolated contract after a successful first purchase.
  It cannot be reached from a reminder, marketing consent or interest selection.

All amounts are USD cents. Use a single fixed, tracked SKU and a single
standard delivery rate. The regular unit price less the plan discount is
rounded to the nearest cent, half up. Take the lower of that and the current
public unit price. Calculate merchandise tax using native order rules.
Delivery is a final tax-inclusive amount. No other discounts are accepted.

The initial quote sets the unit, delivery and total ceilings. Anchor dates
are local wall times at minute precision in the specified IANA zone.
Add 4, 6 or 8 calendar weeks. Use the first occurrence in a fold and the
first valid minute after a gap. Events are ordered by absolute time.
Cycle 1 is the initial quote. A new cycle needs a successful notice at least
72 elapsed hours before its due time. An increase from either ceiling or
notice blocks that cycle. Expired, missing or rejected notices cannot
authorize a later cycle. A due event more than six hours late pauses
the schedule. A projection has no financial effect.

Skip advances the cycle. Pause invalidates pending notices. Resume requires
a newly chosen future local date and a new notice. Cancel is terminal.
Events for old cycles cannot change the current one. No side effects occur
when a scenario is repeated.

## Process boundary experiment

A shadow worker may sign a single projection with its own ephemeral Ed25519
key. The receiver must already know the public key and the complete expected
binding, including store, contract, cycle, versions, merchant generation,
order, inventory proof, quote digest and expiry. Neither a shopper signature
nor a shadow signature is valid for the other audience. This is a simulation
protocol only. No production listener accepts it. A verified signature alone
cannot establish current consent, valid stock, or permission to debit.

## Scenario fields

Use the [reminder example](../../services/jobs/cmd/replenishment-shadow/testdata/reminder.json)
to model a reminder opening after a price change. Set `OptIn` only for reminders.
`Accepted` on a reminder models channel permission and acceptance. On a notice
it models a provider receipt. A second failed notice invalidates the first.
`TaxE4` uses 0.0001 percent units. Omit `Sale` when there is no active sale.
`Available` is an observed count, never a reservation. All offers in the same
scenario must have the same SKU, quantity, market and currency.

Use `notice` and `due` with complete offers. Use `skip`, `pause`, `resume` and
`cancel` with the current cycle number and timestamp. Supply a local `Date`
in YYYY-MM-DD format for resume. The new cycle retains the local time of day.
A blocked projection does not initiate recovery, follow-up mail or collection.

## Test store contracts

These interfaces use a separate purchase agreement, distinct from newsletter
consent. All four controls start off. Only Stripe test mode is eligible.
Restoring a store blocks new admission. A pause, cancellation or freeze must
win against any later admission. Previously admitted funds remain subject to
reconciliation and ordinary order handling.

* Owners configure the independent controls with PUT /api/v1/purchases/settings
  and publish an immutable plan version with POST /api/v1/purchases/plans.
  Use the current version to edit a plan. Enrolment and freezing are separate.
* Order readers use GET /api/v1/purchases for plan versions, contract attention
  and stock requirements for the next 7 and 28 days. Projections reserve nothing.
* Order writers may pause or cancel with POST /api/v1/purchases/contracts/{id}.
  The current contract version and a nonempty reason are required. Staff cannot
  authorize purchases, set amounts or supply a payment method.
* The explicit purchase_contracts.read scope allows an integration to read
  /purchase-contracts/{id} only while extensions are enabled. This view
  excludes contact details, addresses, authorization text and payment data.
  Signed purchase_contract events carry a stable event ID, contract ID,
  version, cycle and any related order ID. Revenue belongs to order.paid.
