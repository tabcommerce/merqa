# Storefront

The storefront renders theme pages and sections, serves the [shopper API](../../packages/contracts/openapi/storefront-api.openapi.yaml)
and handles cart, checkout, receipts and customer accounts. Run `pnpm dev` from
the repository root. Configure [origins](../server/README.md#origins) separately
for the storefront, Admin, preview and review media.

## Rendering

Resolve the host, market, currency, language, catalog and published theme against
store data. Collect finite dependencies from the template, layout and settings.
Fetch a bounded [custom data graph](../../packages/contracts/custom-data-storefront.md)
and project selected fields before rendering. Section previews share the page path.
Public `POST /api/storefront/v1/metaobjects/query` supports type, handle or name prefix,
ID/handle/name ordering, cursors, projection and optional counts.

Use [storefront SEO](../../packages/contracts/storefront-seo.md) for canonical URLs
and crawler files. The first-party analytics script runs on live theme and checkout
pages. Session intake checks same-origin requests, strict JSON and a 1,024-byte limit.

## Cart and checkout

- Keep cart tokens in HttpOnly cookies. Require same-origin JSON writes and
  prevent caching of personal responses. Never log bodies, tokens or order keys.
- Only published, sellable items qualify. Private variants return `product_unavailable`.
  Require the displayed `expected_total`. A changed quote returns `total_changed`.
- Lock the cart, reprice, conditionally deduct stock, write the order and lines,
  then empty the cart in one transaction. Reread state after an uncertain write.
- `/cart/<id>:<quantity>,…` links start a fresh cart. Previews never use the live cart.
  Theme settings include `cart_type=drawer|page` and `quick_view=true|false`.
- Signed-in wishlists live in `customer_account_bindings`. Guest favorites remain
  in the browser. `/account/wishlist` loads product details in batches.

## Product reviews

`modules/reviews` owns purchase identity and submission eligibility: a signed-in customer (or the holder of a review link) may review a product of their own completed order, once per product and purchase; a rewrite returns the review to moderation. All review API operations use same-origin POST JSON and no-store. Review media and review mail are not served by the Storefront.

`/reviews/` is the shared composer for product links, `/account/orders/<number>` line-item links (`/reviews/?order=<number>&product=<id>`: the account center shows *Write a review* or *Edit review* where `GET account/orders/{id}` answers a line's `review` as `write` or `edit`; customer-account-pages.md "Product review entry") and guest invitation links. Grants remain in URL fragments and page memory, never query strings or local storage. The composer supports bounded photo/video uploads, private previews, retries and version conflicts. `/__merqa/reviews.{js,css}` serves its assets. Starter 1.8.0 adds the product list and order-entry links; existing merchant themes require a normal theme update or equivalent integration.

Theme Liquid drops expose `product.reviews` (always present with normalized `"1"`–`"5"` `rating_counts`, `write_url` and safe defaults, plus first-page approved reviews on product pages) and `routes.reviews_url` without metafield mapping. On preview hosts (`<token>.<PreviewDomain>`), `POST /api/storefront/v1/reviews` and the `/reviews/` brand shell resolve the previewed store read-only, while `/context`, `/submit`, `/upload`, `/media` and `/request-link` refuse preview hosts with `403 preview_read_only`.

## Storefront URL modes and public queries

Storefront password (storefront-password.md): `PasswordGate` stands in front of every route; with the password on, visitors without a valid `__Host-merqa_storefront_access` cookie get the platform's password page (`modules/pages/password.go`, branded from Brand; themes do not render it), private and noindex, and `/api/*` answers `401 password_required`. A platform host is indexable while it is the primary domain.

`internal/modules/customdata` resolves the storefront host, market and locale and answers public metaobject queries from the store's own `commerce.public_metaobject*` projections.

## Built-in forms

`GET /api/storefront/v1/forms/{id}` answers a form's public definition (no-store) and `POST …/submissions` takes an answer (`packages/contracts/storefront-forms.md`). Reads also resolve preview hosts through `forms.Deps.ReadHost`; writes resolve live hosts only. `/__merqa/form.js` (`routes/forms/form.js`) fills the theme's own templates. Editor preview pages load it even when no form is on the page, because a section added in the editor is patched in and scripts in patched markup never run; other pages get it from the theme's form snippet.

## Same-origin storefront verification

The first-party challenge is always on: account forms carry a proof of work that Storefront verifies against the PostgreSQL replay ledger before it acts. There is no `STOREFRONT_POW` switch, Turnstile widget or regional delegation.

## Testing and profiling

Run `go test ./services/storefront/...` with the [disposable database](../db-migrator/README.md).
The native HTTP suite covers browsing, login, cart, order placement, receipts and
order history. Run `node --test packages/go/starter/shopping.test.mjs packages/go/starter/product.test.mjs`
for theme behavior.

`DEBUG_ADDR=127.0.0.1:6061` enables loopback-only `/debug/pprof/`. Profiles may
contain memory contents. Renderer processes need separate profiling.
