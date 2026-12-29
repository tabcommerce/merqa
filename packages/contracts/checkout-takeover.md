# Theme checkout pages and the payment element

> **Transitional contract.** The [standalone baseline](README.md#standalone-baseline) governs data ownership, deployment and dependencies.

A store uses the [default checkout layout](checkout-layout.md) unless the merchant enables a theme layout or a theme template takes over. With a template, the
theme owns the whole page — layout, flow, copy, scripts — except one
platform piece, the payment element `<merqa-payment>`, which owns the payment
fields, the pay button and everything after it. Same shape as the account
center (`customer-account-pages.md`): one same-origin API, a platform page by
default, a theme template to take over.

## Which page `/checkout` serves

The market prefix is resolved before template selection.

The theme editor stores the choice in the root of `config/settings_data.json`, alongside `current` and `presets`. Switching presets or overriding a market's colors leaves the choice in place. Base ships these defaults.

```json
{
  "use_theme_checkout": false,
  "theme_layout": "cards"
}
```

- With `use_theme_checkout: false`, all pages use the standard platform layout, even when templates exist. Branding and content blocks remain active.
- With `true`, each page first looks for its own template. Checkout uses `templates/checkout.json` or `templates/checkout.liquid`. The receipt uses `templates/thank-you.json` or `templates/thank-you.liquid`.
- Without a matching template, `true` and `theme_layout: "cards"` select the theme's card layout. It uses the trusted shell, including the platform's form, payment controls, receipt authorization, translations, policies and content security policy. Other layouts fall back to the standard shell.
- An absent switch preserves existing themes' automatic template selection. Cards always require an explicit opt-in. Invalid switch values and unreadable settings use the standard shell.
- Order pay, cart recovery and recurring purchase consent always use the trusted shell. They can use cards. Policy documents always use the platform policy viewer. The switch does not affect accounts.

Unsupported gateways are unavailable. An empty set of eligible methods prevents payment.

Stripe's manual attempt returns to this store's resolved checkout or order-pay address. Storefront overwrites `merqa_return_url` from the browser, using its configured scheme, resolved host, market path and the existing key for order-pay. Before rendering the password page or theme, and before forwarding to the source, Storefront redirects to that same local page with Stripe's intent, client secret and status stripped. The response is private, no-store and no-referrer. The return query does not certify payment. The existing cart session or order key and the existing completion APIs drive settlement. When that settlement finds the attempt unpaid after the shopper came back from the provider's page (they cancelled there, or the provider refused; Stripe reports Klarna's cancel as a decline), checkout and `<merqa-payment>` say the payment was not completed (`checkout.payment_retry`) as information, not an error and without the provider's reason, and the form stays usable for another attempt or method. A failed order found by status polling is that same answer, never a connection error; a request that gets no answer keeps polling, and the connection error remains for failures with nothing more to say.

The payment-data pair `merqa_confirmation_token` and `merqa_stripe_method_type` identifies a Stripe-issued token and the selected method. Bridge reads the unused token with the order's Stripe credentials and verifies its mode and method. Woo derives the amount, currency, provider account, shipping for Klarna and return URL from the order and verified storefront context. A card token uses manual confirmation; the other accepted methods are the regional ones below. Bridge refuses a `link` token before any Stripe request: Stripe refuses manual confirmation of a token issued by Stripe Elements, and Elements cannot offer Link on its own. The card and wallet element therefore sends everything it collects, including Link (its Bank tab, a Link-saved card, and Klarna offered through Link), as a Stripe payment method in `merqa_payment_method`. Woo confirms that payment method on a manual intent exactly as it does a card: Woo makes the first confirmation, the amount, currency and account come from the order, and later confirmations use only the payment method the attempt recorded. Older browser bundles and Bridge editions can continue using `merqa_payment_method`. The element follows the Stripe account's Link setting. Woo's manual intent names no method list, so it uses the account's default payment method configuration. With Link off there, Stripe refuses a `link` payment method, while Stripe.js still shows Link because checkout lists it. The restricted-key gateway therefore reads that configuration (cached for 15 minutes) and sends `link: false` when Link is off, and checkout then runs the element without Link (no Bank tab, no Klarna through Link, no Link sign-up). When Bridge cannot read the setting (a key without Payment Method Configurations read access, Stripe not answering), it sends nothing and checkout keeps Link. When the payment succeeds, Woo records how the buyer paid as the order's payment method title, which the receipt, emails, the account pages and Admin show: `Link` for a Stripe payment method of type `link` (Stripe does not say which bank, card or Klarna account is behind it), `Klarna`, `iDEAL` or `SEPA Direct Debit` for the regional methods. A card (and a wallet, which pays as a card) keeps the gateway's checkout label. Woo reads the type from Stripe (the payment method of the original intent; a regional attempt's pinned method); if Stripe does not answer, the label stays and the payment is unaffected.

With the restricted-key Stripe gateway and `regional_confirmation_tokens`, EUR checkout can also collect iDEAL or SEPA Direct Debit. With `klarna_confirmation_tokens`, checkout in a Klarna currency (AUD, CAD, CHF, CZK, DKK, EUR, GBP, NOK, NZD, PLN, RON, SEK, USD) can collect Klarna the same way; the card and wallet element never asks Stripe for its Klarna method. In USD, Link shows its own Klarna tab in that element whenever the element runs with Link on, and that tab pays as Link. So in USD the method selector offers Klarna only when the card and wallet element runs without Link: Bridge does not advertise `confirmation_tokens`, Bridge reports `link: false`, or the element with Link failed to load and checkout fell back to card only. In the other Klarna currencies the selector offers Klarna as usual. Woo refuses a Klarna token in any other currency before calling Stripe, and a currency the Stripe account cannot take for Klarna is refused by Stripe without creating an intent. Stripe Elements receives a dynamic allowlist containing the selected regional method alone. Woo pins that same list, initiates and confirms the automatic PaymentIntent under the existing checkout admission rules and order lock, and records the attached payment method on the attempt. The only regional buyer action in a Merqa response is an HTTPS Stripe redirect. Completion, signed webhooks and scheduled reconciliation read the bound intent from Stripe before recording the result. A failed regional intent is retired before retry, which creates a new intent. Stripe's buyer-action state remains actionable for retirement even when its redirect is suppressed. Woo checks the provider intent against the amount and currency saved with the first request. Settlement separately checks the current Woo order and holds a successful amount mismatch for reconciliation.

After Stripe accepts a SEPA debit, a repeated checkout still refers to the original basket. When the shopper starts changing the cart, Bridge clears the submitted basket if it is still present, then removes the order's cart and draft references under the cart lock. The accepted debit and Woo order remain bound for webhook, order-scoped completion and reconciliation. Later settlement leaves the new basket alone. If Stripe cannot confirm acceptance or retirement, the cart stays protected. If a regional selection fails to load in Elements, checkout immediately prompts the buyer to select another method.


Connect exposes its regional offers through `connect_methods`, a map from an allowed Stripe type to accepted billing-country codes. Missing preferences, configuration lookup failures, unsupported currency or an unknown country leave the regional selector empty. The card element keeps its existing options. A regional submit carries the connection generation, confirmation token and selected type. The platform page, theme element and order-pay page use the Woo billing country. Bridge checks the final Woo order independently.

A new Connect bank attempt first reserves all stock owners and locations using the same long reservation as an unpaid merchant invoice. The ordinary cart timeout cannot release a still-chargeable attempt. After 30 minutes a returned or periodically reconciled redirect asks Stripe to cancel. Woo releases stock only after Stripe confirms retirement, and a racing bank success settles the original order. A shopper back from an unfinished or failed bank page may submit any other offered method on the same cart, another bank method or a card: Woo places the same order again and, under the order lock, Bridge cancels the waiting intent and creates the replacement only after Stripe confirms the cancellation. The reservation moves to the new attempt in one step (a card keeps the ordinary checkout hold) and never returns to stock in between. If Stripe reports the bank attempt already paid (the shopper approved in the bank app and the return was lost), the submit answers with the paid order and no second payment is opened; if the cancellation gets no answer, the submit answers unknown and the original attempt stays the order's payment. Repeating the submit that started the attempt (its own confirmation token) replays its first answer; a new token for the same method resumes the original bank page. A cart whose SEPA debit the bank accepted answers any Connect submit with that order, waiting for the bank. Every intent an order stops using stays on the order as a retired reference (`_merqa_payment_retired`); payments-relay.md says what a late event for one does. The merchant sees the method on the paid order and its refund window on an ineligible refund attempt.

Connect also offers EPS (EUR, Austria), Przelewy24 (EUR or PLN, Poland), TWINT (CHF, Switzerland) and Wero (EUR; Belgium, Germany, France, Luxembourg, Netherlands) through the same single-method element, token and redirect as iDEAL, and BLIK (PLN, Poland) through its own field. Each is offered only in its currencies and amount range (payments-relay.md "Connect local methods") for an eligible billing country; the shopper's own country's method comes first (NL iDEAL, BE Bancontact, AT EPS, PL BLIK, CH TWINT). A Dutch shopper offered "iDEAL | Wero" does not also see Wero. An unfinished EPS, Przelewy24 or Wero attempt waits for its bank's one-hour window (Bridge asks Stripe to cancel after 65 minutes); the other redirects keep 30 minutes. Stripe does not support BLIK with an element mounted before the intent exists, so the BLIK row holds a visible six-digit code field (numeric keyboard, one-time-code autofill) and no Stripe element; the submit carries `merqa_stripe_method_type` `blik`, `merqa_blik_code` and the generation, and the required acknowledgements are admitted before anything reaches Stripe. Woo creates the intent without the code under the order lock (holding the basket as for the other bank methods), confirms it with the code in one request and never stores the code, then answers the `approve` next action while Stripe waits for the banking app. The page says to approve in the banking app and asks the order's status until Stripe's verdict; it never decides payment itself. While an approval waits, a checkout page's completion asks reuse a Stripe read of that order for 15 seconds; Stripe's event and the reconciler read at once. A paid order goes to the receipt. When Stripe refuses the code (wrong, expired, declined in the app, timed out) the order fails and releases the basket, Bridge marks it (checkout status `payment_failure: code`, completion `reason: code_declined`; Woo's own answer to the submit names every refused payment alike, so the Storefront asks the status after a BLIK submit) and the Storefront answers `payment_code_declined`, and the page says at the code field and above the button, in the shopper's language and without Stripe's reason, to get a new code; the field is emptied and focused. Every other refusal after a BLIK submit (the method is unavailable for the order, stock changed, too many codes) keeps its own meaning: Every fixed English refusal sentence a Bridge payment exception can carry to a shopper (Stripe, Mollie and the shared gateway code) is worded in the shopper's language from the theme's `checkout` strings through one table (`packages/web/checkout/src/payment/sentences.ts`); its test reads the Bridge providers and fails on a shopper-facing sentence without words. A message outside the table (a card issuer's reason) is shown as sent. Bridge's status carries `payment_failure_at`, the time it marked the refusal, and the Storefront names a refused code only when that mark is no earlier than the submit, so a second wrong code on a cart whose failed order Woo places again is still named. A tab that sent a code keeps BLIK chosen after a reload and asks why a failed order failed; any result (paid, refused, unpaid) clears that tab's mark. BLIK is not offered while Ops has not confirmed BLIK on the platform account for the mode. A new code on the same cart or order replaces the failed intent only after Stripe confirms it can no longer charge. Each order takes three codes and each cart four an hour; Stripe's refusals of a code count toward payment protection like declined cards. If no verdict arrives in Stripe's time the page keeps the status check and never pays again. A new method submitted while another attempt waits is checked against the offer before that attempt is touched. TWINT is offered only when Switzerland is among the store's shipping destinations (or the store ships nowhere). BLIK and TWINT payments can be disputed: a dispute holds the order like a disputed debit (no shipping, no refund from Merqa); a dispute won or withdrawn lifts the hold, a lost one keeps it.

Mollie (`merqa_mollie`, [payments-mollie.md](payments-mollie.md)) exposes the shopper's choices through `config.methods`, each with its Mollie method ID, title, amount bounds and currency. A submit carries `merqa_mollie_method` and `merqa_mollie_generation`; every Mollie method pays on Mollie's hosted page through the generic `redirect` next action. A bank transfer settles as `awaiting_payment` after the shopper has seen the hosted bank details, with the order on hold and stock reduced until Mollie reports it paid or expired.

## Retrying a declined card

After Stripe confirms a decline, the order records the failure and stock is released, the same cart session can review its selection again. A checkout address refresh with unchanged details preserves the original order. A new card retries that order at the same total. Editing the basket starts a new checkout. A pending payment never restores the selection as a second purchase.

## The theme's page

Rendered in the theme's layout like any page, with the globals every page has
(`shop`, `routes`, `request`, `localization`, settings, translations) and **no
cart, checkout or customer data**: the theme's script reads and writes the
checkout through the Storefront API — `GET checkout/form` (fields, countries,
address rules), `GET checkout`, `PUT checkout/customer`, `PUT
checkout/shipping`, `POST`/`DELETE cart/coupons` — and pays through
`<merqa-payment>`. Answers are `private, no-store`, `noindex`, `X-Content-Type-Options:
nosniff`, never framed (the Admin on editor previews).

`content_for_header` carries, after the usual head content:

```html
<script type="application/json" id="merqa-payment-config">{…}</script>
<link rel="stylesheet" href="/__merqa/checkout-payment.css?v=…">
<script src="/__merqa/checkout-payment.js?v=…" defer></script>
```

The config holds the market, locale, cart address, the preview flag, the
store's payment methods with each provider component's public config, and the
theme's `checkout.*` translations (the element's strings).

### Content Security Policy: the script inventory

The page that takes payment loads scripts only from places listed in advance:

```
default-src 'self';
script-src 'self' <theme asset origin> <payment component origins> <external_origins>;
connect-src 'self' <payment component origins> <external_origins>;
frame-src 'self' <payment component origins> <external_origins>;
style-src 'self' 'unsafe-inline' https:;  img-src 'self' data: blob: https:;
font-src 'self' data: https:;  media-src 'self' https:;
form-action 'self'; base-uri 'none'; object-src 'none'; frame-ancestors 'none'
```

- **No inline scripts run.** Put scripts in theme assets (`{{ 'checkout.js' |
  asset_url | script_tag }}`); data blocks (`type="application/json"`) are
  fine. A layout made for the rest of the store may carry inline scripts:
  give the template its own layout (`"layout": "checkout"` in a JSON
  template, or `{% layout 'checkout' %}`).
- **`external_origins`** in `config/checkout.json` (`checkout-layout.md`) are
  the third-party origins the page may load from: at most 10 exact `https://`
  origins (lower-case host, optional port; no path, no wildcard). The list is
  the payment page's script inventory (PCI DSS 6.4.3); publishing the theme
  authorizes it, and Admin › Settings › Checkout shows it.
- Payment component origins (Stripe) are added by the platform when a method
  on the page uses them. Checkout takes no edge challenge (edge.md), so no
  challenge origin is added.

**Trade-off.** Card data stays inside the providers' own frames, and every
order rule stays in the API and the Bridge; but a declared third-party script
could still draw something over the page. The platform page keeps
`script-src 'self'` only; a theme that takes the checkout over owns what its
declared scripts do.

## `<merqa-payment>`

Place one where payment goes:

```html
<merqa-payment></merqa-payment>
<script src="{{ 'checkout.js' | asset_url }}" defer></script>
```

It draws the payment methods available for the cart, the selected method's
hosted fields (built-in test gateway, PayPal note, Stripe Payment Element), a
notice area and the pay button with the amount (`checkout.pay_amount`,
`checkout.place_order`), and loads the checkout itself.

**Order details.** On pay the element asks the theme for the order:

```js
const payment = document.querySelector('merqa-payment')
payment.details = async () => {
  if (!myFormIsValid()) return false // stop; the theme shows its own errors
  return { billing_address, shipping_address, additional_fields, customer_note }
}
```

Let the theme's own pending checkout calls (an address save, a rate change)
finish before `details` resolves: Woo answers overlapping writes to one cart
with 409, and the element then reports the save as failed and offers a retry.
All keys are optional; without `details` (or for a key it leaves out) the
addresses already saved on the session (`PUT checkout/customer`) are used.
Addresses use Woo's fields as in the API. Then the element:

1. saves the addresses (`PUT checkout/customer`) so Woo prices what the
   shopper sees, or reads the checkout when there are none;
2. stops when the total differs from the amount on its button — it shows the
   new amount and says the order was updated; nothing is submitted;
3. collects the payment data from the provider's fields. Loading the
   provider's fields gives up after 15 seconds. Collecting may open the
   provider's own window (Link's modal, a wallet sheet, Klarna's popup) and
   waits for the buyer there: the 15 seconds count only while the buyer is on
   the page itself (not in a provider window or a provider frame outside the
   payment fields, such as Link's modal; not on another tab) and start over
   when they come back, so a stall in front of the buyer still releases the
   pay button. Focus left in the provider's input frames inside the payment
   fields (the card number the buyer just typed) is the page itself. Closing the provider's window returns its error at
   once. The platform checkout and order-pay pages collect the same way;
4. submits `POST checkout` with `expected_total`, and follows the answer
   exactly as the platform page does: 3D Secure, PayPal approval, polling
   after a lost answer (never a second submit), recovery after a reload,
   then the order-received page.

**Events** (bubbling, on the element):

| Event | `detail` | When |
|---|---|---|
| `merqa-payment:placed` | `{order}` | The order request was accepted, before any redirect or payment step. Subscribe the shopper to news here (`forms/subscribe`, `keepalive`). |
| `merqa-payment:error` | `{message, fields}` | A refusal; `fields` lists `{field, message}` with the API's field paths (`billing_address.postcode`) for the theme's own inputs. |
| `merqa-payment:busy` | `{busy}` | Paying starts or ends; disable the theme's own inputs. |

**Keeping the amount current.** After the theme changes the cart (shipping
rate, discount code, address), pass the new checkout answer:
`document.dispatchEvent(new CustomEvent('merqa:checkout:changed', { detail: {
checkout } }))` (or `payment.refresh(checkout)`). The element sends the same
event, with `source: 'merqa-payment'`, when its own save changes the checkout.

**Looks.** Light-DOM markup sharing the platform page's method list and pay button
classes (`merqa-co-tiles`, `merqa-co-tile`, `merqa-co-payment-panel`, `merqa-co-submit`, `merqa-co-trust`, plus
`merqa-pay__notice` for messages), with class-level defaults scoped to the element
(`merqa-payment .merqa-co-submit`), so a theme's element rules (`label`, `input`) do not reach inside;
restyle with class rules or the custom properties `--merqa-pay-accent`, `--merqa-pay-accent-text`,
`--merqa-pay-text`, `--merqa-pay-line`, `--merqa-pay-fill`, `--merqa-pay-radius`. Stripe's fields read
`--merqa-accent`, `--merqa-text`, `--merqa-font-body` and `--merqa-radius` from the page body.

**Analytics.** With first-party analytics on, the element reports
`begin_checkout` and `add_payment_info`; `purchase` is reported by the
Bridge. The theme may report `add_shipping_info` with `merqa:analytics`.

## Previews

In the theme editor the template renders on the preview host, framed by the
Admin, with the editor bridge. The host shops the store's real cart, so the
theme's script works as on the store; the element shows the methods and
refuses to pay (`preview: true`), and the Storefront refuses `POST checkout`,
`POST checkout/payment`, `POST orders/{id}/pay` and its completion on preview
hosts and fixed preview listeners, with or without a valid URL token, with `403 preview_read_only`, so no order comes from the editor.
`merqa theme dev` does not serve a theme checkout page yet (ponytail: upgrade
path is the CLI preview rendering `templates/checkout` with the element in
preview mode).

At placement only, a verified storefront request may carry `extensions.merqa.marketing`
containing fbp, fbc and the canonical checkout URL under event_source_url. The Storefront service
requires marketing consent and enabled conversion settings. Woo retains this context on the order.

For new paid orders the payment element gives the checkout response's `order_button_label` precedence over every theme, amount and provider string. The final refresh returns a changed label to the element before submission. Themes must route every new order, including wallet orders, through that placement control.

The payment element owns the final button wording returned in `order_button_label`, busy state included. By default the element also draws the market's legal places directly above its button, from its own checkout read and in this order: policy introduction and links (each opens in a new tab), the acknowledgement boxes (unchecked until the shopper checks them; a required one left unchecked stops the press with a message on that box before any payment data or wallet sheet is requested), the final review when `show_final_summary` is on (compact on phones, with item details opening in place), then a line asking for another press when the final refresh changed the button text or total. It sends only the proofs of the boxes checked in the current checkout and ignores `accepted_acknowledgements` from the theme's details. A theme that draws these itself sets `legal="theme"` on the element; then its details may include `accepted_acknowledgements: ["<checked proof>"]` from explicitly selected controls, it renders the texts, links, introduction and final summary from the same checkout read immediately before the element, and never populates selections from all available proofs. When the server returns 422 acknowledgement_required, the element (or a `legal="theme"` theme) fetches checkout again, clears every box and says the terms were updated (`checkout.terms_updated`). Wallets in the card element open only from this button, after these checks. Existing-order settlement does not repeat admission.

After a Stripe bank page (iDEAL, Bancontact, Klarna) the page keeps a trip marker in session storage and, for two hours, in local storage, because a bank app often opens the return in a new tab. A page that finds it shows that it is checking the payment (`checkout.checking_title`) and asks checkout status and completion; the address never decides. Paid or an accepted debit goes to the order received page; a failed or cancelled attempt says the payment was not completed with the form usable; a bank page still waiting for the shopper says so (`checkout.bank_unfinished`) with the form usable and a way back to the bank (`checkout.bank_return`). Bridge retires that waiting bank attempt when the shopper pays another way, bank or card, or answers with the paid order when the bank already approved it. The regional Stripe methods are listed as radios after card and wallets, the shopper's own bank method first (iDEAL in NL, Bancontact in BE), then SEPA Direct Debit and Klarna, each bank method with one plain line (`checkout.bank_redirect`, `checkout.sepa_debit_line`); the SEPA element always shows Stripe's mandate, which names the creditor.
