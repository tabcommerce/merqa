# Pickup points

> **Launch scope (2026-12-13).** Only address delivery is offered. Carrier pickup points and lockers are dormant. This takes precedence over pickup flows described below. Admin excludes stored pickup options from editing, reordering and market copies. Checkout never offers them, even with a stored Sendcloud connection and a client advertising `pickup_points`. Search and selection for an otherwise valid cart return 404 `pickup_rate_unavailable`. Existing orders retain their collection details.

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

> **Direction (2026-12-10).** The Shipping app is decided for removal as an app ([decision record](../../docs/product/2026-12-10-ghost-form-architecture-decision.md); [README.md](README.md) baseline rule 9): Sendcloud becomes a built-in integration of the core `shipping` module. Pickup points are then resolved by an in-process call; the Storefront-to-app callback, its short-lived JWT and the app's periodic capability report go away. The shopper-facing rules below carry over. Rewritten in G5 (roadmap §7A).

## Native checkout and labels

The single-store implementation uses the existing Storefront search and select routes. Starter's hosted checkout sends the `pickup_points` capability and renders the same-origin picker. The API process supplies an in-process lookup that holds the merchant's sealed Sendcloud key.

In Shipping settings, the merchant connects Sendcloud and enters up to ten carrier codes on a pickup option. Checkout prices the option from the store's rates. When the shopper searches or selects a point, the adapter intersects the option's codes with Sendcloud service-point products for the store country, delivery country and weight of the heaviest parcel. A destination with shipping-based state tax is excluded when the point's region cannot be established. For postcode and city rules the selected point must match the delivery address's tax rates.

Selection reads the current cart, releases the transaction, checks the point and its availability, then rechecks the cart under lock before saving. A verified point expires after 30 minutes. Submission stores the collection address, carrier, ID, post number and typed recipient with the native order. Admin shows the collection address and carrier. The shopper's receipt omits the carrier identifier and customer number. Sendcloud uses the recipient as the contact and the service-point ID as the destination.

The following transitional sections describe the earlier transport and capability reports.

A shopper can have an order delivered to a carrier's parcel shop or locker. The merchant offers it as a shipping option of kind `pickup_point` in a market (`shipping.md`). The store's Shipping app (`shippo-labels.md`) reaches the carriers through the merchant's own aggregator account, today Sendcloud. Plan: `docs/plan/2026-11-29-pickup-points.md` (roadmap E7).

Rules that hold on every path:

- **The browser talks only to the store's origin.** The browser never talks to the app or the aggregator. Only the central Storefront calls the app. No aggregator script, map tile or credential reaches the page.
- **Nothing is offered that the merchant's account cannot serve.** A pickup option is offered only while the installed Shipping app reports at least one of its carriers for the destination country and the parcel's weight.
- **No order without a point the platform resolved itself.** The point is never built from address data the browser sent, and it must have been verified within 30 minutes.
- **No unpaid shipping.** A pickup option is priced by its own rates exactly like any option, and the reservation recheck covers it.
- **The order explains itself without the app.** Once paid, the order's shipping address is the point, so wp-admin, Woo REST, ERPs, emails and the customer account show where the parcel goes, also after an uninstall. Before that, every reader the platform controls shows the point from the order's record.

## Who does what

| Party | Holds and does |
|---|---|
| Shipping app | The merchant's aggregator credential (sealed in its own database). It reports which carriers can deliver to points (`PUT /api/public/v1/shipping/pickup-points`), answers point searches and point checks for the platform (`checkout.pickup_points`), and buys the label to a point. |
| Platform PostgreSQL | The pickup kind and carriers of shipping options, and the store's last capability report (`store_pickup_providers`). Neither holds personal data. |
| Central Storefront | Searches points, selects a point, signs the selected point into the Woo cart session. It is the only place that calls the app. |
| Regional Storefront | Nothing pickup-specific. It serves checkout reads and writes that need no app call. |
| Bridge (Woo) | Offers pickup options from the runtime copy, keeps the signed point on the cart session, refuses a pickup order without a valid point, records the point on the order and makes it the shipping address once the order is paid. |

## Merchant model

- A shipping option has `delivery`: `address` (the default; every option before this milestone) or `pickup_point`. A pickup option has `carriers`: 1–10 distinct carrier codes (`^[a-z0-9][a-z0-9_]{0,39}$`). An address option has none. Rates, `free_over`, scopes, transit time, enabling and position are as for any option.
- The merchant sets no weight. The parcel's weight is checked against the reported limit of each carrier for the destination country.
- One option can cover several carriers at one price. A different price per carrier means separate options.

## Capability report (app → platform)

`PUT /api/public/v1/shipping/pickup-points` needs scope `pickup_points.write` (restricted, planned public with fulfillment apps). `GET` with the same scope reads what is stored. The installation's access token identifies the store and installation.

```json
{"provider":"sendcloud","provider_name":"Sendcloud",
 "carriers":[{"code":"dhl","name":"DHL","countries":{"DE":{"max_weight_grams":31500},"AT":{"max_weight_grams":31500}}},
             {"code":"dpd","name":"DPD","countries":{"DE":{"max_weight_grams":31500}}}]}
```

- `provider` must match `^[a-z][a-z0-9_]{1,31}$`. `provider_name` is 1–60 characters of plain text.
- `carriers` holds 0–30 entries with distinct `code`, and `name` of 1–60 characters.
- `countries` holds 1–40 upper-case ISO 3166-1 alpha-2 codes, each with `max_weight_grams` an integer from 1 to 1,000,000.
- A limit may carry `narrowed: true` (optional; omitted or `false` is a full limit): the app measured it with a sample parcel, so it is the weight bracket holding that parcel and may be lower than the carrier's. It is stored with the report and shown in the Admin (`limits_narrowed`); the runtime copy carries only `max_weight_grams`. A report differing only in `narrowed` is a different report.
- `countries` are the destination countries where the provider can deliver to points. The app decides them (Sendcloud: EU27, GB, CH and NO, each kept only when the account has a service-point shipping option there); it needs no `markets.read`. The platform offers a pickup option only for a destination country a reported carrier lists, so the market's own countries narrow it.
- An empty `carriers` means the account serves no points now. With it, the optional `reason` says why, as a closed value:
  - `provider_disconnected`: no provider key is saved in the app;
  - `provider_without_points`: the selected provider delivers to no points (Shippo);
  - `labels_off`: labels are switched off in the app;
  - `no_point_carriers`: the account has no service-point carriers.
  `reason` with carriers is refused (`422 invalid_pickup_report`, field `reason`); an empty report without it is stored without one. Unknown keys are refused.
- The answer is `200 {"data":{"provider","provider_name","carriers","reported_at","changed","options"}}`. `GET` answers the same for the stored report (`changed: false`; `404 pickup_report_not_found` when there is none).
  - `options` is `{"total":n,"offered":m}`: how many of the store's shipping options deliver to pickup points, and how many of those are enabled and name a carrier of the stored report. These are the options shoppers can be offered, apart from the Bridge's own support and each cart's destination and weight. It says nothing else about the options, so the app needs no `markets.read` to tell the merchant whether one exists.
  - A report equal to the stored one answers `changed: false` and changes nothing else.
  - A different one replaces the stored report and advances the store's runtime revision in the same transaction, so Bridge receives it.
- Errors:
  - `422 invalid_pickup_report` with the failing field;
  - `403 insufficient_scope`;
  - `402 feature_required` below the plan (`apps.md`), which keeps the stored report: pickup keeps working below the plan, like an app's storefront rendering.
- **When the app reports:** after every settings save and every connect or disconnect, at least once a day while connected, right after a new grant of an installation it still holds connected (a reinstall whose uninstall it never heard of: the platform dropped the old revision's report), and within about 20 minutes after the owner approves `pickup_points.write`. The app asks the platform every 10 minutes while the scope is pending; approving revokes the installation's tokens, and its next call renews them with the new scope. A failed report, including one that ran out of time, is recorded and retried after an hour; the daily pass reports up to 10 installations at once.
- **What a report costs (Sendcloud).** One `POST /shipping-options` per country (30), with the sender's country and the destination. The sender is where parcels ship from: the public `GET /shop` `ship_from_country` (the first active location that fulfills online orders), else its `country` (the store address).
  - Without the sender's country Sendcloud may answer `data: null`. An answer without data fails the report: the stored one stays and the report is retried in an hour. A store whose Bridge reports neither country is not reported (the app records `no_store_country`).
  - One run measures every country the same way. It asks without a parcel: parcels narrow the list to the options whose weight range holds them, so a carrier selling its point product in weight brackets would report one bracket. When Sendcloud answers a country with its documented `EmptyParcels` 400, the run starts again from the first country with one ordinary 1 kg parcel, and every limit of that report is `narrowed: true`; a report never mixes full and narrowed limits. Usually 31 queries, at most 60. The next run starts without a parcel again.
  - Sendcloud counts the query as a write, so the queries are spaced 3.1 seconds apart: at most 20 in any 60 seconds, about 95 seconds a report. In the worst case (60 queries, 2 seconds allowed per answer) a report takes about 306 seconds; the deadline (6 minutes) starts once the report holds its installation's lock; saves made while a report waits for the lock add no report of their own.
- **What ends a report:** an uninstall, a grant revocation, or the platform ending the installation (owner or store gone) deletes the store's report in the same transaction and advances the runtime revision. The runtime copy also carries a report only while its installation is `installed` with a live grant at the reported revision. A store holds at most one report: the one from its installation of the app that declares `checkout.pickup_points`.

## Checkout extension (platform → app)

Manifest key `checkout_extensions`: optional, 1 entry, `[{"target":"checkout.pickup_points","path":"/checkout/pickup-points"}]`.

- `checkout.pickup_points` is restricted (planned public with fulfillment apps) and requires `pickup_points.write` among the manifest's `scopes`.
- `path` is a path inside the app (it starts with `/`, is at most 200 characters, and has no query, fragment or `{id}`). It is called on the origin of `app_url`, which follows the `app_url` host rule, checked at publication and before each call.
- Publication refuses an unknown target, a target above the publisher's trust level, a missing scope, an invalid path, or two entries on one target. A release that adds the entry needs no new consent beyond the scope it requires (`apps.md` "Requested scopes").

### The call

The central Storefront sends `POST {origin of app_url}{path}` through the platform's public-egress client. There are no redirects, the deadline is 2 seconds, and the answer may be at most 64 KiB.

- Headers: `Authorization: Bearer <checkout token>`, `Content-Type: application/json`, `Accept: application/json`.
- The body is one of the two operations below. Unknown keys must be ignored by the app.

Search:
```json
{"op":"search","country":"DE","postcode":"10115","city":"Berlin","carriers":["dhl","dpd"],"weight_grams":2300,"locale":"de","limit":20}
```
- `country` is the shipping destination's country.
- `postcode` is 0–12 characters and `city` 0–80, and at least one of the two is non-empty. Both are sent normalised, exactly as the platform caches the answer: inner spaces collapsed to one, the postcode upper-cased, the city lower-cased.
- `carriers` is the option's carriers that the stored report lists for this country with a limit at or above `weight_grams`.
- `weight_grams` is the cart's exact weight, 0–1,000,000. 0 means the cart has no weight, and no weight filter applies.
- `locale` is the shopper's page language tag.
- `limit` is 1–20.

Check one point:
```json
{"op":"get","id":"1000001","carriers":["dhl","dpd"],"weight_grams":2300,"country":"DE"}
```

Answers:
- A body that breaks the request rules: `400 {"error":"invalid_request"}`.
- Search: `200 {"points":[Point, …]}`, at most `limit`, nearest first. When the provider finds no place for the postcode or city (Sendcloud: `geocoding.status` `not_found` on a 200), `422 {"error":"location_not_found"}`, never an empty list.
- Check: `200 {"point":Point}` only when the provider says the point exists, is not expired, is available now, is of one of `carriers`, is in `country`, and its carrier takes `weight_grams`. Otherwise `404 {"error":"point_unavailable"}`. "Available now" may be the app's own answer from the last 60 seconds: a point found open is not asked again within a minute.
- Provider failure (rate limited, geocoder down, credential refused, not connected), or the installation's checks for the minute spent (below): `503 {"error":"unavailable"}`. Anything else is a failure too.

Point:
```json
{"id":"1000001","carrier":"dhl","carrier_name":"DHL","name":"Packstation 105","type":"locker",
 "street":"Invalidenstraße","house_number":"1","postcode":"10115","city":"Berlin","country":"DE",
 "latitude":52.5321,"longitude":13.3849,"distance_m":420,
 "opening_hours":[{"day":1,"open":"00:00","close":"24:00"}],"post_number":"required"}
```

| Field | Rule |
|---|---|
| `id` | The provider's own ID (Sendcloud `id` as a string), 1–64 characters of `[A-Za-z0-9._:-]`. |
| `carrier` | Carrier code, as in the report. |
| `carrier_name` | Display name, at most 60 characters. |
| `name` | 1–120 characters. |
| `type` | `locker`, `shop`, `post_office` or `depot`. Sendcloud `general_shop_type` `locker`, `servicepoint`, `post_office`, `carrier_depot`; any other value is `shop`. |
| `street` | 1–120 characters. |
| `house_number` | At most 20 characters. |
| `postcode` | At most 12 characters. |
| `city` | 1–80 characters. |
| `country` | The request's country. |
| `latitude`, `longitude` | Numbers or `null`. |
| `distance_m` | A non-negative integer or `null`. |
| `opening_hours` | At most 21 entries `{day: 1 (Monday) to 7, open "HH:MM", close "HH:MM" or "24:00", open < close}`. Empty when unknown. |
| `post_number` | `required`, `optional` or `none`: whether the carrier needs the shopper's customer number at this point (DHL Packstation "Postnummer"). Sendcloud `requirements.post_number`, with `not_applicable` → `none` and any unknown value → `optional`. |

A point that breaks a rule is dropped. An answer that is not JSON, too large, late or not 200 fails the whole call. Text fields are plain text (no control characters).

### Checkout token

The token is a JWT signed with EdDSA (Ed25519), header `{"alg":"EdDSA","typ":"JWT","kid":…}`. Package `tabcommerce.io/platform/appcheckout` signs and verifies it.

| Claim | Value |
|---|---|
| `iss` | `merqa-checkout` |
| `aud` | the app's ID |
| `store_id`, `installation_id` | the store and its installation of the app |
| `iat`, `exp` | issued at, and 60 seconds later |
| `jti` | unique per call |
| `body_sha256` | base64url SHA-256 of the exact request body |

- The app verifies against `GET {API}/api/apps/v1/checkout/keys`. That is a JWK Set of `OKP`/`Ed25519` keys with `kid` and `use: "sig"`, public, cacheable for 5 minutes. When a token names a `kid` it does not know, the app fetches the set again once.
- The app must check the algorithm, the signature, `iss`, that `aud` is its own ID, `body_sha256` against the body it received, `exp`, `iat` no more than 60 s in the future, and that the installation is one it holds as granted for `store_id`. It refuses a `jti` it has already seen within the token's lifetime. A failure answers `401` with no body detail.
- A held key set with the token's key answers at once. Once it is older than 5 minutes it is refreshed in the background, at most every 10 seconds. Only a token naming a key the app does not hold waits for a fetch. One fetch runs at a time. A set it could not refresh for an hour is no longer trusted (`503 unavailable`).
- The token is not a member session, an event signature or a credential for any platform API. It authorizes only answering this call for that installation.
- The central Storefront holds the private key (`STOREFRONT_APP_CALL_KEY`). The API publishes the public keys it is given (`APP_CHECKOUT_VERIFY_KEYS`, comma-separated, current first, so keys can rotate). Neither holds the other's secret, and regional nodes hold neither.
- The app must keep its own ceilings per installation and never store or log the request's postcode or city:
  - 600 calls a minute;
  - 20 provider availability checks for `get` in any 60 seconds (a sliding window; Sendcloud's `check-availability` is a write). Beyond that a `get` of a point not known open answers `503 unavailable` without a provider call.

## Shopper-facing Storefront API

Every answer is `private, no-store`.

**Clients.** A client opts in to pickup by sending `X-Merqa-Checkout-Capabilities: pickup_points` on its checkout calls (the platform checkout does).
- Every cart and checkout route accepts the header (`GET cart`, `POST cart/items`, `PUT`/`DELETE cart/items/{key}`, `POST`/`DELETE cart/coupons`, `PUT cart/note`, `POST cart/recover`, the checkout routes and submit). A client that renders a picker sends it on every call, so each recalculation (a coupon, a quantity, an address change in the same country) offers the same rates, and Woo keeps a chosen pickup rate. A submit without it prices the cart without pickup rates and answers `409 cart_changed`.
- The Storefront passes the opt-in to Woo as `X-Merqa-Pickup-Points: 1` on its Store API calls for that visit, and Bridge computes pickup rates only for such calls. A client that does not opt in therefore never gets a pickup rate from Woo: not in `GET checkout`, `PUT checkout/customer` or `PUT checkout/shipping` answers, not as Woo's default rate, and not in its totals.
- Such a client cannot select a pickup rate (`400 invalid_shipping_rate`), and selecting a rate costs it no extra Woo read.
- Selecting another rate (`PUT checkout/shipping`, or the Store API rate selection sent straight to Woo) removes a chosen point from the cart session: a point is only ever the point of its own option's rate.
- A theme checkout opts in when it renders a picker.

A pickup rate carries:
```json
{"rate_id":"merqa_shipping:42","name":"Pickup point","price":390,"…":"…",
 "pickup":{"carriers":[{"code":"dhl","name":"DHL"},{"code":"dpd","name":"DPD"}],"parcels":1,
           "point":{"id":"1000001","carrier":"dhl","carrier_name":"DHL","name":"Packstation 105","type":"locker","street":"Invalidenstraße","house_number":"1","postcode":"10115","city":"Berlin","country":"DE","post_number":"required","post_number_value":"12345678"}}}
```
`point` is `null` until one is selected for this option. `parcels` is how many parcels the order reaches the point in: one per stock location it ships from, 1 when the Bridge does not say. A locker takes one parcel per pickup code, so a rate with `parcels` above 1 never lists or accepts a `locker`.

**`GET /api/storefront/v1/checkout/pickup-points?rate_id=merqa_shipping:42[&postcode=…][&city=…]`.** Postcode and city default to the session's shipping address. The country is always the session's shipping country.
- Answer: `200 {"data":{"rate_id","country","postcode","city","points":[Point, …]}}`.
- For a rate with `parcels` above 1 the answer has no point of type `locker`.
- Errors:
  - `400 invalid_request`;
  - `404 pickup_rate_unavailable`: the cart does not offer that pickup rate, needs no shipping, or the client did not opt in;
  - `422 pickup_location_not_found` (`fields: [{field: "postcode"}]`): the provider found no place for the postcode or city;
  - `429 pickup_search_limited`: `Retry-After` and `details[0]` (`field: pickup`, `details.retry_after`) give the seconds until the refusing limit reopens (1–3600);
  - `503 pickup_unavailable`: the app is not installed or granted, or did not answer, or the provider failed.

**`PUT /api/storefront/v1/checkout/pickup-point`** with body `{"package_id":"0","rate_id":"merqa_shipping:42","point_id":"1000001","post_number":"12345678"}`.
- It always asks the app (`op: get`), never the search cache.
- It checks the post number:
  - `required`: needs one;
  - `optional`: may have one;
  - `none`: it is dropped;
  - the format is 6–10 digits for carrier `dhl`, otherwise 1–20 characters of letters, digits, spaces and hyphens.
- It signs the point into the cart session, selects the rate, and answers like `PUT checkout/shipping`.
- Errors:
  - `404 pickup_rate_unavailable`;
  - `409 pickup_point_unavailable` (the app says no, or the point is a `locker` and the rate's `parcels` is above 1; a held locker is refused that way without asking the app);
  - `409 pickup_point_required`: Bridge refused the signed point (a store clock more than 5 minutes off, or a Bridge without pickup support); the shopper chooses again;
  - `409 pickup_point_tax_area`: the point is taxed differently from the typed address ("Tax"); the shopper chooses a point near the address or changes it;
  - `422 invalid_post_number` (`fields: [{field: "post_number"}]`);
  - `429 pickup_search_limited` (also when the cart's, the network's or the store's first selections for the minute are spent), with `Retry-After` and `details[0].details.retry_after` as for the search;
  - `503 pickup_unavailable`.
- Repeating it with the same point re-verifies the point and renews its 30 minutes. The checkout does this right before submitting when the point was verified more than 10 minutes ago.
  - A re-verify is the same point with the same post number for the rate the cart holds it for; a corrected post number is a new selection. Re-verifies have their own budget, so other shoppers' first selections never use it up.
  - A re-verify is best effort. When a limit or the app refuses it (`429`/`503` otherwise), the answer is the checkout with the held point unchanged, not renewed. The submit then goes ahead and Bridge's 30-minute rule decides. A point the app says is gone is still `409 pickup_point_unavailable`.

**`POST /api/storefront/v1/checkout`** on a pickup rate never calls the app. Bridge refuses a missing, foreign or expired point. Storefront answers `409 pickup_point_required`, and the checkout asks the shopper to choose the point again; a point in another tax area than the typed address is `409 pickup_point_tax_area`. When a point was chosen but its pickup rate is no longer the order's (it vanished between the read and the submit), Bridge refuses with `merqa_shipping_changed` and Storefront answers `409 cart_changed`: the checkout reloads the shipping options instead of silently delivering home.

**Limits.** These are checked before any app call. Each is per Storefront instance, and only the central instance runs these routes.
- 10 searches a minute per store and shopper network (the IPv4 address or the IPv6 /64).
- First selections a minute: 3 per store and cart, and 15 per store and shopper network. One office or mobile-carrier NAT holds many carts, and one network alone still leaves 5 of the store's 20 for everyone else.
- Re-verifies of a held point: 5 a minute per store and shopper network and 10 per store, apart from first selections.
- 30 searches an hour per cart.
- 300 uncached searches a minute per store. Each is one provider read: at most 30% of Sendcloud's 1,000 reads a minute per account.
- 20 first selections a minute per store across every network. Each is one provider read and, unless the app found the point open within the minute, one write.

A call is checked against every limit that applies before any of them counts it: a refusal by one spends none of the others. A search the store's 300 refuses gives the network and the cart their search back. The cart is keyed by a SHA-256 digest of its token, never the token.

**Sendcloud's budget per account, in any 60 seconds** (1,000 reads; 100 writes shared with label buying), with one Shipping app instance:
- Shopper selections: at most 20 writes. The app's sliding window allows 20 per installation in any 60 seconds, whatever the platform sends; the platform's fixed windows alone could pass 40.
- The capability report: at most 20 writes (3.1-second pace). One report per installation runs at a time.
- Settings saves and the daily connection check: one write each at most (the tracking webhook).
- So shoppers and the app together use at most about 42 writes in any minute, and label buying keeps at least 58, about 14 labels. A label costs about four writes: an availability check and the options query at the quote, an availability check and the announcement at the purchase.
- Searches: at most 300 reads; selections add at most 20.

Searches are cached for 15 minutes. The cache key is the installation and its revision, country, the normalised postcode and city exactly as sent (above), the sorted carriers, and the weight band (next 1,000 g up). The app is asked with the exact weight of the cart that missed. The carriers are those whose reported limit takes this cart's weight, so any cart in the band naming the same carriers can use the answer. An answer that found no place is not kept. The cache holds at most 512 searches per store and 4,096 overall; when full it drops the store's oldest search, then the oldest search of the store holding the most, never everything. Concurrent identical searches share one call. Cache hits do not count against the store's search budget.

**Several instances.** The limits above, the search cache, the app's replay memory, its per-installation ceilings and its per-installation report lock are per process. Today one central Storefront and one Shipping app instance run.
- With N central instances each platform limit is N times as wide; the app's own ceilings still bound what reaches Sendcloud.
- With several app instances the Sendcloud bounds above multiply by the instance count (two reports of one installation could run at once), and a token could be used once per instance. The token part is harmless: it is bound to its body and lives 60 seconds.
- Running more than one app instance needs a shared store for the ceilings and the lock first.

**Where it runs.** Only the central Storefront has the platform database (the installation and its `app_url`), the checkout-token key and the public-egress route to apps.
- Edge sends `GET /api/storefront/v1/checkout/pickup-points` and `PUT /api/storefront/v1/checkout/pickup-point` to `STOREFRONT_ORIGIN` also for stores assigned to a region (`edge.md`).
- A regional instance that receives either one anyway (an older Worker) answers `503 pickup_central_only`, no-store. Edge retries a GET at the central origin; the checkout shows the PUT as `pickup_unavailable`.
- Every other checkout request, including submit, runs on whichever node serves it. None of them calls the app: the point travels in the Woo cart session, signed with the store's connection secret, which every node can verify and Bridge verifies again.

## Cart session

The former signed cart-session handoff was retired with the Shipping app. Native pickup-point selection belongs to the built-in shipping integration in G5.

## Placing the order (Bridge)

Placing (`POST /wc/store/v1/checkout`) is guarded on `woocommerce_store_api_checkout_update_order_meta`, while the order Woo built from the cart has not held coupons or stock and its status has not changed. Three guards run there, in this order: `CheckoutGuard::link` (priority 10: which order this submit places; a second order for a continued submit is refused), this pickup guard (15), and `StockGuard::precheck` (20: the reservation's checks). None writes anything a refusal would have to undo, and all run before the order turns pending, so a refusal by any of them leaves no pending order, no hold and no legal evidence. The order needs one pickup line at most, and that line needs the session point:
- its signature valid for this store;
- the same `option_id`;
- `verified_at` within the last 30 minutes;
- a carrier the option lists that the stored report still lists for the destination country with a limit at or above the order's shippable weight (the rate's own carriers, checked again);
- the same country as the shipping destination;
- a post number when the point requires one;
- not a locker when the order ships as more than one parcel (a locker opens one compartment per pickup code);
- taxed as the typed address is ("Tax" below).

Otherwise Bridge refuses with `409 merqa_pickup_point_required`. A pickup line beside any other shipping line, or a second pickup line, is refused the same way. A cart that WooCommerce itself splits into several packages (only a third-party plugin does) is offered no pickup rate, so offer and refusal agree. An order the platform ships from several locations is one package and one shipping line with several parcels, one per location. Each parcel goes to the point on its own label, so each must fit the carrier's limit: the rate is offered for, and the placement checks, the heaviest parcel's weight. Because the guard runs before the order turns pending, a refusal leaves no order anyone sees and no hold. It also converts no checkout-recovery record, records no `order.created` and writes no order note. A draft this placement created is deleted once Woo has answered (as a stock refusal's is: Woo never names a refused new draft the session's), so repeated refusals leave no rows; a draft an earlier attempt left and Woo reused stays the session's. This applies to every Store API checkout, including one sent straight to the Woo origin.

On `woocommerce_store_api_checkout_order_processed` (priority 0, after Woo saved the customer, before StockGuard reserves stock at 5) the order gets the point's record and the line meta below, with the 30-minute rule applied at the guard's moment. If that one rule crossed in between, the refusal turns an order that was Woo's draft in this request back into one.

### While the order is unpaid

WooCommerce's addresses on the order are the shopper's own, untouched by Bridge: billing and shipping as typed. The point lives only in the order's record (`_merqa_pickup_point`) and on the pickup line's meta. So everything WooCommerce does to an unpaid order works as for any home delivery, on every supported version (11.2.1 on `pwbridge-s4`, 11.3.1 on `pwbridge-s5`):
- **Retry after a decline.** Woo reuses the session's unpaid order by its own rules, decided by `CheckoutGuard` (`checkout-continuation`), which writes the request's addresses onto the continued order before Woo reprices it. Those are the shopper's addresses, which an unpaid pickup order keeps anyway; the placement then records the session point again, with the contact and address typed now (a corrected name becomes the record's recipient).
- **A cart write between attempts, order pay, the customer's saved addresses.** No Bridge involvement. Woo's own syncing moves only the shopper's addresses.
- **Order pay** (`POST /wc/store/v1/checkout/{id}`, from any session, at any time). It needs no session point. A pickup line without a record is refused (`409 merqa_pickup_point_required`). On WooCommerce 11.2, `CheckoutGuard` puts the order's own shipping address back at `order_processed` (priority 0) and taxes the order again for it; the swap comes later, at the end of the request, and changes no amount, so a card that settles at once leaves the order at its point with the order's tax.
- **Placed again without a pickup line.** A retry that switched to home delivery removes the record. If a point is still in the session but the order has no pickup line (the pickup rate vanished and the shopper chose nothing else), Bridge removes the point and refuses with `409 merqa_shipping_changed` before any hold. The informed second submit places the order.
- **The merchant's edit.** An edit of the shipping address does not change the point. A changed shipping first name, last name or phone is the person collecting: it is carried into the record's `recipient` and the line meta, so the swap and the label use it (only outside Store API requests: there it is WooCommerce copying the shopper's addresses). The merchant removes pickup by removing the pickup shipping line, as for any shipping change: an order saved without the line of the recorded option loses the record, and is a home delivery to its address (an order note says so, below).

Everyone who looks at an unpaid pickup order sees it is one, and where it goes:
- The pickup line carries the visible `Pickup point` and `Carrier` meta (wp-admin, Woo's emails).
- Woo's formatted shipping address (`woocommerce_order_formatted_shipping_address`: platform and Woo emails, including pending and on-hold, wp-admin's address display, the account) is the point's address form below.
- The received order (receipt, order pay page, account order) gives `shipping_address` as the point's address form and `pickup_point`.
- The relayed Woo REST read gives `shipping` as the point's address form and `merqa_pickup_point`.
- A payment provider that is told where the order ships is given the point: Klarna through Stripe the point's address form; PayPal (`SET_PROVIDED_ADDRESS`) the recipient's name, `address_line_1` the point's street and number, `address_line_2` its name, its postcode, city and country, and no `admin_area_1` (the provider gives points no region, and the recipient's need not match the point's postcode). The post number is the carrier's, not sent to PayPal. A PayPal order still waiting for the shopper never outlives a shipping change: any cart write (choosing another rate, or a point) first settles or retires it (`CheckoutGuard` → `Payments::release_cart_payment`), so the next attempt creates a PayPal order with the new destination.
- The order's emails (platform mail, `notifications.md`) carry `order.pickup_point`, and the built-in templates head the address *Pickup point*.
- WooCommerce REST reads made with the merchant's own keys (ERPs) show the order's own addresses until it is paid.

### When the order is paid

The order first becomes paid when its status changes into one of `wc_get_is_paid_statuses()` (`processing`, `completed`) from one that is not (`woocommerce_order_status_changed`). This is the moment the platform records `order.paid` (`application-events.md`), whoever makes the change:

| Path | Becomes paid when |
|---|---|
| Card settling in the checkout request | the provider marks it paid in that request |
| Redirect method (3-D Secure, iDEAL, PayPal) | the return or the webhook marks it paid |
| Bank transfer | the confirmation, days later, moves it from `on-hold` |
| Mollie | the webhook marks it paid |
| Cash on delivery | the checkout request sets `processing` |
| The merchant marks it paid | wp-admin, the platform Admin or Woo REST sets `processing` or `completed` |
| Order pay | the payment of that request, or its later confirmation |

Bridge notes the order and swaps its address once the request ends (WordPress `shutdown`), after WooCommerce and the provider have finished with it. Under the order's lock, and only if the record has no `swapped_at`, the shipping address becomes the point's address form, the record gets `swapped_at` and `before` (address 1, postcode, city and country the order had until then), and the line meta is written again. An order that lost its pickup line before it was paid loses the record instead. Concurrent requests that both saw the change (a return and a webhook) change the order once. When the lock stays taken for 10 seconds, the swap is queued once in Action Scheduler (`merqa_bridge_pickup_swap`, group `merqa`) and runs again with the same checks; a second miss is logged (`merqa-bridge`) and left to the repair below.

**A missed swap is repaired.** A paid order whose record has no `swapped_at` (the request that paid it died before its end, the swap's save failed, its lock stayed taken) is swapped:
- at the end of any request in which the Bridge reads it to show it (the shown address: emails, the receipt and account, the relayed order read, payment providers);
- by the reconciliation pass (`POST /admin/payments/reconcile`, each Jobs run's first page): up to 20 paid orders with an unswapped record a run, so nobody needs to look at the order. An order whose swap throws is set aside for a day (`merqa_pickup_swap_failed`), so it cannot keep the ones behind it waiting.

**The point's address form.**

| Field | Value |
|---|---|
| `first_name`, `last_name`, `phone` | the recipient's (as the shopper typed them for delivery) |
| `company` | the point's name |
| `address_1` | street and house number |
| `address_2` | `Postnummer {n}` for carrier `dhl`, else `{n}`, when a post number was given; else empty |
| `postcode`, `city`, `country` | the point's |
| `state` | the state the point's postcode places it in ("Tax"), else the recipient's |

Billing is never changed. The customer's saved addresses keep what the shopper typed: Bridge writes only the order, and only after payment.

After the swap:
- A paid order never goes back to the shopper's address by itself. Refunds, status changes and disputes do not touch it.
- **The merchant's edit.** Only the merchant's saves are judged: a shopper's Store API request (a reused order's rebuilt lines, WooCommerce 11.2's order pay copying billing over shipping, which `CheckoutGuard` puts back) never drops, keeps or notes anything. Judged only when a save changes the shipping company, address 1, postcode, city or country (wp-admin's Update posts every field each time; a status change posts them unchanged). Both sides are compared as WordPress sanitises a form field (`sanitize_text_field`: tags, octets, line breaks and runs of white space), case-folded. The company is compared with the point's name (a home address in the point's own building is not the point), address 1 with its street and number, and postcode, city and country with the point's.
  - Still the point: nothing changes (the collector's name and phone are carried as before payment).
  - Exactly `before`, within 12 hours of the swap (a page opened before payment posting back the address it drew): not a decision. The point stays, `before` is consumed, an order note says so, and wp-admin shows a notice on the page the merchant saved on. The posted address is kept as `pending`: the public order read gives it as `pickup_point.pending_address`, and the Shipping app asks the merchant where a label goes (below). Saving that address again is the merchant's edit. Later than 12 hours, or a second time, a save of that address is an edit like any other.
  - Anything else: a home delivery to the edited address. The record and the line's pickup meta are dropped (the record kept aside as `_merqa_pickup_point_dropped`), and an order note says what happened and how to undo it. Setting the shipping address back to the point (or, before payment, adding the pickup line back) brings the record back, with a note.
- **Record and order agree at the swap.** The person collecting is who the order names when it is paid: the swap takes the recipient (name, phone and address) from the order's shipping fields as they are then, what the shopper last typed (also after a refused continued submit) or the merchant last corrected.
- **Points are taken clean.** The Shipping app collapses runs of white space in a point's texts; the Bridge stores the point's name, street, house number, postcode and city sanitised as a form field would be, so the paid address survives a routine Update unchanged.
- **Derived orders.** An exchange's replacement order (unpaid when created) becomes an unpaid pickup order like any other: its shipping address is the recipient's, it gets a pickup line of the same option at no charge (hidden meta `_merqa_pickup_derived`: the source order's ID; the reservation recheck does not price it) and the record without `swapped_at`. It is shown going to the point, and ships there once paid. Once its items are known it must fit the point as a placement would: a locker takes one parcel, and each parcel must be within the carrier's reported limit for the point's country. Otherwise its pickup line and record go, and an order note says it ships to the shipping address and why.
- **Parcels after placement.** The reservation recheck compares a pickup line's parcels (`_merqa_pickup.parcels`) as it compares the price: an order that would now ship as another number of parcels is refused (`merqa_shipping_changed`). The Shipping app refuses a label to a locker for an order planned from several locations, or one that already has a label to the point (`422 locker_one_parcel`).

**Order notes** (English, the merchant's own record; `%s` the point as *name, street and number, postcode and city (carrier)*):

| When | Note |
|---|---|
| Paid, address changed | Shipping changed from the pickup point {point} to {address}. To ship to the pickup point again, set the shipping address back to {point address}. |
| Pickup line gone | Shipping changed from the pickup point {point} to the shipping address, because the order has no pickup shipping line now. To ship to the pickup point again, add the shipping line “{option}” back. |
| A form opened before payment | This order was paid and ships to the pickup point {point}. A save from a page opened before payment sent its old shipping address, which was not applied. To ship to {address} instead, save that address again. |
| Undone | This order ships to the pickup point {point} again. |
| wp-admin notice (on the page of the ignored save) | This order ships to the pickup point {point}. The address you saved was the one from before payment and was not applied. Save it again to ship to that address instead. |
| Unpaid order whose point the tax rule now refuses (once) | This order can’t be paid with the pickup point {point}: it may be taxed differently from the customer’s address. To take payment, replace the pickup shipping line with another shipping method. |
| Paid after the tax rule changed (once, at the swap) | This order now ships to the pickup point {point}. Its tax was charged for the customer’s address, which is taxed differently from the point: recalculating the order’s taxes in WooCommerce may change them. |
| Replacement that does not fit | This replacement ships to the shipping address, not to the pickup point {point}: a locker takes one parcel and the replacement ships as {n}. / …: a parcel weighs {kg} kg, over the {limit} kg {carrier} takes there. |

### Tax

Price and tax follow the address the shopper typed, as for any order. WooCommerce prices and taxes the unpaid order there, and the swap changes no amount. So a point must be taxed as the typed address is.

This matters only with taxes on and based on the shipping address (`woocommerce_tax_based_on` = `shipping`). It is checked for every tax class of the order: its taxable items', and shipping's own class when it has one.

**A point's state.** A point carries street, house number, postcode, city and country. The provider gives no region: Sendcloud's documented service point has `address.street`, `house_number`, `postal_code`, `city` and `country_code` and no state, province or region (v3 [Retrieve a service point](https://sendcloud.dev/api/v3/service-points/retrieve-a-service-point) and [list](https://sendcloud.dev/api/v3/service-points/retrieve-a-list-of-service-points); the same in v2, whose list cannot filter by region either). So the Bridge derives the point's WooCommerce state from its postcode, where the country's postcodes tell it unambiguously (`PickupPoints::point_state`). The patterns are Google's address data, libaddressinput `sub_keys`/`sub_zips` (`chromium-i18n.appspot.com/ssl-address/data/{ES,US,CA}`, the data Chrome's autofill validates against):

| Country | Rule | Not placed |
|---|---|---|
| Spain | The first two digits are the province (01–52; Wikipedia "Postal codes in Spain"). | 26127, which is listed under both La Rioja and Soria. |
| United States | ZIP prefixes per state, including AA, AE and AP. | Codes listed for two states (05501, 05544, 06390, 73301, 73344, 83414). The territories PR, VI, GU, AS, MP, PW, FM and MH, which are WooCommerce countries of their own. |
| Canada | The first letter is the province; X0A–X0C are Nunavut and X0E, X0G, X1A the Northwest Territories. | K1A and R8A, each listed for two provinces. |

A malformed postcode, one no pattern matches, and every other country have no state. That includes Italy, whose provinces created since 1992 share codes; Germany, Switzerland, Ireland and Greece, whose postal areas cross state lines; and the other countries WooCommerce gives states.

**The rule.** A **state-keyed country** is one where the store has any tax rate row with a state, in any class, either for that country or with no country (WooCommerce matches a row with a state and no country in every country).

| Typed address | Point's state | State-keyed country | Result |
|---|---|---|---|
| in a state-keyed area (Tenerife) | known, the same state and rates (Tenerife) | yes | accepted |
| in a state-keyed area (Tenerife) | known, an equal rate on another state's row (Las Palmas) | yes | refused |
| in a state-keyed area | known, other rates (Madrid) | yes | refused |
| outside one (Madrid, Alicante) | known, same rates (Madrid) | yes | accepted |
| outside one (Madrid) | known, other rates (Tenerife) | yes | refused |
| any | unknown | yes | refused: nothing shows the point shares the typed address's rates |
| any | known or unknown | no | rates compared as before: no rate there depends on a state |

When the point's state is known, WooCommerce's rates for the point (its state, postcode and city) must equal the typed address's (its state, postcode and city). Rates are compared by what they are (rate, compound, shipping, priority), so one row per postcode at the same rate passes. Each rate is also compared by the state its row is keyed by: both sides must find the same states. So after the swap, a wp-admin *Recalculate* leaves every tax line keyed by a state on a row of the same state at the same rate. A US point in New Jersey at 6 % for a New York address at 6 % is refused: the tax line would move to New Jersey. A New York point matching another New York row (one keyed by state and postcode) at the same 6 % is accepted, as a postcode-only row at the same rate is.

**Where no point can pass.** A country is state-keyed with no postcode rule (a store keying Italian rates by province, a German rate by Land). There, a pickup option is not offered at all: offer and refusal agree. The shipping facts name these countries (`pickup_state_tax`), and the Admin pickup option editor says so ("Admin").

**A refusal.**
- Keeping the point in the cart is refused: `409 merqa_pickup_point_tax_area`, which the Storefront answers as `409 pickup_point_tax_area`.
- Placing is refused the same way, before any hold, when the typed address moved out of the point's tax area after it was chosen.
- Paying an existing unpaid order is refused when its point no longer passes: the merchant keyed a rate by state after the order was placed, or its pay request carried a shipping address in another tax area (WooCommerce 11.2 writes that address onto the order). The pay page has no picker, so the refusal is `409 merqa_pickup_point_unpayable`, which the Storefront answers as `409 pickup_order_unpayable` with *This order can’t be paid with its pickup point. Contact the store to change the delivery.* The checkout words it by that code in the shopper's language and offers no retry The merchant gets one order note, not one per attempt (hidden meta `_merqa_pickup_unpayable_noted`), saying how to take payment ("Order notes"). The tax check is not relaxed to keep the order payable. A pay request carrying another country is still `409 merqa_pickup_point_required`.
- A cart that chose a point before its country stopped being offered (a rate keyed by state added) reaches placement on a rate Woo no longer offers: it is refused with `409 merqa_shipping_changed` before any hold, and the checkout shows the options again.

**The swap and a later *Recalculate*.** The paid order's shipping `state` is the point's derived state when known, else the recipient's (the point's address form below). A wp-admin *Recalculate* taxes the paid order by its shipping address:
- With the point's state known, that is the lookup the rule compared.
- With it unknown, the country has no state-keyed rate, so the recipient's state cannot change the rates.

Either way the recalculated tax is the tax the order was paid with, for an order whose point passed when it was paid. A payment that completes after the store's tax rule changed (a webhook, a redirect return, a bank transfer confirmed, the merchant marking it paid) still settles and ships to the point, since the money is taken. If the point would not pass now, the swap adds one order note: the tax was charged for the customer's address, and recalculating it may change it.

**What this covers:** postcode- and city-keyed areas (Büsingen, Livigno, Heligoland, Ceuta and Melilla where keyed by postcode) both ways, and state-keyed areas in Spain (Canary Islands, Ceuta, Melilla), the United States and Canada both ways.

**What it does not cover:**
- A state-keyed country without a postcode rule gets no pickup points, rather than precise ones.
- A ZIP code crossing a state line (42223 Fort Campbell, 97635 New Pine Creek) is placed in its prefix's state.
- With taxes based on the billing or store address the point does not matter.
- Today's provider serves EU27, GB, CH and NO, so the US and Canadian rules are ready for a provider with points there.
- PayPal is given no region for a point (`admin_area_1` empty), also where the point's state is known. Whether and how to send it must be settled before any provider with US or Canadian points: PayPal requires a state for US addresses.

### The record

**Order meta `_merqa_pickup_point`** (hidden):
```json
{"provider":"sendcloud","id":"1000001","carrier":"dhl","carrier_name":"DHL","name":"Packstation 105","type":"locker",
 "street":"Invalidenstraße","house_number":"1","postcode":"10115","city":"Berlin","country":"DE",
 "post_number":"12345678","option_id":42,"verified_at":1764417600,"swapped_at":1764418100,
 "recipient":{"first_name":"Lena","last_name":"Vogel","company":"","address_1":"Torstraße 5","address_2":"","city":"Berlin","state":"","postcode":"10119","country":"DE","phone":"+4930123456"}}
```
- `recipient` is the delivery contact and address the shopper typed (the order's shipping address at placement; the billing phone when none was typed). It is the label's consumer address and the fallback address.
- `swapped_at` and `before` are absent until the order is paid; `before` is consumed by the first save that posts it back. Neither is in the public read.

**The pickup option's shipping line** gets the visible meta `Pickup point` (name, street and number, postcode and city) and `Carrier` (carrier name), plus the same hidden `_merqa_pickup_point`.

**Woo REST order reads relayed for the platform** (signed admin) add `merqa_pickup_point`; other REST reads do not.

## Public order read and the label

`GET /api/public/v1/orders/{order_id}` (`orders.read`) adds `pickup_point`. It is `null` for an order without one: no record, an unpaid order without its pickup line, or a paid order whose shipping address the merchant changed away from the point (above). Otherwise it is the object of `_merqa_pickup_point` without `option_id`, `verified_at`, `swapped_at` and `before`, paid or not, plus `pending_address`: the address a save after payment sent that was not applied (`{first_name, last_name, company, address_1, address_2, city, state, postcode, country, phone}`), else `null`. The order's `shipping` is the point's address form in both cases:
```json
{"pickup_point":{"provider":"sendcloud","id":"1000001","carrier":"dhl","carrier_name":"DHL","name":"Packstation 105","type":"locker",
  "street":"Invalidenstraße","house_number":"1","postcode":"10115","city":"Berlin","country":"DE","post_number":"12345678",
  "recipient":{"first_name":"Lena","last_name":"Vogel","company":"","address_1":"Torstraße 5","address_2":"","city":"Berlin","state":"","postcode":"10119","country":"DE","phone":"+4930123456"}}}
```

**Who the carrier notifies (the person collecting, not the payer).** A label to a point is addressed as follows:

| Label field | Value |
|---|---|
| name | `recipient.first_name` + `recipient.last_name` |
| phone | `recipient.phone`, else the order's `billing_phone` |
| email | the order's `billing_email` (the only email a Woo order has) |
| address | `recipient`'s address lines, the consumer address the aggregator asks for (Sendcloud v3 `to_address`) |
| post number | `post_number` (Sendcloud `to_address.po_box`) |
| point | `id` (Sendcloud `to_service_point.id`) |

- The app checks the point is still available before quoting and buying. A closed point stops before any charge, and the app offers a quote to the recipient's own address instead (quote body `destination: "recipient"`).
- Sendcloud's label URL needs the merchant's key pair, so the app serves the label PDF itself at `GET /api/orders/{id}/labels/{request_id}/document` (session-authenticated, like its other pages).
- A provider without points refuses a pickup order (`422 provider_without_points`) instead of shipping it to the point's address as if it were a home address.
- The app judges a pickup order by `pickup_point`, paid or not: eligibility needs the point's street, city and country, never the WooCommerce shipping address, and the label goes to the point unless the merchant chooses `destination: "recipient"` (the closed-point way out above).
- A purchase reads the order again: when its destination changed since the quote (a point now, none now, another point), it answers `409 order_changed` before any provider call.
- While `pending_address` is set, a quote must say where the label goes: without `destination` it answers `409 destination_required` ("An address saved in WooCommerce after payment was not applied. Choose where this label goes."); `destination: "pickup_point"` quotes to the point, `"pending_address"` to that address (a purchase of such a quote answers `409 order_changed` once the address is no longer waiting). The order page shows *Address changed after payment*, the address, *Choose where this label goes.*, with *Ship to saved address* and *Ship to pickup point*.
- An order shipped from several locations (only to a parcel shop or post office; lockers take one parcel) has one parcel per location, each quoted and bought on its own label to the same point. The app's order page says *N parcels to this pickup point, one label each*.

**The shopper's own pages.** The Bridge received order (`POST /storefront/orders/received`, also the order pay page and the account's order) carries `pickup_point: {carrier_name, name, type, street, house_number, postcode, city, country}` for the same orders as the public read, else `null`; no post number, provider ID or typed recipient. Its `shipping_address` is the point's address form for those orders, paid or not. The order confirmation and the account's order page show it as *Pickup point* with *Collected by* (the shipping name), never as the shopper's address (order-received-page.md, customer-account-pages.md).

## The platform checkout's picker

The platform checkout (`packages/web/checkout`; plan `docs/plan/2026-11-29-pickup-point-picker.md`) sends `X-Merqa-Checkout-Capabilities: pickup_points` on every call it makes, cart and coupon routes included. The cart recovery page sends it too (`GET cart`, `POST cart/recover`), because the cart it restores opens in this checkout. The theme payment element and the receipt draw no picker and send nothing.
- A pickup rate's line says what it is and its carriers. Selected, a panel opens under it: the points for the postcode and town the shopper typed (searched only once the shopper chose the option or pressed *Search*; only postcode and town are sent), nearest first with carrier, type, street and town, distance, today's hours and the week on demand (the locale's clock, first weekday and words), and a search by postcode and town that never changes the address. A list, no map.
- An order of several parcels says so on the option's line and next to the chosen point in the order summary (*2 parcels*). No locker is listed for it.
- A point in another tax area than the typed address (`pickup_point_tax_area`, at the choice or at the order) reopens the panel with *This point is in another tax area than your address. Choose a point near your address, or change your address.*
- A point is marked in the list and confirmed with *Ship to this point*; the post number is asked there when the point's `post_number` is `required` or `optional` (DHL: 6–10 digits, checked before sending).
- The chosen point shows under the option (name, carrier, type, street, post number, *Collected by*) with *Change*, and in the order summary under Shipping.
- The order button with a pickup option and no point says so in the panel and moves the focus there. A point verified over 10 minutes ago, or before this page loaded, is selected again right before the order; only a definite refusal stops it (`503` and `429` go on).
- `429 pickup_search_limited` is asked once more before it is shown, after the `details.retry_after` the store names (3 seconds when it names none). A wait over 30 seconds is shown at once, not sat through. A point or pickup option the store dropped by itself (a coupon, a heavier cart, the option switched off, a reload after `409 cart_changed`) is said at the option and the points near it are listed again; every other delivery option stays selectable and payable.

## Admin

`GET /api/v1/shipping` adds `pickup` and per-option fields:
```json
{"pickup":{"state":"ready","reason":null,"limits_narrowed":false,"state_tax_countries":[],"provider_name":"Sendcloud","carriers":[{"code":"dhl","name":"DHL","countries":["AT","DE"]}]},
 "options":[{"id":42,"market_id":"de","delivery":"pickup_point","carriers":["dhl","dpd"],"pickup_status":"offered","…":"…"}]}
```
- `state` values:
  - `not_installed`: no installed app declares `checkout.pickup_points`;
  - `scopes_pending`: the installation has not been granted `pickup_points.write`;
  - `report_pending`: the installation holds `pickup_points.write` and its first report is on its way. The app reports within about 20 minutes of the approval, and about 2 minutes after a connect; the merchant waits and connects nothing. It replaces the earlier `not_connected`, which is no longer answered. It lasts at most an hour from the later of the installation's grant and its last change (a scope approval);
  - `report_failed`: no report came within that hour. The merchant opens the Shipping app and checks the provider connection; the app's settings say what failed. `reason` is `null`;
  - `no_carriers`: the app reported none. `reason` says which, with the merchant's action:
    - `provider_disconnected`: connect the provider in the Shipping app;
    - `provider_without_points`: select a provider with pickup points;
    - `labels_off`: switch labels on in the Shipping app;
    - `no_point_carriers`: enable service-point carriers in the provider's account;
    - `null`: a report without a reason;
  - `bridge_update_required`: the store's Bridge did not report `features: ["pickup_points"]`;
  - `ready`.
- `reason` is `null` in every state but `no_carriers`.
- `state_tax_countries` (always present, sorted, `[]` when none) is the Bridge facts' `pickup_state_tax`: the countries where no pickup point is offered because the store's tax there depends on the state and a point's state cannot be told ("Tax"). The pickup option editor shows under the carriers, for those of the option's countries one of its chosen carriers reaches (elsewhere the carrier is the reason): *Not offered in {countries}: your tax rates there depend on the region.* A Bridge before this sends none: `[]`. `state_tax_anywhere` (always present) is `true` when the cause is a tax rate with a state and no country (the facts' `pickup_state_tax_anywhere`). The sentence is then *Not offered in {countries}: one of your tax rates has a region but no country.*, so the merchant can find the rate.
- `limits_narrowed` is `true` when a weight limit of the stored report is `narrowed`, else `false`. The pickup option editor then shows under the carriers: *Weight limits may be lower than the carrier's.* It says nothing about orders shipped from several locations: such an order is one shipping line with a parcel per location and is offered when every parcel fits.
- The OSS edition is always `not_installed`.
- `pickup_status` on a pickup option is `offered` when the state is `ready` and at least one of its carriers is reported. It is `carrier_unavailable` when none is. It is `state_tax` when every one of its countries that its chosen carriers reach is in `state_tax_countries`: no point is offered anywhere. The options list shows it as *Not offered* with *Not offered in {countries}: your tax rates there depend on the region.* Otherwise it is the store's `state`. Address options have `delivery: "address"`, `carriers: []` and no `pickup_status`.
- `save-option` takes optional `delivery` and `carriers`:
  - Omitted on an update, they keep the stored values; omitted on a create, they mean `address`.
  - A pickup option needs `carriers` (1–10, each in the current report): `422 invalid_shipping`.
  - Saving one needs `state: ready`, else `422 pickup_unavailable` with the state.
  - Changing an option between kinds is allowed.
  - Options of a store whose report lost a carrier stay saved and show `carrier_unavailable`.

## Runtime copy

- A pickup option carries `delivery: "pickup_point"` and `carriers`. An address option carries neither key, so its shape is unchanged.
- `shipping.pickup` is `{provider, provider_name, carriers:[{code, name, countries:{CC:{max_weight_grams}}}]}`. It is present only with a live report.
- The API sends either only to a Bridge whose `/admin/shipping/facts` answered `features` containing `pickup_points`. It refuses to save a pickup option for another Bridge.
- Bridge offers a pickup option only when:
  - the Store API call carries `X-Merqa-Pickup-Points: 1` (a client that opted in), or the reservation recheck prices the order's package (it must see the rate the order was placed on);
  - `shipping.pickup` lists one of its carriers for the destination country;
  - the heaviest parcel's shippable weight, converted to grams, is at most that carrier's `max_weight_grams` (a parcel is a shipment of the platform's plan, one per shipping location; without a plan, the package);
  - a point in the destination country can be shown to share the typed address's tax: not in a state-keyed country without a postcode rule ("Tax");
  - WooCommerce did not split the cart into several packages;
  - it prices.
- The rate is a normal `merqa_shipping:<id>` rate with hidden meta `_merqa_pickup` `{carriers, grams, parcels}`: the carriers that take the heaviest parcel, its weight, and how many parcels the package ships as (one per shipment of the plan, at least 1). The rate cache key holds the package plan (its parcels) and the package count. The `merqa-shipping` cart extension adds `pickup: {carriers:[{code,name}], grams, parcels, point}` for it. `point` is `null` for a session point the rate cannot take (another option, country or carrier, or a locker when `parcels` is above 1). A Bridge before `parcels` sends none; readers take it as 1.

## Personal data

A search sends country, postcode, city, carriers, parcel weight and page language from the central Storefront to the store's app and from there to the aggregator. Nothing else is sent: no name, street, email, IP address, user agent or cart token. It happens only when the shopper opens the picker of a pickup option. It is a transmission the shopper requested, not tracking, and needs no consent category (`storefront-consent.md` inventory). Nothing is stored on the device for it.

The selected point and the shopper's typed delivery contact live on the Woo order like any address. The aggregator is the merchant's processor (Sendcloud General Terms 7.2 and its data processing terms). The platform keeps no copy of points beyond the 15-minute in-memory search cache.

## Release prerequisites

| Deployment | Needs |
|---|---|
| API | `APP_CHECKOUT_VERIFY_KEYS`: the public half of every live `STOREFRONT_APP_CALL_KEY`, base64url raw Ed25519, comma-separated. Migration 154. |
| Central Storefront | `STOREFRONT_APP_CALL_KEY`: base64url Ed25519 seed (32 bytes). Without it the pickup routes answer `503 pickup_unavailable` and log it at start. |
| Regional Storefront | Nothing new. It must not be given `STOREFRONT_APP_CALL_KEY`, and refuses to start with it. |
| Edge Worker | The release that routes the two pickup paths to the central origin. |
| Bridge | The release that reports `features: ["pickup_points"]`, accepts the new runtime keys and guards placement. It must be deployed before the API sends them; the API checks per store. |
| Shipping app | The release declaring `checkout_extensions` and `pickup_points.write`. Owners approve the new scope once; the app reports within about 20 minutes. |
