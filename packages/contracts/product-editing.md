# Product editing

Product organization, publication, variants and collection membership. Products, variants, options, categories, brands, tags and collections are native master data in the engine's PostgreSQL; every write below is a versioned write to those tables. Baseline rules: [README.md](README.md) "Standalone baseline". Batch edits and CSV are in [merchant-admin.md](merchant-admin.md); stock is in [inventory.md](inventory.md).

## Organization

Merqa classifies products with merchant-defined terms only: **categories** (hierarchical), **brands**, **tags**, plus **collections**. Brand covers what a product type used to describe.

- Admin edits them inline on the product: categories in a searchable multi-select tree (several per product; a search with no match offers to create the category in a dialog, optionally under a parent); brands in a server-searched multi-select where a typed name with no exact match offers to create the brand, which is created at once and selected; tags are searched on the server too, and a new tag name is created when the product is saved.
- Maintenance pages under Products (Categories, Brands, Tags) offer a searchable index with product counts, add in a dialog, edit of name, URL handle and description (plus parent and image for categories, image for brands), and delete with a confirmation naming the product count.
- Categories use `/api/v1/product-categories`; brands and tags use the versioned content API `/api/v1/content/{brands|tags}`. Creation is idempotent; update and delete carry `expected_version`. A change in a term's product count does not make its version stale.
- Deleting a term keeps its products. A product may have no category; the engine assigns no implicit default category.

Product saves send `category_ids`, `brand_ids` and `tags` only when they changed (a new product only when non-empty). Omission preserves the relationships; an empty list clears them.

`vendor` and `product_type` (one merchant string each, at most 200 characters) are retained product attributes: Admin product, bulk and list editing neither shows nor edits them, so saves omit them and existing values are never cleared or inferred. The product API and CSV keep accepting them. In Liquid, `product.type` returns the stored product type as is (empty when none), with no fallback to brand or category; `product.vendor` is the stored vendor when non-empty, else the name of the product's first brand (by name), else empty.

## Publication

Product `publication` is an atomic pair `{status: active | draft | archived, online_store: boolean}`, stored on the product.

- `draft` and `archived` products are not reachable on the storefront, whatever `online_store` says.
- `active` + `online_store: true` is published on the storefront. `active` + `online_store: false` is active for other channels and APIs but not shown on the storefront.
- The inclusion preference of a draft or archived product is kept and defaults to true when absent.
- A publication write replaces both values together. Unrelated product edits do not send publication.
- List and bulk editing use the same pair. Combining publication with any other visibility input in one request is rejected.

Bulk editing rereads the selected products when the page opens. Before submitting publication changes it reads the current products and refuses the whole pending write when any edited product's publication differs from the editor baseline; the merchant reloads and reviews the draft. Confirmed rows update the displayed baseline. The server enforces the same rule with the product version: a stale `expected_version` is refused with 409 and nothing written.

## Smart collection conditions

- Conditions on `category`, `brand` and `tag` match the exact term (`eq` / `neq`). Admin picks category and brand values from the store's existing terms; a tag value may be typed. A smart condition requires choosing an existing term.
- Conditions may also test product metafields (`field: metafield` with `metafield_key`), with the operators of the definition's type. Admin lists them under Product metafields with type-appropriate value editors. See [custom-data-filters.md](custom-data-filters.md#smart-collection-conditions).
- An empty value does not match `eq` and does match `neq`.
- Existing `vendor` and `product_type` conditions keep their exact-match semantics; Admin shows them read-only with a remove action and does not offer them for new conditions.
- Membership is evaluated by the engine and recomputed in the same transaction as the product, term or metafield write that can change it. There is no periodic reconciliation pass.

## Variants

Admin `PATCH /api/v1/products/{product_id}/variations` takes `variations` (updates) and `delete` (variant ids), together 1–100 items, with an id in at most one of them.

- Deletes are checked against the product's own variant ids first; an id that is not one of them is reported failed and nothing is done for it.
- Updates and deletes are applied in one transaction per request. Deletion is permanent.
- The response returns the saved variants plus a per-variant result: `deleted` ids and `failed` `{id, message}` for every refused update or delete. A partial outcome is a 200 with the failures listed and is never retried automatically.
- Admin marks selected variants for deletion in the product draft (rows show as removed; Discard restores them) and the save bar applies them with the other variant edits.
- The integration API keeps update-only variation PATCH and 422 partial semantics. Both APIs reject invalid selections atomically with 422.

A variant has `virtual`, `weight`, `dimensions`, `backorders` and `stock_managed_by_parent`. Weight and dimensions read the variant's own override: an empty value inherits from the product, and zero is an explicit value. `manage_stock` means the variant tracks its own quantity; `stock_managed_by_parent` reports that the product tracks one shared quantity and cannot be written. A variant write never sets a stock quantity ([commerce-v2-ledger.md](commerce-v2-ledger.md)).

## Product collection membership

- `GET /api/v1/products/{product_id}/collections` returns the product's current memberships (manual and smart) with title, version and mode. Collection search uses the paginated content search. Nothing creates collections or maps classifications automatically.
- `PUT /api/v1/products/{product_id}/collections/{collection_id}` takes `included` and `expected_version`. It validates the product and the collection, compares the version, refuses smart collections, then adds or removes only this product, preserving every other member and the collection's settings. A matching version whose desired state already holds is a successful no-op. A stale version fails 409, an unknown resource 404, a smart-collection mutation 422. The write is serialized with collection editing by the collection's row.
- Batch manual membership changes target one collection and 1–100 product ids with `included` and `expected_version`, under the same serialization.

The product page exposes these actions in a dedicated collection dialog whose Save applies only collection membership; the main product Save keeps owning product fields. An unsaved product must be created first. Failures keep the dialog open, and a stale conflict requires reloading before resubmission. Smart memberships link to their rules and are not directly editable.

## Listing and export

- The product listing filters by `category`, `brand` and `tag` term ids before pagination; list rows include `categories` and `brands`. Exact `vendor` and `product_type` list parameters remain as API filters, not Admin controls.
- Term pickers allow no selection on products and on optional filters. All collection product badges use `publication.status`.
- The default CSV export and template use the `#merqa-products-v2` marker. It includes `status` (active / draft / archived), `online_store` (true / false), `vendor` and `product_type` alongside the ordinary product fields; the retained columns stay accepted on import for round-trip compatibility.

## Implementation status

Wave 1 code stores all of this in the merchant's WooCommerce through the Bridge:

- Categories, brands and tags are the Woo taxonomies `product_cat`, `product_brand` and `product_tag`; Woo assigns its default category to a product left with none; category writes go through Woo REST with last-write-wins.
- `publication` is mapped onto the native post status (`publish` / `private` / `draft`) with `_merqa_lifecycle` and `_merqa_online_store` metadata keeping the intended state, and native statuses set outside the platform are surfaced rather than rewritten.
- `vendor`, `product_type` and a retained `taxonomy_category_id` are `_merqa_*` product metadata; product responses still carry `merqa_default_category_id` and `has_legacy_classifications`.
- Variant updates and deletes are one Woo `variations/batch` call, and collection membership is a signed Bridge call with a named content lock.
- Smart-collection membership for directly written metadata relies on a periodic reconciliation.

Wave 2 creates the native product, variant, option, category, brand, tag and collection tables and switches every route above to them. The request and response shapes, the publication pair and the versioning rules do not change. `taxonomy_category_id`, `merqa_default_category_id` and `has_legacy_classifications` are not carried into the native model.

## Native product options

A product has options, which make its variants, and metafields, which describe it. There is no store-wide attribute. `scripts/ci/check-no-attributes.mjs` refuses WooCommerce's attribute names outside the importer, the migration reader and released migrations.

Admin and public product details return `options: [{id,name,position,values:[{id,name,has_variants}]}]`. Omit options to leave them untouched. Send the complete list to replace it, including IDs for retained rows. Omitted IDs create rows. Positions are one-based and default to array order. Values follow array order. Names are unique ignoring case within their parent. Write only id and name for a value. The response computes has_variants. A fourth option, a 101st value, a 2049th variant, an unrelated ID, removing a selected value or removing an option in use returns 422. Renames retain selections and translations.

When PATCH adds one or more options to a product with variants, each existing variant selects the first listed value of each new option. The replacement and selections commit together under the product lock. Existing variant IDs, prices, stock and retained selections stay unchanged. Adding options creates no variants. Generate missing combinations separately.

Variants return `selected_options: [{option_id,name,value_id,value}]`. On creation or replacement provide one selection per option by value_id or case-insensitive name and value. Supplied identifiers and labels must agree. Combinations are unique. Generation fills missing combinations and rejects an oversized Cartesian product atomically. Discovery uses availability, price, tag, brand, option:<lowercase name> and metafield:<product|variant>:<namespace>.<key>. New filters must be ready. A previously saved filter which becomes private, disabled or unavailable may be retained unchanged or removed when saving other settings. Deleted sources remain in `filters` until removed and have no corresponding `available_filters` entry. Re-adding a removed key requires readiness. Up to 25 filters are allowed. The first spelling of a case-insensitive option name supplies its default label.
