# Admin content, catalog and collection rules

## Admin API identity

Sign-in and sign-up set an HttpOnly session cookie. Development uses `merqa_session`.
Other environments use `__Host-merqa_session` with Secure, Path=/ and no Domain.
Read only the cookie for the environment. The instance determines the store.
Nonmembers receive 403 `store_forbidden`. Admin middleware rejects anonymous
requests with 401 `unauthenticated` except for explicit route policies in
`services/api/internal/http/routes/access.go`. Handlers verify device tokens,
provider signatures and OAuth callbacks where applicable.

Check `Sec-Fetch-Site` and `Origin`. Cross-origin writes receive 403
`cross_origin_request`. Accept browser sessions only on same-origin requests
and top-level GET navigation to Admin. Treat other same-site and cross-site
browser requests as anonymous. Clients without Fetch Metadata can still connect.
See [Admin hosts](admin-host.md) for routing and CORS.

## Content management

Use `/api/v1/content/{kind}` for articles, pages and brands and `/api/v1/blog` for
blogs. Create with `idempotency_key`, update or delete with `expected_version`.
Only details include the editable body.

Pages, articles, blogs and collections accept single-line `seo_title` (70 characters)
and `seo_description` (320) without control characters. Omission preserves the value
and an empty string clears it. Both affect the version. Brands and tags reject
these fields. See [SEO](storefront-seo.md) for fallback order. The optional
`template_suffix` allows lowercase letters, digits, underscores and hyphens up
to 100 characters. Clear it to restore the default.

## Catalogs and tags

`/api/v1/catalogs` manages versioned catalogs and market associations. Price
batches at `/api/v1/catalogs/{catalog_id}/prices` allow 100 items. Reject version
conflicts. Submit both `price` and `compare_at_price` independently. Null clears,
zero is valid. `include_compare_at_price` defaults to true. Read-only
`POST /api/v1/products/query` applies `include_ids` and `exclude_ids` before
pagination. Omitted inclusion is unrestricted. An empty list matches nothing.

`/api/v1/content/tags` supports search, pagination, name, slug, description,
product count and versioned edits. Count changes alone preserve the version.
`/api/v1/product-tags` supplies suggestions. Tags have no hierarchy or templates.

## Variants and files

Variation updates include `expected_modified` and can change `virtual`, `weight`,
`dimensions` and `backorders`. Empty measurements restore inheritance. Zero
overrides the parent. Omission preserves. `manage_stock` refers to the variant.
`stock_managed_by_parent` is read-only.

Filter `/api/v1/files` by `q` and `type` before pagination and sort by date or name.
Details include metadata, preview, dimensions, nullable size and version.
Update with name, alt text and expected version. Permanent deletion also checks
version. Uploads accept PNG, JPEG, WebP, GIF, MP4, WebM and PDF up to 20 MiB.
Replay with `Idempotency-Key`. HTTPS `POST /api/v1/files/import` takes `url`
and `idempotency_key` and verifies content type and size. Reference reports
cover native covers and product galleries only.

## Collections

`/api/v1/content/collections` shares content write semantics. An optional
`collection` has `mode`, `storefront_visible`, `rules` and `product_ids`.
Switching to manual requires an explicit selection (up to 5,000 IDs).
Automated mode requires valid rules and rejects manual members. Recalculation
alone leaves the version unchanged. Reject hidden or missing collection queries
instead of returning the entire catalog.

`sort_order` accepts `title_asc` (default), `title_desc`, `newest` or `oldest`.
Optional `sources` overrides the compatibility fields and accepts 1–8 sources.
For each source take the union of rule matches and `product_ids`, then subtract
`excluded_product_ids`. Each ID list allows 5,000 members. An empty source matches
nothing. Union the results across sources.

## Inventory update switch

`PUT /api/v1/store/inventory` changes the merchant's write lock, off by default.
Read it from `/api/v1/store/shop.inventory`. Blocked writes return 409 `inventory_locked`.
