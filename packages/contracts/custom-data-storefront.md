# Custom Data public rendering v1

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

This slice implements FR-17 finite public page-data projections and theme dynamic sources. It does not enable query indexes, object web pages, translations, market overrides or draft preview. These remain rejected capabilities.

A saved setting is `{kind:"custom_data",version:1,root:{kind:"product",id:"current"},path:[{namespace:"custom",key:"material"}],fallback:"Previous text"}`. Static roots use a positive decimal ID; `shop` uses `0`. Context roots support product, collection, page, article. Metaobject roots are static. Native private kinds (customer/order) are never selectable. Path steps use namespace/key, optional `on_type` (Metaobject type discriminator), and `first`/`after` for list windows. Up to six steps (five reference hops); list windows default 24, maximum 50. Bindings targeting a scalar control cannot traverse lists. Fallback is retained solely for disconnect, never used to mask missing or private content.

`PageDataRequest.data_plan` is `{version:1,selections:[{root,path}]}`. Selected theme bindings plus explicit template `custom_data` selections are deduplicated into this plan. A template selection may use the root `{kind:"product",id:"listed"}` to read the same fields for every product summary the page lists (collection/search results, related products, product and collection resources; at most 100). Its root maps to null and each listed product is a node; Liquid sees the fields as that card's `product.metafields`. Settings cannot bind `listed`, because a setting resolves one value. `PageData.custom_data` is `{version:1,roots:{"kind:id":"kind:actualID"|null},nodes:{"kind:id":{kind,id,system,fields:{"namespace.key":{type,is_list,value,page_info?}}}},cache_policy:"no-store"}`. Metaobject fields use key without namespace. Reference field values are projected `{kind,id}` references, never full stored documents. Only selected visible fields/targets are returned; all traversed owners must pass their native visibility policy. Same physical node shares selected fields; incompatible windows on the same field are rejected instead of silently overwriting a projection.

Reads use a consistent merchant DB snapshot and batch each depth by kind. Selection count ≤200, unique visited resources ≤500, selected fields ≤2000, response ≤2 MiB, execution ≤2 seconds. Hidden scans count toward the budget. Exceeding any budget fails the entire request as `query_budget_exceeded`; malformed selectors fail `invalid_query`. Upstream errors never become empty data. Reference pagination filters hidden targets before counting the window, preserves order and binds opaque cursors to store, source revision, field and market/language context. A changed document/schema invalidates its cursor.

Liquid gets preloaded typed Metafields (`type`, `is_list`, `value`, `page_info`) and Metaobjects (`system`, selected fields). Finite selection paths bound expansion; JSON serialization exposes only this projection. Rich text is rendered through a whitelist and ordinary text is escaped when inserted into HTML settings. `metafield_tag` never inserts unescaped stored text.

Any declared plan forces no-store at the process and HTML layers, including empty/hidden roots and failures. Public preview obeys the same visibility as live pages; no request flag elevates to private drafts. Engine collection/save validation rejects malformed bindings and unsupported global dynamic lookup; no render-time HTTP. Bridge status advertises `custom_data.public_plan_version=1`. Publishing or saving the live theme verifies that capability once with a five-second deadline, and returns `capability_unavailable` before changing the live version on mismatch/failure. Unpublished drafts remain editable. Storefront capability mismatch also fails explicitly.

## Native product and variant fields (2026-12-11)

Standalone storefront pages render product and variant custom fields without a theme declaration. A definition is storefront-readable when the merchant opens it to the online store (`public` on the Admin field, `public_read` in `commerce.native_field_definitions`); product and variant definitions may be opened at creation or later with `fields/update`, which changes nothing else. Shop, page and article fields stay admin-only, and customer fields keep their own rule (only that customer, in the account center).

Every product a page render loads (the route's product, listings, related products, product and collection resources) carries its open fields, and so does each visible variant. One query reads the open fields of a page's products and variants together; each referenced kind then resolves in at most one more read, so a page's reads do not grow with its product count. Fields that are private, keys without a definition, and values that do not match their definition are left out, never guessed. The public product query (Storefront API JSON) carries no custom fields.

Liquid reads `product.metafields.<namespace>.<key>` and `variant.metafields.<namespace>.<key>` as `{type, is_list, value}`, where `type` is the base value type. Values are typed: `single_line_text_field` and `date` (`YYYY-MM-DD`) are strings, `number_integer` an integer, `number_decimal` a number, `boolean` true/false, and a text list a list of strings. `product_reference`, `variant_reference`, `page_reference` and `article_reference` resolve one hop to the target as the shopper may see it in the selected market and language. The target reads like a small drop with its `system` (the graph node's identity): a product has `id`, `handle`, `title`, `url`, `vendor`, `type`, `price`, `price_min`, `price_max`, `compare_at_price`, `available` and `featured_image`; a variant has `id`, `title`, `sku`, `price`, `compare_at_price`, `available`, `options`, `image`, `url` (`<product url>?variant=<id>`) and `product` (the product card); a page has `id`, `handle`, `title` and `url`; an article also has `excerpt`, `published_at`, `author` and `image`, with its URL under its blog. A target that is unpublished, private, out of the market's catalogs or beyond 100 distinct targets of its kind on one page is `nil` for a single reference and dropped from a list, which keeps the visible targets in stored order. Referenced products carry no custom fields of their own unless a theme declares the hop (below). `metafield_text` prints list entries joined by commas and a reference target by its title; `metafield_tag` escapes values, links reference targets and renders lists as `<ul class="metafield">`. Fields a template's `custom_data` selects (for `product:current`, a product resource or `product:listed`) merge into these by namespace and key, the selected field winning because it may carry deeper hops.

Pages stay cacheable: a write to a product or variant document, or to a product or variant definition, enqueues the shop-wide CDN purge in its transaction (migration 13). The starter's Product field block (`blocks/_product-metafield.liquid`) renders one field by namespace and key.

## Standalone Custom Data graph (2026-12-11)

`PageData.custom_data` is built in-process from the store's own database, with no Bridge and no capability round trip. The Storefront (`commerceread`) and the API's developer page data (`themedata`, which CLI preview reads) both build it with `domain/storefront/customgraph` inside their own read-only snapshot, using the same public reads. Both then project it with `storefront.ApplyCustomData`: the Storefront right after reading the page, and CLI preview after the page arrives as JSON. A theme therefore renders the same fields in preview as on the live store. There is a single path: the open product and variant fields above are graph nodes too, projected by the same code as declared plans.

The graph holds:

- every product and variant the page shows, with all its open fields;
- the targets of those fields, one hop;
- whatever the theme's `data_plan` declares.

Declared roots are `product` (`current`, an id, or `listed`), `collection`, `page` and `article` (`current` or an id), `shop:0`, and `metaobject` (`current` on an object page, or an id). Only product and variant fields can be opened to the online store, so collection, page, article and shop nodes carry identity and cards but no fields. Metaobject nodes carry the public text fields and public reference fields of active entries of public definitions; reference targets are visible entries in stored order. The storefront role reads them only through the `public_metaobjects`, `public_metaobject_edges` and `public_metaobject_fields` views (migration 14), and so does the API role for developer page data. A list step's window defaults to 24 and is at most 50. Hidden targets are filtered before the window is counted, and `page_info` reports `has_next_page` with a null `end_cursor`. A declared `after` cursor fails the page with `invalid_query`, as do malformed selections. A plan that visits more than 500 resources or reads more than 2000 fields fails the page as `query_budget_exceeded`. A declared plan makes the page live (not cached); pages without one stay cacheable.

Object pages (`/pages/<type>/<handle>`) resolve on both readers to `PageData.metaobject` (`id`, `type`, `handle`, title = handle, `url`) and render `metaobject.<type>` templates with `metaobject:current` bindings. A missing or withdrawn entry is not found.

## Typed image and resource-list bindings (2026-10-30 extension)

`image_picker` accepts scalar `file_reference` values only when the resolved
public attachment is an image. `product_list` and `collection_list` accept the
corresponding list reference types. The terminal list step declares `first`
(1–50, default 24); the editor displays and edits this limit. Intermediate
reference hops remain scalar; no implicit stringification or list flattening.
The graph's public native nodes may carry `system.resource`: a bounded image,
product card or collection card projection. It excludes content bodies, variants
and nested collections. Missing/private targets render empty, never fallback.
Files retain direct media-origin URLs. Image filters receive typed image drops.

## Object pages

`/pages/<type>/<handle>` is a reserved first-party route. Only `online_store`
definitions with `public_read` access and active entries resolve publicly. Old
handles remain reserved and redirect to the current localized path. A missing
or withdrawn entry is a 404; it never falls back to WordPress content.

Object templates are `metaobject.<type>[.<suffix>]`, with an optional generic
`metaobject` template. The `metaobject` drop exposes public metadata and only
explicitly selected fields. Dynamic bindings may use `metaobject:current`.
Sitemaps add the `objects` kind. Object pages always bypass content caches,
including pages with no selected fields, so publication revocation is immediate.

## Public metaobject query (2026-11-02)

`POST /api/storefront/v1/metaobjects/query` is a read-only, same-origin, no-store endpoint. Host identifies the store; market/locale use the existing signed context. Bridge endpoint: `POST /storefront/custom-data/query`, storefront signature only. Request: `{type, first?:24, after?, query?, sort?:"id"|"handle"|"name", reverse?:false, include_total?:false, select:[path...]}`. `query` is a base display-name/handle prefix (not full text); sorting is by the corresponding stored base identity, with ID tie-breaker. Contextual fields and localized handles are projected after visibility filtering; sorting never silently changes to translated names. Each selected path is the existing finite public graph path. Up to 20 paths and 200 root/path pairs; first 1–50. Unknown keys, nulls, private preview parameters, arbitrary field predicates and unsupported sorts are rejected, never ignored. Field predicates remain unavailable until metaobject field indexes support them; this endpoint does not claim arbitrary SQL/GraphQL or full-text search.

Only public definitions and active entries participate in selection/count/pagination. Unknown and private types return the same not-found error. Response contains `nodes` (selected root graph nodes), `page_info`, optional exact `total`, and `graph` (finite selected referenced nodes). Private fields/references are omitted by the same PublicGraph policy as SSR. Query, projection and optional count run in one read-only snapshot with a two-second/2 MiB budget. Signed cursors bind store, schema/content revision, normalized query, context and sort position, expire after one hour, and reject changes with `cursor_invalid`. No cross-request snapshot is promised. Requests never receive draft grants.


Example (same-origin storefront host):

```json
{"type":"guide","first":12,"query":"size","sort":"handle","include_total":true,"select":[[{"key":"title"}],[{"key":"body"}]]}
```

Send the returned `page_info.end_cursor` as `after` with the same query to request the next page. A 409 means content, schema or context changed (or the cursor expired); restart from the first page. Public field predicates, generalized Liquid query roots and arbitrary custom-field sorting remain outside this endpoint.
