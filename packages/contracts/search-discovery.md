# Search and product discovery

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

PostgreSQL holds the ordered filter configuration under `commerce.store_settings.checkout_settings.discovery.filters`. Both storefront and theme preview read it in their catalog snapshot.

Synonyms are deliberately excluded: synonym expansion belongs to a dedicated full-text
search engine rather than SQL `LIKE` matching over Woo tables.

## Storefront filters and search controls

Admin `GET/PUT /api/v1/products/discovery` reads and saves a versioned configuration
(`filters`, `boosts`, `version`) alongside read-only discovery metadata
(`available_filters`, `locales`).

- **Filters (`filters`)**: Ordered list of up to 25 distinct enabled storefront filters
  (`{ key, label }`). Optional `label` (up to 80 characters) overrides the default label;
  `label` is the primary language override. Optional `labels` maps configured locales to plain titles. The exact locale override takes priority, then the translated option or definition name, then the source name. Supported filter keys:
  - Built-ins use `availability`, `price`, `brand` and `tag`. An unsaved configuration enables availability then price. A saved empty array disables filtering.
  - Product options use `option:<lowercase source name>`. Values merge case-insensitively and use the earliest public spelling.
  - Metafields use `metafield:product:<namespace>.<key>` or `metafield:variant:<namespace>.<key>`. Only public, filterable definitions qualify. Skip removed or ineligible definitions and vanished option names in both search and collection listings. Keep the remaining order.
  - Return facets in merchant order. Reject unconfigured or unknown conditions with 400 `merqa_bad_filter`. Match all variant conditions on one published variant using the active market price. See [the catalog contract](custom-data-filters.md) for URL, visibility and counting rules.
  - Existing catalog capacity limits remain authoritative: collections above 5,000
    products disable filters; search facets compute over the first 1,000 results; each
    facet caps at 100 distinct values (selected values remain removable).

- **Search & query boosts (`boosts`)**:
  - Public search splits normalized queries on whitespace into up to 6 distinct tokens
    and requires every token (`AND`) to match translated title, translated description,
    translated short description, parent SKU, or visible variation SKU. Predictive
    (`prefix: true`) search matches every token against translated title or SKU.
  - Titles and SKUs match a token anywhere in the text (case- and accent-insensitive per
    the store's database collation). Descriptions and short descriptions match the same
    way until the Bridge's search index covers every product; from then on a token made
    of Latin, Greek or Cyrillic letters (except ß æ œ ĳ ŉ ſ) and digits, within the
    index's word lengths (3–80 by default), matches a description word that **begins**
    with it, and every other token (shorter, with punctuation, from scripts written
    without spaces) still matches anywhere in the description. The index only proposes
    candidates; publication, visibility, catalogs and stock are decided on Woo's own
    data in the same read (docs/plan/2026-11-27-bridge-catalog-read-path.md).
  - Under the default search sort (`manual`), results rank by locale-scoped exact query
    boost order first, then SQL relevance tier (exact SKU > title phrase > all tokens in
    title > variation SKU > body), then `ID DESC`. An explicit shopper sort overrides
    boost and relevance order.
  - Up to 50 query boosts each bind a configured locale (empty means the store's primary
    language; non-empty values must match a configured store market locale) and exact
    normalized query (2–100 characters, unique per locale) to 1–20 ordered product IDs.
    A boost cannot surface hidden, excluded, or non-matching products.
  - `synonyms` and any unknown fields are rejected with `422`.
  - Signed catalog cursors embed the discovery configuration version and refuse traversal
    (`409`) after filter or boost changes. Configuration writes use compare-and-save
    (`expected_version`) plus identical-intent replay, a Woo named lock, and storefront
    cache invalidation.

## Product recommendations

- `GET /api/v1/products/discovery/recommendations` returns a paginated, searchable
  overview of store products with their `related_mode`, `related_count`, and
  `complementary_count` read live from Woo.
- `GET/PUT /api/v1/products/{product_id}/recommendations` reads and saves a versioned
  pair of ordered related/complementary selections (up to 20 each) and related mode
  `automatic|manual`. Both the centralized Search and Discovery overview and the
  single-product editor share this endpoint and Woo native storage.
- Native Woo upsell IDs supply manual related selections; cross-sell IDs supply
  complementary selections. Automatic related mode uses Woo's related-product source;
  manual mode preserves an intentionally empty list. Product status, password, market
  inclusion, visibility and configured out-of-stock hiding apply before public output.
  The source product cannot recommend itself. Native product writes outside this editor
  invalidate the version rather than being silently overwritten.
- Storefront product data exposes `related` and `complementary` with cache tags for each
  recommended product; Starter includes both sections.

## Aggregate observations and insights

An explicit same-origin Storefront discovery event endpoint records submitted searches
and recommendation impressions/clicks. It resolves host and market server-side, refuses
cross-origin requests and preview collection, and accepts only bounded event shapes.
The runtime follows the visitor's analytics consent and skips automated browsing.
There is no merchant switch (analytics.md "Always on"). Woo never records
predictive keystrokes. Search observations verify the current native result count;
recommendation observations verify the source and recommended product remain eligible.

Reports hold at most 30 daily buckets and 1,000 dimension rows total. Each row contains
only a normalized term/locale or source/target product IDs plus counts and last-seen
time; no visitor, email, IP, cart or order identity. Email/URL/phone-like search strings
are discarded. Event UUID hashes deduplicate retries for up to 24 hours (at most 5,000
accepted events in that window). When the 1,000-row cap is reached for a new dimension
key, Woo evicts the lowest-volume oldest row (minimum total count, tie-break oldest
`last_seen`) rather than permanently starving new observations. Reaching dedupe or lock
limits drops the observation without affecting shopping. Totals describe accepted
observations, not unique people or complete attribution. Disabling collection preserves
historical aggregates until retention expiry. No external analytics provider is called.

Admin Insights aggregates the 30-day rows into top searches, top no-result searches
(with one-click query boost creation), and recommendation performance with resolved
product names and links.

## Acceptance

PostgreSQL tests cover filter ordering and labels, variant intersection, market currency, public values, rejection of unconfigured keys and safe skipping of stale configuration. Other acceptance covers tokenized multi-word
search and relevance ranking, locale-scoped query boosts under visibility and explicit
shopper sorts, synonym/unconfigured-locale rejection, cursor invalidation, settings CAS,
recommendations overview and manual/automatic selections, market exclusions, consent/
privacy/deduplication, and bounded 1,000-row eviction. Go tests prove host/tenant/RBAC/
input boundaries and Liquid filter drops. Runtime and Admin tests prove consent,
predictive multi-token queries, cross-rule validation, error recovery, and insights
aggregation. Local desktop/mobile acceptance verifies all four Admin tabs and live
Storefront filtering/search/recommendations. Demo settings and fixture products/terms
are backed up and restored.

Public filtered/search page data and product-query results may be reused for 30 seconds inside Storefront. Cache identity includes tenant, market, locale and the normalized request. Preview reads bypass the page cache. A full observation window rejects search events before catalog lookup.
