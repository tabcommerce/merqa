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

## Offline contribution report

Use [synthetic exposures](../../services/jobs/cmd/replenishment-shadow/testdata/contribution.json)
to compare the options shown to eligible shoppers, including those who
never purchase. This report describes each group without inferring causality.

```sh
go run ./services/jobs/cmd/replenishment-shadow --contribution < services/jobs/cmd/replenishment-shadow/testdata/contribution.json
```

Supply one exposure per merchant, SKU and synthetic numeric customer ID.
Use `reminder` for the reminder offer and `automatic` for the group shown
the additional automatic option. Both groups can buy once. The report
separates merchants, SKUs, channels and offer groups. Use RFC 3339 timestamps.
Each window starts at exposure and excludes the instant exactly 56 days
later. Windows still open at `AsOf` contribute only to `Observing`.

Each entry records amounts in USD cents. Add pre-discount merchandise
(`Gross`) and shipping collected, then subtract discounts, tax included in
the receipts, goods, packaging, fulfillment, payment fees, net refund losses
and extra support costs. Record each amount once. An exposure without entries
contributes zero. `TotalCents` includes only mature windows. Divide by
`Mature` to obtain `PerEligibleCents`, rounded to the nearest cent with ties
away from zero. The mean is null until a window matures.

## Shopping and managing deliveries

Base 2.19.0 shows purchase options for an eligible SKU on the product page.
The default is a one-time purchase. A custom theme can request
`GET /api/storefront/v1/purchase-plans?product_id=10&quantity=2` with the
current market and locale. Use the returned unit and subtotal in minor units.
Refresh both on quantity changes. A simple product has a zero variant ID.
Only show plans matching the selected variant, product and currency.

Use the market-prefixed checkout URL with `purchase_plan`, `product_id` and
`quantity` for a separate delivery agreement. This route always uses the
same checkout form as a one-time order. The delivery address determines
shipping. Include a separate `billing_address` in both requests if the
first order uses one. Changing either address requires a fresh quote.
Display the quoted `shipping_method_name` beside the shipping price.
Send the required `contact_email` and optional `customer_note` only on
confirmation. They belong to the first order. The authenticated customer
retains the agreement and receives any renewal notices.

Use the same order schedule, agreement and confirmation for every gateway.
Show the merchant's terms in the language supplied, beside the agreement.
Product offers and quotes return the plan version's translation for the
exact storefront locale, falling back to the merchant's original terms.
The quote binds the selected language, displayed text and plan version.
Keep the original terms and the accepted text with the authorization.
The customer's account shows the accepted text even when viewed in another
language. Renewal checks the original terms against the contract's pinned
plan version. A later plan publication cannot change that evidence.
Checkout uses the theme's `checkout.purchase_*` messages, including
`purchase_agree`, with built-in translations for older themes. Keep card
storage, charge limits and notice details with the payment method that
offers them. Identify simulated payments there too.
The buyer must accept the displayed terms before submitting a card.
An identical replay after a shopper challenge can finish the original
submission within its original window. A new card or quote needs fresh
confirmation. When a quote changes, retain the address, compare the old and
new amounts and terms, and clear the prior consent. Never put a card
reference or a client secret in a link.

The customer can review deliveries at `/account/orders?view=subscriptions`.
The test store admin provides plans, contracts, stock forecasts and renewal
cohorts under Orders → Subscriptions. Store-wide controls are under
Settings → Subscription settings. Turning off signups leaves existing
agreements intact. Turning off charges prevents new renewal admissions.

## Test store contracts

These interfaces use a separate purchase agreement, distinct from newsletter
consent. All four controls start off. Only Stripe test mode is eligible for provider payments. Password-protected
sample stores with the built-in test gateway can also simulate the initial
purchase. On explicit checkout, POST an empty JSON object to
`/api/storefront/v1/account/sample-session` to get a temporary customer
session without supplying an identity. The server assigns a unique invalid
email address. Sample sessions end on logout, after one hour, or when the
sample gateway closes. Quote the actual delivery address and confirm the
quote and consent as usual. Use `merqa_test:1` to approve, `merqa_test:2`
to decline or `merqa_test:3` for a gateway error. Only approval creates
an order and agreement. No reusable card is saved and these agreements
can never submit a renewal to a provider.
Restoring a store blocks new admission. A pause, cancellation or freeze must
win against any later admission. Previously admitted funds remain subject to
reconciliation and ordinary order handling.

* Owners configure the independent controls with PUT /api/v1/purchases/settings
  and publish an immutable plan version with POST /api/v1/purchases/plans.
  Use the current version to edit a plan. Enrolment and freezing are separate.
  Optional `terms_translations` maps market language codes such as `fr_FR`
  to manually reviewed plain text (up to 8192 characters per language).
  The supplied map replaces all translations. An empty object clears them.
  Omitting the map preserves translations only if the source terms have
  not changed. Publish a new version to change even one translation.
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

## Storefront example

Use a signed-in customer session on the store origin. These endpoints use the
same JSON, cookie and payment challenge protections as native checkout.
[Storefront OpenAPI](openapi/storefront-api.openapi.yaml) specifies the complete
request and response shapes. A regular cart stays separate throughout.

```js
async function request(path, body) {
  const response = await fetch('/api/storefront/v1/' + path + '?market=us&locale=en_US', {
    credentials: 'same-origin',
    method: body ? 'POST' : 'GET',
    headers: body ? { 'Content-Type': 'application/json' } : {},
    body: body && JSON.stringify(body),
  })
  const result = await response.json()
  if (!response.ok) throw new Error(result.error.code)
  return result.data
}

const account = 'account/purchase-contracts'
const selection = {
  plan_id: selectedPlan.id,
  timezone: 'America/New_York',
  quantity: 2,
  address: {
    first_name: 'Ada', last_name: 'Lovelace', address_1: '1 Main St',
    city: 'Austin', state: 'TX', postcode: '73301', country: 'US',
  },
}
const quote = await request(account + '/quote', selection)
const key = crypto.randomUUID()

// Call on explicit confirmation of the displayed recurring terms and caps.
function confirmPurchase(paymentMethod, accepted, contactEmail) {
  if (accepted !== true) throw new Error('Recurring consent required')
  return request(account + '/checkout', {
    ...selection, contact_email: contactEmail, quote_digest: quote.quote_digest, idempotency_key: key,
    payment_method: paymentMethod.id, accept_recurring: accepted,
  })
}
```

Obtain `selectedPlan` from `GET /api/storefront/v1/purchase-plans?market=us&product_id=42`
using the customer's chosen product and variant. Display the quantity, terms,
frequency, item unit price, shipping, tax, total and next charge date before
requesting confirmation. Prices use the market currency's minor units.
For the same market and quantity, compare the plan's `unit` with
`one_time_unit` to show savings over a one-time purchase. The plan's
`discount_bps` applies to the regular price. A sale can reduce the
additional savings to zero.
Obtain the PaymentMethod from Stripe's test card component. Reuse the same
key and request only when checking an uncertain submission. A changed quote
requires another review and a fresh key.

Read `(await request(account)).contracts` for current versions and order numbers.
When the issuer requests authentication, present the returned payment action.
Continue that order through `POST /account/purchase-contracts/{contract}/payment`
under the same API prefix with `{"order_number":"1001"}`. Check the resulting
contract status separately. A paid order alone does not establish permission
to renew.

When the first payment fails after enrollment, the HTTP 402 response includes
a payment entry in `error.details` with `details.contract_id`. Match this ID
against the signed-in customer's contracts and check `retry_order` before
offering another payment. If the ID is absent or unmatched, direct the customer
to their account. Never select a contract by recency or product name.

After a confirmed decline, offer the customer one replacement attempt within
the original payment window. Show the existing order and amount. Collect a
new test PaymentMethod and separate confirmations for immediate payment and
recurring use. Send `POST /account/purchase-contracts/{contract}/retry` with
the current contract version and the same order number.

```json
{
  "order_number": "1001",
  "version": 3,
  "payment_method": "pm_new_test_method",
  "expected_total": 2300,
  "currency": "USD",
  "confirm_payment": true,
  "accept_recurring": true
}
```

Only offer the action after the original attempt has ended and its stock has
been released. A changed quote, unavailable stock, expired payment window,
unknown result, cancelled order or prior payment prevents a replacement.
Check the order again after a lost response. Never resend automatically.

Send a customer-confirmed action to `POST /account/purchase-contracts/{contract}/actions`.
For example, `{"action":"skip","version":3}` invalidates the unadmitted cycle.
A resume or frequency change needs a future local `date` with more than 72 hours
for a new notice. To change just the date, use the frequency action with the
existing `weeks` value. To review changed prices, post the current version and date
to `/{contract}/quote` under the account path. After renewed consent, send
`action: "authorize"`, the same version and date, the returned `quote_digest`
and `accept_recurring: true` to the actions endpoint. Include any new `address`
or `weeks` in both requests. A price increase over the last notice also
requires fresh consent when still within the original caps. Cancellation works even
when new enrollment has stopped.

## Operators

`GET /api/v1/purchases/readiness` returns missing capabilities to an owner.
The payment process authenticates the request with the Admin public key and
checks reads on the selected Stripe test account. A write-capable restricted
key still needs the explicit sandbox exercise above. The notice provider must
have a verified configuration that returns a receipt ID (Resend). SMTP
acceptance without an ID cannot establish the notice window. Disabling
automatic charging does not require a working Stripe connection.

Jobs uses [a separate signing key](../../services/server/README.md#renewal-signatures)
and the same pricing and order transaction as checkout. At 96 hours before
the local due date, Jobs schedules an itemized notice. Acceptance must be at
least 72 elapsed hours before the due instant. A missing receipt, suppression,
changed recipient, expired notice or higher price prevents an automatic order.
A day-one or day-three stock check never authorizes a late payment. Late work
over six hours old needs a new date. Payments independently checks the signed
due instant, order, version, consent and ceilings under the admission lock.
A provider timeout permits reconciliation of the original attempt only.

For emergency stops, retain the payment service for in-flight work. Disable
`charging` and preserve the other three current switches unless they too
must be stopped. Disable `enrolling` to prevent new agreements. Freeze an
individual plan to stop that plan's renewals. A restored database remains
quarantined for automatic purchases even after ordinary operations reopen.
Do not roll back the schema with unresolved purchases.

The workspace's first and second renewal cohorts use the original dates
saved at checkout, per product and variant. Each observation matures seven
days after the scheduled instant. Cancellation, deferral, failure and skips
stay in the denominator. An order counts only after completion in its window
and a full refund removes its contribution. These quantities measure
fulfillment. They do not estimate profit or incremental sales.

## Integration example

After verifying the [webhook signature](application-events.md), deduplicate
on the event UUID. Fetch the contract from the store's Admin origin with a
server-side credential scoped to `purchase_contracts.read`. Keep one current
row per store and contract. Refresh on each event and periodically reread
known IDs in case an event was lost. For a four-week stock estimate, project
only the next delivery of each active contract. This example assumes a
single store and a map refreshed with the latest API answers.

```js
function unitsDue(contracts, now = Date.now()) {
  const end = now + 28 * 24 * 60 * 60 * 1000
  const units = new Map()
  for (const contract of contracts.values()) {
    const due = Date.parse(contract.next_due_at)
    if (contract.status !== 'active' || !(now <= due && due < end)) continue
    const key = contract.product_id + '/' + contract.variant_id
    units.set(key, (units.get(key) ?? 0) + contract.quantity)
  }
  return units
}
```

The estimate has no stock reservation or revenue effect. Use the merchant
workspace for availability and shortages. A renewal and an order payment
linked to the same order ID represent one sale.
