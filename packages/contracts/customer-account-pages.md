# Customer accounts (contract v2)

> **Transitional contract.** The [standalone baseline](README.md#standalone-baseline) governs data ownership, deployment and dependencies.

Sign-in with an emailed code and the account center on the store's own domain. One account center for every store: the platform serves it as a single-page app, and a theme may take it over with one template and its own script. Both use the same-origin JSON API `/api/storefront/v1/account/*` (storefront-api.openapi.yaml).

**Commerce v2 (P5).** PostgreSQL owns sign-in challenges, sessions, native customer bindings and saved wishlist IDs. WordPress remains authoritative for the customer, staff capabilities, addresses and posted orders. Scope every credential and binding to the store and its current server-resolved `woo_connections.source_id`, never to a browser-supplied customer ID, store, source, or catalog generation. A source replacement, including switching back to an earlier site, never reuses a source ID. A binding is not permission: recheck the native customer and verified address before minting a session and before serving private data. Refuse an unknown, deleted, staff or email-mismatched identity; an unavailable authority is not proof of identity. The sole exception for unknown emails is a first sign-in: only after successful email proof, and only when the source still allows registration, may it create a Woo customer. Export only durable customer bindings and wishlist IDs; never export code, session, network-limit or other live credential material. The Bridge storage descriptions below describe the pre-cutover implementation, not a fallback for Commerce v2.

v1 rendered these pages from the theme's `customers/*` templates with live `form` tags. v2 drops that: those templates are ignored (as Shopify ignores them under its new customer accounts), and the `customer_*` form types render inert previews everywhere.

**P5 code delivery.** Only central Storefront issues a code. To avoid persisting a reversible mail payload, it submits one bounded, signed `POST /api/internal/customer-code` to the configured platform API origin (`CUSTOMER_CODE_API_ORIGIN`, HTTPS outside development). This is not a browser or app API. The two platform processes share a dedicated 32-byte hex `CUSTOMER_CODE_MAIL_KEY`; never provide it to WordPress, apps or regional nodes. The MAC covers the exact letter (store, source, random delivery ID, issuance time, recipient and code). The API accepts a fresh request only for a verified matching source, claims its notification receipt once, and sends only the merchant’s `customer_code` template through that store’s verified provider. It stores no address, code or rendered mail. No Woo mail fallback, retry of an ambiguous send, or authority to call another API. Request a fresh code when a delivery is lost. A confirmed account email change signs the shopper out on every device.

## Addresses

Account paths follow the [storefront URL contract](storefront-urls.md) under each market prefix.

| Address | Answer |
|---|---|
| `/account`, `/account/login`, `/account/register` | Sign in with an emailed code. First sign-in creates the account. |
| `/account/orders`, `/account/orders?page=<n>` | Orders list |
| `/account/orders?view=subscriptions` | Signed-in customer's replenishment subscriptions |
| `/account/orders?view=subscriptions&subscription=<id>` | Details and management for one of the customer's subscriptions |
| `/account/orders/<number>` | One order by its customer-facing number |
| `/account/addresses`, `…/billing`, `…/shipping` | Saved addresses |
| `/account/profile` | Name, display name and email |
| `/account/logout` | Sign out and return home |
| `/account/wishlist` | Signed-in or guest wishlist |

**The account page** is the same document for every address in the table marked so: status 200, `Cache-Control: private, no-store`, `X-Robots-Tag: noindex`, `Referrer-Policy: same-origin`. The browser routes; the server does not look at the session to render it. A POST to these addresses is 405 (the account forms of v1 are gone). Other `/account/…` paths (downloads, payment methods) are 404.

### The platform account center

When the rendered theme has no `customers/app` template, the account page is the platform's trusted shell: the Storefront's own HTML (`packages/go/domain/storefront/account`), `/__merqa/account.js` and `/__merqa/account.css` (immutable under `?v=<content version>`), no theme layout, script or `content_for_header`. CSP: `default-src 'none'; script-src 'self'; style-src 'self' 'nonce-…'; img-src 'self' https: data:; font-src 'self' https: data:; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'` (the Admin origin on editor previews). The theme contributes data only:

- **Brand**: the checkout brand (checkout-layout.md) with the theme's whole Checkout and accounts branding (as Shopify's customer accounts take the checkout's): its logo and logo alignment (left, center or right), background, text, accent, button colour, error colour, field style and fonts, else the theme's accent, button colours and fonts, else the store Brand's primary colour (corners are not branded: the account center keeps the Admin's rounded corners, 8px fields and 12px cards, under every theme, as Shopify's customer accounts do); the logo from Branding, else the theme's `logo` setting (Logo and favicon), else the Brand logo; else the shop name. **Colours are per surface** (checkout-layout.md "Branding colours", Shopify's customer accounts configuration): the header takes `customer_accounts.header` (background, else the cards' colour; text, else derived); the page takes `customer_accounts.main` (background, else #fafafa: the theme's own page colours never reach it; text, else the theme text where it reads at 4.6:1, else derived); cards, sections, dialogs, menus and toasts take the **section** colours derived from main (Shopify's section styling: white on a light page, a lighter step on a middle or dark one, held by a hairline in their own border colour), with their own text (main's where it reads, else derived); everything placed directly on the page (titles, the order number, Buy again, the policy links) is in main's colours. Sign-in takes `sign_in` (background, else the account page's background when Branding sets one, else the cards' colour; text, else derived; its accent and button, else the shared ones, with button text derived from the button). On every surface the subdued text, borders, fills, fields (and their placeholders), links, status colours and button text are derived from that surface (checkout-layout.md lists the rules), so all text reads at 4.5:1 (placeholders at 3:1 or more); nothing on a surface is a fixed white or ink. The shell writes them as `--merqa-ac-header-*`, `--merqa-ac-main-*`, `--merqa-ac-section-*` and `--merqa-signin-*` in its one brand style (the editor's in-place refresh swaps it), and `styles.css` sets the Admin component tokens (`--p-color-*`) from them on each surface. A v1 `accent` in `config/accounts.json` still wins for the account center's accent and buttons.
- **Strings**: the theme's `customer.*` translations for the page's locale (the starter ships them in six languages), with English defaults for any key a theme lacks. Placeholders are `{{ name }}`, `{{ email }}`, `{{ date }}`. `customer.kit.*` names what the page's UI kit says by itself (close a dialog, the toast region, the pager) under the kit's own keys (`modal_close` is its `modal.close`); what a theme lacks stays English.
- **Market**: the prefix, market and locale of the address, so links and API calls stay in the shopper's market.

What shoppers see, as on Shopify's customer accounts: a header with the logo and **Shop · Orders · Subscriptions · Wishlist · Profile** (plus the links of the theme's chosen menu) and an account menu (Subscriptions, Profile, Wishlist, Sign out); on a phone (under 40rem) those links move into the account menu (Shop, Orders, Subscriptions, Profile, Wishlist, the menu's links, Sign out), so the header is the logo and one menu button (the initial, the name of the section on screen and a chevron) and no link hides past its edge.

**Orders** shows a separate card for each purchase, newest first. Cards sit side by side when space allows and stack on a phone. Each card opens with a product preview. A single line shows the product name and thumbnail. Multiple lines can show a strip of thumbnails. The preview receives up to four lines. An overflow count uses the full `line_count` minus the lines shown, while `item_count` counts all units including repeated quantities. A list without photos omits the thumbnails. The card spells out approval, payment and fulfillment in plain text. Emphasis and spacing distinguish the main status from supporting information without dot indicators. A paid order still shows that it is paid while the store prepares it. The order number, date and total appear together below the status. Company orders show the location and PO number on the card. Expanding that line reveals the labelled company, location and PO number. Each card has one action on the trailing side, wrapping below the text on narrow screens. A company instalment shows the amount due and its due date from `company_payment` separately from the order total. The card offers *Pay now*, *Pay deposit* or *Pay balance* when the order or instalment has a `pay_url`, otherwise *Buy again*. **Buy again** adds the order's items to the cart at current prices and opens it, a customer with company locations first choosing whom the order is for (the order's location to start with, nothing when they lost it, and the button says when it would change the buyer of a cart that already has items), and price changes or items that stayed out are shown before the cart; the cart's `company_location_id` is checked after each step, so a refused location never becomes a personal order.

The **order page** laid out like the Admin's order: where the order stands (progress placed → being prepared → shipped or partially shipped → completed while it is fulfilled, the bar alone on a phone, where the status title already names the step; waiting for payment, payment failed or on hold with Woo's payment instructions; a bank payment still processing or disputed, and a payment still to make, read from the order's `payment_state` (order-received-page.md "Payment state") in the shopper's language, never from the Bridge's English sentences (an older Bridge without the field reads by status as before), an awaiting bank transfer's account, amount and reference as labelled values each with a copy control (order-received-page.md "Bank transfer"); cancelled or refunded with the amount) and Woo's customer notes, the shipments (Woo core fulfillments: carrier, tracking number, *Track package*, date, the photos of what is in each parcel, and what is in no parcel yet), the returns the merchant authorized (open, partially received, received, closed, cancelled; the exchange's replacement order linked; a replacement links back to its order), the items (a variation as its product's name with its options apart as *Size: M*, values the title already says left out) with refunded and returned units (photo, options, quantity, line price, and *Write a review* or *Edit review* where "Product review entry" allows; past five lines the rest fold behind *Show N more*, so a 20- or 80-line order stays readable), the order summary with each Woo refund (date, Woo's reason, amount) and the net payment, and return/cancel requests in the main column, contact, payment, addresses and shipping method in the sidebar (on a phone right under where the order stands, not after everything else); parcels and returns show their state as a small icon and words; an order's files are asked for by the order in its address and matched again by its number, wait with their reason while it is unpaid, being confirmed, failed, refunded or cancelled, and its attachments show only when there are some or they failed to load; a billing address that is the shipping address reads *Same as shipping address*; a pickup order (the order's `pickup_point`, pickup-points.md) shows *Pickup point* and *Collected by* in place of the shipping address (`customer.order.pickup_point`, `collected_by`); every page loads with a skeleton in its own shape, chosen by address before the account state answers; **Profile** in one readable column (45rem): name and email (a new email confirmed with a code) and Woo's two addresses as rows (billing reads *Same as shipping address* when it is), each changed in a dialog (the address dialog is the Admin's: searchable country and state pickers, Woo's labels for the state and postcode fields of the chosen country), then the customer's visible fields. `/account/addresses/<type>` opens the address dialog. The Profile page is at `/account/profile`, with saved addresses at `/account/addresses`.

The **order page** also shows up to three static content blocks above where the order stands (Shopify's `customer-account.order-status.block.render`): the theme's `config/checkout.json` `order_status` blocks (checkout-layout.md "Blocks"), which the shell passes to the app sanitized as `order_status_blocks` in its page data and the app draws in their content type (plain text, warning banner, border box, subdued box; collapsible ones open from the title; links open in a new tab).

On an editor preview host the shell runs on built-in sample data, calls no API, answers the editor's `refresh-page` (in place, as checkout-layout.md "Editor" describes: no reload, it answers `page-refreshed`; the blocks come with the refreshed page data) and `navigate` messages and reports `ready` (template `customers/account`); `merqa theme dev` serves the same shell on sample data. In a preview the shell marks the header `data-merqa-section="header"`, the order page's status `data-merqa-section="order_status"` and its blocks `data-merqa-block="order_status:<index>"`, so clicks select them in the editor.

### Replenishment subscriptions

The signed-in account menu and navigation open `/account/orders?view=subscriptions` under the current market prefix. A shopper who signs in there stays on that view. The labels use `customer.subscriptions.*` in the theme locale with English defaults. Editor previews use local sample data and disable card collection.

Entering or leaving this view loads a new document. Only this account view outside previews extends the shell CSP with the checkout Stripe component’s allowlist. Scripts and frames may use `https://js.stripe.com` and `https://*.js.stripe.com`. Frames may also use `https://hooks.stripe.com`. Connections may also use `https://api.stripe.com`. The app loads Stripe.js on demand for a test card or a bank challenge. Card details stay in Stripe’s hosted field.

The list shows the product, quantity, interval and next scheduled charge in the subscription's time zone. Each entry links to a detail page within the same view using the `subscription` query parameter. The page resolves the ID against the signed-in customer's subscriptions and shows the delivery address, order numbers, accepted terms, per-item, delivery and total limits, and latest notice amount when available. The schedule picker uses calendar days in the subscription's time zone. Skipping, pausing and cancelling require confirmation. An in-flight order can still complete after a pause or cancellation. Cancelled subscriptions are read-only.

The shopper reviews a fresh quote before changing the schedule, resuming or updating the delivery address. A price increase beyond the agreed limits or notice needs explicit acceptance of new terms and limits. Changing cards requires consent for recurring use. A bank challenge continues the existing order. A replacement attempt requires separate confirmation of the original order amount and recurring use of a new card. After an uncertain outcome the app fetches the latest subscription state. See [replenishment](replenishment.md#storefront-example) for the payment and consent rules.

### Appearance (`config/accounts.json`)

A theme file, saved and published with the theme and edited on the theme editor's account pages (Order status, Orders, Profile and Sign-in in the page picker's Checkout and accounts group, as Shopify's customer accounts pages; checkout-layout.md "Editor"): the Header section sets `menu` (its only setting; the look is Checkout and accounts settings, checkout-layout.md "Branding"). Strict: unknown keys and values over the limits refuse the save; a file that does not parse at render time gives the defaults. This file holds no blocks: the Order status page's blocks are in `config/checkout.json` (`order_status`) with the checkout's, edited on the Order status page's Order status section (checkout-layout.md "Editor"); Orders and Profile take none (Shopify's order index and profile block targets are app extension points).

| Key | Meaning |
|---|---|
| `menu` | A menu reference (`{kind: menu, id}`): its first five top-level links with a store path or `https://` address (titles cut to 40 characters) follow Orders and Profile. A menu that no longer exists adds no links. |

`merqa theme dev` shows no menu links (ponytail: sample data resolves no store menus; upgrade path: resolve menus from the snapshot).

### Theme takeover

A theme that ships the template `customers/app` (JSON or Liquid) owns the account page: the Storefront renders it in the theme's layout, like any page, for every address marked "account page", with the globals every page has (`shop`, `routes`, `request`, `localization`, translations) and **no customer data**. The theme's script reads `request.path`, routes, and calls the account API. Shipping the template is the opt-in; there is no store setting. The theme then owns everything shoppers see there, including the sign-in form; sessions stay HttpOnly and every rule below stays in the API and the Bridge. `/account/logout` and `/account/wishlist` keep their own behaviour.

Every theme page exposes the corresponding `routes` links. The recovery link opens `/account/login#recover` for passwordless sign-in.

## Account API

`/api/storefront/v1/account/*` (storefront-api.openapi.yaml "account"). Every answer is `private, no-store`, `Referrer-Policy: no-referrer`; `{data}` on success, `{error: {code, message, details}}` otherwise, `message` written for the shopper.

| Call | Does |
|---|---|
| `GET account` | `signed_in`, `customer` (`id`, `email`, `first_name`, `last_name`, `display_name`) and `creates_accounts`: whether a first sign-in with a new address creates the account (Woo's store-wide "Allow customers to create an account on the My account page"; it says nothing about any address). A Bridge that does not answer it reads as `false`. |
| `POST account/code` | `email`. Emails a sign-in code ("Sign-in codes"); the same answer `{resend_after}` whether or not a code went out. 400 `invalid_email`, 429 `code_limit`. |
| `POST account/sign-in` | `email`, `code`. Signs in (creating the customer on a first sign-in when Woo allows account creation) and answers the account state. 400 `invalid_code`. |
| `POST account/logout` | Ends this session and clears both cookies. |
| `GET account/orders?page=` | 10 a page, newest first: `orders[]` (with `items[]`: the first four line items' name, quantity and thumbnail), `page`, `pages`, `total`. |
| `GET account/orders/{id}` | `{id}` is the order number (the `id` of an order row, which is the order number). The order (as on the order-received page, Woo's field names), `updates[]` (the notes Woo shows the customer), `service_requests` (`can_return`, `can_cancel`, `requests[]`), `pay_url`. Anyone else's, a guest order, a draft or a missing number: 404 `no_order`. Woo's internal id never appears in an answer; order rows and related orders (exchange replacements) carry `id` = `number`. Each line carries `review` (`write`, `edit`, `none`; "Product review entry"). |
| `GET account/purchase-contracts` | The signed-in customer's replenishment subscriptions and test card configuration. |
| `POST account/purchase-contracts/{contract}/…` | `quote`, `actions`, `card`, `payment` and `retry` follow the [Storefront OpenAPI](openapi/storefront-api.openapi.yaml). |
| `POST account/orders/{id}/requests` | `kind` `return`/`cancel`, `reason`, `idempotency_key` (UUID). The same key never duplicates; resend it when an answer is lost. 400 `invalid_request`. |
| `GET account/addresses` | `billing` (with `email`), `shipping`, and the `countries` each may use with their `states` and Woo's `state_label` and `postcode_label`. |
| `PUT account/addresses/{billing\|shipping}` | One address in Woo's field names; Woo's `save_address` rules for the chosen country. 400 `invalid_address`, `details[].field` in Woo's names (`billing_postcode`). |
| `GET account/wishlist` | The saved products, newest first, in the request's market: `items[]` (`product_id`, `title`, `url`, `image`, `price`, `price_varies`, `compare_at`, `in_stock`, `variant_id`: the only variant, else 0), `full`, `currency`, `currency_decimals`; unpublished products left out. |
| `GET account/fields` | The customer's own Custom Data fields the merchant made visible (custom-data.md): `fields[]` (`namespace`, `key`, `name`, `type`, `value`), scalar types only. |
| `PUT account/profile` | `first_name`, `last_name`, `display_name`. 400 `invalid_profile`. |
| `POST account/email/code` | `email`: the new address. Emails it a code to confirm it. 400 `invalid_email` (not an address, or another account's), 429 `code_limit`. |
| `POST account/email` | `email`, `code`: makes the confirmed address the account's email (its sign-in). 400 `invalid_code`. |

`market` and `locale` query parameters select the same context as the cart API (links such as `pay_url` carry that market's prefix; Woo's messages its language where Woo has one).

**Requests.** Writes are same-origin (`Origin` must be the store) and `Content-Type: application/json`; otherwise 403 and 415. Cross-site reads are 403. Schema violations are 422.

**Challenge.** With Edge ingress (always in production), `code`, `sign-in`, `email/code` and `email` need `X-Merqa-Turnstile-Token` for action `account` (edge.md); `/account` pages carry the challenge client, so a script gets a token with `await window.MerqaTurnstile()` when that function exists. A form that asks for a token gives the check a place with an empty `<div data-merqa-challenge>` inside it (the platform account center does), so a check that needs the shopper appears in that form. Without it (local development, the open-source edition) send no header. Other account calls are gated by the session, not a challenge.

**Errors every call may give:** 401 `sign_in_required` (no session, or it has ended: both cookies are cleared), 403 `challenge_required` and 503 `challenge_unavailable` (get a fresh token), 429 `rate_limited`, 503 `account_unavailable`.

Refusal messages are the engine's own sentences in the request's `locale` (storefront-shopping.md "Refusals and their language").

## Sign-in codes

- A shopper enters an email and gets a 6-digit code by email (Woo's email template, the store's name); entering it signs them in. There is no password, registration or reset in the account center.
- A first sign-in with a new email creates the Woo customer (when Woo's "Allow customers to create an account on the My account page" is on; Woo's new-account email is not sent: the code already proved the address) and links that email's earlier guest orders to it (`wc_update_new_customer_past_orders`). With account creation off, only existing customers get codes.
- The sign-in page says a first sign-in creates the account only when `creates_accounts` is true; otherwise it asks for the email of an existing account.
- `account/code` answers the same for every address (a known customer, a new one, one Woo would not let in, a staff account), so it does not tell who has an account. Staff accounts (administrators, shop managers: anyone who can manage Woo or edit posts) never get a storefront code.
- A code is good for 10 minutes and one sign-in; a new code replaces the previous one. Five wrong entries end a code. One code per address per 60 seconds (`resend_after`), five per hour (then 429 `code_limit`). Across all emails, a shopper's network address (an IPv6 address by its /64) gets at most 10 codes and 20 sign-in attempts an hour, and the store at most 500 codes and 2000 attempts an hour (then 429 `code_limit`; the Bridge filter `merqa_signin_code_limits` changes these). Codes are stored only as keyed hashes in the store's WordPress, in transients that expire an hour after their last use, never by the platform.
- Changing the account email sends a code to the new address; the email changes when that code is entered (another account's address is refused).

## Session

- Signing in sets the customer cookie (`__Host-merqa_customer`, HttpOnly, Secure, SameSite=Lax; the opaque Bridge session, base64url) for 14 days and replaces the cart cookie with the customer's cart; the guest cart joins the account's saved cart.
- Every Store API request (cart, checkout) carries the session, so checkout orders belong to the account and Woo fills its addresses. The checkout page offers "Sign in" in its Contact section only to guests (its config carries `signed_in` from the request's customer cookie). The order-received page of a customer's order opens for that customer; for anyone else it asks to sign in (`order_received.login_url`, which comes back to the order).
- When WordPress has ended the session (signed out elsewhere, "Log Out Everywhere", the user deleted), the next account call answers 401 `sign_in_required` (`GET account` answers the guest state) and the next cart call `409 cart_expired`; both drop the customer and cart cookies.
- Signing out ends this session only and drops both cookies; the account's cart stays saved in Woo.

## Rules

- The API takes no customer id: the Bridge resolves the customer from the session on every call.
- Codes are never echoed back, logged or stored by the platform.

## Pay page

`<prefix>/checkouts/pay?key=<key>` opens a pending order in checkout. The order key stays out of the path. The server determines whether payment is allowed.

| Visit | Answer |
|---|---|
| An order the merchant created in the admin (or an exchange replacement), while it needs payment | The pay page, by key alone (order-operations.md "Merchant-shared checkout links") |
| A customer's order, signed in as that customer | The pay page |
| A customer's order, otherwise | 303 to `/account/login?return_to=<pay address>` |
| A guest order with its key, within 10 minutes of placing it, or from the shopper's own session | The pay page |
| An older guest order | An email check on the page (a same-origin form post of `email`); the pay page once it matches |
| A paid order | 303 to its order-received page |
| A wrong key or a missing order | The theme's 404, private |
| A store on native checkout | 303 to Woo's own order-pay page on the origin, through a one-time sign-in address for a signed-in customer |

The account API's order rows and order carry `pay_url` (this address) while an order needs payment; the account center links it as "Pay".

## Wishlist

`<prefix>/account/wishlist` is private and no-store. For a signed-in customer it is a page of the
platform account center (unless the theme ships `customers/app`): the saved products as cards
(whole photo, name, price or "From" price, compare-at price struck through) with *Add to cart* for a
product with one variant (the cart API), *Choose options* (the product page) otherwise, *Sold out*
when it is, and remove on the photo; the data comes from `GET account/wishlist`. For a guest it
renders the theme's `customers/wishlist`. `routes.account_wishlist_url` includes the market prefix.
The page is GET-only. Public product/card pages contain no personalized selection;
the script reads the same-origin wishlist API once to fill heart states and counts.
Without JavaScript the heart buttons remain hidden.

`wishlist` contains `products` (ordinary theme product objects in saved order),
`product_ids`, `count` (the number of rendered products), and `signed_in`.
Products are resolved in the page-data batch with theme resource references;
deleted, unpublished and variation IDs are omitted.

Guests keep at most 50 product IDs, newest first, in localStorage `merqa:wishlist`
on this store origin. Their page link carries `?products=12,34`; repeated IDs,
invalid IDs and entries beyond 50 are skipped. The starter aligns a guest page's
URL with local storage, then removes IDs omitted by the fresh guest page from local
storage so unavailable products do not consume capacity. Signed-in theme pages (themes with `customers/app`) ignore `?products=` and read only the
session customer's Woo user meta `_merqa_wishlist`. No account wishlist is stored
in the platform database or public HTML cache.

On sign-in the script adds the local list through `POST /api/storefront/v1/wishlist/items`.
Only confirmed success clears the local list. Existing entries keep their order;
new entries are prepended in supplied order until 50. **Guest entries that do not
fit are dropped after a successful merge.** The limit matches the theme loop limit;
pagination is required before increasing it. A full list reports `full=true`, and
attempts to add another product announce that limit.

`GET /api/storefront/v1/wishlist` returns `{data:{signed_in,product_ids,full}}`;
guests return false/[]/false without a Bridge wishlist call. POST adds product IDs;
DELETE `wishlist/items/{product_id}` removes one. Writes require same-origin JSON
and a session; repeats are set operations. An ended session clears both cookies:
GET becomes a guest response and writes return `401 sign_in_required`. API read
failures leave hearts hidden rather than treating the shopper as signed out;
failed writes preserve selection and announce a retry message. The script
serializes mutations within a page. Cross-tab account writes are serialized in Woo.


## Product review entry

On the order page, a line that can take a review shows *Write a review*, or *Edit review* when the customer already reviewed it from this order, linking to `/reviews/?order=<order number>&product=<native product id>` (the order's `number`; `/reviews/` has no market prefix). `GET account/orders/{id}` says so per line in `review` (2026-11-28, plan `2026-11-28-reviews-order-numbers` Task 6):

| `review` | When |
|---|---|
| `write` | The order is completed, Woo reviews are on, the product is published and allows reviews, and no review of it from this order exists. |
| `edit` | As `write`, but the customer's review of it from this order exists and is pending or published (the composer opens it). |
| `none` | Anything else: an order not yet completed, reviews off, a product that is gone, unpublished or closed to reviews, a review the merchant marked spam or trashed. |

The Bridge decides `write`, `edit` or `none` from Woo, by the same rules a review save checks (product-reviews.md). Reviews are built into the store (product-reviews.md "Built-in reviews"): every completed order's lines answer `write` or `edit` by those rules, with no app installed. A theme that takes the account over reads the same field.

The composer sends the number as `order_number` to the same-origin review context API, which finds it among the signed-in customer's own orders; the URL grants no authority. Guest invitations use the same composer with a Go-issued capability in the URL fragment. They do not grant access to the order detail or account pages. See [product reviews](product-reviews.md).

## Withdrawal shortcut

See [Withdrawal from a distance contract](withdrawal.md) for the market setting, request and response fields, storage and delivery rules.

## Company purchases

The shared account center shows an authenticated buyer's current
`company_locations` on the account response. The role applies to a location.
An ordering contact can view their own orders. A location administrator can
also view orders at that location while the assignment is active. They cannot
use a colleague's payment link. Signing out clears access to the directory.

Order rows, details and receipts use the submitted `company_purchase` and
`company_deposit` snapshots, including the purchase order reference where
provided. A held deposit is a partial payment. The order total includes that
deposit. The balance is collected separately. See [company deposits](company-deposits.md).
A checkout draft has no payment due before approval.
