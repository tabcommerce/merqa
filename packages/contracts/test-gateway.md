# Test payment in a standalone store

`merqa-server store init --sample` enables **Test payment — no charge** (`merqa_test`) once, in a password-protected store without a selected payment provider. Empty installs and upgrades leave it off. Removing the storefront password or selecting any real checkout provider, including a sandbox account, switches it off permanently. Reinstating the password, disconnecting the provider and repeating provisioning do not bring it back. Checkout rechecks availability when placing the order.

The store settles a test order locally as paid in the ordinary checkout transaction. No provider, payment credentials, webhook or external charge is involved. Order-pay does not offer this method. These are ordinary Admin orders with real stock effects. Use an address you control. The payment method identifies the simulation. Commerce reports include the order and its refunds under the same rules as other payments. This exercises the storefront and Admin order flow. Testing a real provider requires its separate sandbox.

Paid simulated orders can download their assigned files only while the store
still has sample payments enabled and password protection active. Ordinary
ownership, expiry, usage, refund and revocation checks apply. Turning off
sample payments disables access even for previous simulated orders.

For a positive total, the checkout renders the test component. Enter a single
digit as the simulated card number. Use 1 to approve, 2 to decline or 3 to
simulate an unavailable gateway. Use fictional details only. The name, future
expiry and three-digit security code are checked locally. Only the scenario
is submitted, as the single payment_data entry keyed merqa_test_result.
Only approval places an order. Retry a refusal with the same cart.
