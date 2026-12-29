# Base sync manifest

`bytes` files must match exactly. `regions` pin exact bytes inside an otherwise customizable controller (inclusive start/end delimiters). `contracts` list required source tokens by file. All Base `locales/*.json` follow a key contract, including schema catalogs: text and additional keys are local. All remaining files are free, including editorial sections/blocks, settings presets, CSS and fonts. Reassess this boundary with each Base feature. Never use this static check as evidence of rendered parity.

```json
{
  "version": "2.22.2",
  "fingerprint": "9ea3629e4667a4d916607ddb6c180a4d7224589f15d6b856b824eb4d72d6ebea",
  "bytes": ["assets/consent.js", "snippets/consent.liquid", "assets/price-information.js", "templates/withdrawal.liquid", "assets/shopping-model.js", "assets/video.js", "assets/cart-company.js"],
  "regions": {"assets/cart.js": {
    "market": ["const query = new URLSearchParams();", " : '';"],
    "request": ["const request = async (path, method, body)", "return result.data;\n  };"],
    "quantity": ["write: (key, quantity) => cart.write(", "undefined),"],
    "add": ["const added=await cart.write(", ");"],
    "coupon": ["const done=await cart.write('cart/coupons'", ");"],
    "removeCoupon": ["cart.write(`cart/coupons/", "'DELETE')"],
    "note": ["writeNote('cart/note'", "})"]
  }},
  "contracts": {
    "assets/forms.js": ["/api/storefront/v1/forms/contact", "body.form_id", "body.revision", "item.key", "idempotency_key"],
    "sections/contact-form.liquid": ["data-label-refresh", "forms.app_reload"],
    "snippets/native-form.liquid": ["data-refresh", "forms.app_reload"],
    "assets/cart.js": ["item.is_gift", "gift_shortfall", "item.gift_title", "item.gift_value", "item.tax_shipping_notice", "item.unit_price", "item.lowest_prior_price", "item.delivery_time", "data.tax_included", "data.discount_display", "data.discounts", "data-add-to-cart", "data-line-property", "MerqaCustomization"],
    "assets/ui.js": ["config.assets.consent", "merqa:consent-open", "data-consent-open"],
    "assets/product.js": ["data-purchase-options", "purchase-plans", "purchase_plan"],
    "snippets/purchase-options.liquid": ["data-purchase-options", "data-plan", "routes.checkout_url"],
    "assets/theme.js": ["MerqaPriceLines"],
    "assets/quantity-prices.js": ["tier.unit_price"],
    "assets/search.js": ["product.tax_shipping_notice", "product.unit_price", "product.lowest_prior_price", "product.delivery_time"],
    "layout/theme.liquid": ["render 'consent'", "'consent.js'", "'price-information.js'", "'video.js'", "'shopping-model.js'", "'cart.js'"],
    "sections/footer.liquid": ["routes.withdrawal_url", "withdrawal.entry", "data-consent-open", "consent.settings"],
    "sections/header.liquid": ["data-prior-price", "products.lowest_prior_price"],
    "sections/main-search.liquid": ["data-prior-price", "products.lowest_prior_price"],
    "sections/main-cart.liquid": ["data-label-gift", "data-cart"],
    "sections/cart-drawer.liquid": ["data-label-gift", "data-cart-drawer"],
    "snippets/shopping-overlays.liquid": ["data-shopping-labels", "products.lowest_prior_price"],
    "snippets/price.liquid": ["product.tax_shipping_notice", "product.unit_price", "product.lowest_prior_price", "product.delivery_time", "variant.tax_shipping_notice", "variant.unit_price", "variant.lowest_prior_price", "variant.delivery_time", "data-unit-price", "data-prior-price", "data-tax-shipping-notice", "data-delivery-time", "products.delivery_time", "products.lowest_prior_price"],
    "snippets/quantity-prices.liquid": ["data-quantity-prices", "tier.unit_price"],
    "snippets/cart-summary.liquid": ["data-cart-grand", "data-cart-discounts", "data-cart-tax-included", "data-cart-checkout", "data-consent-keep", "cart.tax_included_amount"],
    "snippets/catalog-filters.liquid": ["filter.param_name", "filter.min_name", "filter.max_name", "'boolean'", "control_id"],
    "snippets/catalog-chips.liquid": ["'boolean'"],
    "blocks/_product-specifications.liquid": ["item.specifications"],
    "snippets/buy-buttons.liquid": ["data-add-to-cart", "data-quantity", "data-variant-id", "data-customization-anchor", "products.add_to_cart", "render 'purchase-options'", "data-plan-checkout"]
  }
}
```
