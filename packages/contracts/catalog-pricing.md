# Catalog pricing

PostgreSQL stores catalog identity, currency, precision, assignment and product membership. A product supplies a default sale item or a set of sale items for its variants. A variable parent cannot receive a price. Item exclusions, price overrides and quantity breaks refer to the sale item. Shared stock never merges price identities.

## Choosing an offer

The catalog reader resolves the market and the applicable company or market catalog before computing an offer. Inherited prices use the source and destination rates and destination rounding. An item is hidden when every applicable catalog excludes it. An included item without a fixed price uses automatic conversion. The Woo REST v3 ERP adapter edits base product prices through the product service. It cannot set catalog prices.

A buyer sees the union of the [location catalogs](customer-workspace.md#location-catalog-assignments)
and explicit market catalogs. A location offer takes precedence over a market
offer for the same variant. Among location offers the lowest base price wins
before quantity breaks and customization charges. Equal prices use the oldest
catalog, including its comparison price and quantity breaks. For catalogs that
predate creation timestamps, the display order at upgrade establishes this
precedence. Reordering the list or the assignments never changes a tie.

A location without assignments uses the normal market policy. All assigned
catalogs must match the primary market currency and precision when assigned.
A different shopping market must support the whole assignment. A missing or
incompatible catalog invalidates the company quote. Storefront prices and
order calculations use the same selection, and orders record the assignment
set at purchase time.

The [price list contract](catalog-price-lists.md) defines the direct and batch commands, settings version, per-item versions, preview binding and retry behavior. The catalog stores fixed and compare-at amounts and each tier in integer minor units. The API accepts decimal strings in the catalog currency. A catalog keeps its currency and precision throughout its lifetime.

## Quantity breaks

A catalog price may have up to 20 tiers. Thresholds are strictly increasing whole quantities from 2 through 999. Unit prices must be nonnegative and nonincreasing. The highest qualifying threshold applies, capped at the regular selling offer. A tier can exist without a fixed override.

The cart combines paid quantities for the same sale item across customization lines. Gifts neither qualify for nor receive paid tiers. Changes to the quantity or catalog require recalculation. The storefront, previews and checkout use the same pricing rules. Public prices use market minor units, with the same display tax basis on the unit amount, comparison and breaks. The cart confirms the current offer before checkout. Editing a price leaves recorded orders unchanged.

## Price comparisons

A catalog comparison is converted on the same basis as the selling price. A comparison at or below the selling price is omitted. A merchant-entered comparison alone cannot prove a historical minimum. Where prior-price evidence is required, a client must verify coverage before making a savings claim. Conditional quantity and coupon benefits remain separate from the public single-unit price.

Unit prices use the shopper-visible offer, in market minor units. Optional `unit_price` has `amount`, `reference` (a measurement label such as “kg” or “100 g”) and `varies` for a variable summary. Selectable variants carry their own amount. Compare offers sharing a reference and show “from” for different amounts. For incompatible references use the unit price associated with the minimum selling offer. A missing measurement or disabled market setting omits the disclosure. Cart lines use the selected item before separately allocated coupon discounts.

Optional `tax_shipping_notice` exposes the displayed amount’s tax basis (`included`, `excluded` or `final` when the store does not charge tax on the offer) and shipping (`calculated` for shippable goods, `none` otherwise). The translated shipping charge notice links to `shipping_url` when the merchant’s selected shipping information page is public. Otherwise show the notice as text. For a basket line the amount shown before the separate tax line is tax-exclusive. Rates, thresholds and available methods come from checkout.

Optional `delivery_time` is a plain-text merchant promise, e.g. `{"text":"2–4 Werktage","varies":false}`. A variable summary returns `{"varies":true}` when its offers differ. Themes translate the label and variant-selection prompt. A public page uses the sole country served by its storefront or the destination-independent promise. A cart reads the customer’s shipping country. At a multi-country storefront, country-only promises may be listed with their country codes until the address is known. Missing merchant data yields no invented period.

Each quantity tier also carries its own optional `unit_price`, based on the displayed tier price in the selected market. For three half-litre packs at £7.50 per pack, the rate beside that tier is £15/l.

For variations expressed per different multiples of the same physical unit (such as 100 g and 1 kg), the variable summary recalculates all offers from net contents using a common SI reference. The selected variation keeps its merchant denominator.
