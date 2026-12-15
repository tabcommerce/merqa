# Shipping

> **Launch scope (2026-12-13).** Only address delivery is offered. Carrier pickup points and lockers are dormant. This takes precedence over pickup flows described below. Admin excludes stored pickup options from editing, reordering and market copies. Checkout never offers them, even with a stored Sendcloud connection and a client advertising `pickup_points`. Search and selection for an otherwise valid cart return 404 `pickup_rate_unavailable`. Existing orders retain their collection details.

Shipping options, their rates, how a checkout is priced, and pickup in store. Shipping options are owned by the engine's PostgreSQL and priced by Go inside the quote; there is no second copy of them and no other pricing engine. Baseline rules: [README.md](README.md) "Standalone baseline". Routing and holds: [inventory-operations.md](inventory-operations.md). Carrier pickup points: [pickup-points.md](pickup-points.md). Carrier labels: the Shippo capability.

## Shipping source

The destination markets of an address are defined in [market-inheritance.md](market-inheritance.md). A market's shipping source is the first active market, walking up from it, whose shipping policy is `custom`; Store default (always `custom`) when none is. An address's shipping sources are the distinct sources of its destination markets: one, unless the address falls in overlapping markets. An address in no active market has no shipping source: it is quoted nothing and is not a checkout destination.

A market's shipping policy is a field of its row in the markets document.

## Option

One row of `shipping_options`: `{id, market_id, position, enabled, title, free_over, rates, delivery, carriers}`.

- `id`: assigned by the engine, unique in the store, never reused.
- `market_id`: the market that owns it. Deleting a market deletes its options.
- `position`: the order within the market, which is the order customers see.
- `enabled`: whether it is offered ("Set as inactive" keeps it, unquoted).
- `title`: 1–100 characters, the name customers see.
- `free_over`: an optional non-negative decimal within the store's price decimals ("Offer free shipping over a minimum order amount").
- `rates`: 1–20.
- `delivery`: `address` (default) or `pickup_point`: the parcel goes to a carrier parcel shop or locker the shopper picks at checkout.
- `carriers`: for a `pickup_point` option, 1–10 carrier codes from the store's pickup capability report; empty for `address`.

Each rate is `{id, type: flat | amount | weight, cost, bands, transit_time, delivery_details, collections, locations}`; any other key is refused.

- `id`: a stable string of 1–40 URL-safe characters, unique in its option.
- `cost`: the price of a `flat` rate (0 is free); blank otherwise.
- `bands`: for `amount` and `weight`, 1–20 ordered, non-overlapping `{minimum, maximum, cost}`. The minimum is inclusive, the maximum exclusive, and a blank maximum means unbounded (last band only). A gap means no quote. Empty for `flat`.
- `transit_time`: `null` or `{minimum, maximum}` whole business days, 1 ≤ minimum ≤ maximum ≤ 99.
- `delivery_details`: up to 100 characters shown to customers at checkout; only a `flat` rate may have them.
- `collections` ("Applies to"): up to 50 collection ids; empty means all products. Existence is not checked at save: a deleted collection matches no product.
- `locations` ("Ships from"): up to 50 inventory location ids; empty means all locations. A newly named location must be an active location of the store.

An option prices one way: every rate has the same `type`, and each type may have several rates. The first rate is the option's price. Each further rate is a price for specific products or locations and must name `collections` or `locations`. There are no state or postal-code conditions: a state's own shipping is a sub-region market.

A store holds at most 200 options. Money is in store currency and weight is in the store unit. The market converts money exactly once; weight never converts. There is no option-level delivery time and no carrier-calculated or app-calculated rate: a pickup option is priced by its own rates like any option.

## Rates at checkout

For each shipping source of the destination, in source order, every `enabled` option of that market in `position` order is priced. A `pickup_point` option is a candidate only when the store's pickup capability lists one of its carriers for the destination country with a weight limit at or above the package's shippable weight; an order on it needs a signed pickup point ([pickup-points.md](pickup-points.md)).

**Pricing.** The routing plan ([inventory-operations.md](inventory-operations.md) "Order routing") yields shipments `{location_id, lines}`. For option O:

1. A rate *covers* a line in shipment s when `collections` is empty or the product belongs to one of them, and `locations` is empty or s's location is listed. Unassigned (location 0) matches only rates without locations.
2. O is unavailable if any line has no covering rate.
3. A specific price comes before the general one. A line's candidates are its covering rates with the most conditions: a rate naming `collections` before one for all products, then a rate naming `locations` before one for all locations. So "Stickers $2" beside "All products $5" charges $2 for a cart of stickers, and $5 once the cart also holds something else. Every rate that is a candidate of at least one line of s is priced:
   - `flat`: its cost;
   - `amount`: the band matching the whole order's merchandise value (discounted, on the same tax basis as price conditions);
   - `weight`: the band matching the total weight of s's shippable lines.

   A rate whose band has a gap is not a candidate. Shipment s's winner is the highest-priced candidate; if s has none, O is unavailable.
4. O's price is the sum of the `weight` winners of all shipments plus the highest `flat` / `amount` winner across shipments (charged once).
5. If `free_over` is set and the whole order's merchandise value reaches it, the price is zero.

**Frozen amounts.** A checkout freezes one selected rate, not one order line per routed shipment. The quote stores the selected service's cost and its taxes by tax rate, and the order's shipping total and shipping tax, each as computed. If the resolved charge after currency conversion cannot be represented at the quote's precision, or an amount overflows, the quote fails; it is never silently rounded or wrapped.

**Tax.** Shipping prices exclude tax, including when merchandise prices include it. Shipping is taxed by the store's shipping tax rates for the destination; compound rates use unrounded prior taxes. A positive charge keeps a matched zero tax entry. A genuinely free rate, a threshold waiver, a promotion waiver or an eligible store pickup has zero cost and no selected-rate taxes; it is still a selected service.

**Presentation.** The quote also yields, per shipment, its lines `{key, quantity}`, its winning rate's `transit_time`, and either its price or `included`: a shipment whose `flat` / `amount` winner is not the one charged is **Included** (the highest matching rate already covers it); a `weight` winner is priced per shipment; when `free_over` applies every shipment is 0. The option's `transit_time` is the slowest shipment's (largest maximum, then minimum), and only when every shipment's winning rate has one. The Storefront API cart carries, for every rate, `{rate_id, transit_time, shipments: [{items: [{key, quantity}], price, included, transit_time}]}` with `price` in minor units of the request currency. The checkout formats transit times in the page language and, for the selected rate of a split order, lists one line per shipment: item count, transit time, price or "Included". The breakdown is kept on the order's shipping line.

A reservation whose plan prices the chosen rate differently from the quote is refused before the order is placed; the shopper reselects shipping and retries ([inventory-operations.md](inventory-operations.md) "Holds").

## Admin API

`GET /api/v1/shipping` and `POST /api/v1/shipping/{action}`, gated by `settings.manage`.

The snapshot holds:

- `version` (the store's shipping revision, as a string);
- `currency`, `decimals`, `weight_unit`, `countries` (with states; Admin address forms and tax rates read them);
- `base_country` (the store address country) and `shipping_countries` (the countries the store ships to), from which Admin derives suggested transit times;
- `markets[{id, name, primary, active, countries (country and state codes), parent_id, storefront_id, shipping: custom | inherit, source_id}]`;
- `options[{id, market_id, enabled, title, free_over, rates, delivery, carriers}]`, ordered by market then position, with `pickup_status` on pickup options;
- `locations[{id, name, address fields, active, fulfills_online, pickup_enabled, pickup_time, pickup_instructions}]`;
- `pickup`: the store's live pickup capability.

Every action carries `expected_version` and `idempotency_key` (16–100 URL-safe characters) and answers the new snapshot. A stale `expected_version` is refused with 409 `shipping_conflict` and changes nothing. Repeating the store's last applied request (same key and same body) answers the current snapshot without applying it again; the same key with another body is 409 `idempotency_conflict`. Rule refusals are 422 `invalid_shipping`; an unknown market or option is 404.

Actions:

- `save-option {market_id, id?, enabled, title, free_over, rates, delivery?, carriers?}` creates (at the end of the market's list) or updates an option of a market whose shipping is `custom`;
- `delete-option {market_id, id}`;
- `reorder-options {market_id, ids}` takes a complete permutation of the market's option ids;
- `set-policy {market_id, mode: custom | inherit}` customizes or follows (not allowed on Store default).

Saving markets without a market deletes that market's options. A change to shipping options takes effect for the next quote as soon as it commits; there is nothing to deliver and no pending state.

**Admin.** Settings › Shipping and delivery lists the shipping options and edits them in place: a store with one market sees "Shipping options" with no market named; with several, one section per market with its own shipping (the market's name, the regions it ships to, its options, "Also used by" the markets that follow it, and Add market below). The same section is on the market page (Markets › market › Shipping).

## Pickup in store

**Dormant, no UI.** The store currently offers no pickup in store: Admin has no Pickup in store section and the Starter theme has no pickup block. The model below is kept so pickup can return.

- A location's pickup settings are `pickup_enabled`, `pickup_time` (`one_hour`, `two_hours`, `four_hours`, `twenty_four_hours`, `two_to_four_days`, `five_or_more_days`, shown as "Usually ready in 1 hour" … "Usually ready in 5+ days"; default `twenty_four_hours`) and `pickup_instructions` (up to 500 characters). They are stored on the location and written only by the shipping action `save-pickup`.
- Pickup can be turned on only at an active location that fulfills online orders. Deactivating a location turns its pickup off.
- **Checkout.** One store-wide pickup method in every market: for each pickup location whose country is the destination country and for which the routing plan, with that location forced, fills every line from its own stock (backorders and Unassigned stock do not count), the quote offers a pickup rate at zero cost and untaxed, labelled with the location name and described by its address.
- Choosing pickup makes that location the order's routing. A reservation whose pickup location can no longer fill the order, or no longer offers pickup, is refused before the order is placed.
- **Product pages.** Variant `pickup_locations` lists every pickup location in rank order as `{id, name, address, pick_up_time, ready}`; `ready` is true when the location currently holds the variant (an untracked variant is ready when in stock). The Liquid variant drop names them `available` and `pick_up_time`.

**Inert scopes.** Custom-data market documents and discount market scopes must name storefront markets. Existing ones naming shipping-only markets are listed in market reads as `inert_scopes` so Admin can show them.

## Implementation status

Wave 1 code prices platform checkout inside the merchant's WooCommerce:

- PostgreSQL is already the authority for options, but the Bridge holds a read-only **runtime copy** that the API compiles and pushes (`store_runtime` revision, `delivered_revision`, a `pending` flag in the snapshot, retries and "copy found behind" recovery). A `woocommerce_package_rates` filter replaces Woo's rates with the platform's; Woo's own zones still answer outside platform checkout.
- Countries, states and locations are read from the Bridge at request time (`/admin/shipping/facts`); shipping tax uses Woo's tax rates and rounding; amounts are handed to `WC_Checkout` in Woo's units.
- A shadow path lets Go quote two certified third-party rate plugins through a signed read-only `/quote/shipping`, bound to a plugin certification registry.

Wave 2 prices shipping in Go from the native options, locations and tax rates, and deletes the runtime copy, its delivery state, the facts call and the certified-plugin exception. The option and rate model, the five pricing rules above and the Admin API actions do not change; the snapshot loses `pending`.
