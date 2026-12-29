# PostgreSQL schema

`migrations/000001_initial_standalone.up.sql` creates the store database from an empty PostgreSQL 18 database. It creates the native commerce master tables, their foreign keys and sequences, the service tables still in use, and the initial control rows. River and Watermill initialize their own storage through the migrator.

Native tables live in `commerce`. The database belongs to one instance. Its UUID lives in `public.store_identity`, whose boolean primary key permits a single row. The migrated template has no identity row. Startup reads the identity and compares it with `MERQA_STORE_ID` when configured. Business tables use their native keys. The table inventory in [the architecture guide](../ARCHITECTURE.md#table-inventory) and the [merchant export inventory](../packages/contracts/merchant-admin.md) describe their ownership and portability. The role scripts under `roles/` define service access. Payments uses its own role.

## Development

- `pnpm test:db` prepares the worktree's embedded test database.
- `pnpm db:migrate` applies migrations to the configured databases.
- `pnpm db:schema` writes the SQLc schema from the migrated test database. Set `PROJECTW_TEST_DSN` to the embedded DSN to dump that database. The PostgreSQL client tools must match the server major version.
- `pnpm sqlc` regenerates queries and models.

The baseline down migration removes the store's data and schema objects. Shared PostgreSQL extensions remain installed. Tests clone a migrated database, including its public and commerce schemas.

## Released migrations

`db/migrations.sum` freezes both directions of each released migration. Add subsequent versions consecutively with a matching up/down pair. Run `node scripts/ci/check-migrations.mjs` to validate the history and `node scripts/ci/check-migrations.mjs --freeze VERSION` to freeze a verified version.

The freeze marker protects the released prefix against the Git merge base. For each schema change, reserve the next number with the integration lane, add the up/down pair, update `schemaversion.Head`, and freeze it in the same change. The up file runs inside a single transaction. Keep transaction control outside the file. Destructive changes require a leading `-- previous-release:` reference. Register new tables in the architecture and merchant export inventories and update grants with their objects. State what rolling the migration back does in `services/db-migrator/internal/bootstrap/reversibility.json` (below); a migration without an entry fails check-migrations and the migrator's tests.

Back up the store, stop the old server, run `migrate up`, then start the new server. Startup checks the clean database version against the binary. After a failed append, the migrator rolls back the transaction and restores the previous clean version under the migration lock. If rollback cannot be confirmed, it reports failure and retains the dirty version for recovery. After a successful migration followed by a failed startup, restore the pre-upgrade backup before restarting the old image. Down migrations are for development and tests.

## Rolling a version back

`merqa-server migrate check-down` reports what rolling the schema back would do, without doing it. It changes nothing and takes no lock.

```
merqa-server migrate check-down <steps>                  # from the database's version, <steps> migrations back
merqa-server migrate check-down --to <version>           # from the database's version down to <version>
merqa-server migrate check-down --from <version> ...     # from a stated version; no database is read
```

Without `--from` it reads the version from `POSTGRES_DSN`; a dirty version is an error (exit 1). `MIGRATIONS_DIR` is the directory `migrate down` would run from. Run it with the release that applied the migrations: an older release does not know the newer versions and answers `unknown_migration`.

The answer for each migration is what its author stated in `services/db-migrator/internal/bootstrap/reversibility.json`, which is built into the binary. It is written by hand with the migration and never derived from the SQL:

| Field | Meaning |
| --- | --- |
| `down` | The down file returns the schema the previous version runs on. `false`: there is no way back but a backup |
| `down_loses` | Data written under this version that the down discards (a dropped table or column, rows it deletes) |
| `up_loses` | Data or original values the up deletes or overwrites and the down does not restore |
| `note` | Additional context about the rollback |

Standard output is one JSON line, newest migration first, the order `migrate down` runs them in:

```json
{"from":27,"to":25,"verdict":"down_loses_data","lossless":false,"migrations":[
 {"version":27,"name":"primary_domain_guard","known":true,"down":true,"loses_data":false,"down_loses":[],"up_loses":[],"note":""},
 {"version":26,"name":"drop_code_injection","known":true,"down":true,"loses_data":true,"down_loses":[],"up_loses":["public.storefront_code_injection: …"],"note":""}]}
```

| Exit | `verdict` | Meaning |
| --- | --- | --- |
| 0 | `lossless` | Every migration of the range has a down and none loses data; also when the range is empty |
| 12 | `down_loses_data` | Every migration has a down, and at least one loses data: `down_loses` and `up_loses` name it |
| 13 | `no_down` | A migration of the range has no down, or its down file is missing from `MIGRATIONS_DIR` |
| 14 | `unknown_migration` | A version of the range is not described by this binary or has no files (`known: false`) |
| 2 | | Wrong arguments, or a target above the current version |
| 1 | | Any other error; no report |

The report is printed for 0, 12, 13 and 14; the worst finding of the range decides. `lossless` says the down keeps the store's data. It does not say the previous release is the right one to start afterwards: that is the release the migration's `-- previous-release:` line names. On a merchant's own server the way back stays the backup (docs/self-hosting/upgrade.md).

## JIT

Store sessions run with `jit=off` (a start-up parameter of the service pools), the Compose PostgreSQL starts with `-c jit=off`, and `commerce.recompute_collection_members(bigint[],bigint[],uuid)` carries `SET jit TO off` (migration 21). The planner prices that function's query in the hundreds of millions on a store of any size, so with JIT on PostgreSQL spent about 0.9 s compiling it for a few milliseconds of work on every product save. A new SQL function with a plan that large takes the same `SET jit TO off`; measure a query on a PostgreSQL built with LLVM and `jit=on`, the embedded test server has no JIT. Migration 24 rewrote the function and added `commerce.collection_member_matches`; both keep `SET jit TO off`.

## Collection positions

`commerce.collection_products.position` is an ordering key, not a rank: read members with `ORDER BY position, product_id` and never as "the n-th product". Since migration 24 the positions of a collection are spaced 1024 apart, so that saving a product writes only that product's rows: `commerce.recompute_collection_members` called for up to 32 named products checks each product against its neighbours, finds its place by a binary search over the stored positions (index `collection_products_position`) and takes the midpoint of the gap. It respaces one collection only when a gap has run out. A call for all products (`{0}`) or for more than 32 compares the whole membership and leaves stored positions alone while they already give the right order. Rows written by anything else (a restore keeps the exported positions) need no spacing; the first insert into a dense run respaces that collection once.

The function returns the rows it wrote. The point path does not re-rank other products' rows in the collections it touches; a full recompute does.

## Order list

`AdminOrders` counts the matching orders only up to a limit the caller passes (`count_limit`, in the API 10,000 past the requested page, rounded up to the next 10,000) and reads line and shipment summaries for the rows of the page only. The API reports `total_more` / `total_count_more` when the limit was reached. The API runs this statement without a cached plan (`QueryExecModeDescribeExec`): its optional filters make the generic plan scan every order. Indexes `orders_created` and `orders_state_created` serve the newest-first walk and `orders_disputed` the disputed-orders read.

## Store currency decimals

`commerce.store_settings.price_decimals` is written with the currency: `store init --currency` and the Admin's setup write the currency's ISO 4217 places (EUR 2, JPY 0, KWD 3), and the settings form writes the owner's choice. Migration 20 filled it for stores set up earlier: the places their default market already carried, else the currency's. A row that names no currency keeps `NULL`, which every reader takes as USD with two places.

## Unique keys

Two keys were added after stores already held data (migration 12). Both are partial indexes, so rows without the value are unconstrained.

- `customers_email_key`: one customer per address, compared in lower case, for customers with an address. The migration stops before any change when two customers share an address and names the address and the customer ids. Decide which customer keeps it, move the other's orders and addresses if they are the same person or change the other's address, then run `migrate up` again. The migration does not merge customers: an account binding and order history follow the row. Services answer a late collision as a taken address (Admin 409 `customer_email_taken`, Storefront its ordinary invalid-address answer). An import adopts a customer who registered in the store with the address and skips a record whose address another customer holds (`email_exists`).
- `content_entries_slug_key`: one page and one blog per handle, one article per handle within its blog, for entries with a handle. The migration keeps the handle on the oldest entry and renames each other entry to `<handle>-<id>`, raising its version; the renamed entries are the rows whose handle ends in their own id. Admin answers a collision with 422 `slug_taken`; an import skips the row as `slug_exists`.

## Owner-less rows

A metafield document (`commerce.native_metafield_documents`) names its owner by kind and id, so no foreign key removes it. A row trigger on `products`, `product_variants`, `content_entries` and `customers` deletes the store's document with its owner, clears the receipts that would replay it and gives its quota back to `commerce.extension_usage`. The trigger takes the custom-data lock every custom-data command holds, so a patch and a delete of the same owner run one after the other. `commerce.custom_values_bytes` is the quota size of a document: the length of the compact JSON the API charges.

## Stock status

`commerce.products.stock_status` and `commerce.product_variants.stock_status` are required and hold `instock`, `outofstock` or `onbackorder` (migration 22). A row that names none is `instock`. An item that tracks its own stock is stored with the status its quantity gives it: `instock` above zero, else `onbackorder` when backorders are allowed, else `outofstock`. Writers settle the value in `products.settledStockStatus`; a status from an import source that is not one of the three is dropped.

## Physical replenishment

Migration 41 adds store-local purchase plans, immutable versions, contracts,
consent evidence and a cycle ledger. Existing purchases confer no authorization.
Only the payment role reads reusable provider references. No process may rewrite
a settled cycle or revive a cancelled contract. The four store controls start
disabled. Restoring an archive independently quarantines renewal even after
ordinary outbound delivery reopens. Reconcile the original writer, merchant
records and cancellations before any future reauthorization.

## Shared images

The library owns the URL, dimensions and default alt text. Product galleries use
`commerce.product_media` in position order. The first entry is the cover. A variant
may select only a file in its parent gallery. Removing the association clears that
selection without deleting the file. The database refuses deletion of an image
used by a gallery, a brand, a collection, an editorial cover, a store image setting,
a swatch, a typed file metafield or a current theme document. Unlink the resource
first. Historical order lines, theme revision history and literal URLs in HTML are
independent. Theme assets have their own lifecycle. A theme document stored only
in object storage blocks deletion until its bytes match the active manifest and its
image references have been indexed.

Migration 78 captures the current form definition. Existing answers use revision
zero, preserving the original keys without guessing historical labels. Downgrading
loses those version links and requires the upload and cleanup queue to be empty.

Migration 81 derives SHA-256 digests from frozen question sets. Revision zero
has an empty digest. Restore checks both current and historical definitions.
A change in storage identity or ten failed attempts pauses media cleanup for
[operator review](../packages/contracts/merchant-media.md#cleanup-review).
Resolve all paused operations before downgrading migration 81.

Migration 60 keeps the first occurrence of each file, appends variant-only images
and matches URL-only images to unique library images. It registers unmatched URLs
without fetching them. Both upgrade paths check all five image owners before
running migration 60. A malformed gallery or an entry with neither a known file
nor a usable URL stops conversion. Repair the original reference on the offline
copy, repeat the audit and retry. If a previous binary already discarded a
reference, compare with the pre-60 backup before deciding how to restore it.
Linked files take precedence over embedded data, including custom alt text.
Downgrading rebuilds snapshots from current files and keeps newly registered files.
Back up before upgrading to preserve the original snapshots.

### Migration lineage at version 60

The released sequence uses shared media at 60 followed by order annotations
through business orders at 61–72. A pre-release sequence started with order
annotations at 60 and ended at 71 without shared media. Never use a numeric
version alone to upgrade or roll back such a database. The migrator refuses
that sequence before applying a step. Keep the original backup and binaries.
Only convert a verified offline copy using the exact missing shared-media
migration, then compare the resulting schema to the corresponding clean
installation and reconcile images and order data before adopting it.
Never force the version to skip a missing migration.

### Offline commerce reconciliation

On an isolated, stopped copy, compare the source migration manifest with its
release and keep the backup intact. Run the following against the copy before
and after the upgrade. The report contains aggregate counts, exact decimal
totals grouped by transaction currency and precision, and inventory by
location. No connection defaults are used in this example.

```sh
psql "${MERQA_OFFLINE_DSN:?set the isolated copy DSN}" -X -v ON_ERROR_STOP=1 \
  -c 'BEGIN TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY' \
  -f db/commerce-audit.sql -c 'ROLLBACK'
```

Expect one row, a recognized journal and an unchanged `facts` object. Stop
on missing or extra rows, a dirty or unrecognized history, or unexplained
differences. Reconcile each `review` count against the underlying receipts
and unfinished commands before resuming writes. The structural checks cover
the listed cutover milestones. They supplement release file verification
and a restore rehearsal. The report never authorizes a migration.

The offline report requires PostgreSQL with XML support. It hashes media
ownership, gallery order and resolved URLs without exposing the URLs. The
`unresolved_media` count includes malformed galleries and unresolvable entries.
Review the original snapshots before changing them.

`refund_mismatches` counts affected orders once. Check order and refund
totals, allocations against each refund, cumulative units and amounts against
the original product or shipping line, and the original capture when available.
Every projected payment refund needs a matching order posting and vice versa.
Compare command, capture, order, currency scale, minor units, quantities, net
and per-rate taxes for each product and shipping line. On manual postings
use the original tax shares and check cumulative usage of each rate.
Manual refunds can include an unallocated balance. The same query runs
under the migration lock before the first pending step from version 59 onward.
For a rejected upgrade, preserve the source and resolve discrepancies against
original receipts on a fresh copy. Never adjust quantities just to pass the check.

Migration 84 restores uniquely attributable manual tax allocations. A partial
refund with several possible positive rates needs review. Migration 85 uses
warehouse movements, pending adjustments and write-off receipts to account for
credited units on each fulfillment plan. Conflicting or ambiguous warehouse
evidence requires reconciliation. Keep the original backup until order,
shipment, return and stock histories agree.

Migration 86 records the effects of a refund at posting time, independently
of stock movements. A later return cannot reopen a cancelled shipment.
When upgrading, compare dated shipments, refund allocations and return
receipts. Missing receipt evidence for a return that spans a refund, an
ambiguous event order, a shipment consuming an already cancelled slot or
disagreement with warehouse credits requires review before continuing.

Migration 87 uses the same unit split for stock reservations and refund
posting. Before upgrading, reconcile warehouse credits against cancelled
and shipped units and check for outstanding returns on refunded shipments.
The offline audit and upgrade preflight also compare each refund's tax with
its allocations at storage precision. From schema 83 they verify cumulative
shop-currency tax differences separately for receipts and allocation lines.
A single upgrade across version 86 runs the refund checks again after
fulfillment classification commits and before migration 87 starts. If the
newly available sources conflict, the database stays at clean version 86.
Keep the original ledger and physical counts for any disputed order.

For a payment refund, match each claimed stock credit to the order, refund
command and original restock decision. A declined request contributes no
stock allowance. Pending reservations and saved write-offs must identify
the reserved order line, stock owner, location and quantity. Keep that
evidence even after a write-off. Missing or conflicting evidence for a
claimed credit requires review in both the upgrade and offline audit.

Migration 88 serializes item refund claims and shipment writes using the
native order lock. The shipping view reserves unposted units without changing
the posted quantities used by refund projection. The upgrade preflight,
offline audit and restock worker check the same warehouse evidence. Compare
stock movements with the original refund requests, pending reservations,
write-offs and shipped or unshipped credits at each warehouse. A movement
or reservation cannot justify a second credit. Reconcile any ambiguity
against the original physical records before proceeding.

### Historical order money

Migration 89 fills missing [shop money](../packages/contracts/commerce-v2-ledger.md)
for native orders whose original accounting unit can be established. It
preserves original amounts, rates, IDs and existing conversions. Compare
sales and product totals with the original orders and their refund allocations.
Orders with insufficient evidence still appear in the separate currency
groups. Their counts are already included in the eligible order count.
Refunds by posting date can include cancelled orders outside the sales cohort.

### Company profiles

Migration 90 adds [company and location details](../packages/contracts/customer-workspace.md#company-directory)
without changing existing purchasing assignments or order snapshots. Verify that
contacts, terms and catalogs still match each location. Downgrade is blocked
while any new profile fields contain data.

### Discount identity review

On a stopped copy, reconcile the claimed rows in `commerce.discount_redemptions` flagged for `identity_review` before reopening per-customer promotions. The database owner calls `commerce.review_discount_identity(claim_id, expected_profile, decision)` with the customer ID currently recorded on the order (NULL for an unlinked order). Use `verified_owner` only with independent evidence of the original owner. An email match alone is insufficient. Use `keep_anonymous` for an irrecoverable identity after review. Both decisions are final, preserve global usage and record the operator and decision in the audit log. Leave disputed cases unresolved. Verify that claimed totals still agree with `commerce.discount_usage` and that only the intended rules have resumed.
