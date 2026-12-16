# Sample store v1

The image ships the repository directory `sample-store/`. Run `merqa-server store init --sample` during initial provisioning only. The importer reads UTF-8 `store.json` and local images, creates ordinary editable records and never reconciles them on startup or upgrade. A populated catalog is skipped. A completed import stays completed through deletion and retries. No customers or orders.

[Minimal fixture](../../services/api/testdata/sample-store/store.json). The root object has integer `version: 1`, a nonempty `products` array and optional arrays below. Use unique lowercase ASCII hyphenated slugs per kind. Supply no database IDs, revisions or idempotency keys. Use Admin create fields and limits ([OpenAPI](openapi/admin-api.openapi.yaml)) with these substitutions.

- `products` — `name`, `slug`, `status: "publish"`, `type` ("simple" or "variable"), optional HTML `description`, `short_description`, `vendor`, `product_type`, string array `tags`, decimal string `weight` (kg), `images` (ordered array of relative file names, first is main), `metafields` (below).
- Simple product or each variation has `sku`, decimal string `regular_price`, optional lower `sale_price` (then regular is compare-at), integer `stock_quantity` (sets tracked inventory). Prices are in store currency. Omit parent prices and stock for variable products.
- Variable products add `options` and `variations`. Include all combinations. A variation may have `image` (one relative file name, also include in parent images) and optional `weight` (inherits parent by default).
  ```json
  {
    "options":[{"name":"Color","values":[{"name":"Red"},{"name":"Blue"}]}],
    "variations":[
      {"selected_options":[{"name":"Color","value":"Red"}],"sku":"C-R","regular_price":"25","stock_quantity":5,"image":"images/red.jpg"},
      {"selected_options":[{"name":"Color","value":"Blue"}],"sku":"C-B","regular_price":"25","stock_quantity":3}
    ]
  }
  ```
- `metafield_definitions` — Admin fields such as `{"owner_type":"product","namespace":"custom","key":"material","name":"Material","value_type":"single_line_text_field","public":true}`. Use scalar text fields. Product `metafields` is an object keyed by qualified name, e.g. `{"custom.material":"Linen"}`.
- Optional `filters` — ordered product metafield names, e.g. `["custom.material", "custom.color", "custom.room"]`. Each must be public and filterable. These are added to the existing storefront filters (availability and price on a new store), using the field names as labels.
- `pages`, `blogs`, `articles`, `collections` — each takes `title`, `slug`, `status: "publish"`, optional HTML `content`, `excerpt`, `image` (relative file). Articles require `blog` (blog slug). Collections require `products` (ordered product slugs, manual, visible).
- `menus` — `title`, `slug` (Base's header shows `main-menu`, its footer columns **Shop** and **Customer care** show `footer` and `customer-care` respectively), `items` array. Each has unique `key`, optional `parent_key`, `title`, `kind` (product, collection, page, blog, article) and `resource` (slug), or `kind: "custom"` and `url` (shop-relative path).
- Optional `footer` accepts plain text in `description` and `signup` for the Base footer brand and newsletter blocks. Base falls back to the store’s brand description when the footer description is empty.
- Optional **object** `home` replaces Base's [templates/index.json](../../packages/go/starter/theme/templates/index.json) in full. Follow Base section/block schemas, including `sections`, `order` and nested `block_order`. Use slug strings in collection/product settings and `"sample:images/hero.jpg"` in image pickers. Use shop-relative links.

Files are relative to sample-store/, e.g. `images/red.jpg`. Use JPEG, PNG or WebP within Admin upload limits. No remote URLs or parent paths. Optional root object `alt` maps file names to alt text. Reused files share a media entry.
