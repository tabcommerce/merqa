# Storefront URLs and redirects

Storefront paths follow Shopify Online Store conventions. Only the home page ends in a slash. The market and language prefix, when present, precedes the whole route.

| Resource | Path |
| --- | --- |
| Product | `/products/<handle>` with optional `?variant=<id>` |
| Collection and all products | `/collections/<handle>`, `/collections/all` |
| Page | `/pages/<handle>` |
| Metaobject | `/pages/<type>/<handle>` |
| Blog and article | `/blogs/<blog>`, `/blogs/<blog>/<article>` |
| Search | `/search?q=<terms>` |
| Cart and checkout | `/cart`, `/checkout` |
| Customer | `/account`, `/account/login`, `/account/register`, `/account/logout`, `/account/addresses`, `/account/orders`, `/account/orders/<number>` |

Collection, search, blog and order lists use `?page=N` after page one. Pagination preserves the active filters, sort and search terms. The theme data request for a content route carries kind `page` with path `pages/<handle>`, `blogs/<blog>` or `blogs/<blog>/<article>`. Each namespace resolves only its own published kind. Articles require a published parent blog.

Merqa keeps its own key-only order links (`/checkouts/thank-you?key=…`, `/checkouts/pay?key=…`), cart recovery (`/checkouts/recover/<id>`), withdrawal (`/withdrawal`), profile and wishlist features. Customer pages keep their existing sign-in and privacy rules.

There is no catch-all content lookup, automatic Woo alias, path-based pagination or trailing-slash fallback. Explicit merchant redirects and resource redirects created on rename or import apply only on a miss. Generated links, theme previews, canonical URLs, feeds and sitemaps use the same public routes.

## URL redirects

Admin shows them as Shopify does, under Content › Menus › URL redirects (`/content/menus/url-redirects`): one list of "Redirect from" → "Redirect to", with search, a Delete row action and bulk delete, one create/edit dialog (opened by Create or a row click, kept in the URL as `?edit=new|<id>`), CSV import and export. They are not a settings page.

**Rows.** A row is `{id, source, target, kind, resource_id}`. `manual` rows have a fixed `target`. Automatic rows (`product`, `page`, `post`, `merqa_collection`) are recorded by native slug edits and follow their item: the listed `target` is the item's current canonical path, or empty while the item is unavailable (deleted, private or outside every catalog), in which case the source answers 404. `product_cat` history is never listed.

**List** (`get`): `after` (cursor, the last row id), `first` (1–250, default 50), `query` (≤ 255 characters, case-insensitive substring of the source, or of a manual target), `id` (one row). Rows are ordered by id; `page_info` carries `has_next_page` and `end_cursor`.

**Sources** are local absolute paths: no scheme, host, query or fragment; no encoded separators, dot segments or reserved commerce/API/admin roots. A source that serves a live resource cannot be a redirect source.

**Targets** are either a local absolute path with an optional query (same path rules, no fragment) or an absolute `http`/`https` URL (a host, no user info, no whitespace or control characters, at most 1024 characters). Local targets must be final: a local target that is itself a redirect source, or a source that is the target of another row, is refused (no chains or cycles). External targets are not checked for chains. A redirect to the same path is refused.

**Writes.** `redirect` creates a manual row. `update` (`id`, `source`, `target`) rewrites one row of any listed kind; an automatic row becomes `manual` with the given fixed target. `delete` takes `ids` (1–250 row ids) and removes rows of any listed kind; a removed automatic row stops redirecting its old path. `import` takes `rows` (1–500 `{source, target}`) and `overwrite`: each row is validated as `redirect` against the state left by the rows before it; with `overwrite` an existing row with the same source is replaced, otherwise the row is refused as existing. The answer is the snapshot plus `import: {created, replaced, failed: [{row, source, error}]}` (row numbers are 1-based within the request). Every write changes the revision and flushes storefront caches once.

**Resolution.** Existing canonical resources take precedence. Generated product aliases redirect by identity; a manual local target gets the current market prefix; an external target is used as written. Redirect responses are 301, no-store, and keep the request's query parameters, added after the target's own (a request parameter already in the target is not repeated). Wildcard redirects are not supported.

**Commerce v2 (P5 storage; not a traffic switch).** The PG editor scopes rows, their revision, and mutation receipts by authenticated store UUID and verified connection source UUID, never a request parameter, URL, key or mirror generation. Source replacement hides the old namespace without deleting it. The API serializes edits within that namespace, checks a scope-bound expected revision, and commits the redirect changes, one store cache-generation bump and the one-week intent-bound response together. Normalized paths (decoded, no trailing slash except root) are the graph keys; query strings are not. Root and `/collections/all` are occupied even in an empty catalog. Checking any other candidate requires authoritative route occupancy, including native and converted aliases; an unknown result is not a free path. Automatic rows carry resource identity, not a cached public slug. Storefront lookup selects only a candidate in the verified namespace; it does not establish visibility or replace canonical routing. Integration with the P3 catalog/market resolver and the P6 switch is separate; no Bridge fallback or dual-write.

For an explicitly enrolled store, the existing Admin URL endpoint pins the verified connection in the same transaction as its PG read or mutation. A replacement source cannot reuse the old version (`409`). Reads of manual rows and deletes need no external catalog. Any operation that requires unknown route occupancy or an unavailable canonical resolver returns `503` without committing the change or contacting Woo.

Exit data includes the scope's revision/last allocated row ID and rows in numeric ID order, including hidden identities. The redirect member is restored to a pristine namespace; short-lived replay receipts are operational and are not restored. Downgrade, disconnection and changing source do not purge the member. Final store erasure removes it.

## Automatic Woo catalog conversion (2026-11-14)

On connected initialization (also for an already connected installation upgrading), Bridge schedules bounded cron work. The first worker freezes a category ID upper bound. Each existing category becomes an visible smart collection, with the union of products assigned to that category and its descendants. Publication/catalog visibility continues to be evaluated by the normal public collection reads. Names, descriptions, thumbnail attachments and native `_merqa_seo_title` / `_merqa_seo_description` overrides are copied, as are existing Bridge title/description translations. Third-party SEO plugin fields remain outside the supported SEO contract. Empty categories are included so existing navigation remains meaningful. Handles are unique and never claim reserved `all` or overwrite an existing collection.

A durable installation-scoped category-to-collection receipt and original native path are committed atomically with the collection. A database lock serializes workers; failure rolls back that category, and the scheduled worker retries without advancing its cursor. Missing/deleted source categories are skipped. Committed collections survive reconnects; merchant edits, deletion and hiding are never overwritten or recreated. Categories created after the frozen boundary are not imported. Original Woo categories, assignments, native rewrite settings and menus remain unchanged. Collection creation is one-time. Membership is dynamic: the ordinary smart rule `category_tree eq <native category ID>` includes that category and all current descendants. Category rename never changes identity; hierarchy changes, assignments and category deletion are reconciled by the normal smart-collection engine. Merchants can edit or replace the rules afterwards.

Conversion receipts do not create route aliases. See [catalog-collections.md](catalog-collections.md#3-old-category-urls).

Native category menu items and exact local custom links to imported paths project as normal collection links in Admin and Storefront; item IDs, custom labels and hierarchy remain intact. Saving a projected menu uses the ordinary collection representation. The original native menu remains untouched until the merchant explicitly saves it. An unavailable converted target is omitted from public navigation. External lookalike paths are never rewritten.

**Commerce v2 conversion receipt.** The receipt is platform business data, keyed by authenticated store, verified Woo source UUID and native category ID. It records a single destination collection ID and the original local path. Commit it with the collection; an identical retry reuses the receipt, and a different destination or path cannot replace it. Catalog rebuild, hide/delete, rename and disconnect do not remove the receipt. After a source replacement, the same native ID in the new source has no claim to it. Owner exit includes all source namespaces in `conversion-receipts.json`, ordered by source and category; restore retains the IDs and paths without creating collections or contacting Woo.

For public navigation, a native category ID (or an exact local custom category path) selects a receipt. Only its collection ID may select a currently visible collection path in the requested market/language. A missing receipt, hidden/deleted destination or absent visibility projection omits that candidate subtree; neither children nor siblings are promoted or reparented. Receipt candidates are not public menu links. The producer supplies the unfiltered candidate hierarchy to the controlled projector; ordinary links use their own visibility checks. No Woo table or old collection slug is a fallback.

Unrepaired v1 manual collections may exceed the ordinary 5000-product selection limit. Their existing members can be retained or reduced when editing; new selection beyond the existing size is rejected. Conversion must never truncate memberships or split a category into surprise collections.

### Smart migration correction (2026-11-14)

`category_tree` uses `eq|neq` and a positive native Woo category ID serialized as a decimal string (maximum signed 64-bit integer). It matches current descendants, including newly added or reparented descendants; a deleted root matches no products for `eq`. Existing `category` name-based conditions keep their direct-assignment semantics. The editor displays category names and hierarchy while retaining the ID in the rule. Generated collections have no manual product selections. Their names, handles and presentation remain independent of category renames.

A bounded v2 repair scans existing installation receipts under the same lock as collection edits. It changes only v1 manual configs with no sources or rules, whose configured and actual memberships both still equal the native subtree under v1’s original publish/draft/pending/private/future status filter. Ordinary smart membership may additionally retain trashed products for restoration; public visibility remains enforced. It keeps the collection ID, handle, presentation, visibility and sort. Deleted collections, explicit merchant rules/sources, or ambiguous changed manual memberships are left untouched. The repair cursor persists each result and survives failures/reconnects; completed v2 installations never reapply the original rule. This supersedes the manual snapshot migration described in earlier release records.

Third-party redirects are never read at render time. Merchants can copy supported rules once through [SEO import](imports.md).
