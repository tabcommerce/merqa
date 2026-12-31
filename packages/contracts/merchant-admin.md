# Merchant admin operations

The owner and staff operations of the Admin that are not specific to one resource contract: bulk catalog work, manual orders, batch fulfillment, taking the whole store away, and erasing a person. Baseline rules: [README.md](README.md) "Standalone baseline".

Every operation here writes the engine's own PostgreSQL. None of them calls another system to learn what a product, an order or a stock level is.

## Order attachments

Staff use `/api/v1/orders/{order_id}/attachments` with order read or write permission as appropriate. Agents use `/api/public/v1/orders/{order_id}/attachments` with an owner integration key granted both `orders.read` and `orders.write`. Installed apps cannot read these files.

- POST a multipart `file` (PDF, JPEG or PNG up to 10 MiB, images up to 16 megapixels) and UUID `X-Merqa-Idempotency-Key`. Omit `line_id` for the whole order. Supply a line ID from the same order to bind the file to that line.
- GET lists immutable revisions. The largest revision for each ID is current. GET `/{attachment_id}/{revision}` downloads its bytes. Removed files remain in merchant history.
- POST `/{attachment_id}` with `key` (UUID), current `revision`, `action` (`edit` or `remove`), `visible` and the display `name` for edits. To upload a correction, POST another multipart file at the collection with `replace` set to the ID and `revision` set to the current revision. Each upload starts internal and increments the file version. Old customer downloads stop working immediately.
- Replay the same key and input after an uncertain result. Conflicting reuse and stale revisions return 409. Refresh history before another change.

Customers can list and download only the current explicitly shared revision using authenticated order or verified receipt access. Attachments do not alter payment, inventory, notes, fulfillment, purchased download grants or email delivery.

## Bulk writes

All bulk operations share these rules.

- **Bounded.** A request names at most a fixed number of records and bytes, and the limit is part of the operation's contract. Over-limit requests are refused before anything is written.
- **Preview before apply.** An operation that the merchant prepares from a file or a selection is previewed first. Apply repeats the server's validation; it never trusts the preview.
- **One intent, one key.** The client holds one UUID for the whole intent and reuses it after an uncertain outcome. The key is bound to the canonical payload: the same key with a changed payload fails, and a completed key returns its original outcome without overwriting later edits.
- **One transaction per row decision.** A row either commits with its receipt or leaves nothing. A row never reports success it cannot prove. Because the write and its receipt commit together in PostgreSQL, an acknowledgement lost in transit is resolved by reading the receipt; there is no remote party whose state is unknown.
- **Per-row outcomes in input order.** Each row answers `saved`, `unchanged` or `failed` with a stable reason.
- **Permissions and audit.** Each route requires the write permission of the resource it changes and writes an audit record.

### Batch edits of products

`POST /api/v1/products/batch-edit` accepts 1–100 distinct product ids and a `product` patch per row. Only fields present in the patch are changed. Missing ids are reported per row. Stock quantities are never accepted, including zero: stock changes go through the inventory operations ([inventory-operations.md](inventory-operations.md)). A product with variants cannot be priced as if it had none; edit its variants ([product-editing.md](product-editing.md)). Tags are resolved together before the update. Empty patches do not write. Requires `products.write`; reading and export require `products.read`.

### Catalog CSV

Preview is bounded to 100 records and 1 MiB of UTF-8. Columns are `id`, `name`, `sku`, `status`, `regular_price`, `sale_price`, `catalog_visibility`, `featured`, `virtual`, `weight`, `tax_status`, `slug`, `seo_title`, `seo_description`. A missing column is an omitted patch; an empty cell clears an optional string. A blank id creates a product without variants (a name is required; it starts as a draft). Duplicate ids, unsupported columns, invalid booleans, enums or decimals, and blank required values refuse the whole apply. Stock columns are not accepted: CSV is not a way around the inventory operations. Exports carry a version marker and escape formula-leading text; the escaping is reversed only for the engine's own format.

### Manual orders and drafts

A staff member builds an order from products, quantities, a customer, addresses, a note and discount codes. The request never carries a payment method, a transaction id, a paid flag, arbitrary metadata or totals: the engine prices the order with the same pricing, discount and tax rules as checkout. No payment is charged. A draft is editable with an expected version and a stale edit is refused; promoting it creates an unpaid order whose stock and payment follow the order ledger ([commerce-v2-ledger.md](commerce-v2-ledger.md)). Collecting payment and later edits: [order-operations.md](order-operations.md).

### Disputed payments

An unresolved or lost dispute on any payment for an order blocks shipment creation and editing, batch fulfillment, manual completion and new shipping labels. The API checks the recorded payment disputes even while the order hold is still syncing. A cleared dispute cannot override a remaining hold. A refused shipment creates no parcel or customer notification.

A tracking-only shipment update keeps its ID. Changing the lines, quantities or location reverses the original and creates a fresh shipment atomically. Read the new ID from the returned order. Deleting a shipment reverses it and restores the pending units. A linked return or a requested, purchased or void-pending label blocks reversal. The private timeline and receipt record the original fulfillment ID, any replacement ID, reason, operator and time. Reversed shipments remain in the archive and are excluded from active fulfillment totals, shipment notifications and label selection.

### Fulfilling orders in batches

The order list previews 1–25 selected orders. The preview reads each order's status, the quantities still to ship after refunds and earlier fulfillments, and a version of that state. Drafts and cancelled, failed and fully refunded orders are refused. The merchant reviews quantities and tracking per order and submits one bounded batch with a UUID, the expected version and a shipment per order. A changed version fails before writing. The batch creates fulfillments; it does not complete or charge an order. Notifying the customer is an explicit choice, and a replay of the same key does not send the notification again.

## Store migration bundle

The whole store can be taken away and brought back to life elsewhere. The bundle is the unit of backup, of moving between self-hosting and Merqa Host in either direction, and of moving between any two servers.

**Three parts.**

1. **Logical database export.** A logical export of the store's database, not a physical backup, so it restores across PostgreSQL minor versions and across deployments.
2. **Media bundle.** The objects the store owns: product images and files, theme assets, review media, uploaded fonts.
3. **Manifest.** The bundle's format version, every member with its length and SHA-256, and what the target instance needs to reseal credentials.

**Rules.**

- **Complete by registration.** Every store-scoped relation is registered below as a member of the bundle or with an exclusion reason. A new relation is not excluded by default, by prefix or by prose; `scripts/ci/check-store-export.mjs` refuses a schema change that leaves a relation undecided or names a member with no reader and writer.
- **No plaintext credentials.** Sealed credentials never leave in the clear. A restore reseals them with the target instance's `SEALING_KEY`; without that step payment and mail credentials are unusable on the target, and the restore says so instead of starting a store that silently cannot take payment.
- **Independent result.** A restored instance runs in a clean environment without the source instance, without any control plane and without any Merqa online service.
- **No replayed side effects.** Restore sends no email, redelivers no webhook, charges and refunds nothing, and restores no preview session, upload staging, sign-in session or temporary signed address.
- **Integrity before use.** A reader verifies every member against the manifest before it writes anything, locates members by name and not by archive order, and refuses a bundle whose format version it does not know. A missing or corrupt member fails the restore; no partial store is left looking complete.
- **Owner only.** Export and restore are the owner's alone on a running instance, and an operator's with shell access to the instance. Plan, payment state and hosting status do not gate export.
- **Available on the way out.** On Merqa Host, a store whose hosting ends for any reason, including termination under the acceptable use policy, can still export its bundle for 30 days.

The manifest format, member names and the resealing procedure are fixed in the planned "Store migration bundle format" contract (README "Planned contracts").

### External apps

[External apps](external-apps.md) travel with the authenticated instance. A new identity revokes app access, clears refresh and family hashes and retains installations as uninstalled for 30 days. Owner exports contain metadata only. The catalog registration is planned.

| Relation (to be added) | Decision | Shape or rationale | Slice |
|---|---|---|---|
| the catalog high-water mark | operational/ephemeral | The highest accepted catalog sequence; rebuilt from the next valid catalog | D3 |

Columns added to existing members travel with them: `integration_tokens.kind` (A2), and on the native field definitions the owning installation and the merchant-editable flag (C1). App metafield definitions and values are ordinary rows of `custom-data.json`, with the owning `client_id`, so that the same app reinstalled after a restore finds its data. Data that is being purged after an uninstall is left out of every bundle.

## Erasing a person

The owner can erase one person from the store's data, named by email, by customer id, or both. A request is durable, is retried until it finishes and is never abandoned. Erasure removes the person's rows and then the private objects that held a copy, and is `completed` only when those objects are confirmed deleted; the end of the row scan is not completion. Every bundle or archive generated before the erasure is withdrawn so that it can no longer be downloaded from the instance; a copy the owner already downloaded is outside the engine. Preserve accounting records when erasing customer information.

## Compatibility reference

The following sections include legacy request and response formats. Apply the
[standalone baseline](README.md#standalone-baseline) to storage and authorization.
The `store-export` block remains the checked registry of portable data.

## Product batch edits

`POST /api/v1/products/batch-edit` accepts 1–100 distinct positive product IDs and a `product` patch per row. Only explicit fields are forwarded to Woo. Products owned by plugins are read-only; missing IDs are reported per row. Stock quantities are never accepted, including zero: use Inventory's compare-and-set. Existing inventory policy still guards tracking/status/backorder fields. A variable parent's prices cannot be written as if it were a simple product; edit its variants.

The API reads products in one bounded request and sends one native Woo update batch. Tags, when provided, are resolved together before the update, not with one network call per product. Empty patches do not write. Responses preserve input order and include `saved`, `unchanged`, `failed` or `unknown` for every ID. A transport failure or missing/mismatched response is unknown, never a claimed success. The UI retains unresolved edits, refreshes actual Woo values and asks the merchant to review before another write; it never automatically retries a batch. No product copy is stored on the platform. The operation is audited and requires `products.write`; export/read requires `products.read`.

CSV uses the same explicit-field rules and preview before apply. Inventory remains a separate interface; CSV is not a bypass for quantity or the inventory restriction. Unsupported columns and invalid rows must be surfaced before writing. Spreadsheet exports escape formula-leading text.

## Other completion slices

Unpaid manual orders and native Woo fulfillment, secret-free owner exports and safe exit are specified below. They must retain Woo ownership, tenant/edition boundaries, and durable resolution of uncertain external outcomes. No Stripe sandbox evidence is claimed without real test credentials. Markets FX/transfers and Custom Data bindings are owned by concurrent tasks.

## Catalog CSV operations

CSV preview is bounded to 100 records and 1 MiB UTF-8. Columns are `id`, `name`, `sku`, `status`, `regular_price`, `sale_price`, `catalog_visibility`, `featured`, `virtual`, `weight`, `tax_status`, `slug`, `seo_title`, `seo_description`. Missing columns are omitted patches; empty cells explicitly clear optional strings. Blank ID creates a simple product (requires name; defaults to draft). Numeric IDs update only those existing products; duplicate IDs, unsupported columns, invalid booleans/enums/decimals and blank required values reject apply. Variable-parent price writes and plugin product writes are refused by Woo. Stock fields are excluded. Exports include a version marker so spreadsheet escaping is reversed only for our own format.

Apply repeats server validation of the original CSV and passes one bounded batch to signed admin-only `/admin/operations/products`. The client holds a UUID for the entire preview/apply intent and reuses it for uncertain outcomes. Each row's durable Woo-side operation record binds the connection store, UUID, row number and canonical payload hash. Reusing a key with changed intent fails. A claimed operation is never blindly rerun; a native product operation marker can resolve a saved object after a lost acknowledgement. Otherwise the row remains unknown for manual review. Completed replay returns the original outcome without overwriting later Woo edits. No product payload is persisted on the platform; Woo options retain operational hashes and compact outcomes, without expiration that could permit duplicate creation. Unknown outcomes cannot be discarded and retried under a fresh key by the UI.

## Unpaid manual orders and drafts

`/admin/operations/order` is admin-signed and uses one UUID per explicit intent. The payload contains `id` (zero to create), `expected_version` for a draft edit, and an `order` object containing only status (`checkout-draft` or `pending`), billing/shipping addresses, customer ID, customer note, product/variation quantities and coupon codes. It never accepts payment method, transaction ID, paid flags, arbitrary metadata or supplied totals. Woo REST computes product prices, discounts and taxes. No payment is charged; a pending order remains unpaid, and inventory follows Woo's status lifecycle. Native checkout drafts remain in Woo and do not count as formally created orders until promoted. Only Merqa manual drafts can be edited through this endpoint; final orders use existing order operations. The version compares the current native Woo order, serializing our own draft writers with a named MySQL lock; unrelated plugins do not participate in that lock. Manual shipping lines keep their reviewed shipping tax during later recalculations on unpaid manual orders. Omitted shipping keeps existing lines and tax, including native tax-rate allocations on older drafts. An empty list clears shipping. A supplied list replaces it.

Woo stores the intent hash and small operation result. Same-key replay returns the original identity; conflicts fail. After an ambiguous create, recovery can return the marked native order but must not silently create another one. Manual drafts are included in the Orders draft filter and can be resumed. Real Woo tests cover replay, unpaid state, totals, draft promotion, stale edit refusal, and rejection of payment/stock-forging fields.

## Batch fulfillment

The order list can preview 1–25 selected orders in one signed Bridge request. Preview reads native order status, pending quantities after refunds and all Woo fulfillments, and a version of that state. Only processing/on-hold/pending/completed orders with remaining quantities are eligible; drafts, cancelled, failed and refunded orders are refused. The merchant explicitly reviews quantities and per-order tracking, then submits a bounded batch with a UUID, expected version and shipment per order. This creates Woo fulfillments; it does not complete or charge an order. Customer notification is an explicit choice.

Each row is serialized by order and bound to a canonical intent in a durable Woo option. Same-key replay returns the same fulfillment without resending email. A native fulfillment metadata marker recovers a lost acknowledgement; a claim without a marker stays unknown and is never retried as a new write. Changed versions fail before writing. Partial failures and unknown rows remain visible and the client retains the original intent for rechecking. Bulk calls cross the platform/Woo network once. External Woo/plugin writers may not share the lock, so Woo quantity validation remains active at save. Orders permissions and audit cover all new routes.

## Owner configuration export

Owner-only `GET /api/v1/store/export` streams the archive as `application/zip` (`Content-Disposition: attachment; filename="store-<id>.zip"`); `themes.zip` is stored inside it uncompressed. One export per store and two per API process run at once; more answer 429. `store.json` explicitly includes schema version, store ID/name and domain/WordPress addresses. `themes.zip` contains every theme's manifest and complete saved files/assets, read from one tenant-scoped snapshot. The archive excludes platform connection keys, sealed credentials, account authentication and session records, payment credentials and commerce records; merchant-authored theme files are included as authored. An archive whose unique current-theme content (each body counted once, however many themes share it) exceeds 64 MiB answers 413 before anything is sent; missing or corrupt content fails the export rather than returning an incomplete archive. WordPress media remains at its existing URLs. Export is available before and after disconnection.

### Archive format 2

The download retains the version-1 store.json fields (including the original capitalized domain keys) and the current themes.zip layout. manifest.json versions the outer archive and describes every member, including itself. Each concept file is an object of named arrays except content.json, which is an array of file bodies. An absent setting produces an empty array. Relational sections come from one read-only repeatable-read snapshot. Rows use a deterministic unique key and pages of at most 128 rows. Current theme contents use the existing separately prepared, bounded library snapshot. content.json contains one base64 body per SHA-256 for historical revision files and merchant-uploaded font faces; a hash in either index identifies its bytes. Merchant-authored theme and template text is preserved verbatim.

Relational metadata and the digest index are staged in a private temporary directory, removed when the writer returns. Disk usage scales with metadata. The transaction ends before file bodies are fetched or bytes are sent to the client. A source file that vanishes or fails its size/digest check aborts the stream.

The P5 integrity extension keeps this owner-only stream and its existing members. Write `manifest.json` last, with the authenticated `store_id` and an `integrity` entry for every other named member (`bytes` and lowercase hex SHA-256 of its uncompressed bytes). Locate members by name, not ZIP order. The manifest does not hash itself. Integrity alone does not make this configuration/theme archive restorable. Jobs' offline exit bundle uses a separate profile; this endpoint does not issue a persistent download link.

The Jobs `merqa/store-export v2` profile includes `saved-themes.zip`. Its regular, uncompressed entries are `store.json`, then `library.ndjson`, `revisions.ndjson`, `current-files.ndjson`, `revision-files.ndjson`, `origins.ndjson`, `publication-slots.ndjson`, `provenance.ndjson`, and one `bodies/<lowercase-sha256>` for each referenced body, in digest order. The manifest row count counts only NDJSON rows. The writer and reader limit the central directory to 100,000 entries and 16 MiB; over-limit archives fail rather than dropping files. Saved paths are manifest data, not ZIP member names. They follow saved-theme path rules, and the raw path/digest sequence is checked against the stored revision digest. Revisions ahead of the saved library version are refused. Store identity comes from the owner request, not an object name or hash. The saved current manifests and all retained revisions are captured in the same database snapshot. In primary mode Jobs holds exactly their verified object generations within that snapshot, and freshly reads and verifies those generations after commit; neither the runtime cache nor a fallback supplies a missing or corrupt object. In legacy/mirror mode it reads the snapshot's PG document bytes and digest-addressed local assets. Live download still uses only the private owner archive endpoint.

The same profile also restores `feed-rules.json`, with the store's explicit default and destination rules (including inheritance), effective and imported patterns, evidence, merchant selection, revision and applied time. It restores no bearer link, generated RSS or Bridge configuration. `tracking-settings.json` restores the GTM container, site verification entries, and Meta pixel and funnel choices. It never carries transport tokens, test codes or provider health; a restored pixel starts disabled and needs a token.

Offline restore requires a trusted manifest receipt, an empty isolated PostgreSQL target in writable legacy or primary theme storage mode, an unused private object directory and disabled outbound workers. Do not publicly serve the restored storefront during validation. Review the saved GTM container before enabling a storefront: an eligible browser can load it even with Jobs disabled. Restore preserves the saved library, revisions, checked bytes, copy origins and current/previous revision slots. Starter version/digest and official catalog entry/release IDs from `provenance.ndjson` are restored as historical facts tied to their store and library/revision parent. Ordinary Jobs archives re-export these facts; for a given pair, live lineage takes precedence if it later exists. Restore neither creates official releases nor reattaches upgrade eligibility. It restores no pending schedule, publication replay receipt, preview, upload, snapshot or delivery authority. Library roles describe saved state in the offline target; they are not permission to launch the restored store. The separate configuration export still reports current files in `themes.zip`, history and schedule/publication metadata in `theme-history.json`, and historical bytes in `content.json`.

When Jobs stages a bundle from the live private review bucket, the relational snapshot defers garbage collection of precisely that store's submitted, ready media for a bounded read (15 minutes). A competing withdrawal before the hold commits may abort the build; no private object is read from an uncommitted snapshot. Withdrawal after commit still revokes storefront visibility immediately. The hold is not download permission, and a crashed builder cannot retain objects indefinitely. Restoring or re-exporting an offline copy does not acquire a live hold.

The authenticated store is the only root. Shared app and region records contribute display names only through a store-owned reference. Staff and invitation email addresses and roles belong to the store directory. Active owners’ pinned apps are included. Staff navigation, login, recovery and other-store membership stay private. Notification transport and custom app configuration are sealed as single units and exposed only through a configured flag. Merchant delivery outcomes exclude recipients. Merchant audit history omits free-text payloads, resource IDs and errors. Internal operator and abuse reports stay private. Billing exports store-specific observations and provider references, including for shared provider accounts. The platform does not fetch external invoices or subscriptions for this archive.

In v1, catalogs, catalog assignments and price lists live in merchant Woo. The P3 shadow catalog instead belongs to the platform: one ordered catalog document (including direct market assignments) and one sparse price row per catalog and concrete Woo ID. Both are keyed by store and the SHA-256 of the verified connection's site URL. Neither depends on a mirror generation. Configuration has an opaque version; price writes require that version but do not advance it. Removing a catalog removes its prices, not those of another origin or store.

Native Woo shipping zones, manual URL redirects, SEO metadata, storefront commerce preferences, custom-data definitions/values, products, orders, customers, original media and settled analytics live in merchant WordPress/WooCommerce. Platform shipping options and their geographic rates are included. Theme market overrides are saved theme files. Independent applications own their installation-private databases.

The store-export v1 profile includes `inventory.json`, `discounts.json`, `discount-codes.json`, `catalogs.json`, `price-history.json`, and `payments.json`. The top-level manifest binds the store identity. Business rows retain their source identifiers. Restore accepts only store-export v1, verifies the manifest HMAC with SEALING_KEY and checks each media member’s size and SHA-256. Offline restore inserts inventory, catalog, rule and interval rows under their original identities. Payment connections and the public capture and refund histories restore into the offline history relation. Its rows carry no provider authorization or dispatch capability.

Both export profiles include inventory reservations in `native-commerce.json` after their parent orders. The snapshot selects reservations with no expiry or an expiry strictly later than `snapshot_at`. A hold that expires in transit keeps its absolute deadline. It no longer reduces live availability, yet re-export using the original cutoff reproduces the snapshot. Checkout UUIDs preserve the order link without including session credentials. Restore rejects invalid inventory owners, missing orders, conflicting checkout IDs or unknown named locations.

The inventory below is checked against all tables and views in the database schema. The identity row supplies the instance UUID in the manifest. The singleton `stores` row supplies public settings in preferences.json. Store-owned families bring their dependent `font_faces` into fonts.json. Exclusions use one of five reasons: secret or credential, operational/ephemeral, derived and rebuildable, another party's data, already in the merchant's WooCommerce.

The last column applies to the authenticated **whole-instance** ZIP only. The merchant-portable decision in the second column still governs the owner export. Instance-only members preserve user identities and password hashes, sealed notification transport and merchant payment grants. Revocation tombstones survive either identity mode. Starting a new identity drops live payment authority. Device OAuth grants expire and are excluded. Shop-owned long-lived integration API credentials are stored in `integration_tokens`. Keeping the store identity preserves staff invitations, token hashes and expiration times. A new identity revokes every unaccepted invitation within the restore transaction and retains the rows for audit. The portable staff export omits invitation token hashes. Source sessions and pending outbound deliveries are excluded. Regional assignments belong to the retired hosting topology and are excluded from the destination instance.

<!-- store-export:start -->
| Relation | Decision | Exported shape or exclusion rationale | Instance restore |
| --- | --- | --- | --- |
| `commerce.stock_locations` | `inventory.json` | Named locations, routing rank and pickup policy by origin. | `inventory.json` |
| `commerce.discounts` | `discounts.json` | Definition, revision, schedule, composition and limits with original rule IDs. | `discounts.json` |
| `commerce.discount_codes` | `discount-codes.json` | Original code IDs, rule reference, code and archive status. Restore regenerates the normalized code and clears the local batch reference. | `discount-codes.json` |
| `commerce.stock_identities` | `inventory.json` | Retired inventory UUIDs with public owner numbers and retirement timestamps. Restoring live owners registers their original identities. | `inventory.json` |
| `commerce.stock_owners` | `inventory.json` | Active inventory UUID, public owner number, version and unresolved physical count flag. | `inventory.json` |
| `commerce.stock_balances` | `inventory.json` | Named balances only, including dormant origins. | `inventory.json` |
| `commerce.stock_commands` | `inventory.json` | Command IDs, immutable intent, version, signed delta, source and recovery state; restore before resuming operations. | `inventory.json` |
| `commerce.catalog_settings` | `catalogs.json` | Revision of the complete catalog configuration. | `catalogs.json` |
| `commerce.sale_items` | `catalogs.json` | Stable UUID, product ID and optional variant ID. Restore before prices and owners in the same transaction. Owner foreign keys are deferred. | `catalogs.json` |
| `commerce.catalogs` | `catalogs.json` | Catalog identity, immutable currency and precision, ordering and non-relational settings. | `catalogs.json` |
| `commerce.catalog_products` | `catalogs.json` | Product selection and position. | `catalogs.json` |
| `commerce.catalog_markets` | `catalogs.json` | Unique market assignment and position. | `catalogs.json` |
| `commerce.catalog_exclusions` | `catalogs.json` | Sale item and variant exclusions in editor order. | `catalogs.json` |
| `commerce.catalog_price_tiers` | `catalogs.json` | Minimum quantity and minor units per sale item and catalog. | `catalogs.json` |
| `commerce.catalog_price_receipts` | `catalogs.json` | Request keys, command digests and results for retries. | `catalogs.json` |
| `commerce.catalog_prices` | `catalogs.json` | Catalog ID, sale item UUID, price and compare-at minor units, including cleared revisions. | `catalogs.json` |
| `commerce.price_intervals` | `price-history.json` | All verified origins: concrete ID, market, currency, scale, covered start/end, public unit amount in minor units and display tax basis digest. Preserve gaps; not rebuildable from today's prices. | `price-history.json` |
| `commerce.collection_publications` | `catalogs.json` | collection publication decisions — origin_key, term_id, published, revision. Woo owns the native slug; a URL alone cannot grant publication. | `catalogs.json` |
| `commerce.checkout_attempts` | `payments.json` | Frozen quote, inventory identity, named-location allocation phase, consent decision, provider and native order references, lifecycle and abandonment deadline. Runtime reconciliation checkpoints contain executable lease state and stay local. | `instance-commerce-checkout_attempts.json` |
| `commerce.checkout_commands` | `payments.json` | Historical command identity, operation, actor, expected version and holds, approval reason and outcome. Restore creates offline history only. Native dispatch permits, claim flags, pseudonymous shopper rate counters and challenge admission data are operational and excluded. | `instance-commerce-checkout_commands.json` |
| `exit_payment_facts` | `payments.json` | Offline historical connections, captures and refunds, keyed by their exported identities. | `instance-public-exit_payment_facts.json` |
| `commerce.payment_captures` | `payments.json` | Confirmed receipt identity, original source and attempt, merchant, currency, captured minor units and original Woo line allocations. No credential or command capability. | `instance-commerce-payment_captures.json` |
| `commerce.purchase_settings` | operational/ephemeral | Target controls default off and remain quarantined after the store reopens. | operational/ephemeral |
| `commerce.purchase_plans` | `native-commerce.json` | Product, variant, market, currency and enrollment controls. | `native-commerce.json` |
| `commerce.purchase_plan_versions` | `native-commerce.json` | Immutable cadence, discount, delivery method and terms. | `native-commerce.json` |
| `commerce.order_attachments` | `native-commerce.json` | Order file history and private object references. | `native-commerce.json` |
| `commerce.shared_attachments` | derived and rebuildable | Latest shared revisions only. | derived and rebuildable |
| `commerce.digital_files` | `native-commerce.json` | Private immutable ZIP and PDF metadata. | `native-commerce.json` |
| `commerce.digital_product_offers` | `native-commerce.json` | Product defaults and download limits. | `native-commerce.json` |
| `commerce.digital_item_offers` | `native-commerce.json` | Variant policies tied to sale item identities. | `native-commerce.json` |
| `commerce.digital_product_files` | `native-commerce.json` | Ordered file references for product defaults. | `native-commerce.json` |
| `commerce.digital_item_files` | `native-commerce.json` | Ordered file references for item overrides. | `native-commerce.json` |
| `commerce.download_grants` | `native-commerce.json` | Purchased file versions and limits. | `native-commerce.json` |
| `commerce.download_events` | `native-commerce.json` | Download audit trail. | `native-commerce.json` |
| `commerce.disputed_orders` | derived and rebuildable | Order IDs with unresolved payment disputes, derived from payment captures. | derived and rebuildable |
| `commerce.download_access` | derived and rebuildable | Current payment and grant eligibility. | derived and rebuildable |
| `commerce.purchase_contracts` | `native-commerce.json` | Customer agreement, address and local schedule. Restore pauses all outstanding contracts. | `native-commerce.json` |
| `commerce.recurring_authorizations` | `native-commerce.json` | Versioned consent evidence and price ceilings. | `native-commerce.json` |
| `commerce.purchase_cycles` | `native-commerce.json` | Schedule, quotes, notice times and order links. Excludes executable intents, leases, retry times and provider notice references. | `native-commerce.json` |
| `commerce.purchase_events` | `native-commerce.json` | Agreement history. Pending deliveries are suppressed on restore. | `native-commerce.json` |
| `commerce.recurring_bindings` | secret or credential | Payment method references restricted to the payment service. A new identity removes all bindings. | `instance-commerce-recurring_bindings.json` |
| `commerce.purchase_attempts` | secret or credential | Restricted processor references and admission history required for reconciliation. | `instance-commerce-purchase_attempts.json` |
| `commerce.payment_grants` | secret or credential | Original merchant authorization (for Mollie including its refresh token), renewal lease and the tombstone saying whether the owner revoked it or the provider refused it; restoring a receipt must not restore the authority to act on it. | `instance-commerce-payment_grants.json` |
| `commerce.payment_reconciliation_runs` | operational/ephemeral | Local scheduler execution and retry windows. | operational/ephemeral |
| `commerce.payment_reconciliation_findings` | `payment-reconciliation-findings.json` | Account-scoped financial differences, acknowledgement and observation times. Restored findings retain their audit history without sending email again. | `payment-reconciliation-findings.json` |
| `commerce.payment_refunds` | `payments.json` | Original receipt, actor, amount, line and per-rate allocations, external/provider reference, outcome and native refund ID. Do not export replay keys. | `instance-commerce-payment_refunds.json` |
| `commerce.payment_capture_history` | `payments.json` | captures — read-only historical receipts, including PayPal order and capture references, even after mirror retirement. | `payments.json` |
| `commerce.payment_refund_history` | `payments.json` | refunds — scoped public history ID, receipt ID, accounting and Woo projection fields; no command ID, intent digest or dispatch marker. | `payments.json` |
| `commerce.jobs_payment_refund_history` | derived and rebuildable | Jobs-only join of the refund history view with each refund's command ID and expected version, used to apply the native refund projection. Refund accounting is exported through the history view; the archive carries no command ID. | derived and rebuildable |
| `commerce.refund_review` | derived and rebuildable | Refund review state follows the payment outbox, receipt and posting witness. | derived and rebuildable |
| `commerce.payment_drain_status` | derived and rebuildable | Current winding epoch and drain eligibility; restoring an archive must not restore a window attestation. | derived and rebuildable |
| `commerce.cdn_purge_outbox` | operational/ephemeral | Per-instance CDN invalidation delivery and retry state. Restore opens with a fresh shop purge. | operational/ephemeral |
| `commerce.payment_outbox` | operational/ephemeral | Internal work identity, immutable event bytes, lease and River fence; the underlying financial history is portable, its replay capability is not. | operational/ephemeral |
| `commerce.payment_outbox_receipts` | operational/ephemeral | Internal consumer acknowledgements for the outbox, never financial receipts. | operational/ephemeral |
| `commerce.payment_hold_work` | operational/ephemeral | Active Jobs lease, original Woo target and purchase version for applying a fulfillment hold. | operational/ephemeral |
| `commerce.payment_grant_status` | derived and rebuildable | Whether a receipt's original authorization is active, revoked, refused or unavailable. No credential or lease; an archive must not carry it. | derived and rebuildable |
| `commerce.checkout_policy_witnesses` | derived and rebuildable | Payments checks whether the frozen order policy revisions still match the original store, source and current translation fields. | derived and rebuildable |
| `commerce.checkout_marketing_facts` | derived and rebuildable | Currently admitted original order and abandonment event identities and occurrence times for installed apps. | derived and rebuildable |
| `commerce.checkout_recovery_entries` | derived and rebuildable | Private owner and authorized app recovery reads for the current original installation, including the latest same-email order suppression. | derived and rebuildable |
| `commerce.checkout_recovery_suppressions` | derived and rebuildable | Original installation and normalized same-email order suppress restoration for the affected generations. | derived and rebuildable |
| `commerce.checkout_cart_commits` | `payments.json` | Source-bound current P3 quote revision, cart-change identity and scoped marketing choice. The archive excludes the session digest and native prepare capability. | `instance-commerce-checkout_cart_commits.json` |
| `commerce.checkout_review_context` | derived and rebuildable | Merchant resolution reads the recorded attempt and native versions and the complete native hold set for the still-paired blocked capture. | derived and rebuildable |
| `commerce.payment_receipt_pairings` | derived and rebuildable | Matches the original receipt to the currently verified connection for a diagnostic read. It is not a portable connection. | derived and rebuildable |
| `commerce.payment_refund_work` | operational/ephemeral | Leased native projection command, wake hash and expected version. Refund accounting is exported through the history view. | operational/ephemeral |
| `commerce.translation_search_texts` | derived and rebuildable | Maintained by the database from products, published variant SKUs and the platform-owned field values in the translations export as those are restored. | derived and rebuildable |
| `commerce.metaobject_definitions` | `custom-data.json` | Stable definition ID, type, name, access and revision. | `custom-data.json` |
| `commerce.custom_field_definitions` | `custom-data.json` | Stable field ID, parent, key, name, value type, visibility, required, list and filterable flags. | `custom-data.json` |
| `commerce.company_catalog_assignments` | derived and rebuildable | Location membership is regenerated from purchasing policies on restore. | derived and rebuildable |
| `commerce.company_records` | `custom-data.json` | Company and location identities, parent links, names, revisions, external IDs, notes, main contact, billing address, tax ID and purchasing policies. The catalog foreign key is derived from the policy on restore. | `custom-data.json` |
| `commerce.native_field_definitions` | `custom-data.json` | Merchant field IDs, native owner kind, namespace/key, value type and cardinality. | `custom-data.json` |
| `commerce.native_metafield_documents` | `custom-data.json` | Private values, stable ID, revision and timestamps under the original Woo source UUID and owner identity, including disconnected sources. | `custom-data.json` |
| `commerce.custom_reference_targets` | `custom-data.json` | Each field's allowed target definition IDs, sorted numerically. | `custom-data.json` |
| `commerce.metaobject_entries` | `custom-data.json` | Stable entry and definition IDs, handle, state, complete values and revision; tombstones keep their deletion time and do not consume quota. | `custom-data.json` |
| `commerce.custom_reference_edges` | derived and rebuildable | Restore ordered references from entry values and field declarations after every target has been restored. | derived and rebuildable |
| `commerce.custom_text_index` | derived and rebuildable | Recreate exact-match and unique-ID index entries from live values and declarations. | derived and rebuildable |
| `commerce.custom_data_commands` | `custom-data.json` | Unexpired command identity, request digest, original result and expiry at the snapshot cutoff. No callable credential. | `custom-data.json` |
| `commerce.public_metaobjects` | derived and rebuildable | Public projection of active entries; private and draft values remain in the owner archive. | derived and rebuildable |
| `commerce.public_metaobject_types` | derived and rebuildable | Public definitions only; allows an empty public catalog without disclosing private types. | derived and rebuildable |
| `commerce.option_swatches` | derived and rebuildable | Active color swatches linked to option values. | derived and rebuildable |
| `commerce.public_metaobject_fields` | derived and rebuildable | Types the public fields of public definitions for storefront Custom Data graphs; private fields and definitions stay out. | derived and rebuildable |
| `commerce.public_metaobject_edges` | derived and rebuildable | Projects only visible targets in declared reference order. | derived and rebuildable |
| `commerce.exit_archives` | operational/ephemeral | The owner's archive request, its build lease and the current generation's receipt. A restored store requests a new archive; no download capability is carried over. | operational/ephemeral |
| `commerce.exit_archive_objects` | operational/ephemeral | Names, sizes and digests of generated private archive volumes, and when each was recorded, kept until their deletion is confirmed. The archive never contains itself. | operational/ephemeral |
| `commerce.privacy_erasures` | operational/ephemeral | An owner's erasure request, its scan cursor and lease. It names the person to erase, so it never enters an archive; a completed request names nobody. A restored store carries no open erasure and never executes one. | operational/ephemeral |
| `commerce.review_records` | `reviews.zip` | Submitted reviews only: identities, imported IDs, product, text, stars, author, replies, timestamp and moderation state, ordered by store, source and ID. Never restore a private buyer draft or its attachments. | `reviews.zip` |
| `commerce.review_public_records` | derived and rebuildable | Approved, anonymized projection; never a substitute for the moderation records. | derived and rebuildable |
| `commerce.review_moderation_receipts` | `reviews.zip` | Restore operation identities, intent fingerprints and results to prevent repeated moderation. | `reviews.zip` |
| `commerce.review_media_uploads` | `reviews.zip` | Restore ready object bytes, verified digest, stable media identity and moderation binding. Exclude staging objects, upload URLs and worker leases. | `reviews.zip` |
| `commerce.review_public_media` | derived and rebuildable | Published media only; the view contains neither object bytes nor a persistent download URL. | derived and rebuildable |
| `marketing_subscriptions` | `marketing-subscriptions.json` | Confirmed email identities, confirmation timestamps and revocation digests. Pending challenges and browser credentials expire at transfer. | `marketing-subscriptions.json` |
| `klaviyo_settings` | `klaviyo-settings.json` | Verified connection and sealed private key. Restore re-seals with the destination key. | `klaviyo-settings.json` |
| `klaviyo_deliveries` | operational/ephemeral | Thirty-day provider delivery receipts and in-flight work. | operational/ephemeral |
| `customer_account_bindings` | `customer-accounts.json` | Source, Woo customer ID and ordered wishlist; no sign-in authority. | `customer-accounts.json` |
| `customer_signin_events` | operational/ephemeral | Authentication throttles. | operational/ephemeral |
| `customer_signin_codes` | secret or credential | One-time codes, address hashes and remaining attempts. | secret or credential |
| `customer_account_sessions` | secret or credential | Customer session bindings must be established anew. | secret or credential |
| `commerce.recovery_sessions` | operational/ephemeral | Live capture fence; do not recreate a browser capability. | operational/ephemeral |
| `commerce.recovery_generations` | `checkout-recovery.json` | Only the ten historical fields listed in checkout-recovery.md; never token, session, attempt or lease state. | `checkout-recovery.json` |
| `commerce.conversion_receipts` | `conversion-receipts.json` | Source, original native category ID and path, permanent collection identity. | `conversion-receipts.json` |
| `commerce.migrator_receipts` | `migrator-receipts.json` | Durable source identity, target identity, content digest and update time. The ephemeral pairing reference is cleared on restore. | `migrator-receipts.json` |
| `commerce.storefront_redirect_versions` | `storefront-redirects.json` | Per-source revision and allocation high-water mark. | `storefront-redirects.json` |
| `commerce.storefront_redirects` | `storefront-redirects.json` | Merchant paths, typed targets and stable resource IDs. | `storefront-redirects.json` |
| `commerce.storefront_redirect_receipts` | operational/ephemeral | Expiring mutation deduplication, not category conversion history. | operational/ephemeral |
| `commerce.translation_fields` | `translations.zip` | Sparse per-source field values, market, locale, source digest and revision. | `translations.zip` |
| `commerce.analytics_session_buckets` | `analytics.json` | Counts per UTC quarter-hour, channel, source, landing page, device and country, including measured conversions. | `analytics.json` |
| `commerce.analytics_pending_sessions` | operational/ephemeral | Checkout visit pending placement, expires after 31 days. | operational/ephemeral |
| `commerce.analytics_conversions` | operational/ephemeral | Session digest for conversion deduplication, expires after 31 days. | operational/ephemeral |
| `commerce.product_feed_id_claims` | `feed-identifiers.json` | Store and source UUID, rule, item/group, owner, preferred and assigned IDs, sorted by primary key. | `feed-identifiers.json` |
| `commerce.extension_usage` | derived and rebuildable | Recount from restored custom data rows and their byte sizes. | derived and rebuildable |
| `migrator_runs` | operational/ephemeral | The migration session's sealed pairing key, source address and preview job, and the older disposable dry-run cursor bound to an installation and verified source. | operational/ephemeral |
| `app_event_applications` | derived and rebuildable | Dispatch view projected from app settings or billing observations. | derived and rebuildable |
| `app_event_deliveries` | operational/ephemeral | Delivery history and pending notifications, including app.uninstalled, stay local. | operational/ephemeral |
| `application_installations` | `integrations.json` | webhooks (excluding uninstall-only destinations) — id, name, topics, creator_id, token_id, integration_key_name, desired_state, revision, configured, created_at, updated_at. | `instance-public-application_installations.json` |
| `audit_events` | `audit.json` | events — id, user_id, action, resource_type, outcome, created_at. Exclude free-form resource IDs, changes and errors that may contain addresses, payloads or credentials. | `instance-public-audit_events.json` |
| `billing_entitlement_observations` | derived and rebuildable | The last plan state Jobs observed at the billing provider. The API's database role does not read Jobs' reconcile state; the subscription itself is at the provider and its history is in `billing.json`. | derived and rebuildable |
| `billing_lifecycle` | operational/ephemeral | Billing observation time and next reconciliation due time. | operational/ephemeral |
| `custom_domains` | `domains.json` | custom — host, phase, provider_status, ssl_status, created_at. Verification tokens and provider DNS challenge records excluded. | `instance-public-custom_domains.json` |
| `developer_attempts` | secret or credential | Authentication, session or replay-protection material. | secret or credential |
| `developer_grants` | secret or credential | Authentication, session or replay-protection material. | secret or credential |
| `developer_refresh_history` | secret or credential | Authentication, session or replay-protection material. | secret or credential |
| `domains` | `domains.json` | hosts — host, kind, is_primary, serves_market, created_at. | `instance-public-domains.json` |
| `edge_cache_state` | operational/ephemeral | Worker coordination, routing delivery, probes or deployment state. | operational/ephemeral |
| `email_feedback_settings` | `notifications.json` | email_feedback — configured, last_event_at. The Resend webhook signing secret is sealed. | `instance-public-email_feedback_settings.json` |
| `email_suppressions` | `notifications.json` | suppressions — address, reason, detail, created_at, updated_at. | `instance-public-email_suppressions.json` |
| `event_consumptions` | operational/ephemeral | Delivery, deduplication, rate limit or request ledger. | operational/ephemeral |
| `checkout_health_counts` | operational/ephemeral | Short-lived service outcome counters for operators. | operational/ephemeral |
| `event_quarantine` | operational/ephemeral | Delivery, deduplication, rate limit or request ledger. | operational/ephemeral |
| `event_receipts` | operational/ephemeral | Delivery, deduplication, rate limit or request ledger. | operational/ephemeral |
| `font_families` | `fonts.json` | families — id, handle, name, category, fallback, license, source, status, created_at, updated_at. Merchant-owned families only. | `instance-public-font_families.json` |
| `feed_id_reports` | operational/ephemeral | Latest product ID check or apply with per-destination decisions and counts. | operational/ephemeral |
| `feed_id_rules` | `feed-rules.json` | Offline exit: explicit destinations, inheritance, choice, effective and imported patterns, evidence, revision and applied time. The separate owner export still reports `google_offer_ids` in `customer-events.json`. | `feed-rules.json` |
| `site_verification_tags` | `tracking-settings.json` | Offline exit: verification UUIDs and public name/content pairs. The separate owner export still reports `verification_tags` in `domains.json`. | `tracking-settings.json` |
| `google_tag_containers` | `tracking-settings.json` | Offline exit: container ID. The separate owner export still reports `google_tags` in `customer-events.json`. | `tracking-settings.json` |
| `inplace_origins` | `domains.json` | origins — host, source_url, origin_ip, media_base, renewal, original_dns, state, updated_at. | `instance-public-inplace_origins.json` |
| `integration_limits` | operational/ephemeral | Delivery, deduplication, rate limit or request ledger. | operational/ephemeral |
| `integration_requests` | operational/ephemeral | Delivery, deduplication, rate limit or request ledger. | operational/ephemeral |
| `integration_tokens` | `integrations.json` | integration_keys — id, kind, name, scopes, created_at, expires_at, revoked_at, last_used_at, deleted_at. Key metadata and scopes only. | `instance-public-integration_tokens.json` |
| `external_apps` | `integrations.json` | external_apps — installed and retained metadata, digest, namespace, scopes, status, installer, timestamps and revision. | `instance-public-external_apps.json` |
| `active_app_extensions` | derived and rebuildable | Projects live installations and active template versions. | derived and rebuildable |
| `external_app_placements` | operational/ephemeral | Theme and checkout slots refer to local installations. | `instance-public-external_app_placements.json` |
| `external_app_releases` | derived and rebuildable | Local template cache, rollback and publisher sequence floor. | `instance-public-external_app_releases.json` |
| `commerce.support_settings_receipts` | operational/ephemeral | Settings retry keys are local to the acting member. | operational/ephemeral |
| `external_app_online_access` | secret or credential | Session-bound interactive grants expire or disappear on sign-out. | secret or credential |
| `external_app_codes` | operational/ephemeral | Single-use authorization codes expire after five minutes. | operational/ephemeral |
| `external_app_directory` | operational/ephemeral | Local replay protection for the signed directory. The destination maintains its own sequence floor. | operational/ephemeral |
| `memberships` | `staff.json` | membership — user_id, name, email, role, created_at, suspended_at. | `instance-public-memberships.json` |
| `merchant_media_retention` | `media.json` | retention — state, entitled, observed_at, purge_after. | `instance-public-merchant_media_retention.json` |
| `merchant_media_uploads` | `media.json` | published — ready uploads with id, content_type, body_bytes, source_sha256 and public_key. Private staging, signed upload URLs and leases excluded. | `instance-public-merchant_media_uploads.json` |
| `merchant_media_usage` | `media.json` | usage — allocated_bytes. Original media remains in WordPress. | `instance-public-merchant_media_usage.json` |
| `meta_conversion_deliveries` | operational/ephemeral | Delivery, deduplication, rate limit or request ledger. | operational/ephemeral |
| `meta_conversion_settings` | `tracking-settings.json` | Offline exit: pixel ID and funnel choices only; no credentials or activation. The separate owner export still reports `meta_conversions` in `customer-events.json`. | `tracking-settings.json` |
| `meta_funnel_daily` | operational/ephemeral | 30 UTC dates of aggregate delivery acknowledgements. | operational/ephemeral |
| `meta_funnel_events` | operational/ephemeral | Pending website-event payload and retry schedule, removed on send, withdrawal or expiry. | operational/ephemeral |
| `meta_funnel_intake` | derived and rebuildable | View of eligible event names from the exported Meta setting. | derived and rebuildable |
| `meta_funnel_receipts` | operational/ephemeral | Bounded, short-lived event digests used for delivery deduplication. | operational/ephemeral |
| `notification_deliveries` | `notifications.json` | delivery_history — event_id, template, state, provider, test, created_at, updated_at, last_failed_at, accepted_at, order_id. The numeric order reference is null when unknown. Recipient, order number, provider message ID and raw diagnostics excluded. | `instance-public-notification_deliveries.json` |
| `notification_settings` | `notifications.json` | provider — configured, revision, verified_revision. The entire transport configuration is sealed, including its sender and provider. | `instance-public-notification_settings.json` |
| `notification_template_texts` | `notifications.json` | template_texts — key, language, subject, html, updated_at. | `instance-public-notification_template_texts.json` |
| `notification_templates` | `notifications.json` | templates — key, enabled, subject, html, revision. | `instance-public-notification_templates.json` |
| `oneclick_unsubscribes` | secret or credential | One-click unsubscribe requests waiting for, or answered by, the store's WooCommerce: a sealed Bridge credential and a token hash; the opt-outs themselves are in WooCommerce (`notifications.md` "One-click unsubscribe"). | secret or credential |
| `ops_audit_events` | another party's data | Operator identity, internal reasons and incident records. | another party's data |
| `preview_sessions` | secret or credential | Authentication, session or replay-protection material. | secret or credential |
| `regional_assignments` | `preferences.json` | regions — desired_node_id, active_node_id, desired_name, active_name, updated_at. | operational/ephemeral |
| `review_deliveries` | operational/ephemeral | Delivery, deduplication, rate limit or request ledger. | operational/ephemeral |
| `review_settings` | `notifications.json` | reviews — enabled, delay_days, enabled_at, version. | `instance-public-review_settings.json` |
| `runtime_manifest_files` | derived and rebuildable | Derived usage, runtime indexes, routing projections or theme thumbnails. | derived and rebuildable |
| `runtime_manifests` | derived and rebuildable | Derived usage, runtime indexes, routing projections or theme thumbnails. | derived and rebuildable |
| `session_buffer` | operational/ephemeral | Traffic counters waiting a few minutes for delivery to WooCommerce, written by the storefront and flushed by Jobs. The API's database role does not read them; delivered counts are in the merchant's WooCommerce. | operational/ephemeral |
| `consent_minute_budget` | operational/ephemeral | Current minute of per-store consent-counter admission. | operational/ephemeral |
| `consent_daily` | `analytics.json` | consent_counts — day, market and aggregate shown, accepted and rejected interactions. | `analytics.json` |
| `session_drops` | `analytics.json` | undelivered_counts — day, sessions. Counts lost to the delivery retention window, per store day. | `analytics.json` |
| `shipping_options` | `shipping.json` | options — id, market_id, market_name, position, enabled, title, free_over, rates, delivery, carriers. Rates include amount or weight bands, delivery details, collection and location scopes. State-level destinations are market definitions. | `instance-public-shipping_options.json` |
| `commerce.shipping_labels` | `shipping-labels.json` | Fulfillment attempts, provider references, state and receipt. | `shipping-labels.json` |
| `shipping_provider_connections` | `shipping-connections.json` | Sealed credentials, sealing key identifier, mode and verification time. | `shipping-connections.json` |
| `store_exit` | `preferences.json` | exit — phase, requested_at, completed_at. | `instance-public-store_exit.json` |
| `store_gateways` | already in the merchant's WooCommerce | Cached scan of Woo’s gateway definitions. | already in the merchant's WooCommerce |
| `store_scan_findings` | operational/ephemeral | Last successful scan’s finding IDs and statuses for comparison. | operational/ephemeral |
| `store_blocked_product_counts` | operational/ephemeral | Daily blocked catalog type counts for connected-store aggregates. | operational/ephemeral |
| `store_job_status` | operational/ephemeral | Worker coordination, routing delivery, probes or deployment state. | operational/ephemeral |
| `store_markets` | `markets.json` | settings — version, markets, fx, updated_at. Saved market definitions include country/state membership and inheritance. FX holds per-market provenance. | `instance-public-store_markets.json` |
| `store_payment_connections` | `payments.json` | connections — provider, live, status, provider_account_id, charges_enabled, bound_at, updated_at. | `instance-public-store_payment_connections.json` |
| `product_feed_reclaims` | operational/ephemeral | Pending private RSS object deletion tickets retained across store deletion. | operational/ephemeral |
| `product_feed_links` | secret or credential | Private bearer links and rebuildable feed status. Create new links when reconnecting. | secret or credential |
| `store_runtime` | derived and rebuildable | Derived usage, runtime indexes, routing projections or theme thumbnails. | derived and rebuildable |
| `team_invitations` | `staff.json` | invitations — id, email, role, role_id, role_name, grants, created_at, expires_at, accepted_at, revoked_at. | `instance-public-team_invitations.json` |
| `team_members` | `staff.json` | members — user_id, name, email, role_name, role, role_id, grants, revision, created_at, updated_at, suspended_at. | `instance-public-team_members.json` |
| `team_roles` | `staff.json` | roles — id, name, description, permissions, revision, created_at, updated_at. | `instance-public-team_roles.json` |
| `theme_creation_receipts` | operational/ephemeral | Staging, idempotency or worker checkpoints. | operational/ephemeral |
| `theme_exit_provenance` | `saved-themes.zip` | Inert source starter/catalog lineage in `provenance.ndjson`, scoped to a saved library or revision parent. | `saved-themes.zip` |
| `theme_files` | `saved-themes.zip` | Current paths, hashes and sizes by theme ID, with exact bytes including market overrides. | `saved-themes.zip` |
| `theme_origins` | `saved-themes.zip` | Origin theme and revision IDs, including historical references that have been pruned. | `saved-themes.zip` |
| `theme_publication_pins` | `saved-themes.zip` | Current and previous slots reference retained revisions; no delivery is resumed. | `saved-themes.zip` |
| `theme_publications` | `theme-history.json` | publications — id, theme_id, revision_id, previous_revision_id, theme_version, theme_name, created_at. | `instance-public-theme_publications.json` |
| `theme_revision_files` | `saved-themes.zip` | Revision ID, path, size, SHA-256 and bytes, including paths no longer in the current theme. | `saved-themes.zip` |
| `theme_revision_placements` | operational/ephemeral | Theme revision settings reference local installations only. | `instance-public-theme_revision_placements.json` |
| `theme_revisions` | `saved-themes.zip` | Stable revision identities, versions, predecessors, actors, sources, protocol, digests and timestamps. Starter/catalog origins are inert provenance. | `saved-themes.zip` |
| `theme_schedules` | `theme-history.json` | schedules — id, theme_id, revision_id, theme_version, theme_name, requires_custom_data, expected main theme/revision and source revision IDs, drift acknowledgment, run_at, state, created_at, updated_at. | `instance-public-theme_schedules.json` |
| `theme_snapshots` | derived and rebuildable | Derived usage, runtime indexes, routing projections or theme thumbnails. | derived and rebuildable |
| `theme_upload_files` | operational/ephemeral | Staging, idempotency or worker checkpoints. | operational/ephemeral |
| `theme_write_limits` | operational/ephemeral | Internal daily budget counters and expiring import admission tickets. | operational/ephemeral |
| `theme_uploads` | operational/ephemeral | Staging, idempotency or worker checkpoints. | operational/ephemeral |
| `themes` | `saved-themes.zip` | Stable library IDs, names, roles, versions and timestamps. Starter/catalog origins are inert provenance. | `saved-themes.zip` |
| `tracking_import_reports` | operational/ephemeral | Latest tracking migration status and per-finding receipts. The Tag Manager container and Conversions API setting are in customer-events.json. | operational/ephemeral |
| `commerce.form_versions` | `forms.json` | Prior question definitions and revision, including unknown history. Restore verifies the definition digest for each known revision. | `forms.json` |
| `commerce.theme_media` | derived and rebuildable | Current theme JSON file IDs, rebuilt from verified documents. | derived and rebuildable |
| `commerce.store_brand_media` | derived and rebuildable | Store image settings linked to library files by trigger. | derived and rebuildable |
| `commerce.metafield_media` | derived and rebuildable | Typed document file references reconstructed by the document trigger. | derived and rebuildable |
| `commerce.swatch_media` | derived and rebuildable | Rebuild swatch file references on entry insertion. | derived and rebuildable |
| `commerce.media_cleanup` | operational/ephemeral | Storage leases, pending deletes and manual reviews belong to the original backend. | operational/ephemeral |
| `commerce.forms` | `forms.json` | Current definitions, definition digests and merchant notification recipients. | `forms.json` |
| `commerce.support_conversations` | `native-commerce.json` | Unexpired inbox state. Restore rotates anonymous browser credentials. | `native-commerce.json` |
| `commerce.support_messages` | `native-commerce.json` | Retained messages and actions, without expired file references. | `native-commerce.json` |
| `commerce.support_files` | `native-commerce.json` | Attached private object receipts. Bytes travel in the verified media inventory and return to private storage. | `native-commerce.json` |
| `commerce.support_origins` | `native-commerce.json` | Visitor hints tied to retained messages. | `native-commerce.json` |
| `commerce.support_records` | `native-commerce.json` | Internal notes and follow-ups tied to retained messages. | `native-commerce.json` |
| `commerce.support_daily` | `native-commerce.json` | Daily counts and durations without identifiers. | `native-commerce.json` |
| `commerce.support_capacity` | `native-commerce.json` | Retention floor and upload allowance. | `native-commerce.json` |
| `commerce.support_duty` | `native-commerce.json` | Preserve the merchant pause switch. | `native-commerce.json` |
| `commerce.support_duty_tokens` | operational/ephemeral | Receiver health is local to the current installation. | operational/ephemeral |
| `commerce.support_waiting` | operational/ephemeral | Rebuilt from unanswered conversations on restore. | operational/ephemeral |
| `commerce.support_duty_receipts` | operational/ephemeral | Pause retries are local to the actor. | operational/ephemeral |
| `commerce.support_capacity_receipts` | operational/ephemeral | Limit change retries are local to the actor. | operational/ephemeral |
| `commerce.support_usage` | operational/ephemeral | Local quota counters and usage samples. | operational/ephemeral |
| `commerce.support_wake` | secret or credential | Sealed callbacks require re-enrollment. | secret or credential |
| `commerce.form_submissions` | `form-submissions.json` | Private submission values, normalized addresses and mail status. | `form-submissions.json` |
| `commerce.store_settings` | `native-commerce.json` | Store-scoped store settings rows with their original keys. | `native-commerce.json` |
| `commerce.tax_rates` | `native-commerce.json` | Store-scoped tax rates rows with their original keys. | `native-commerce.json` |
| `commerce.products` | `native-commerce.json` | Store-scoped products rows with their original keys. | `native-commerce.json` |
| `commerce.product_option_values` | `native-commerce.json` | Ordered values with stable IDs. | `native-commerce.json` |
| `commerce.variant_option_values` | `native-commerce.json` | Each variant selection keyed by variant and option. | `native-commerce.json` |
| `commerce.metafield_filter_values` | derived and rebuildable | Rebuilt from filterable definitions and metafield documents after restore. | derived and rebuildable |
| `commerce.product_options` | `native-commerce.json` | Store-scoped product options rows with their original keys. | `native-commerce.json` |
| `commerce.product_media` | `native-commerce.json` | Ordered references to library files. Restore after products and files, before variants. | `native-commerce.json` |
| `commerce.product_variants` | `native-commerce.json` | Store-scoped product variants rows with their original keys. | `native-commerce.json` |
| `commerce.product_brands` | `native-commerce.json` | Store-scoped product brands rows with their original keys. | `native-commerce.json` |
| `commerce.product_brand_links` | `native-commerce.json` | Store-scoped product brand links rows with their original keys. | `native-commerce.json` |
| `commerce.product_tags` | `native-commerce.json` | Store-scoped product tags rows with their original keys. | `native-commerce.json` |
| `commerce.product_tag_links` | `native-commerce.json` | Store-scoped product tag links rows with their original keys. | `native-commerce.json` |
| `commerce.collections` | `native-commerce.json` | Store-scoped collections rows with their original keys. | `native-commerce.json` |
| `commerce.collection_products` | `native-commerce.json` | Store-scoped collection products rows with their original keys. | `native-commerce.json` |
| `commerce.content_entries` | `native-commerce.json` | Store-scoped content entries rows with their original keys. | `native-commerce.json` |
| `commerce.menus` | `native-commerce.json` | Store-scoped menus rows with their original keys. | `native-commerce.json` |
| `commerce.media_files` | `native-commerce.json` | Store-scoped media files rows with their original keys. | `native-commerce.json` |
| `media_storage_settings` | `media-storage.json` | Singleton storage settings and checkpoint. Current and previous credentials travel as sealed ciphertext with the sealing key identifier. | `media-storage.json` |
| `commerce.customers` | `native-commerce.json` | Store-scoped customers rows with their original keys. | `native-commerce.json` |
| `commerce.customer_addresses` | `native-commerce.json` | Store-scoped customer addresses rows with their original keys. | `native-commerce.json` |
| `commerce.stock_holds` | `native-commerce.json` | Reservations whose expiry is absent or strictly after the snapshot cutoff. Preserve the UUID, order and checkout IDs, inventory owner, location, quantity and original timestamps. | `native-commerce.json` |
| `commerce.stock_movements` | `native-commerce.json` | Store-scoped stock movements rows with their original keys. | `native-commerce.json` |
| `commerce.stock_documents` | `native-commerce.json` | Store-scoped stock documents rows with their original keys. | `native-commerce.json` |
| `commerce.stock_document_lines` | `native-commerce.json` | Store-scoped stock document lines rows with their original keys. | `native-commerce.json` |
| `commerce.inventory_operation_receipts` | operational/ephemeral | Owner-only applied inventory commands keep their intent and result for replay. Unused preparation permits expire on the source. | `instance-commerce-inventory_operation_receipts.json` |
| `commerce.orders` | `native-commerce.json` | Complete order rows with original keys, archived flag, ordered tags, guest checkout and business purchase snapshot. | `native-commerce.json` |
| `commerce.order_lines` | `native-commerce.json` | Store-scoped order lines rows with their original keys. | `native-commerce.json` |
| `commerce.order_shipping_lines` | `native-commerce.json` | Store-scoped order shipping lines rows with their original keys. | `native-commerce.json` |
| `commerce.discount_usage` | `discount-usage.json` | Claimed count by rule, reconciled with active redemptions on restore. | `discount-usage.json` |
| `commerce.discount_redemptions` | `discount-redemptions.json` | Order redemptions, nullable discount subjects, review flags and release history. | `discount-redemptions.json` |
| `commerce.order_discount_allocations` | `order-discount-allocations.json` | Minor-unit debit and refund attribution by order line and rule. | `order-discount-allocations.json` |
| `commerce.discount_code_batches` | operational/ephemeral | Code generation progress. Issued codes belong to the rule and survive export. | operational/ephemeral |
| `commerce.order_discounts` | `native-commerce.json` | Store-scoped order discounts rows with their original keys. | `native-commerce.json` |
| `commerce.order_fulfillment_plans` | `native-commerce.json` | Store-scoped order fulfillment plans rows with their original keys. | `native-commerce.json` |
| `commerce.order_fulfillment_lines` | `native-commerce.json` | Ordered shipment quantities linked to their order and order line. | `native-commerce.json` |
| `commerce.stock_restock_pending` | `native-commerce.json` | Exact outstanding refund stock movements by order, owner and location. | `native-commerce.json` |
| `commerce.order_fulfillments` | `native-commerce.json` | Active and reversed shipments with their original keys, locations and tracking. | `native-commerce.json` |
| `commerce.order_returns` | `native-commerce.json` | Store-scoped order returns rows with their original keys. | `native-commerce.json` |
| `commerce.order_refund_allocations` | `native-commerce.json` | Posted item and delivery amounts, tax and units keyed to the original order and refund. | `native-commerce.json` |
| `commerce.sale_inventory` | derived and rebuildable | Maps each current sale item to its effective owner and inventory identity from the restored catalog and tracking policy. | derived and rebuildable |
| `commerce.digital_assignments` | derived and rebuildable | Derived from exported relations. | derived and rebuildable |
| `commerce.digital_delivery` | derived and rebuildable | Derived from exported relations. | derived and rebuildable |
| `commerce.catalog_price_values` | derived and rebuildable | Derived from exported relations. | derived and rebuildable |
| `commerce.order_line_shipping` | derived and rebuildable | Shipment capacity after reserving unposted item refunds. | derived and rebuildable |
| `commerce.order_line_fulfillment` | derived and rebuildable | Remaining shipment slots and return matches from posted quantities. | derived and rebuildable |
| `commerce.order_line_sales` | derived and rebuildable | Line totals after posted allocations. | derived and rebuildable |
| `commerce.order_shipping_sales` | derived and rebuildable | Delivery totals after posted allocations. | derived and rebuildable |
| `commerce.order_refunds` | `native-commerce.json` | Store-scoped order refunds rows with their original keys. | `native-commerce.json` |
| `commerce.withdrawal_receipts` | `native-commerce.json` | Confirmed declarations, order links and notification event identities. | `native-commerce.json` |
| `commerce.order_notes` | `native-commerce.json` | Store-scoped order notes rows with their original keys. | `native-commerce.json` |
| `commerce.order_operation_receipts` | operational/ephemeral | Owner-only command, review and publication receipts preserve prior outcomes without repeating fulfillment or notification. | `instance-commerce-order_operation_receipts.json` |
| `commerce.order_return_lines` | `native-commerce.json` | Store-scoped order return lines rows with their original keys. | `native-commerce.json` |
| `account_codes` | secret or credential | Transient authentication material expires on the source. | secret or credential |
| `account_mail_limits` | operational/ephemeral | Local delivery throttle window. | operational/ephemeral |
| `host_sso_keys` | secret or credential | The Merqa Host control plane's sign-in key belongs to the deployment; a restored store trusts no control plane until one is set again ([host-sso.md](host-sso.md)). | secret or credential |
| `host_sso_tickets` | operational/ephemeral | Spent sign-in ticket ids, useless after 90 seconds. | operational/ephemeral |
| `expired_unverified_signups` | derived and rebuildable | View over underlying records. | derived and rebuildable |
| `font_faces` | `fonts.json` | Merchant font faces belonging to exported families. | `instance-public-font_faces.json` |
| `ops_settings` | another party's data | Legacy operator configuration. | another party's data |
| `ops_staff` | another party's data | Legacy operator configuration. | another party's data |
| `regional_nodes` | another party's data | Legacy operator configuration. | another party's data |
| `sealing_key_directory` | derived and rebuildable | Destination key directory is initialized locally. | derived and rebuildable |
| `sessions` | secret or credential | Transient authentication material expires on the source. | secret or credential |
| `starter_release_files` | derived and rebuildable | Catalog artifacts. Retained merchant theme files travel with the saved library. | derived and rebuildable |
| `starter_releases` | derived and rebuildable | Catalog artifacts. Retained merchant theme files travel with the saved library. | derived and rebuildable |
| `runtime_lease` | operational/ephemeral | Web and worker ownership is acquired anew on restore. | operational/ephemeral |
| `store_identity` | `manifest.json` | Instance UUID in the archive manifest. The transient rekey journal is excluded. | `manifest.json` |
| `store_restore_state` | operational/ephemeral | Target-local restore receipt and quarantine status. | operational/ephemeral |
| `storefront_challenge_nonces` | secret or credential | Transient authentication material expires on the source. | secret or credential |
| `stores` | `preferences.json` | Singleton merchant settings. | `instance-public-stores.json` |
| `theme_blobs` | `saved-themes.zip` | Referenced bytes travel with the saved manifests. | `saved-themes.zip` |
| `theme_body_references` | derived and rebuildable | View over underlying records. | derived and rebuildable |
| `theme_catalog_entries` | derived and rebuildable | Catalog artifacts. Retained merchant theme files travel with the saved library. | derived and rebuildable |
| `theme_catalog_release_files` | derived and rebuildable | Catalog artifacts. Retained merchant theme files travel with the saved library. | derived and rebuildable |
| `theme_catalog_releases` | derived and rebuildable | Catalog artifacts. Retained merchant theme files travel with the saved library. | derived and rebuildable |
| `theme_content_objects` | `saved-themes.zip` | Referenced bytes travel with the saved manifests. | `saved-themes.zip` |
| `theme_gc_candidates` | operational/ephemeral | Destination storage maintenance state. | operational/ephemeral |
| `theme_storage_control` | operational/ephemeral | Destination storage maintenance state. | operational/ephemeral |
| `users` | secret or credential | Engine administrator credentials are provisioned locally for the portable merchant bundle. | `instance-public-users.json` |
<!-- store-export:end -->

## Persistent exit archive and personal data erasure

Both are the store owner's alone. The session must hold the `owner` role, and every statement behind these operations checks again that the signed-in user is an unsuspended owner of that store at that moment. A team role, a custom permission, another store's owner, and a session resolved before the owner was removed or suspended get 403 `owner_required` or 404, never a byte. Plan, billing pause, Edge pause and store exit do not gate either.

### Store exit archive

`POST /api/v1/store/exit-archive` (202) queues the store's one archive: the offline exit bundle whose members are listed under "Archive format 2" as P5 exit members, split into objects of at most 8 MiB plus `manifest.json`. A request already queued or being built, and an archive generated in the last ten minutes, are returned unchanged. `GET /api/v1/store/exit-archive` reads it: `state` is `requested`, `building`, `ready` or `withdrawn`, with `reason` `erasure`, `expired` or `failed` when withdrawn. A ready archive carries `manifest_sha256`, `bytes`, `files`, `ready_at` and `expires_at` (24 hours after it was generated). An authorized owner receives HTTP 200 with `{"data":null}` before the first request.

For each media entry in manifest order, concatenate its 8 MiB volumes
(the last can be shorter). For entry zero, the first name is
`library-00000000.part-000001`. Check the complete length and SHA-256 before
restore. Index pages in format 3 use the [store export](store-export.md)
chain. Save the flat files together. A portable bundle excludes instance
credentials. A full CLI backup is sensitive and requires the source keys.

Jobs writes format 2 by default. Set `EXIT_ARCHIVE_FORMAT=3` only after
all readers support the indexed format. The first claim pins the format
for all retries of the same request. Jobs stages the media, reads back
up to four media volumes concurrently and verifies them before it uploads
the index and manifest. Keep a compatible reader for
every downloaded generation.

Only the current writer can attest to a complete, compatible generation.
A legacy generation lacks this proof, even when its recorded parts are
present. Status reports it as withdrawn with reason `failed` and a new
request can replace it immediately. No legacy object is served. Verify downloaded
archives offline with the matching reader and trusted manifest digest.
Missing media cannot be reconstructed from the database. Request a fresh
snapshot, which has its own timestamp and request ID. See the
[offline portable restore procedure](store-export.md) for the trusted digest,
matching schema and storage requirements.

Jobs builds from one repeatable snapshot under a lease, records every object's name, length and SHA-256 before it sends a byte, and writes to a bucket used for nothing else under `exit/stores/<store>/<generation>/`. The generation is the builder's lease token, so a builder that lost its lease can neither publish nor overwrite. A request gets at most five attempts. Failure or recovery of an expired lease schedules the next attempt after 30, 60, 120 or 240 seconds. Orderly cancellation under a valid lease and replacement by erasure refund the interrupted attempt. A crashed builder cannot refund an expired lease. The request then ends as `withdrawn`/`failed`. Objects of a generation no request holds are deleted by Jobs, and their records are kept until the bucket confirms each deletion.

`GET /api/v1/store/exit-archive/{request_id}/objects/{name}` downloads `manifest.json` or one volume it lists. The API reads the object from the private bucket itself; it issues no link, key or redirect. The key is built from the authenticated store and the generation the database names; `name` only selects a recorded object and is a single path segment. Each call is authorized on its own, the whole object is compared with its recorded length and digest, and the authorization (current unexpired archive, same generation, current owner) is checked a second time after that read. Only then is the first byte sent, with `Content-Length`, `X-Merqa-Content-Sha256`, `Cache-Control: private, no-store` and `X-Content-Type-Options: nosniff`. So an archive withdrawn, expired or replaced, or an owner removed, while storage was being read releases nothing; an object already verified and being sent (at most 8 MiB) is not cut off. A stored object that differs from its record answers 502 `exit_archive_integrity_failed` and none of it. At most eight objects are held per API process; more answer 429 `exit_archive_busy`.

Configure `EXIT_R2_ENDPOINT`, `EXIT_R2_BUCKET`, `EXIT_R2_ACCESS_KEY_ID` and `EXIT_R2_SECRET_ACCESS_KEY` for a private HTTPS bucket on Jobs and the API; the bucket must differ from the review, media, runtime and theme buckets. Jobs also needs an absolute `EXIT_STAGING_DIR` outside `ASSETS_DIR`, on a filesystem with advisory locking, and the review bucket to include review media. Without it, the staging directory is `exit-staging` beside an absolute `ASSETS_DIR` (`/var/lib/merqa/exit-staging` in the official image, on the same volume); with neither, Jobs refuses to start with an error that names `EXIT_STAGING_DIR`. `EXIT_STAGING_DIR` without the bucket is ignored with a warning: nothing is built. Jobs creates a missing staging directory (mode 0700) before each build. Each staging root holds at most one active build. Under the local lock Jobs clears only its reserved `.jobs-exit-build` subtree before checking for work, including after a crash; offline exports do not use that subtree. The API needs read access only. Without the bucket the API answers 503 `exit_archive_unavailable` and Jobs builds nothing.

### Personal data erasure

`POST /api/v1/store/privacy/erasures` (202) records a durable request to erase one person from this store's platform data. The body names them by `email`, by `customer_id` (a decimal string: the customer of the store's currently verified WooCommerce connection, bound to that connection's source on the server), or both. Asking again while that person's erasure is open returns the open request; a store holds at most 100 open requests (429 `erasure_requests_limit`). `GET /api/v1/store/privacy/erasures` lists the latest 50 and `GET /api/v1/store/privacy/erasures/{id}` reads one.

| `state` | Meaning |
|---|---|
| `pending` | Accepted; Jobs has not started. |
| `erasing` | Jobs is erasing matching rows. `retrying` is true while the last attempt failed; the request is retried with a growing delay and never abandoned. |
| `purging` | Every matching row is gone (`erased_at`). Private objects that held a copy still exist. |
| `completed` | Those objects are confirmed deleted (`completed_at`). The request no longer stores the email or customer ID. |

Jobs first withdraws the store's exit archive, then scans in bounded windows: submitted reviews written under that email. Each window's deletions commit together with the cursor that passed them, under a lease; a stopped worker's successor continues from the last commit and a worker that lost its lease changes nothing. An erased review loses its text, title, author, email, native identity, store replies, moderation receipts and pending WooCommerce projection in that transaction; its media leave public reads at once and are deleted from the private review bucket by the review media cleanup, which also releases their storage allowance. A reply that person wrote under someone else's review is deleted. Every transaction that erases a row also withdraws the exit archive and restarts one being built, so no archive generation containing that row can be published or downloaded afterwards. The last scan is the storefront account and checkout recovery data: for a `customer_id`, the customer's account binding under the connection's source with its wishlist and every signed-in session, and the sign-in codes issued to that customer; for an `email`, every checkout recovery captured under it, open or finished, 256 per transaction. The two are not inferred from each other: an email names no account, because the addresses in the account tables are hashes keyed with a secret only the Storefront holds and Jobs is never given it; a customer ID names no recovery, because recoveries record only the email. Sign-in rate-limit events hold only such hashes and leave by their own retention; `recovery_sessions` holds a session digest and a counter, no address. Deleting the binding does not delete the WooCommerce customer, who can sign in again and start a new one.

`completed` requires that no archive object recorded before the scan ended, and no erased review's media, remain to be deleted. The end of the row scan is not completion. Erasure does not reach WordPress: reviews, customers and orders held by WooCommerce are erased with WordPress's own privacy tools, and an archive the owner already downloaded is outside the platform.

## Store disconnection and deletion

Owner requests disconnection only after confirming their public DNS and native WordPress checkout work independently. The platform does not change merchant DNS. SaaS requires Stripe to confirm no live subscription or open/uncertain Checkout under the same account lock used for new subscriptions. Checkout is refused while an exit record exists. An unconfigured billing account with no customer/intent can exit; an existing account whose remote state cannot be verified cannot. While an in-place domain (custom-domains.md "In-place source handoff") is armed, live or in rollback, disconnection is refused with 409 `inplace_domain_connected`, checked under the store lock that arm also takes: completing the exit clears the connection the pin relies on, so that hostname would stop reaching WordPress. The owner finishes its rollback (DNS restored and verified) first; `prepared` and `restored` profiles do not block. Admin disables Disconnect with that reason.

The request persists a store-scoped exit and pauses the store in one transaction. Key rotation is refused while pending. Jobs waits for all platform host pause acknowledgements and cache purges (the platform's own work), then sends one best-effort signed Bridge disconnect command with a short timeout and completes the exit whatever the outcome (user decision 2026-11-24: when a merchant stops using the platform, the platform lets the store go and manages nothing afterwards; exit never waits for the Bridge). Completion clears the platform connection secrets and records whether Woo confirmed (`bridge: confirmed` or `unreachable` on the `store.disconnected` audit event; an unconfirmed exit keeps a note in its `last_error`); a completed exit is never retried. Bridge revokes storefront/admin commerce access, disables platform URL rewriting and new platform-gateway selection, and retains the old admin key only for replaying this exact disconnect receipt. Ordinary signed calls fail. Native Woo orders, customers, products, configuration and existing payment callbacks are preserved. A new explicit WordPress connection supersedes the receipt. A Bridge that did not receive the command falls back by itself (woo-takeover.md "The Bridge gate" and "Configuration"): the platform answers its next event delivery with `410 store_gone` and the Bridge revokes the same way, and its takeover and mail flags lapse seven days after Jobs last refreshed its configuration. The merchant points their domain back at Woo; nothing else is required of the platform. No step replays a commerce operation.

After disconnection, an explicit separate owner deletion removes the platform store and its cascading store-scoped records. Unreferenced merchant theme document bodies are collected under a lock shared by theme writers; shared starter bodies and static assets remain available to other stores; WordPress and payment-provider records are not deleted. Owner accounts are separate from stores. Reconnecting a retained store issues fresh keys while preserving the original enrollment timestamp. Platform public hosts remain paused until a fresh launch. Transactional audit records describe disconnection requests and confirmed outcomes without credentials. Explicit store deletion also removes its audit history.

## Refund replay

The API derives refund lines from original order values and lets Bridge resolve the operation key before checking current refundable quantities. For a new request Bridge validates cumulative quantities (including duplicate line IDs) inside the platform refund lock. A completed same-key request returns its receipt without another refund or restock. The key is bound to the connection, order and canonical body; changed intent returns `merqa_idempotency_conflict`. Refund receipts are durable, including refused responses. An interrupted operation retains its claim and requires reconciliation, never automatic replay after expiry. Native Woo amount/provider checks remain active; independent Woo admin writers do not share the platform lock.

## Home and connection onboarding

Home and connection onboarding can read the notification deliverability summary (notifications.md). The existing setup read `GET /api/v1/store` also includes `order_email`, with `code: order_email`, status `pass` or `warning`, a display message and a stable reason on warnings. The setup read is informational. The opening mutation requires acknowledgement.

### Prior-price notice on discounts

Discount list and detail responses expose optional read-only `prior_price_impact` with `qualifies`, `store_wide`, `affected_products` (distinct published product parents across eligible storefront markets, zero for inactive discounts, null when exact scope exceeds the recording bound), and `lookback_days` (30). An older Bridge omits the object. Show the notice for qualifying automatic monetary offers. A store-wide offer can pause all sale badges; a scoped one can pause badges for its covered offers while active and for 30 days afterwards. A campaign with an unprovable original reference needs a fresh qualified reduction. The count is independent of whether the merchant currently advertises a sale.

`POST /api/v1/discounts/prior-price-impact` with `{"discount_id"?: 42, "discount": {…the fields a save would send…}}` answers the same `PriorPriceImpact` for a draft before it is saved: the store builds the draft in memory (over the saved discount when `discount_id` is given) with the same rules as a save and counts the products it covers as if it ran. Nothing is written. It needs `discounts.write`, refuses market scopes without the Markets edition like a save, and answers 404 for a missing discount.

External app fields in custom-data.json carry external_app_id and merchant_editable. The installation in integrations.json binds the namespace to its client. Expired namespaces are omitted from definitions and documents.

Order metafields are private. Erasing a native customer by ID clears the associated order documents and invalidates their PATCH receipts in the same erasure transaction. The accounting orders remain.

## Customer support

Use `GET /api/storefront/v1/support` on the shop origin to establish a private browser cookie without creating a conversation. A signed-in customer uses a separate thread for that account in the same browser. Signing out returns to the anonymous thread. Switching accounts, losing the cookie or using a different browser changes the visible history. The cookie alone grants no access to an account or order.

When composing a message, save the displayed thread's `data.send_prefix` from GET. Build `idempotency_key` by appending a unique nonempty suffix to those 16 characters. Keep the entire key and payload unchanged across retries. The prefix binds the send to the store, visitor and current account session. It grants no access. A missing or stale binding returns 412 (`support_session_changed`) before any message or attachment is stored. Discard the pending send and reload the conversation. Never replace the prefix on an earlier draft or retry.

Send `POST` to the same path with the exact shop Origin. JSON accepts `text` and `idempotency_key`. Multipart form data accepts one `file`, the key and optional `text`. Both can include `order_id` as a positive decimal string. Only a valid account session can associate a message with a customer. Only that customer's order can be linked. The server derives the customer ID and rejects a caller-supplied `customer_id`. These identifiers stay out of visitor responses. Staff and bot replies both appear as `store`.

Use `GET /api/storefront/v1/support?after=<sequence>` to read visible messages. Continue while `more` is true. Fetch files from `/api/storefront/v1/support/files/{file_id}` with the same cookie and account context. `DELETE /api/storefront/v1/support` erases the current thread and preserves the random browser credential used by other account partitions. If the customer session has expired, writes and erasure return 401 and clear the expired login cookie. Reload account state before retrying.

While the storefront is visible, open the same-origin server-sent event stream at `GET /api/storefront/v1/support/availability` without opening a conversation. The store password gate still applies. It works even while visitor access is closed and creates no visitor cookie or conversation. The first `availability` event and subsequent changes carry only `{"enabled":true}` or `{"enabled":false}`. Ignore heartbeat comments. Reconnect for a fresh snapshot after the bounded stream ends and back off on failures. This flag grants no access to messages.

After creating a thread, open `GET /api/storefront/v1/support/events?after=<sequence>` with the last sequence actually read. The server-sent event stream sends at most one `changed` hint with an empty JSON object and closes. With no conversation it returns 204. Reconnect after a timeout or network interruption and use the regular read endpoint to catch up. Advance the cursor only after consuming the messages. Sequence numbers may skip internal actions.

The staff inbox lists conversations in descending activity order with an opaque cursor.
Thread reads accept an exclusive after sequence. Writes require the observed expected_version
and a unique idempotency_key. Staff reply takes control, takeover fences pending Bot responses,
release restores automation, handoff requests staff attention, and resolve closes the pending
item. Further guest messages reopen it without silently undoing a takeover.
A Bot can only act on pending work in bot mode. Changes to an existing request or stale
writes return conflict. Attachments are private downloads. Text expires after 90 days by default and
attachments after 30 days. No model inference or external transcript indexing is required.

### Private attachment storage

The API, storefront, cleanup worker, export and restore use the same
[attachment storage settings](../../docs/self-hosting/support-files.md).
With `MERQA_SUPPORT_STORAGE` unset or empty, managed media
(`MERQA_MANAGED_MEDIA=1`) requires the primary private R2 bucket. Other
installations use private disk by default or a complete `SUPPORT_S3_*` configuration.

Set `MERQA_SUPPORT_STORAGE=private-disk` to use
`<ASSETS_DIR>.private/support/<store UUID>/<file UUID>` even with managed media.
The store UUID comes from the store identity. This setting leaves public media
management unchanged. Unknown values, a missing assets directory in disk mode,
or combining explicit disk storage with any `SUPPORT_S3_*` setting or a managed
primary R2 bucket block attachment operations. Storage errors never switch backends.

### Support duty

Owner access uses `integrations.manage`. Read `GET /api/v1/support/duty` to obtain the automation pause flag, independent version, waiting and overdue counts, the oldest 50 waiting threads and monitored bot credentials. A successful pending scan with both support scopes records sync at most once every 15 seconds. Subscribing also starts monitoring. No successful scan for 15 minutes means stale. A scan cannot confirm a reply. Token expiry within ten minutes triggers a warning. A conversation is overdue after 15 minutes without a reply, even after takeover. The worker records incidents and can queue [signed alerts](application-events.md#support-alerts).

Send `PUT /api/v1/support/duty` with `paused`, `expected_version` and a new `idempotency_key`. Pausing empties the bot queue and blocks automated conversation actions. It preserves staff control, visitor access and authorized reporting. Resume rechecks the queue. Remove an individual grant to stop that client's access.

### Support retention and capacity

Owners with `integrations.manage` use `GET /api/v1/support/capacity` for the current policy, today's upload bytes, warning, retained payload size and recent usage. These figures omit indexes, backups and storage provider overhead. Preview a change with `POST /api/v1/support/capacity/preview` using `retention_days` (30, 90, 180 or 365) and `daily_upload_bytes` (5 MiB through 1 TiB). The impact counts reflect the current snapshot. Commit with `PUT /api/v1/support/capacity`, both limits, `expected_version`, a fresh `idempotency_key` and `confirm_expiry` true for any shorter window. Changes apply to existing history. Increasing retention cannot reopen expired records. A restore preserves configured limits and pause mode, resets local counters and rebuilds waiting state. See [support operations](support-operations.md) for the lifetime of handover records and anonymous reporting.

### Visitor access to customer support

On enable, an optional `installation_id` UUID binds visitor access to an
active app with both support scopes. Settings return that ID when linked.
Uninstall, credential revocation or loss of either scope closes linked access
and advances the settings version. Omit the ID for independent access.
A restored store keeps independent settings and drops installation links.

An owner can read `GET /api/v1/support/settings` to obtain `enabled` and the shared
store settings `version`. Access starts closed. Before the first settings record
exists, the version is zero. Use `PUT /api/v1/support/settings` with `enabled`,
the observed `expected_version` and an `idempotency_key` of 1–96 printable ASCII
characters without spaces. A successful write returns the resulting settings.
An identical retry by the same owner returns the original result. Changing the
intent under that key or writing against a stale version returns HTTP 409.

Closing visitor access retains the inbox, the right to erase, pending work and
separately authorized Bot grants. An app may supply a chat embed through a theme
extension. App installation and theme visibility do not grant visitor access.
Opening visitor access does not install an app or change a theme.
