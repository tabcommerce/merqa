# Migration in

Bringing an existing store into Merqa. Migration in is **one-way, read-only and removed when done**: the importer reads a source store and writes the engine's own PostgreSQL master data. It never writes back to the source, never keeps a connection after the migration, and is not a synchronization channel. Baseline rules: [README.md](README.md) "Standalone baseline".

Sources are WooCommerce (native REST v3) and Shopify (read-only Admin GraphQL).

## Shopify sessions

Open a session as usual. PUT the canonical HTTPS myshopify.com URL and
a write-only `shopify` object containing `client_id` and `client_secret` with
the revision to the source endpoint. The server uses the client credentials
grant for an installed app owned by the shop's organization. It checks granted
scopes on every exchange and obtains a new token before the old one expires.
A successful shop and permission check atomically replaces the pending connection with sealed app credentials, shop origin, access token and expiry.
It returns `source_kind: shopify` without a pairing key and clears
any old preview. End the session to change back to WooCommerce. A Shopify write
requires a completed preview of that connection. Both connection and write
start reject mismatched shop currencies with HTTP 422 and
`import_currency_mismatch`. Prices are copied without currency conversion.
The Shopify-only `menus`
resource imports three levels of navigation as editable links. Links to the
source shop become relative paths. Incompatible menus are skipped as a unit
with reason `unsupported_menu`. The opaque pagination cursor
is private job state. Reconnecting the shop requires a fresh preview.
Automatic token renewal preserves the cursor.

See [the Shopify migration guide](../../docs/self-hosting/shopify.md) for the
supported resources, permissions, and limits.

## WooCommerce authorization

A missing or invalid HTTPS Admin callback origin returns HTTP 422 with `import_admin_https_required`. No grant is created. The owner must open a publicly reachable HTTPS Admin before authorizing WooCommerce.

After a store manager submits the site address, redirect to the returned `authorization_url` on that site's `/wc-auth/v1/authorize` endpoint. Request only `read`. Woo POSTs JSON to the configured HTTPS Admin origin at `/api/v1/imports/woo/callback`. A single-use random `user_id` binds the callback to the sealed site and session for 15 minutes. The callback checks the keys against the selected site's orders endpoint before committing with revision check. The browser returns to `/settings/migration` and reloads the session. A browser return never grants access. Finish by revoking the key in WooCommerce.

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
| Product gallery images | Native media | Originals are copied into the engine's object storage; the source's URLs are not referenced afterwards |
| Customers and addresses | Native customers | Passwords are not imported; customers sign in with an emailed code |
| Order history | Native orders, read-only as history | Imported orders carry their original numbers, totals, taxes and statuses as recorded; they are not re-priced and take no stock |
| Stock quantities | Opening balances | Recorded as one opening movement per stock owner at Unassigned ([inventory-operations.md](inventory-operations.md)) |
| Reviews | Native reviews | Native review text, rating, verification and moderation state |
| SEO titles and descriptions | Native SEO fields | Public pages, best effort |

| Existing redirect rules | Separate CSV import | Private plugin rules are not available through Woo REST. |


Payment credentials, payment tokens, subscriptions' stored payment methods, plugin settings that have no Merqa equivalent, and WordPress users other than customers are not imported.

## URL continuity

Search traffic and existing links must survive the migration.

- For every migrated product, category, page and post whose public URL changes, the importer writes a 301 redirect from the old path to the new one.
- Import existing redirects separately. Private plugin data, multilingual relationships and SEO configuration are not reconstructed.
- A source path that cannot be mapped is reported in the dry run with its reason, so the merchant can decide before switching the domain.
- After the domain points at Merqa, every old URL that had a public page either serves the equivalent page or answers one 301 to it. This is an exit condition of the Woo migration, measured on a sample of the source's sitemap.

Redirect storage and matching: [storefront-urls.md](storefront-urls.md).

## Finishing

End the session to destroy the sealed credentials and preview. Revoke the REST API key in WooCommerce.

## Migration session

The Admin's Migration page drives one session per store through the Admin API (`/api/v1/imports/sessions`, operations tagged `imports` in [admin-api.openapi.yaml](openapi/admin-api.openapi.yaml)). Every session command needs the `settings.manage` permission. The session is the pairing of rule 3 and carries the latest job.

| Step | Operation | Result |
|---|---|---|
| Open | `POST /sessions` | Start in `pairing`. Only one active session is allowed. |
| Read | `GET /sessions/current` | HTTP 200 with the session or `{"data":null}` when none exists. |
| Connect | `PUT /sessions/{id}/source` | Begin Woo authorization. Only this response includes the authorization URL. A new attempt invalidates the previous one. |
| Preview | `POST /sessions/{id}/preview` | Starts a preview job in state `running`. It replaces a job that is not running. |
| Drive | `POST /sessions/{id}/jobs/{job}/advance`, `/stop`, `/resume` | See "Job status". |
| End | `DELETE /sessions/{id}` | Finishing or abandoning: the session row is deleted with its key, source address and preview. Repeating it is not an error. |

| Session state | Meaning | Exits |
|---|---|---|
| `pairing` | Waiting for authorization. | connect → `pairing`, valid callback → `connected`; end; idle → `expired` |
| `connected` | An authenticated read of the source succeeded. Jobs can run. | connect Woo again → `pairing`; end; idle → `expired` |
| `expired` | The session was untouched for 30 days. Its key, source address and job were destroyed when this was first observed; only the fact remains. Every command answers `import_session_expired`. | end; open replaces it |

Every command except open and end carries the `revision` the client last read and is a compare-and-swap on it: a stale revision answers `import_session_conflict` and changes nothing, and the client reads the session again. This is also the recovery after a lost answer. Each saved change returns the whole session with its new revision and moves `expires_at`.

The source must be a public HTTPS site without credentials, query or fragment. Keep subdirectory paths. Send HTTP Basic credentials only to fixed Woo REST endpoints. No redirects. WordPress REST, public pages and sitemaps receive no credentials. Private sources are development-only.

### Source errors

A failed source read has one stable class. The engine keeps and returns no remote message. On connect the class is the error code with the prefix `import_` (HTTP 422 for `source_url_invalid`, 504 for `source_timeout_failed`, 502 otherwise). During a job it becomes the job's `error_class`.

| Class | Cause | What the owner does |
|---|---|---|
| `source_url_invalid` | The address is not a public HTTPS site address. | Correct the address. |
| `source_connect_failed` | DNS, connection or TLS failed. | Check the address and that the site is up. |
| `source_timeout_failed` | No complete answer within 15 seconds. | Retry; the site may be slow. |
| `source_redirect_refused` | The address answers with a redirect. | Enter the address the site finally answers on (for example with `www`). |
| `source_reader_not_found` | Missing REST route | Check the site URL and REST availability. |
| `source_pairing_refused` | Authorization failed | Connect again with read permissions. |
| `source_unavailable` | The reader or its database failed, or the site is busy. | Retry. |
| `source_invalid` | Invalid REST page | Check site responses and pagination. |


## Preview

A preview job reads every native export resource of the reader, in this order, at most 50 records a page: `terms`, `products`, `variations`, `media`, `customers`, `orders`, `reviews`, `content`. It writes no master data. For each resource the job reports its state (`pending`, `running`, `completed`), the number of records read, a breakdown, and up to five sample records. Products and variations show records with a reason first, then ordinary records, preserving source order within each group. Other resources show the first five records.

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

`advance` does the work: it reads up to ten source pages, or for about eight seconds, then saves the progress in one step and returns. For previews this budget includes the initial sitemap scan. The server saves the scan and complete pages before its request deadline. A page interrupted by the remaining budget retries on the next advance. A page that times out even with a fresh budget reports a source timeout. The client repeats it while the state is `running`; nothing runs in the engine between calls, so a job whose page was closed simply waits in `running`. No database transaction or lock is held while the source is read. If a `stop`, another `advance` or an end lands first, the later save fails with `import_session_conflict` (or `import_session_not_found`) and its pages are discarded; the job continues from the saved cursor. A page is counted once: the cursor and the counts are saved together.

## Durable Woo object receipts

A committed page records each source object's native target type and ID, SHA-256 content digest and update time in `commerce.migrator_receipts`. Source object keys must distinguish source sites and resource namespaces even when their numeric IDs overlap. Closing the pairing clears the run reference. Whole-store export includes these mappings in `migrator-receipts.json` without the pairing or its credentials.


A connected session accepts `POST /api/v1/imports/sessions/{id}/write` with its current revision. The response includes a queued write job. River consumes native REST pages and commits the target writes, receipts and next checkpoint in a single transaction. Status exposes `counts`, `amounts_by_currency`, `public_urls` and `covered_urls` in the job report. Stopping a write leaves its committed prefix in place and the job becomes cancelled. A new write reuses the saved target IDs. A target transaction failure returns the public class `target_write_failed`.

A record the store cannot take is skipped, and the job still completes: the report's `skipped` maps `<resource>/<source id>` to a reason and `<resource>_skipped` counts them. `slug_exists`: a product, term or content entry whose address the store already uses. `email_exists`: a customer whose email address belongs to another customer of the store; the report does not repeat the address. `parent_skipped`: a record of a skipped product. One customer holds an email address. A source customer written for the first time whose address a customer registered in the store already holds becomes that customer: name and phone follow the source, the marketing consent and the creation time the store recorded stay. A customer that an earlier source record became is never adopted by a second one.


### Native Woo attributes

Woo REST attributes supply their display names, order, visibility, variation flags and option values. A global attribute uses its ID and a local attribute its name. Missing selections in a native variation mean any value. When combinations overlap the first variation in menu order wins. Products exceeding option or variant limits require draft review.

### Public pages and coverage

WooCommerce supplies product permalinks and Store API category permalinks. WordPress supplies published pages and posts. Same-site HTML reads extract titles and descriptions, with Open Graph fallbacks. A noindex directive, missing public path or failed page read holds the record for review. Private plugin tables are out of scope. System pages stay in draft. Canonical differences and language links appear as counts for manual review.

The preview checks at most 2,000 same-site sitemap paths from up to ten XML documents against source records. The content breakdown reports the sample and unmatched paths, or an unavailable inventory. This is separate from the write report, which counts aliases and direct matches in Merqa. Check actual redirects after the domain switch.
