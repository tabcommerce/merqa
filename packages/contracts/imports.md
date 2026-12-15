# Migration in

Bringing an existing store into Merqa. Migration in is **one-way, read-only and removed when done**: the importer reads a source store and writes the engine's own PostgreSQL master data. It never writes back to the source, never keeps a connection after the migration, and is not a synchronization channel. Baseline rules: [README.md](README.md) "Standalone baseline".

The first source is WooCommerce. Shopify follows once the Woo migration has passed its acceptance.

## Parts

| Part | Where it runs | Licence | Lifetime |
|---|---|---|---|
| Source reader plugin | The merchant's WordPress | GPL | Installed for the migration, deactivated and deleted afterwards |
| Migration capability | The engine (a built-in first-party capability) | The engine's licence | Always present; idle when no migration is in progress |

The source reader only answers read requests about the site it is installed on. It creates no tables, options, cron tasks or credentials on the source, changes no source data, and sends nothing anywhere on its own. Deactivating and deleting it removes it completely.

## Rules

1. **Read-only at the source.** No request the importer makes can create, change or delete source data. This holds for every module, including a retried or resumed run.
2. **One direction.** Data flows from the source into the engine. Nothing the merchant later changes in Merqa is sent to the source.
3. **Pairing is temporary.** The owner starts a migration in the Admin and pairs the instance with the source reader for that migration only. The pairing secret is sealed in the engine, is scoped to read operations, and is destroyed when the owner finishes or abandons the migration. After that the engine holds no address, key or schedule that refers to the source.
4. **Dry run first.** Every module can be previewed before it is applied. A preview reports what would be imported, what would be kept or changed, and what would be skipped and why, without writing master data.
5. **Re-entrant.** A run is resumable after a stop or a failure and repeatable after completion. Re-running imports what is new or was skipped and does not duplicate what was already imported: each imported record keeps its source identity.
6. **Explicit outcomes.** Every item ends with an outcome (imported, kept, changed, skipped or failed) and a stable reason code. Nothing is dropped silently, and no raw plugin or database message is stored.
7. **The engine owns the result.** Imported records are ordinary native records from the moment they are written. They are edited, exported and deleted like any other, and they do not depend on the source continuing to exist.
8. **No runtime dependency afterwards.** A migrated store renders, sells and takes payment with the source switched off.

## Scope of the Woo migration

| Data | Imported as | Notes |
|---|---|---|
| Products, variants, options, categories, brands, tags | Native catalog | Source ids are kept as import identities for redirects and re-runs |
| Product images and files | Native media | Originals are copied into the engine's object storage; the source's URLs are not referenced afterwards |
| Customers and addresses | Native customers | Passwords are not imported; customers sign in with an emailed code |
| Order history | Native orders, read-only as history | Imported orders carry their original numbers, totals, taxes and statuses as recorded; they are not re-priced and take no stock |
| Stock quantities | Opening balances | Recorded as one opening movement per stock owner at Unassigned ([inventory-operations.md](inventory-operations.md)) |
| Reviews | Native reviews | Including moderation state and media where the source plugin is supported |
| SEO titles, descriptions, canonical and noindex | Native SEO fields | From supported SEO plugins |
| Translations | Markets translations | From supported translation plugins, mapped onto Markets languages |
| Redirects | Native redirects | From supported redirect plugins |
| Tracking ids, feed product-id rules | Channel settings | From supported plugins |

Payment credentials, payment tokens, subscriptions' stored payment methods, plugin settings that have no Merqa equivalent, and WordPress users other than customers are not imported.

## URL continuity

Search traffic and existing links must survive the migration.

- For every migrated product, category, page and post whose public URL changes, the importer writes a 301 redirect from the old path to the new one.
- Redirects the merchant already had in a supported plugin are imported as native redirects. A chain is collapsed to its final target; a loop is skipped with a reason.
- A source path that cannot be mapped is reported in the dry run with its reason, so the merchant can decide before switching the domain.
- After the domain points at Merqa, every old URL that had a public page either serves the equivalent page or answers one 301 to it. This is an exit condition of the Woo migration, measured on a sample of the source's sitemap.

Redirect storage and matching: [storefront-urls.md](storefront-urls.md).

## Finishing

The owner ends a migration explicitly. Finishing destroys the pairing, deletes preview and run state that has no further use, keeps the item outcomes for the merchant's record, and tells the merchant to deactivate and delete the source reader plugin. Abandoning a migration does the same without requiring that anything was applied. Records already imported stay.

## Migration session

The Admin's Migration page drives one session per store through the Admin API (`/api/v1/imports/sessions`, operations tagged `imports` in [admin-api.openapi.yaml](openapi/admin-api.openapi.yaml)). Every operation needs the `settings.manage` permission. The session is the pairing of rule 3 and carries the latest job.

| Step | Operation | Result |
|---|---|---|
| Open | `POST /sessions` | Creates an Ed25519 key pair. The private half is sealed with the instance's `SEALING_KEY` and never leaves the engine; the session shows the public half for the source reader's `MERQA_MIGRATOR_PUBLIC_KEY`. State `pairing`. A store has one session: a second open answers `import_session_in_use`, except that an expired session is replaced. |
| Read | `GET /sessions/current` | HTTP 200 with the session or `{"data":null}` when none exists. |
| Connect | `PUT /sessions/{id}/source` with the site address | One signed read of the source proves the address and the pairing. On success the state is `connected` and any earlier job is discarded; a different address also gets a new source `id`. On failure the session is unchanged and the answer is a source error (below). |
| Preview | `POST /sessions/{id}/preview` | Starts a preview job in state `running`. It replaces a job that is not running. |
| Drive | `POST /sessions/{id}/jobs/{job}/advance`, `/stop`, `/resume` | See "Job status". |
| End | `DELETE /sessions/{id}` | Finishing or abandoning: the session row is deleted with its key, source address and preview. Repeating it is not an error. |

| Session state | Meaning | Exits |
|---|---|---|
| `pairing` | The key exists and no source is connected. | connect → `connected`; end; idle → `expired` |
| `connected` | A signed read of the source succeeded. Jobs can run. | connect again → `connected`; end; idle → `expired` |
| `expired` | The session was untouched for 30 days. Its key, source address and job were destroyed when this was first observed; only the fact remains. Every command answers `import_session_expired`. | end; open replaces it |

Every command except open and end carries the `revision` the client last read and is a compare-and-swap on it: a stale revision answers `import_session_conflict` and changes nothing, and the client reads the session again. This is also the recovery after a lost answer. Each saved change returns the whole session with its new revision and moves `expires_at`.

The source address must be a public HTTPS site address without credentials, query or fragment; a subdirectory install keeps its path. The engine appends the reader's `/wp-json/merqa-migrator/v1/export/<resource>` routes, signs each request as the reader's README describes, sends no cookies and follows no redirect. DNS answers are checked at dial time, so a name that resolves to a private address is refused. Development instances also accept plain HTTP and private addresses.

### Source errors

A failed source read has one stable class. The engine keeps and returns no remote message. On connect the class is the error code with the prefix `import_` (HTTP 422 for `source_url_invalid`, 504 for `source_timeout_failed`, 502 otherwise). During a job it becomes the job's `error_class`.

| Class | Cause | What the owner does |
|---|---|---|
| `source_url_invalid` | The address is not a public HTTPS site address. | Correct the address. |
| `source_connect_failed` | DNS, connection or TLS failed. | Check the address and that the site is up. |
| `source_timeout_failed` | No complete answer within 15 seconds. | Retry; the site may be slow. |
| `source_redirect_refused` | The address answers with a redirect. | Enter the address the site finally answers on (for example with `www`). |
| `source_reader_not_found` | No Merqa Migrator route answers there: the plugin is not active, is too old to have export routes, or the address is not this WordPress. | Install or update the plugin; check the address. |
| `source_pairing_refused` | The reader refused the signature: the public key is missing or belongs to another session, or the two clocks differ by more than five minutes. | Copy the session's public key to the site; check the site's clock. |
| `source_guard_unavailable` | The reader's replay guard directory is not configured. | Set `MERQA_MIGRATOR_NONCE_DIR` as the plugin's README describes. |
| `source_unavailable` | The reader or its database failed, or the site is busy. | Retry. |
| `source_invalid` | The answer is not a page the engine accepts: missing fields, more items than asked, IDs not ascending (for variations, the pair of menu_order and ID must increase), a cursor that is not the last ID, or an unfinished empty page. The whole page is refused. | Update the plugin; report it if it persists. |
| `source_version_mismatch` | The reader refuses the engine's request format. | Update the plugin. |

## Preview

A preview job reads every native export resource of the reader, in this order, 50 records a page: `terms`, `products`, `variations`, `media`, `customers`, `orders`, `reviews`, `content`. It writes no master data. For each resource the job reports its state (`pending`, `running`, `completed`), the number of records read, a breakdown, and up to five sample records. Products and variations show records with a reason first, then ordinary records, preserving source order within each group. Other resources show the first five records.

| Resource | Breakdown by | Sample label and attributes |
|---|---|---|
| `terms` | `category`, `tag`, `brand`, `option_value` | Name; taxonomy, slug, path |
| `products` | Product type, `option_value` (assigned choices), `specification` (lists), `too_many_options`, `too_many_option_values`, `missing_option_values` | Title; type, status, SKU, path |
| `variations` | `variations` (concrete rows after deduplication), `expanded` (rows produced by sources yielding multiple combinations), `variant_any_unexpanded`, `too_many_variants`, `variant_fully_covered` | Title; parent ID, status, SKU |
| `media` | MIME type | File name; MIME type |
| `customers` | — | Email with the local part masked after its first character; registration time |
| `orders` | Status without the `wc-` prefix | Order number; status, currency, total, creation time |
| `reviews` | `approved`, `pending` | No label; product ID, rating, creation time |
| `content` | `page`, `post` | Title; type, path |

Preview temporarily indexes term metadata through the product pages and selection choices through the variation pages. Completed previews retain only samples, issues and counts. They hold no customer name, address or phone number, no review text and no page content. A breakdown counts at most 40 distinct values; further ones count as `other`. Counts are those of the source at the time each page was read.

The preview also lists what the owner should know before migrating. Each issue has a code, the number of records it concerns and up to five of them.

| Issue | Counts |
|---|---|
| `nested_categories` | Categories that have a parent. Each source category becomes one collection, and a parent's collection contains the products of its descendants. |
| `duplicate_term_slugs` | Slugs used by more than one category, tag or brand, once per slug. The sample is the second term found. |
| `products_in_several_category_branches` | Products whose categories do not all lie on one line of the category tree, so the product has no single trail from a root. |
| `term_check_truncated` | Categories, tags and brands beyond the first 10,000. The two checks above cover the first 10,000 only. |

The reader exports no navigation menus, so a category placed under several menu parents is not detected here.

## Job status

A job is one unit of migration work on a connected session. `preview` is the only kind until the write side exists; an import job reports through the same object and the same states. A session shows its latest job.

| Field | Meaning |
|---|---|
| `id`, `kind` | The job and what it does. |
| `state` | One of the states below. |
| `error_class` | A source error class while `failed`; empty otherwise. |
| `started_at`, `finished_at` | `finished_at` is set only when `completed`. |
| `resources` | Per resource: `state`, `count`, `breakdown`, `samples`. |
| `issues` | See "Preview". |

| State | Meaning | Exits |
|---|---|---|
| `running` | Pages are still to be read. | `advance` → `running` / `completed` / `failed`; `stop` → `stopped` |
| `stopped` | The owner paused it. The cursor is kept. | `resume` → `running` |
| `failed` | A source read failed. The cursor is at the last page that was accepted, and `error_class` says why. | `resume` → `running` |
| `completed` | Every resource was read. Terminal. | — |

A command that is not an exit of the current state answers `import_job_state_conflict` and changes nothing. Starting a new job is allowed from every state except `running`.

`advance` does the work: it reads up to ten source pages, or for about eight seconds, then saves the progress in one step and returns. The client repeats it while the state is `running`; nothing runs in the engine between calls, so a job whose page was closed simply waits in `running`. No database transaction or lock is held while the source is read. If a `stop`, another `advance` or an end lands first, the later save fails with `import_session_conflict` (or `import_session_not_found`) and its pages are discarded; the job continues from the saved cursor. A page is counted once: the cursor and the counts are saved together.

## Implementation status

The session, the read-only source reader, the preview and the job status above are implemented in the core `imports` module. The write side (native destinations for catalog, customers, orders, media, reviews, SEO, translations and redirects) follows and implements the same job status. The rest of this document describes the earlier app-bound importers, which are removed with the app platform:

- The original importer ("Signed Bridge operations" below) runs **inside** the merchant's WordPress through the live Bridge and copies plugin values into Merqa-owned Woo metadata. That is a write to the source and depends on the Bridge; it is retired with the Bridge in Wave 2.
- The newer path ("Commerce v2 source pages" below) is the direction this contract takes: a separate, read-only source reader plugin with previews kept in the engine. Today it still authenticates through the Bridge pairing, and several modules wait for a destination that does not exist yet (`catalog`, `markets`, `reviews`).
- Catalog, customer, order and media migration do not exist yet: they need the native master data of Wave 2.

Wave 3 delivers the one-way importer described above: its own temporary pairing, native destinations for every module, catalog, customer, order and media migration, and URL continuity.

## Wave 1 protocol reference

Everything from here to the end of the file is the Wave 1 importer protocol, kept unchanged because the Migration capability and its tests are built against it (the "Mapping and outcomes" table, the "Sources and destinations" table and the reason-code sentences are parsed by tests). It is transitional: where it writes into the merchant's WooCommerce, relies on the Bridge or names an edition, the sections above and the baseline override it.

The Bridge copies source-language values into merchant-owned Woo metadata or manual URL redirects. Storefront rendering only reads the Merqa fields. The first-party Migration app accesses these operations through its installation grant.

| Module | Source | Storage | Plugin reference |
|---|---|---|---|
| search-listings | yoast | Post meta _yoast_wpseo_{title,metadesc,meta-robots-noindex,canonical} and product_cat in wpseo_taxonomy_meta | Yoast SEO 28.9 |
| search-listings | rank-math | Post and term meta rank_math_{title,description,robots,canonical_url} | Rank Math SEO 1.0.283 |
| translations | wpml | WordPress-prefixed icl_translations, icl_strings and WCML settings/price inventory | Documented layout and isolated fixtures below |
| redirects | redirection | WordPress-prefixed redirection_items and group status | Redirection 5.10.1 |
| redirects | rank-math-redirections | WordPress-prefixed rank_math_redirections, one item per source pattern | Rank Math SEO 1.0.283 |

## Signed Bridge operations

All requests are POST JSON to `/merqa/v1/admin/imports/{action}` with the connection's admin signature. Each request supplies module and source as listed above. The connection selects the store. Successful responses are HTTP 200 with `{"data": ...}`. Invalid inputs return 422, missing runs 404, competing starts 409 and storage unavailability 503. Reads use private, no-store caching.

| Action | Additional JSON request fields | Response data |
|---|---|---|
| scan | Optional boolean `overwrite`, default false | Scan result below. |
| start | Optional booleans `overwrite` and `dry_run`, both default false. Optional `retry` is `"failed"` or `{"reason":"template"}` with any documented reason code. | Run status below. |
| stop | Required string `id` containing the run UUID | Run status at the next batch boundary. Already committed changes stay. |
| status | None | Latest run status for this module and source. Before the first run, returns HTTP 404. |
| items | Optional `outcome` and `reason` strings, integer `after` ≥ 0 (default 0), integer `first` 1–100 (default 50) | Ledger page below. |

The scan data has this shape. Every counter is an integer. An empty map is `{}`. `detected` reflects source data and `active` reflects plugin activation. An uninstalled plugin has an empty version string. Only local resource identities, display titles and candidate values enter samples.

```json
{"module":"search-listings","source":"yoast","version":"28.9","active":true,"detected":true,"total":2,"counts":{"titles":1,"descriptions":0,"noindex":1,"canonical":0,"supported_redirects":0,"unsupported_redirects":0,"unclassified_redirects":0},"by_kind":{"product":2},"by_reason":{"noindex":1},"category_counts_unknown":false,"samples":[{"kind":"product","id":"42","title":"Blue shirt","field":"title","value":"Blue cotton shirt"}]}
```

Scan groups structural counts in Woo and examines at most ten candidate fields or patterns for samples. Fewer samples can appear when candidates already have a Merqa value, use an unresolved template or would be skipped. Redirection structural counts cover the stored enabled, match, regex and action flags. A Rank Math row contains serialized patterns. Its array header supplies the estimated pattern count. Unclassified patterns and all per-item outcomes are resolved by the worker. For Yoast, scan and start read the length of the serialized taxonomy option first. Above 4 MiB the synchronous total excludes its categories and `category_counts_unknown` is true. The worker decodes categories during a run. These exceptions keep scan and start within a two-second test budget on the 5,000-item fixtures per source. Per-item work uses the store’s WordPress permalink resolver and the active plugin’s template functions. Custom rewrites and plugin hooks affect both request latency and worker cost.

The status data has this shape. Allowed states are `running`, `stopped`, `failed` and `completed`. Times are UTC RFC 3339. An unfinished run has a null `finished_at`. An infrastructure failure sets `error_class` to `batch_storage`.

```json
{"id":"03f84172-4276-4ef8-b8ea-b3bbd8aa4827","module":"redirects","source":"redirection","status":"running","dry_run":true,"overwrite":false,"total":5000,"processed":50,"outcomes":{"imported":47,"kept":1,"changed":2,"skipped":0,"failed":0},"started_at":"2026-11-29T03:00:00Z","finished_at":null,"error_class":""}
```

Start records the aggregate count and upper source IDs. The cron worker reads source values in cursor order in batches of up to 50, several batches per tick ("Worker" below). There is no preparation phase. A plain start resumes a stopped or failed run with its original options and cursor. An explicitly different dry_run mode begins a new run. A start after completion begins a fresh run. Retries read only the selected identities from the ledger. New relational source IDs beyond the starting bounds wait for the next run. Edits to existing source items and changes to the serialized Yoast map can be observed before their batch. The worker corrects the estimated total when data or serialized cardinality differs, and completes with processed equal to total and to the sum of all five outcomes. An unreadable source cell counts as a failed item. Other items continue.

`dry_run:true` evaluates the same rules and records projected changes privately in Woo. Later batches consult those projections for collisions and redirect chains. The check writes run progress and attention rows without writing storefront metadata, redirects, store revisions or change events. A real run updates or removes the checked rows as it processes each item. A store can run one source per module at once, including check runs. Different modules can run simultaneously. Status polls read one indexed run record independently of source size. Cron advances bounded batches each minute while scheduled. Lock contention can extend wall time.

The ledger page has this shape. Cursor order is ascending internal ledger ID. An empty page has a null end cursor. `id` on a node is always the source ID as a string. Rank Math redirect IDs append a colon and the one-based pattern ordinal.

```json
{"nodes":[{"kind":"product","id":"42","title":"Blue shirt","record_kind":"product","record_id":"42","display_title":"Blue shirt","field":"description","outcome":"skipped","reason":"template","dry_run":true,"error_class":"","updated_at":"2026-11-29T03:00:05Z"}],"page_info":{"has_next_page":false,"end_cursor":85}}
```

The source identity and legacy `title` remain stable. Optional strings `record_kind` and `record_id` identify the actual Merqa Admin record, including a converted collection or an existing manual redirect. A projected redirect has no ID until written. `display_title` is a plain item label, limited to 120 Unicode characters. `language` is the WPML code, and `locale` is its uniquely matched WordPress locale (for example `fr_FR`). `field` continues to identify the specific affected field. Older rows omit the new keys. Readers can present the field and reason without a record link.

Resource kinds are product, page, post, product_cat, merqa_collection and redirect. WPML also uses product_option, product_option_value, metafield_definition, metafield_value, product_variation, product_tag, wpml_schema and wpml_string. The ledger has no row cap. Its key contains store, module, source, kind, source ID and field. A plain imported outcome removes a prior attention row. Every other outcome upserts the item. Display titles have a 120-Unicode-character limit. Error classes contain no raw plugin or database messages. Disconnect and uninstall remove import runs, projections, attention rows and cron schedules. Imported merchant values and manual redirects stay.

## Measured worker cost

On the isolated pwbridge stack, each source held 5,000 items. The signed scan and start timings below include the Bridge request handlers. Five real worker batches imported 250 items per module. The 10,000-item estimate scales that measured worker time and excludes scheduler waits.

| Source | Scan | Start | Resolver calls in scan | Time for 250 writes | Estimated active work for 10,000 |
|---|---:|---:|---:|---:|---:|
| Yoast titles with variables | 47 ms | 68 ms | 10 template calls | 0.586 s | 23.4 s |
| Redirection exact paths | 53 ms | 32 ms | 10 WordPress URL lookups | 0.796 s | 31.8 s |

Both scans returned ten samples. Both starts returned with zero processed.

**Worker.** The cron hook fires once a minute while a run is running. One tick keeps taking batches, each in its own transaction, for up to 20 seconds (`Imports::TICK_SECONDS`, filter `merqa_import_tick_seconds`), then yields until the next tick; a stop is seen at the next batch boundary. Storefront caches are told once per tick that changed something. At the measured cost a 10,000-item run needs two ticks, so about two minutes of wall time on this stack; a store whose own WordPress work is ten times slower needs about ten ticks. Status polling and the platform Jobs heartbeat also wake due cron work.

## Mapping and outcomes

Products, pages and posts receive post meta, collections receive term meta. Product categories use the catalog conversion receipt. WordPress added, updated and deleted post or term metadata hooks feed the same cache marks as merchant edits. Product metadata also enters the ProductChanges journal and EventSources emits product.changed when platform event delivery is configured. The worker flushes storefront cache changes after commit. See [storefront SEO](storefront-seo.md) for fallbacks and [redirect rules](storefront-urls.md) for allowed destinations.

Only explicit per-item values qualify. The active plugin's own function resolves title/description variables. A remaining variable, or a template whose plugin is inactive, is skipped. The starter layout appends an en dash and shop name to every nonblank page title, and shows just the shop name when blank. Import removes a matching trailing separator and shop name. A fallback needs no override. Field limits are 70 and 320 Unicode characters, shortened to the last word boundary that fits or the hard limit for one long word. Existing nonempty overrides and redirects survive unless overwrite is true.

| Outcome | Reasons |
|---|---|
| imported | A value was written without adjustment. No ledger row. |
| kept | kept (existing Merqa value) |
| changed | shortened, code_changed (non-301 converted to 301), fallback (cleared an override equal to the fallback with overwrite) |
| skipped | fallback, template, unsupported, no_collection, source_removed, noindex, canonical, regex, match, disabled, non_redirect, invalid_source, invalid_target, shadows_resource, chain, cycle |
| failed | write_failed (error_class metadata_write or redirect_write), unreadable_source (error_class source_decode). |

## Installation Public API

A platform publisher may request `imports.read` for scan, status and items, and `imports.write` for start and stop. Each action is POST JSON under `/api/public/v1/imports/`. The operation body and the successful `{"data":...}` response are the corresponding signed Bridge shapes above. Only the installation grant supplies the store. The existing credential admission, per-token limits, request receipts and Ops-bound plan feature apply. Both scopes require the member's Settings management permission inside the app. Invalid inputs return 422, a missing run 404, a competing run 409, an absent feature 402 and a revoked credential 401.

When status finds a running run it restores a missing one-minute event. If the event is due, it can ask the site's own wp-cron.php to run asynchronously, at most once per ten seconds per site under ordinary polling. The cron endpoint takes its own lock. A blocked loopback leaves the Jobs heartbeat free to take that lock. Polls never scan source data or run batches inline.

The app's HTTP contract, discovery and CSV format are in [Migration](../../apps/migration/README.md).

## WPML translations

The pair is `translations/wpml`. Discovery, runs, CSV attention export and retries use the same installation and store as other modules. Sending `overwrite:true` is invalid. New category conversion ignores translated terms. Signed catalog reads and public collection lookup also hide historical collections whose conversion receipt still points to a WPML-translated category. The native collection, merchant edits and membership remain intact in Woo. The identity in the ledger is the WPML translation_id (string), native kind and field. An unsupported kind, missing group, unpublished/private translated post or unmapped language never supplies publishable text. Every mapped field slot, including an empty slot, receives one outcome. Unmapped String Translation registrations count as unsupported. An original is the unique row of the same element_type and trid with NULL source_language_code. The original language must match the site's source locale. An indexed icl_languages.code/default_locale mapping takes precedence when present. Otherwise a bare WPML code maps to a market locale only when the base language has one candidate; a region-qualified code must match exactly (case and hyphen/underscore normalized). The source locale participates in ambiguity checks. Configure the target locale in Markets before retrying an unmapped language.

| WPML/WCML source on translated object | Original Merqa target |
|---|---|
| Product post_title, post_content, post_excerpt, post_name | product title, description, short_description, slug |
| Explicit product _merqa_seo_title / _merqa_seo_description, Yoast title/metadesc or Rank Math title/description | product seo_title / seo_description. Conflicting nonempty inputs or unresolved plugin variables require review. |
| Page title, body, slug | page title, content, slug |
| Article title, body, excerpt, slug | post title, content, excerpt, slug |
| Product category term name, description, slug | Original category's converted collection if it exists, otherwise product_cat. The original taxonomy ID is resolved to a term ID. |
| Global pa_* term name | Fan out by original taxonomy ID to product_option_value.name per product and metafield_value.label per definition and source value. |
| Variation fields, attribute term descriptions/slugs and product tags | No matching native field. Variations render their parent/translated terms. |
| Page excerpt, page/post SEO and taxonomy SEO | The native translation field sets have no matching fields. |
| WCML attribute labels | Unique taxonomy registrations fan out to product_option.name or metafield_definition.name for descriptive attributes. Unmatched strings remain inventory only. |
| Registered strings (themes and gettext) | No stable Merqa theme-file/setting or object identity. Count registrations; do not match on text. |
| Prices with currency suffix, currency settings, stock, orders | Inventory/report only for secondary currency price keys. Never import trade data. |

Scan adds `by_language` keyed by WPML code with `{objects,items,locale,action}`. An ambiguous entry also gives `candidates`, the exact configured locales the code matched. Actions are `ready`, `add_market_language`, `ambiguous_language` or `source_language`. Counts are translated group rows and candidate field slots.

`counts.old_urls` counts translated product, category, page and post identities for URL review. Orphaned and unpublished identities can increase this upper bound. `url_examples` gives up to ten local identities and translated slugs, including the WPML language and wordpress_url resolved by the current WordPress installation.

For each example the Bridge gives the current localized storefront alternate in `merqa_url` as a site-relative path and `market` as its market ID. The installation API qualifies it using the serving directory, registered market domains and the store's primary origin. If several storefronts serve the same locale, the scan takes the first eligible storefront alternate. A current native translation of the slug wins over the original slug. A missing destination omits the URL and supplies `merqa_url_reason` (`language_unmapped`, `unpublished`, `no_counterpart`, or `storefront_unavailable` when the platform cannot route the address). A private translated copy contributes to the total but has no public old address to sample.

`url_mode` reports directory, domain, parameter or unknown from the stored WPML setting. On an inactive installation WordPress can return only its current native permalink. For example, a historic `/fr/produit/chemise/`, a French domain’s `/produit/chemise/`, or `/produit/chemise/?lang=fr` could each correspond to Merqa’s `/fr/products/chemise/` on a primary market. Confirm the market domain, handle and translated slug before installing a rule. These are review candidates: determine the old host, site-specific permalink bases, optional default-language directory and query routing before creating a permanent redirect. Merqa’s primary market has an unprefixed default language and a language prefix for other locales. Other storefront markets use a market handle and optionally a language segment. Local manual redirect rules cannot distinguish different source hosts or language parameters. Route those at the old host, then use Merqa path redirects for verified local paths.

`currency_prices` maps observed currency codes to stored regular, sale and effective secondary-price meta row counts combined. wcml_currencies lists configured currency codes, including currencies using only automatic conversion. wcml_multicurrency is the stored enable flag. Currency inventory reads settings documents up to 256 KiB and excludes all amounts and rates. Prices are scan-only inventory.

Kept reasons are `kept` and `translation_conflict`. Skips include `empty_field`, `language_unmapped`, `source_language`, `source_removed`, `unpublished`, `unsupported`, `string_unmapped`, `template`, `seo_conflict` and `slug_conflict`. A corrupt group/schema or unreadable field reports `unreadable_source`; a refused write reports `write_failed`. The frontend can retry by any of these reasons. A successful fill uses the native sanitized value and source digest and enters the normal cache/event path. Imported items have counters and the shared attention-ledger retention rules.

Fixtures model WPML's documented translation and string tables and WCML's product/variation meta keys. Reference family: WPML 5.4 / WCML 5.9 as described in the vendor REST documentation. [WCML 5.6.3 public source](https://plugins.trac.wordpress.org/browser/woocommerce-multilingual/tags/5.6.3/classes/class-woocommerce-wpml.php) also confirms _wcml_settings, enable_multi_currency and currency_options. The paid runtime, undisclosed custom language mappings, custom rewrite hooks and exact indexes of every plugin release have not been certified. [WPML database layout](https://wpml.org/documentation/support/wpml-tables/) and [WCML REST storage](https://wpml.org/documentation/support/wcml-rest-api/). [WPML language URLs](https://wpml.org/documentation/getting-started-guide/language-setup/language-url-options/).

## Tracking IDs to sales channels

Use `{"module":"tracking-ids","source":"plugins"}` for all five Public API operations. The signed Bridge accepts **scan only** for this pair and returns `data.findings`. It reads plugin storage only. A zero result means no settings found in supported plugin storage. Theme snippets, other plugins and the contents of external containers are outside the scan.

Each finding has a kind and a list of `{plugin,active}` sources. Only `gtm` and `meta_pixel` have a public `value`. Repeated public IDs share one finding. Redacted inventory contains one finding per observed configured entry, including direct GA4, Google Ads or other Google tags, AMP, TikTok, Pinterest, other pixels, malformed IDs and server tokens. There is no raw value, token fragment, hash, snippet or arbitrary option payload for those findings. Active means the plugin is active in WordPress. The legacy facebook_config source lists both Meta plugins with shared true and their individual activation flags. The option cannot identify its original writer. Other pixels include the verified PixelYourSite Bing and OpenAI settings.

Scan adds `tracking` with the projected per-finding outcomes, the same fields used by items. `counts` and `by_kind` count findings by kind; `by_reason` counts reasons. A nonblank channel setting equal to the source is kept; a different one is kept with reason `channel_conflict`. Multiple distinct IDs for a destination block automatic selection (`source_conflict`), including disagreement with inactive plugins. An inactive-only candidate is skipped (`inactive_source`). Invalid and unsupported inputs are skipped. Status uses the existing five counters. Conflicts are counted as kept when a destination exists and skipped for unresolved source disagreement. Each item carries the sources, destination `admin_path`, `next_action` and retained `existing_id` when applicable. Redacted reasons include `direct_tag`, `unsupported_pixel`, `server_token`, `unsupported_container`, and `invalid_id`.

Start freshly reads the signed store's inventory. It requires BOTH imports.write and the restricted installation scope `channels.tracking.import`, including for a check. Both map to settings.manage in the app. Old grants require approval of the updated app release. Input has no store selector, destination, ID or token. An overwrite or selected retry is refused (422); check and run again operate on the whole small inventory. Reads require imports.read. After the Woo read the transaction rechecks and locks the token and installation grant. Revocation before the write refuses the import. The platform transaction fills only empty destinations, invalidates Google tag caches on change, records channel write audits, and stores the latest completed report. A dry run saves projections only. Status and matching stop return the latest completed run, 404 before any run or for a different stop ID. Items returns every outcome, with normal filters and cursors. A new explicit run can report a previously imported value as kept. Repeated runs do not rewrite existing channel configuration, increment its revision, dispatch an event or invalidate caches. The latest report belongs to the store. A later run replaces it, store deletion cascades to it, and reinstalling Migration on the same store can read it with a new grant. Errors before commit leave both settings and the prior report intact.

The Migration row must show all source witnesses and activation flags, distinguish existing versus discovered IDs, count skipped settings with reasons, and explain the plugin-only scan even when empty. Use check/import, details and CSV; omit overwrite, partial retry and stop controls. Follow the item's store-relative admin_path. Google displays its saved web container. Meta displays the saved Pixel, disabled delivery and the action to create a new Events Manager token and enter it in the channel. Show this action for a matching saved Pixel only while the channel still needs a token.

A Google import check can return the following scan. The item ID is the validated public identifier when carried; a redacted item has a one-based positional ID in this report. The item title mirrors the public ID or names the redacted kind. Items without a channel destination omit admin_path and next_action. A shared witness has the additional boolean shared.

```json
{"data":{"module":"tracking-ids","source":"plugins","version":"","active":true,"detected":true,"total":1,"counts":{"gtm":1},"by_kind":{"gtm":1},"by_reason":{},"category_counts_unknown":false,"samples":[],"tracking":[{"kind":"gtm","id":"GTM-ABCD","title":"GTM-ABCD","field":"gtm","outcome":"imported","reason":"","dry_run":true,"error_class":"","updated_at":"2026-11-29T08:00:00Z","sources":[{"plugin":"gtm4wp","active":true}],"admin_path":"/settings/customer-events/google-tag-manager","next_action":"none"}]}}
```

A completed Meta import has a durable channel destination and next step. The items page for a one-item run is:

```json
{"data":{"nodes":[{"kind":"meta_pixel","id":"123456","title":"123456","field":"meta_pixel","outcome":"imported","reason":"","dry_run":false,"error_class":"","updated_at":"2026-11-29T08:01:00Z","sources":[{"plugin":"meta-pixel","active":true}],"admin_path":"/settings/customer-events/meta","next_action":"enter_meta_token"}],"page_info":{"has_next_page":false,"end_cursor":1}}}
```

Only the latest committed report is paginated. A fresh scan reads the current channel settings, while items describes the decision at the time of that run. The caps are 1 MiB per named plugin setting and 1,000 findings per inventory. An oversized source refuses the entire scan/import so no channel is selected from a partial inventory.

## Review plugin data

The module is `review-details`. Each source has its own scan and history. CusRev (`cusrev`) and Photo Reviews for WooCommerce (`villatheme`) attach extra fields to native reviews. YITH Advanced Reviews (`yith`) can link its own review post to a native review. Site Reviews (`site-reviews`) uses separate posts and product assignments. Product Reviews Pro (`reviews-pro`) can be identified when installed. Its proprietary field layout is unverified. Hosted Judge.me, Trustpilot, Yotpo, Stamped and Loox reviews require a file export through Reviews.

The scan returns `file_import_services:["Judge.me","Trustpilot","Yotpo","Stamped","Loox"]`. The worker total and `by_kind` count review fields. A local media field includes the review’s attachment set. The scan’s additional `counts.photos`, `videos` or `attachments` count individual source references. For native comment sources, `review_count`, `verified` and `replies` count matching reviews, stored Woo verified flags and already-approved native child replies. For Site Reviews, counts.source_titles, source_responses and source_verified describe product-assigned plugin records destined for file import. Its verification flag identifies a review verified by that plugin. These inventory facts are independent of run progress. Native Woo verified flags and child replies already remain attached to the review. Only verified local attachment IDs qualify. The private media store requires validated private copies. YITH child review posts can supply merchant replies when the parent links to the same native product review, each child belongs to that product and the author may moderate comments. Source approval persists, an existing native reply thread is kept, and hidden fields stay private. Original files, plugin records, Woo approval and existing Merqa fields (including an explicit empty media list) survive every run. No overwrite mode. Samples and item details contain product titles and identifiers. Optional string `product_id` accompanies `record_kind:"review"` and the native review’s `record_id`. Report standalone records without claiming native identity.

Review skip reasons are `review_votes`, `review_criteria`, `review_qa`, `review_external_media`, `review_file_import`, `review_media_limit`, `review_visibility`. Other outcomes reuse the general ledger reasons.

## Google and Meta product IDs

The module/source pair stays `google-offer-ids` / `plugins`. Scan returns `google_ids.feeds[]` with the plugin, destination, name, active flag, rule, language and variation mode. A missing rule denotes an unsupported mapping. The Bridge reads the vendor configuration and evaluates a bounded set of rules against published offers during the scan. The scan calls neither advertising platform. Plugin versions and source files are recorded in the implementation plan (`docs/plan/2026-11-30-product-feeds-ids.md`, deleted; on the `archive/woo-saas-v2` branch).

`google_ids.decisions[]` has one decision per destination with the candidate rule, current and default revisions, outcome, reason and counts. The existing `decision` is the Google summary. `start` and `status` carry `id_decisions` on the run. The origin, scopes and transactional grant recheck follow the existing restricted import. A check writes only its report. A successful apply remembers the candidate even when the merchant keeps their active rule. It records `feeds.import_id_rule` when applying an imported choice.

If both Google and Meta feeds are found and every feed agrees, apply saves the shared rule as the store default. Single-destination evidence updates only that destination and preserves the store default and the other destination. Different rules become independent overrides. Existing conflicting settings stay in place. A replacement uses `"replace":{"destination":"meta","revision":2,"default_revision":1}` from a fresh scan; another merchant edit invalidates that approval. Legacy `overwrite:true` applies only to Google and cannot replace an Admin selection. Items accepts optional `destination` and pages fallback examples for the last run. Item reasons are `offer_id_missing`, `offer_id_duplicate` and `offer_id_taken`, all under skipped. The report stores counts and rules. Products remain in Woo.

See [product feeds](product-feeds.md) for the published ID and collision rules.

Applying destination rules requires `imports.write` and the restricted `channels.feeds.offer_ids` grant. The earlier `channels.google.offer_ids` grant alone can apply only the Google row. For a general apply, the Migration backend sets `all_destinations:true` in the Public API request only when the signed member session has the broader scope. A request without this opt-in or an explicit Meta replacement remains Google-only, even with a broader installation token.

Tracking discovery includes site_verification_google, site_verification_meta, site_verification_pinterest and site_verification_microsoft. Each positive finding uses the existing tracking row shape, the token as id and /settings/domains as admin_path. Merge by name and content. Keep existing pairs, skip inactive-only sources and extra values beyond five per platform. Check projects the same results without changing tags.

## Commerce v2 source pages

The separately installed Migrator exposes `POST /merqa-migrator/v1/page`. It is a server-to-server read, not an installation API or an apply endpoint. Sign the fixed route, store header and exact JSON with the current site's paired v2 admin key, fresh 32-hex nonce and five-minute timestamp. Send only to the verified connection; do not follow redirects. Never send the installation token to WordPress. The signed body binds the verified connection incarnation (`source_id`, distinct from the plugin name), run UUID, module/source pair, exact scopes, and keyset window. The platform must verify the current installation/token scopes and source UUID before signing and again before saving a page. Supported sources are `redirects/redirection`, `redirects/rank-math-redirections`, `search-listings/yoast`, `search-listings/rank-math`, `translations/wpml`, `review-details/{site-reviews,reviews-pro,cusrev,villatheme,yith}`, `tracking-ids/plugins` and `google-offer-ids/plugins`, with both `imports.read` and `imports.write`. Other pairs and all writes are refused by this reader. The platform decodes an answer strictly: a request echo, page or item field this contract does not name refuses the whole page, so a reader cannot attach source content the platform does not check.

Search listings use native keys `product:ID`, `page:ID`, `post:ID` and `product_cat:ID`. `upper` freezes the highest matching post ID; `term_upper` separately freezes the highest matching category ID (omit it on discovery; echo both bounds thereafter). Order is numeric object ID, then fixed field slot: post title, description, noindex, canonical (1–4), then the same category fields (5–8). A positive `position` resumes after that slot at `after`; zero or omitted means the ID is exhausted. Holes or edits below the bounds do not renumber other fields. Duplicate relational metadata uses its first row. Yoast reads only `product_cat` from `wpseo_taxonomy_meta` (4 MiB maximum); a corrupt/oversized map refuses the page rather than silently dropping categories.

Only explicit title and description candidates carry `text` (up to 4 KiB of UTF-8); an item with a reason carries no value. Explicit noindex and canonical are inventory only; invalid cells, unsupported settings, empty fields and unresolved templates carry named reasons. For templates, only the active vendor's own resolver may expand native title, term, separator and site-name variables; custom fields and unknown variables are not evaluated. This is a source preview: category-to-collection mapping, destination fallback, shortening, conflicts and overwrite decisions wait for a real target. No v1 Merqa metadata is input. `POST /api/public/v1/imports/dry-run/{start,advance,stop,resume,status}` uses the same commands and preview-only receipts for each supported pair.

Two `review-details` sources are inventory only. Site Reviews (`site-reviews`) emits one `site_review:ID` / `record` / `review_file_import` per standalone review assigned to at least one product, ordered and bounded by the plugin's review post ID, never a Woo comment ID. Duplicate assignments count once. The reader neither selects nor transmits review bodies, authors, emails or verification flags. Product Reviews Pro (`reviews-pro`) reports only whether WordPress recognizes the installed plugin, including when inactive: one `plugin:1` / `schema` / `unsupported` receipt, never a claimed review count. Neither source has an apply command. Missing sources at discovery and loss mid-run follow the redirect reader's rules below.

CusRev (`cusrev`), Photo Reviews (`villatheme`) and YITH Advanced Reviews (`yith`) preview the extra fields these plugins keep beside reviews. A key names the source object, never an assumed destination: `review:ID` is the native product review comment, `question:ID` a CusRev question, `yith_review:ID` a top-level YITH review post. `upper` freezes the highest matching source ID. Order is source ID, then fixed field slot: title, media, reply, votes, criteria, external_media, qa, record (1–8); a positive `position` resumes after that slot at `after`. CusRev carries title, media, votes, criteria, external_media and qa; Photo Reviews carries media; YITH carries title, media, reply and votes. A usable title, local attachment list or YITH reply thread returns `target_unverified` with a version that only detects a change. Previews never transmit title plaintext, bodies, authors, attachment IDs or files. Versions use HMAC-SHA-256 with material derived from the site's own WordPress secret keys (wp-config constants or the copies WordPress keeps in its options). Rotating those keys makes fields look changed. A site with no usable secret refuses the page with `unreadable_source`. Other reasons include `unsupported`, `source_private`, `review_media_limit`, `review_external_media`, `unreadable_source`, `review_votes`, `review_criteria` and `review_qa`. A YITH post is tied to a native review only when its linked comment is a top-level product review of the product the post records; any other YITH post is one `record` / `review_file_import` item. An object whose fields disappeared after discovery is one `record` / `source_removed` item.

CusRev is the only review source with apply, and only for titles. A candidate requires one title row, a publicly approved top-level Woo review of a published, non-password-protected product, and nonempty single-line plain text of at most 200 Unicode code points after stripping markup and trimming. A nonpublic candidate is `source_private`; other detail fields remain inventory. Only an explicit platform `apply/advance` after a complete preview may add `open_review_titles:true` to the signed source request. Each eligible title then includes `review_title:{product_id,text,witness}`. To bind that opening, the version is HMAC-SHA-256 of `key + "\n" + decimal product ID + "\n" + title UTF-8` under a per-value witness key derived with a domain-separated HMAC of the same bytes using the site's secret. `witness` is the lowercase hex of that per-value key, never the site secret; a preview includes neither it nor the title or product ID. The reader has no write operation. The platform validates every opening and compares the whole page to its saved preview proof without the openings. Changed or missing source items refuse the page. Only an already imported, approved root with the same store, current source, native comment and product can receive an empty title; already filled titles are preserved, and a missing eligible target refuses the page as `target_unavailable` without moving the cursor. The title and version update commit with the checkpoint; no review is created, approved, linked to a purchase or written back to Woo.

Raw CusRev titles over 2,048 UTF-8 bytes are `unsupported`, even if a truncated prefix would normalize to a short title. A nonempty password always prevents the title from leaving the site, including passwords consisting only of spaces. Title apply takes the store's exit lock and checks its phase before and after HTTP; it commits nothing once exit has started.

`tracking-ids/plugins` and `google-offer-ids/plugins` are whole inventories of at most 50 entries, read from exact plugin option keys. Keys are one-based ordinals; `upper` is the entry count, and every version also covers the whole inventory. An inventory above 50 entries, or an oversized or corrupt settings document, refuses the page (`unreadable_source`); a changed entry count mid-run refuses it with `source_changed`. An empty inventory is a completed run with no items, not `source_missing`. A tracking item has the finding kind in `field`, the witnesses in `sources` and, only for a valid GTM container, Meta Pixel or site verification value, the public ID in `text`; every other finding carries its redaction reason and no value. This reader does not fetch the home page, so the `home-head` witness of the signed Bridge scan is absent. A product ID item has `field` `google` or `meta`, and `feed:{plugin,active,rule,variations,language}`: reason `target_unverified` with the canonical rule, or `unsupported` with a null rule. No feed name, account or catalog ID, synced count, product or offer ID is read. The preview stores keys, fields, versions and reasons only.

WPML freezes the highest translated `translation_id` in `upper`, and independent maxima in `wpml_bounds:{strings,prices,settings}`. Omit the latter on discovery; echo it unchanged thereafter. Order by numeric source ID then field slot: the fields in the WPML table above (1–6 in the order listed for that kind), registered string (7), secondary price metadata (8), setting (9). Keys are `kind:ID`. A setting ID is 1 for URL mode, 2 for the multicurrency flag, or 3 plus the zero-based base-26 index of its uppercase three-letter configured currency. This keeps cursors stable across edits. Inventory reports the mode, flag, configured currency codes and one currency code per matching product/variation price row; no rates, amounts, string contents or private option values cross the boundary.

Each translated row gets all native field slots, including empties. A group must have exactly one distinct original of the same type and group; both native objects must exist, with taxonomy IDs resolved through the native taxonomy. WPML's language code and optional declared locale are source evidence only. Neither the WPML default language nor a WordPress locale proves the platform's source or target locale. For an otherwise usable field the preview returns `target_unverified` and a version bound to the source field, language and original identity, never translated text. It cannot claim a destination, a localized URL, an existing translation or a successful import. Private/password-protected content is not a candidate. SEO checks explicit Yoast/Rank Math fields only, not v1 Merqa overrides. Over-64-KiB fields, ambiguous metadata or corrupt source data require review. Registered strings, unsupported kinds and WCML inventory are reason-only receipts. No WPML apply command exists.

Rank Math stores several source patterns in one row. Its keys are `row:ordinal` (one-based); the page's `after` is the row ID. When that row has more patterns, the page returns `position`, the last consumed ordinal. Pass the same positive `position` in the next signed request to continue within the row. Omit it after a complete row. A corrupt or oversized serialized list (over 64 KiB) yields one `unreadable_source` item without exposing its contents.

Redirect page example: `{"source_id":"594aed89-7d89-4730-b41c-65c30fd52bf9","run":"fce9fc90-3e8e-4278-84a7-492753b69921","module":"redirects","source":"redirection","scopes":["imports.read","imports.write"],"after":0,"upper":null,"first":50}`. The initial read captures the maximum source ID; subsequent reads keep the same bounds. Cursor order increases strictly and pages have 1–50 slots. Local table names always use the site's WordPress prefix. A missing source at discovery yields `source_missing`; loss mid-run refuses the page, not successful completion. An inactive plugin's remaining rows are still source data. An unreadable cell yields `unreadable_source` for that ID, not partial source values. Redirect rows contain only source key, field, digest version, reason, and for a candidate its exact source path, destination and code. A candidate is not a committed redirect; collision and target validation belong to the eventual PG destination. No source content, raw SQL or installation credential belongs in a dry-run receipt.

For a platform dry run, `start` fixes the source UUID and upper bound without consuming any rows. `advance` reads at most 50 items. `advance`, `stop` and `resume` must address the current run and revision. Losing an acknowledgement requires reading the current status before continuing. A stopped/failed run resumes at its saved cursor. A concurrent stop invalidates an in-flight page, even if a resume already made the run active again. The platform commits the cursor, revision and item receipts together after the network read, never while holding the connection or grant locks across HTTP. Starting again after completion or after reconnecting discards only old preview state. Revoking the installation removes the preview; neither this cleanup nor plugin uninstall can delete any applied business write or its destination's idempotency record.

When an active source page fails, the run keeps its cursor. A missing vendor table records `source_missing`; unreadable source settings that prevent evaluating the whole page record `unreadable_source`. Other failures record `source_unavailable`. The run never stores remote error messages.

### Sources and destinations

Every pair has a preview. Apply exists only where the destination already lives in platform PostgreSQL. A pair without a destination names what it waits for and refuses every `apply/*` command with 422; the platform never writes to a stand-in destination, and a preview is not an import. The platform and the Migration app both enforce this table.

| Module | Source | Destination | Additional grant | Waits for |
|---|---|---|---|---|
| `redirects` | `redirection` | `redirects` | | |
| `redirects` | `rank-math-redirections` | `redirects` | | |
| `search-listings` | `yoast` | | | `catalog` |
| `search-listings` | `rank-math` | | | `catalog` |
| `translations` | `wpml` | | | `markets` |
| `review-details` | `cusrev` | `review_titles` | | |
| `review-details` | `villatheme` | | | `reviews` |
| `review-details` | `yith` | | | `reviews` |
| `review-details` | `site-reviews` | | | `file_import` |
| `review-details` | `reviews-pro` | | | `unsupported` |
| `tracking-ids` | `plugins` | `channel_settings` | `channels.tracking.import` | |
| `google-offer-ids` | `plugins` | `feed_id_rules` | `channels.feeds.offer_ids` | |

`catalog` is the platform's own product, page, post and collection identity with its listing fields (Commerce v2 P3). `markets` is the published market and locale directory those translations attach to (P3). `reviews` means a verified destination mapping is still required for the source's fields; media and reply bodies never leave the site through this reader. `file_import` sources are standalone records the merchant exports and imports through Reviews. `unsupported` has no verified source layout. Product ID conflict counts wait for a platform product source and stay zero.

Every dry-run and apply response carries the row's `target` and `waits_for` (one of them is an empty string). `dry-run/status` and `apply/status` add `preview:{items,ready,by_reason}` counted from the saved receipts of the current run: `items` is every recorded field slot, `ready` those without a reason, and `by_reason` the count per named reason, including `target_unverified` for a usable source value without a verified destination row. The counts describe the preview; an apply does not change them.

### Applying a preview of redirects

`POST /api/public/v1/imports/apply/start` accepts `{module,source,id,revision}` for a **completed redirect preview**. It rewinds that run to its first page without writing a redirect. `apply/advance` explicitly authorizes one page; `apply/status`, `apply/stop` and `apply/resume` follow the preview commands' scopes and revision rules. Neither a dry-run command nor a search-listings run can write redirects. A fresh preview may replace a stopped or failed apply. No command accepts candidate values, a target version or an overwrite flag from the caller.

Each preview page records a digest over its ordered keys, versions, reasons, values and ending cursor, not the values themselves. Apply reads the same signed window and compares the whole digest; a changed, inserted or removed item refuses that page (`source_changed`). The redirect namespace revision is pinned at preview discovery and advanced only by this run's own commits. A target edit (`target_changed`), an invalid or occupied source, or a chain refuses the entire page. Unknown route occupancy is retryable (`target_unavailable`); until the P3 authoritative resolver is available it is never treated as vacant. Fix conflicts and start a fresh preview. Prior committed pages remain in place.

Source items carrying a skip reason create no redirect. New candidates create ordinary manual 301 redirects under the PG editor's rules, including conversion of supported non-301 source codes. One transaction commits the page, its checkpoint, the redirect revision, one cache invalidation if rows changed, and destination replay keys for each imported `(store, verified source, plugin, key, field, version)`. Replaying within the editor's one-week receipt window cannot recreate a merchant-deleted row, including after reinstall or a new preview with different page boundaries. After expiry a new explicit import still never overwrites an existing redirect. Uninstall removes the preview and progress, not redirect rows or their destination receipts.

### Applying a previewed plugin inventory

`apply/{start,advance,stop,resume}` also accept `tracking-ids/plugins` and `google-offer-ids/plugins`. Besides `imports.read` and `imports.write`, the token and installation must hold `channels.tracking.import` or `channels.feeds.offer_ids` respectively; the grant is locked again in the committing transaction. The legacy `channels.google.offer_ids` grant cannot apply here. Apply rereads the single signed page and compares its digest with the preview; any difference fails the run with `source_changed` and writes nothing.

One transaction then applies the existing channel rules above and replaces the store's latest report, which `status` and `items` of the same module return. Tracking fills only empty destinations, with the same conflict, inactive-source and verification-limit outcomes and audit rows. Product IDs use plugin evidence only: there is no Merchant Center sample and no evaluation against products, so the report's clean and fallback counts are zero until a product source is available to the platform. A rule shared by Google and Meta feeds becomes the store default; single-destination evidence changes only that destination; an existing different rule or a merchant selection is kept (`channel_conflict`). There is no overwrite or `replace` on this path. Replaying or running again never rewrites a saved setting.

## Durable Woo object receipts

A committed page records each source object's native target type and ID, SHA-256 content digest and update time in `commerce.migrator_receipts`. Source object keys must distinguish source sites and resource namespaces even when their numeric IDs overlap. Closing the pairing clears the run reference. Whole-store export includes these mappings in `migrator-receipts.json` without the pairing or its credentials.


A connected session accepts `POST /api/v1/imports/sessions/{id}/write` with its current revision. The response includes a queued write job. River consumes signed source pages and commits the target writes, receipts and next checkpoint in a single transaction. Status exposes `counts`, `amounts_by_currency`, `public_urls` and `covered_urls` in the job report. Stopping a write leaves its committed prefix in place and the job becomes cancelled. A new write reuses the saved target IDs. A target transaction failure returns the public class `target_write_failed`.

A record the store cannot take is skipped, and the job still completes: the report's `skipped` maps `<resource>/<source id>` to a reason and `<resource>_skipped` counts them. `slug_exists`: a product, term or content entry whose address the store already uses. `email_exists`: a customer whose email address belongs to another customer of the store; the report does not repeat the address. `parent_skipped`: a record of a skipped product. One customer holds an email address. A source customer written for the first time whose address a customer registered in the store already holds becomes that customer: name and phone follow the source, the marketing consent and the creation time the store recorded stay. A customer that an earlier source record became is never adopted by a second one.


### Native Woo attributes

Signed terms carry taxonomy_label, taxonomy_orderby and term_order from Woo attribute taxonomies and termmeta. Only matched WCML taxonomy label translations may accompany terms. No arbitrary registered string contents are exported. Attribute archive paths count as uncovered. Product attributes follow source position. Variable axes use term names ordered by Woo or trimmed custom values separated by pipes. Other attributes become custom list.single_line_text_field specifications with visibility unioned across products in the same import. New public definitions follow the last product specification position in encounter order. Hidden definitions have no position. Importing again preserves existing settings and order. Default selections are ignored. Preview and write counts use `option_value` and `specification`. Variations claim combinations in ascending Woo menu_order, then ID, including across pages. Empty selections expand only to unclaimed combinations with copied price and stock. Only the first remaining row carries the SKU. Explicit choices have no priority. A fully covered source variation creates no row, appears under variations/<source ID> with reason variant_fully_covered, and its receipt points to the owner of its first combination for historical order lines. Both preview and write apply the 2048 limit after deduplication. Products drafted by these limits contribute neither a URL nor a covered URL. Preview counts expanded rows. More than three options (`too_many_options`, names included), 100 values per axis or 2048 variants require draft review. Excess wildcard expansion (`variant_any_unexpanded`) retains a private representative with the first allowed selections while capacity remains. Once full, additional variants count as `too_many_variants` and are skipped. The preview keeps source counts separate from these breakdowns.

The report lists omitted axes under `skipped["options/<product ID>"]` with the reason and axis names. Omitted expansions use `skipped["expansion/<variation ID>"]` and identify the product in detail. `counts.variations` includes all created rows. `specification_labels_unmapped` counts only labels without a unique taxonomy match. Other unmatched registrations remain in the WPML string inventory. A term receipt uses the source site, taxonomy ID and product ID, with target type `product_option_value` or `metafield_value`. Historical orders keep pointing to the first expanded row.
