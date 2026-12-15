# Payment reconciliation

The payment process reads seven days of captures, refunds and holds per merchant
account, mode and provider. Windows include the start and exclude the end. Allow
one hour of lag for Stripe and three hours for PayPal. Retry the persisted window
after interruption. Reconciliation never changes the transaction ledger.

Stripe requires balance transactions and expanded source objects. Match captures
by PaymentIntent ID and refunds by refund ID. Compare gross amounts in minor units
of the transaction currency, currency and status. PayPal requires transaction search
for seller receipts and refunds and the disputes API for case IDs. For holds compare
case ID and resolution. Date ledger-only cases by their original capture.

| Finding | Meaning |
|---|---|
| `missing_in_ledger` / `missing_at_provider` | Only one side has the payment |
| `amount` / `currency` / `status` | Matched records disagree |
| `duplicate_at_provider` | One finding per repeated reference in that window. Continue with other references. |
| `run_failed` | Unparseable, incomplete or ambiguous results, exhausted page budget or stalled cursor |

Failed runs leave previous findings unresolved. Retry after 1, 2, 4, 8, 16 and
then 24 hours, returning to daily runs after success. Successful reruns close
disappeared findings in the same window.

Owners can queue configured accounts with `POST /api/v1/payment-reconciliation/runs`,
page through 100 findings in ascending ID order with
`GET /api/v1/payment-reconciliation/findings?after=<id>` and acknowledge via
`POST /api/v1/payment-reconciliation/findings/{id}/acknowledge`.

Payments and Jobs check committed work at startup and on timers. Each new finding
increments `merqa_payment_reconciliation_findings` on the optional [metrics endpoint](engine-metrics.md).
Jobs notifies the current owner through verified mail settings. Exclude credentials
and raw statements. Runs retain a diagnostic reason. Log only provider, run ID and counts.
