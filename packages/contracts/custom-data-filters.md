# Storefront metafield filtering

## Sources and URL

PostgreSQL refreshes `commerce.metafield_filter_values` transactionally when definitions and documents change. Restore rebuilds these derived rows. Read only public filterable product or variant definitions. Supported types are single-line text (scalar or list), scalar boolean and scalar integer or decimal.

| Discovery key | Parameter |
| --- | --- |
| availability | filter.v.availability (1 or 0) |
| price | filter.v.price.gte / filter.v.price.lte |
| tag, brand | filter.p.tag, filter.p.brand (slugs) |
| option:color | filter.v.option.color |
| metafield:product:custom.fabric | filter.p.m.custom.fabric |
| metafield:variant:custom.weight | filter.v.m.custom.weight.gte / .lte |

Use .gte and .lte on numeric fields of either owner. Repeat list parameters for literal values, including embedded commas. A single parameter matches a literal value first, then falls back to comma-separated alternatives. Labels may be translated. Keys and selections use source values. Unknown or inactive filters return 400 `merqa_bad_filter`.

## Public query

Allow 10 conditions of up to 50 distinct values each and 100 selections total. Preserve explicit empty text, exact decimal bounds and boolean 1/0 (stored as true/false). Match alternatives within one key and intersect keys. Option, availability, market price and variant metafield predicates must hold on one published variant. Deduplicate products before pagination. Count distinct products with only the facet’s own condition removed. Keep visible selected values even at zero count within the 100-value cap. Never echo missing or hidden values.

Read in a repeatable snapshot with a one second SQL statement limit and five second request budget. Compare warm p95 with 500 ms at concurrency one and 1500 ms at four, cold with 3 and 5 seconds respectively. Report query and HTTP measurements separately.

## Theme filter links

Search and collection drops expose the same `filters`, capacity metadata and `filters_clear_url`. Clearing all filters preserves `q` and returns to the unpaginated collection/search URL. Each text facet value exposes `url_to_remove` that removes only that exact selection; a numeric facet exposes `url_to_remove` that removes both bounds. Other selections, exact decimal strings and empty text values remain intact. All removal links reset pagination and retain the market-prefixed base path. Building links does not mutate the incoming query.

## Shopify-aligned capacity and pagination (user decision, 2026-10-29)

The user explicitly selected both pagination and filtering capacity boundaries. This supersedes the earlier requirement for full-catalog exact facets across 100k products. Keep 100k fixtures to validate storage, rebuild, and safe boundary handling; do not report a full-catalog 100k facet pass.

- Collection/category/shop scopes with more than 5,000 currently visible products do not provide facets. The boundary is evaluated before selected metafield/option filters, so a supplied filter cannot bypass it. Return `filters_available=false`, `filters_unavailable_reason=collection_limit`, and `facets=[]`. A request that supplies filters in this state fails with 400 `merqa_filters_unavailable`; never silently discard conditions. Browsing remains available.
- Nonempty keyword searches use a deterministic window of the first 1,000 visible keyword matches in the query's existing stable order. Filter matches, counts and disjunctive facets are exact within this window, not global estimates. `results_limited=true` reports that additional keyword matches exist; the theme asks the shopper to narrow the query. Changing field selections does not shift the underlying keyword window. This states Project W's bounded-window semantics explicitly; it does not claim Shopify's private ranking or SQL algorithm. Existing literal keyword matching remains unchanged.
- Non-search traversal ends at item 25,000. Counts above that return the 25,001 sentinel with `results_limited=true`; pages cover at most 25,000. Search traversal ends at item 1,000. Crossing either boundary fails with 400 `merqa_pagination_limit`. A final page can contain fewer items than the requested page size.
- Results additionally expose `filters_available`, `filters_unavailable_reason`, `results_limited`, and `results_limit` (1,000 or 25,000). Empty/hidden sources do not become zero-valued public identifiers. Database failures still fail closed, not as empty results.
- Theme navigation retains page numbers. API cursor connections support `first/after` and `last/before`, stable ordering with an ID tie breaker, opaque signed context-bound cursors, and `page_info`. Legacy page input remains supported without a consumer mode switch. Cursor and page inputs cannot be mixed. Maximum page size is 250; page-number input is bounded additionally by the item traversal limit. A cursor does not preserve a database snapshot across separate HTTP requests.

Source: Shopify [filter limitations](https://help.shopify.com/en/manual/online-store/storefront-search/search-and-discovery-filters), [Liquid search](https://shopify.dev/docs/api/liquid/objects/search), [Liquid paginate](https://shopify.dev/docs/api/liquid/tags/paginate), and [API cursor pagination](https://shopify.dev/docs/api/usage/pagination-graphql). These bounds apply to public queries; merchant-owned index storage is not truncated to the public browsing window.

## Smart collection conditions

An automated collection can test any product metafield definition of a type below. Nothing has to be turned on for the definition, it need not be public, and no filter index is involved. Variant metafields are not offered.

**Condition shape.** Collection rules (`rules` and `sources[].rules`) take `{"field":"metafield","metafield_key":"<namespace>.<key>","operator":"…","value":"<string>"}`. A condition that names no existing product definition, or an operator or value its type does not allow, is refused with 422 `rules_invalid`, and nothing is stored. `definition_id` and the definition property `collection_condition` are reserved: the engine refuses both.

| Type | Operators |
|---|---|
| `single_line_text_field` | `eq`, `neq`, `starts_with`, `contains` |
| `single_line_text_field`, list | `contains`: the list holds exactly this value |
| `number_integer`, `number_decimal` | `eq`, `neq`, `gt`, `gte`, `lt`, `lte` |
| `boolean` | `eq` |
| `date` | `before`, `after` |

**Semantics.** Conditions read the product's own source value, never a translation. Text is exact and case-sensitive. A product without a value matches no metafield condition, including `neq`.

**Refresh.** Membership is recomputed in the transaction that writes the metafield.

**Deleted definitions.** Deleting a definition marks the conditions that use it `disabled` (read-only). A disabled condition matches nothing and stays disabled when the same key is defined again. A collection cannot be saved while it has one, so Admin shows it as "Source removed" and offers only to remove it.
