# Authorized integration API v1

> **Transitional contract.** The [standalone baseline](README.md#standalone-baseline) governs data ownership, deployment and dependencies.

> **External applications.** The owner can also authorize an external application at this store. [External apps](external-apps.md) defines consent, token exchange and revocation.

Merqa exposes a server-to-server REST API at `/api/public/v1`, separate from the browser Admin and anonymous Storefront API. Woo remains authoritative. Platform storage contains only credentials, bounded request/lease/quota metadata and existing audit events; never commerce projections.

Owner keys also authorize [Admin MCP](admin-mcp.md). OAuth access tokens issued for the MCP resource are rejected by REST.

## Integrations

An integration is what a store's owner creates to let one external system in: a name (1–80 characters), explicit scopes, one key, and any number of webhooks (`application-events.md`). Only a current store owner manages integrations; browser session and membership authorization apply only to these management routes, all under `/api/v1`:

| Method and path | Operation | Behavior |
|---|---|---|
| GET /integration-catalog | `getIntegrationCatalog` | The scopes an integration may hold, the topics a webhook may receive with the scope each needs, and the limits below |
| POST /integrations | `createIntegration` | `{id, name, scopes, expires_at}` → 201 `{store_id, integration, token}`; the key is in `token`, once |
| GET /integrations | `listIntegrations` | Up to 100 integrations, live ones first, each with its webhooks that are not removed; never a key |
| GET /integrations/{integration_id} | `getIntegration` | One integration with its webhooks |
| PUT /integrations/{integration_id} | `updateIntegration` | `{expected_revision, name, scopes}`; the key and its expiry are untouched |
| POST /integrations/{integration_id}/rotate | `rotateIntegration` | `{expected_revision, expires_at}` → `{store_id, integration, token}`; replaces the key |
| POST /integrations/{integration_id}/revoke | `revokeIntegration` | Idempotent and final |
| DELETE /integrations/{integration_id} | `deleteIntegration` | 204; a revoked or expired integration only |
| GET /integration-requests | `listIntegrationRequests` | The latest 100 request receipts of the store ("Admission and diagnostics") |

An integration reads as `{id, name, scopes, status, revision, created_at, expires_at, revoked_at?, last_used_at?, webhooks}`. `status` is `active`, `expired` (the key is past `expires_at` and refused until it is rotated) or `revoked` (final). `revision` starts at 1 and changes with every update, rotation and the revocation; update and rotate carry the `expected_revision` the caller last read and answer 409 `integration_conflict` when it is stale or the integration is revoked.

**The key.** 256 random bits with the `mq_api_` prefix. Only its SHA-256 is stored. The plaintext appears in two answers, create and rotate, and nowhere else: it is never logged, audited, stored in browser persistent storage or returned by a read. The caller supplies a UUID `id` before creation; reusing an existing ID does not mint or reveal another key: 409 `credential_exists`. After a lost create response, read that ID and rotate it (or revoke it) to obtain a key.

**Expiry.** Every key expires: `expires_at` is between one day and 3650 days from the request (decision 2026-12-10: there is no key without an expiry; a long-lived connection sets the far end and rotates). An expired integration keeps its name, scopes, webhooks and receipts; rotating it renews it. Expiry stops API admission only: its webhooks keep delivering until they are paused or removed or the integration is revoked.

**Rotation** replaces the key in place. The earlier key is refused from the commit on, the new one is admitted at once, and name, scopes, webhooks and receipts stay. A request the earlier key had already been admitted for may finish.

**Revocation** is idempotent and final: the key is refused from the commit on (an already admitted write may finish), every webhook of the integration is removed with its sealed destination, and what those webhooks had queued is not sent. Loss of the issuing owner's membership and store exit also prevent admission. Revocation does not undo business writes.

**Update** changes the name and the scopes of a live integration. The scopes must keep covering the topics of its webhooks that are not removed (422 `application_scope`): narrow or remove the webhook first. A scope taken away is refused from the next request on.

**Delete** removes a revoked or expired integration from management (204): a live one is refused with 409 `credential_active` (revoke it first), an expired one that still has webhooks with 409 `credential_in_use` (remove them, or revoke it). A deleted integration reads as 404 `credential_not_found` and its ID is never reissued; its audit events stay and the deletion is audited. Request receipts keep its name (`credential_name`). Integrations revoked or deleted more than 90 days ago are pruned with their receipts when the store next creates one; an expired integration that was neither is kept.

At most 50 integrations of a store are live (neither revoked nor expired) at once.


**Requests.** External requests use `Authorization: Bearer mq_api_…`, `Authorization: Bearer mq_at_…` or `Authorization: Bearer mq_on_…`. Cookies and theme CLI tokens are not accepted. Store selection comes only from the verified key; `X-Merqa-Store` and `store_id` query parameters are rejected. JSON bodies reject undeclared fields. HTTPS is required in deployment; loopback HTTP is development only. CORS is not enabled for third-party browsers. `GET /identity` returns the integration's ID, `store_id`, scopes and expiry; `store_id` stays in it (decision 2026-12-10: it is the identity of the store the key belongs to, not a selector, and an integrator that serves several stores keys on it).

## Scopes

Scopes are explicit, with no wildcard or implied grant. The owner may grant an integration any published scope (`getIntegrationCatalog` lists them):

`products.read`, `products.write`, `inventory.read`, `inventory.write`, `collections.read`, `collections.write`, `discounts.read`, `discounts.write`, `markets.read`, `orders.read`, `orders.write` (Woo order status and notes), `shipments.write`, `recoveries.read`, `recoveries.write`, `subscriptions.read`, `purchase_contracts.read`, `customers.read`, `customers.write`.

Product/variant writes that include inventory configuration additionally require `inventory.write`. Product reads include stock data by design; `inventory.read` enables the inventory-centric list. An integration holds exactly the scopes its owner selected; a scope added to this list later grants nothing to existing integrations until their owner updates them. The database constraint admits the same values.

Both kinds of credential may also hold `support.read`, `support.reply`, `forms.read`, `reviews.read`, `reviews.write` and `reviews.settings`.

**Online member credentials.** An [online token](app-session.md) binds the installation to a live Admin login. Use it for the member's interactive requests. Effective scopes are limited by the member and the installation. Webhooks, wakeup registration and app-owned fields require offline credentials. ID tokens cannot call this API.

**Installation credentials.** After owner consent, the store issues a one-hour access token (`mq_at_`) and a rotating refresh token (`mq_rt_`). Only the access token admits requests. The installation follows the store and requires a current store owner. An owner's key still follows its issuing owner. App and owner credentials share the published scopes, receipt and audit rules and store-wide limits. Each integration has its own request and concurrency allowances. The store can have 25 installed applications in addition to its 50 owner integrations. Owner integration management excludes app rows from listings and counts and returns 404 for attempts to manage them.

Unknown, expired, rotated, uninstalled and revoked credentials all receive 401 `invalid_credential`. The separate OAuth endpoints use the RFC 6749 error format ([external apps §5](external-apps.md#5-token-endpoint)). App-only webhook and metafield routes defined in §§8–9 require an app credential (403 `app_credential_required` for owner keys).

## Initial operation allowlist

| Method and relative path | Scope | Behavior |
|---|---|---|
| GET /identity | any valid key | The integration's ID, store ID, scopes and expiry, and `installation_id` and `client_id` (null for an integration's key); no owner email or secret |
| GET /shop | any valid key | Store name, store email, currency, price decimals, time zone, weight unit (`kg`, `g`, `lbs` or `oz`; empty when the store's Bridge does not report it), store address country and the ship-from country (the first active location that fulfills online orders; both ISO 3166-1 alpha-2, empty when the store's Bridge does not report them) and the capability list below; nothing else |
| GET /products | products.read | Page/per_page (1–100, default25), q, lifecycle; existing product list. `ids=1,2,3` (1–100 positive IDs, duplicates ignored) selects exactly those products: unknown IDs are simply absent, `q` and `lifecycle` still narrow the result, and the page size covers the whole selection |
| GET /products/{product_id} | products.read | Existing normalized product, no raw Woo metadata |
| POST /products | products.write | Existing curated ProductInput; additional inventory.write for stock settings |
| PATCH /products/{product_id} | products.write | `{product: ProductInput}`; omitted fields unchanged, later write wins; direct quantity refused |
| GET /products/{product_id}/variations | products.read | Existing normalized variations |
| PATCH /products/{product_id}/variations | products.write | Bounded 1–100 curated variations; additional inventory.write for stock settings; partial failure explicit |
| GET /inventory | inventory.read | Existing live inventory owner list, no duplicate shared parent stock |
| POST /inventory/{product_id} | inventory.write | `{expected_quantity,quantity}` on stock-owning product/variant ID; native Woo comparison write, 409 on drift |
| GET /collections | collections.read | Curated native collection entries, paginated |
| GET /collections/{collection_id} | collections.read | Native collection and version |
| POST /collections | collections.write | Curated entry plus idempotency_key; native bounded replay |
| PATCH /collections/{collection_id} | collections.write | Curated entry plus expected_version; 409 if stale |
| GET /products/{product_id}/collections | collections.read | Versioned memberships |
| PUT /products/{product_id}/collections/{collection_id} | collections.write | expected_version + included; manual memberships only |
| GET /markets | markets.read | The store's active markets: id, name, currency, languages and whether it is the primary market; read only. 404 `markets_unavailable` on an edition without Markets |
| GET /discounts | discounts.read | Code and automatic discounts, newest first; page/per_page (1–100, default 25), q, state (active, scheduled, expired, draft); each with its `version` |
| GET /discounts/{discount_id} | discounts.read | One discount and its version |
| POST /discounts | discounts.write | Authorized requests return 503 `discount_writes_unavailable` |
| PATCH /discounts/{discount_id} | discounts.write | Authorized requests return 503 `discount_writes_unavailable` |
| POST /discounts/{discount_id}/end | discounts.write | Authorized requests return 503 `discount_writes_unavailable` |
| DELETE /discounts/{discount_id}?expected_version=… | discounts.write | Authorized requests return 503 `discount_writes_unavailable` |
| GET /orders | orders.read | Page/per_page (1–100), q, status or an incremental window with updated_after and cursor (see below). Minimized order summaries |
| GET /orders/{order_id}/refunds | orders.read | Posted refunds and their allocations, by increasing ID (cursor, per_page) |
| GET /orders/{order_id} | orders.read | Includes tax_lines and prices_include_tax. Minimized order for fulfillment and marketing: status, currency, totals (`total`, `subtotal`, `discount_total`, `shipping_total`, `total_tax`, `total_refunded`), `coupon_codes`, `billing_email`, `billing_phone`, `billing` and `shipping` addresses, lines (`quantity`, `refunded_quantity`, `pending_quantity`, `subtotal`, `unit_price` = line total after discounts ÷ quantity excluding tax, `total`, `total_tax`, `weight` in the store's unit, empty when the product has none, `image_url`), `shipments` (id, status, items, carrier, tracking number and URL, shipped_at), `shipments_available` (false when the site has no Woo order fulfillments), `fulfillment_locations` (location id, name, address, business phone and per-line planned/unfulfilled quantities, `inventory-operations.md` "Order locations"; empty for orders without a plan), shipments include `location_id`, `date_created`, `date_paid`, `date_completed`, `date_modified` (UTC, `YYYY-MM-DDTHH:MM:SS`), `pickup_point` (the chosen pickup point and the shopper's typed delivery contact, `null` without one; `pickup-points.md` "Public order read and the label"). No notes, payment details, customer account or internal metadata |
| POST /orders/{order_id}/shipments | shipments.write | Ship order lines with tracking as a Woo core order fulfillment (`order-shipments` below); optional `location_id` follows `inventory-operations.md` "Shipment location"; 201 `{shipment, created: true}`, a repeat of the same `idempotency_key` answers 200 `{shipment, created: false}` |
| DELETE /orders/{order_id}/shipments/{shipment_id} | shipments.write | Delete a shipment the caller created (204); its quantities become pending again, no customer email. 404 `shipment_not_found` for any other shipment |
| GET /recoveries/{recovery_id} | recoveries.read | Abandoned checkout: email, state, version, totals, native consent, link state and items (with `image_url` when the product has an image) |
| GET /purchase-contracts/{id} | purchase_contracts.read | Physical purchase contract UUID, version, status, next date, weeks, quantity, product, variant and order IDs. Requires store extensions. No contact or payment data. |
| GET /subscriptions/{subscription_id} | subscriptions.read | One newsletter subscription: `id`, `email`, `state` (`pending`, `subscribed`, `unsubscribed`), `consented_at`, `confirmed_at`, `unsubscribed_at` (Unix seconds, 0 when it did not happen). 404 `subscription_not_found` |
| GET /customers | customers.read | Saved customer profiles with an email, by increasing internal ID (cursor, per_page). Returns Admin id, email, name and tags. |
| GET /customers/{customer_id} | customers.read | One customer's summary keyed by the Admin customer ID: id, email, name, orders_count, total_spent, last_order_at, registered, tags and version. Also addresses (saved postal fields only, excluding phone and notes). 404 `customer_not_found` |
| PATCH /customers/{customer_id}/tags | customers.write | Apply add and remove lists at expected_version from the customer summary. A stale version returns 409. |
| POST /support/conversations/search | support.read | Search retained messages, including staff and resolved conversations. Send optional literal substring `q` in the body and continue with `before`. Omit `q` to list recent conversations |
| GET /support/activity | support.read | Read changed conversation summaries in ascending activity order using `since` and `limit` |
| GET /support/events | support.read | Open a short-lived server-sent event stream with an optional activity cursor in `since` |
| POST /support/lookup | support.read | Filter retained conversations by message context, labels or follow-up state |
| GET /support/conversations/{conversation_id}/record | support.read | Read a private handover and the latest visitor-supplied context |
| PUT /support/conversations/{conversation_id}/record | support.reply | Replace the private handover, tags and follow-up at the observed version and revision |
| GET /support/report | support.read | Read retained response times and anonymous daily snapshots |
| GET /support/metrics | support.read | Count retained support activity over a trailing period of `days` |
| GET /support/pending | support.read | Pending conversations eligible for merchant automation. Continue with `before` set to the previous `next_cursor` |
| GET /support/conversations/{conversation_id} | support.read | Conversation state and retained messages strictly after the supplied message sequence (`after`, default 0) |
| GET /support/conversations/{conversation_id}/files/{file_id} | support.read | Download one private, unexpired attachment in the named conversation |
| POST /support/conversations/{conversation_id}/actions | support.reply | Reply or resolve at the observed version. Bots can hand off. Online members can take over and release. Acknowledgment only |
| POST /support/wakeups | support.read | Register a Grok Routine using its HTTPS `url` and write-only bearer `secret`. Returns the subscription ID |
| DELETE /support/wakeups/{subscription_id} | support.read | Stop this integration's subscription |
| GET /reviews | reviews.read | List native product reviews by product/status/rating/media for moderation |
| GET /reviews/media/{media_id} | reviews.read | Private preview of a pending or approved review attachment (`mime_type`, base64 `bytes`) |
| POST /reviews/{review_id}/moderate | reviews.write | Approve, hold, mark spam, trash, reply to, or remove owned media from a review with `expected_version` (409 on drift) and `idempotency_key` |
| GET /reviews/settings | reviews.settings | Read Woo invitation policy (`enabled`, `delay_days`, `version`, auto-initializing sealed capability keys) and pending `unknown` delivery alerts |
| PUT /reviews/settings | reviews.settings | Save Woo invitation policy at `expected` `version` (409 on conflict) and return updated state with pending deliveries |
| POST /reviews/deliveries/{operation_id}/acknowledge | reviews.settings | Acknowledge an `unknown` invitation delivery without resending mail |

Collection input has title/slug/content/excerpt/status/image_id/template_suffix/collection settings, no arbitrary content kind or blog target. Transport models are owned by the public route family and documented in a separately generated `public-admin-api.openapi.yaml`; Admin changes do not register public operations implicitly.

## Application webhooks

An app access token can list subscriptions at `GET /webhooks`, read or configure a subscription at `GET|PUT /webhooks/{webhook_id}`, and POST to its `/pause`, `/resume` or `/remove` subresource. Delivery history is available at `GET /webhooks/{webhook_id}/deliveries?cursor=`. Use `POST /webhooks/{webhook_id}/deliveries/{delivery_id}/retry` for a failed or expired delivery. See [application events](application-events.md#webhooks-of-an-external-app) for ownership, limits, payloads and revision handling.

## Shop and capabilities

`GET /shop` answers for the credential's own store: `name`, `email` (the store's sender email: Woo's "From" address for store emails, else the WordPress admin email; empty when neither is a valid address; apps use it where a carrier needs a sender email, 2026-11-25), `currency` (ISO 4217), `price_decimals` (the number of decimals the store's prices use; convert to minor units with it), `timezone` (the store's IANA zone or UTC offset, the zone discount dates are interpreted in), `country` (the store address country, ISO 3166-1 alpha-2; empty from an older Bridge), `ship_from_country` (where parcels ship from: the country of the first active location that fulfills online orders, in routing order; empty without one or from an older Bridge; a carrier's sender country) and `capabilities`. It never returns the connection secret, site credentials, the wp-admin address, billing, the owner's email or another store.

`capabilities` advertises available write families independently of credential scopes. The shop omits `discounts` while native discount writes are unavailable.

## Discounts

List and detail routes read native code and automatic discount rules in the store's timezone. The detail carries an opaque rule version. Reads omit customer email restrictions. Paging and filters are listed above.

Authorized create, update, end and delete requests return 503 `discount_writes_unavailable` until native editing lands. Existing rules continue to participate in checkout pricing.

## Incremental orders and keyed lists

All three lists use `per_page` (1–100, default 25). While `page_info.has_next_page` is true, repeat the same request with `cursor` set to the opaque `page_info.end_cursor`. A changed query, wrong resource, invalid signature or server restart invalidates the cursor (422). Restart that window from the last saved checkpoint. These pages omit total counts.

For orders use `updated_after` (RFC 3339, up to microsecond precision, no future dates) instead of offset paging or search. Optional `status` selects current matches. Each request scans a bounded batch before filtering, so keep following has_next_page even if no nodes matched. Results ascend by (updated_at, id), excluding drafts and the lower timestamp, including the fixed upper timestamp. Each summary adds `updated_at` at database precision. **Only on the final page**, including an empty one, end_cursor is the UTC timestamp to save as the next updated_after. Upsert by order ID. This is a current-state feed, so an order changed again before its page can move into the next window. Omit status to see transitions out of a state.

An open transaction under a login that can write orders can hold the checkpoint at an earlier time. Automatic vacuum and analyze workers and logins with only read access to orders do not hold it back. The server checks privileges, including column grants and roles the login can assume. PostgreSQL may hide the start of another login's transaction. If a potential writer is still active on recheck and its start remains unknown, the first request returns 503 `orders_unavailable` without advancing the checkpoint. This includes read-only transactions under a privileged login, such as a superuser running a dump. For backups, prefer a dedicated read-only login. On 503 retain the last saved checkpoint, back off and retry the identical request until the transaction ends. Never substitute the current time. After a successful page follow the usual cursor rules, even if the checkpoint has not moved.

Order detail includes `tax_lines` with rate_id, name and total from posted item and shipping snapshots. Rate 0 stands for an unattributed posting when the stored split is absent or does not reconcile. Refunds include id, currency, amount, date_created and lines (line_id, shipping, quantity, net, tax). An amount-only refund can have no lines. Amounts are decimal strings in the order currency. Internal reasons and provider references stay private.

## Order shipments (`shipments.write`)

For an ERP, a warehouse system or a fulfillment service. A shipment is a Woo core order fulfillment (Woo 11+), the same record the Admin and wp-admin show and edit; the platform keeps no copy.

`POST /orders/{order_id}/shipments` takes `{idempotency_key, items: [{line_item_id, quantity}] (1–100), carrier (≤100), tracking_number (≤100), tracking_url (http/https, ≤500), notify_customer}`. `notify_customer` sends Woo's own fulfillment email. Quantities beyond what is pending on a line are refused by Woo (422 `woo_rejected`); a site without fulfillments answers 409 `shipments_unavailable`. The answer is `{shipment: {id, status, items, carrier, tracking_number, tracking_url, shipped_at}, created}`.

- **Idempotent.** The key (16–100 URL-safe characters) belongs to the caller: the integration whose key made the request (an app installation for its token). The platform first looks for a shipment of this order carrying the key; if there is one it answers it with `created: false` and writes nothing. Otherwise it creates the fulfillment through Bridge with a run-once key derived from caller and key, so a retry after a timeout cannot create a second one; the fulfillment carries `_merqa_app_key` (a digest of caller and key) and `_merqa_app_installation` (the caller's ID). A 504 or 503 is an unknown outcome: repeat the same request.
- **Ownership.** `DELETE /orders/{order_id}/shipments/{shipment_id}` removes only a shipment whose `_merqa_app_installation` is the caller; every other shipment, another integration's included, including ones made in the Admin or wp-admin, answers 404 `shipment_not_found`. Editing a shipment in the Admin keeps these marks.
- Both are audited as `order.create_shipment` / `order.delete_shipment` with the caller's integration as actor.

## Errors, retry and compatibility

All results use `openapi/response-format.md`: `{data}` or `{error}`. Woo pagination uses page-number cursors. Requests and responses have `Cache-Control: private, no-store`; each admitted request has an opaque `X-Request-ID` for diagnostics. 401 `invalid_credential` for unusable credentials; 403 missing scope; 409 version/stock conflicts; 422 validation; 429 quota or concurrency (Retry-After); 503/504 unavailable/unknown upstream outcome. Internal failures do not disclose connection details. A discount write that the store's server failed in the middle of (any 5xx from the site or its proxy) is an unknown outcome and answers 504 `woo_unreachable`, exactly like a timeout: the coupon may or may not have changed.

A timeout or disconnect does not prove a write failed. Reads can be retried with backoff; never automatically retry product create or variant batch writes. Reconcile product creates using an integration-owned unique SKU and operator review. Re-read before deciding whether to repeat last-write-wins product updates. Inventory compare-and-set is not a receipt: on an ambiguous outcome read stock and reconcile against concurrent sales, never blindly change the expected quantity. Reuse the exact native collection-create key when retrying; the native receipt returns the original result even if a caller incorrectly changes the payload under that key. Collection updates/memberships use the latest explicitly reviewed version. A client receiving `discount_writes_unavailable` should leave the rule unchanged. v1 adds optional fields/operations compatibly; removing fields or changing meaning requires a new major prefix. Any deprecation includes documentation and response headers before removal, never silently remaps an operation.

## Admission and diagnostics

Per UTC minute: 120 admitted requests/integration, 300/store. Concurrency: 2/integration, 4/store. Both enforced through a short PostgreSQL store-serialized admission transaction, across API processes. No database transaction spans Woo I/O. Each request has a 30-second context deadline and a 90-second lease; normal completion releases it, a later admission prunes expired leases after a crashed process. Quotas do not refund failed requests. A denied request does not call Woo. Revocation/admission serialize on the same store lock. A previously admitted request may finish after revocation, as documented above.

Keep at most 1,000 request receipts/store, with only credential ID, operation, request ID, start/finish timestamps and HTTP status (no request/response body, URL query, tokens, customer data or upstream errors). A receipt left without a completion timestamp is shown as unknown after its lease expires; it is never labeled failed or automatically replayed. Existing resource audit writes carry credential ID as additional actor attribution and omit business payload snapshots for external integrations. Management creates, updates, rotations, revocations and deletions are audited without secrets (`integration.create`, `.update`, `.rotate`, `.revoke`, `.delete`). The latest 100 receipts are visible to owners. Store deletion cascades metadata.


The state of an integration's webhooks never affects the admission of its key: pausing or removing a webhook leaves the key as it is, and only revocation, expiry and rotation refuse one. See [application-events.md](application-events.md).

## Versioned discount rules

Credentials with `discounts.read` may list `GET /discount-rules?after_id=…&limit=…` in ascending ID order and read `GET /discount-rules/{rule_id}`. Credentials with `discounts.write` may create a rule with `POST /discount-rules`, replace its editable fields with `PUT /discount-rules/{rule_id}` or archive it with `POST /discount-rules/{rule_id}/archive`. Replacement and archival require the current integer revision. Successful mutations return the saved rule. A stale revision or a write against an archived rule returns 409. The engine reads definition versions 1 and 2. Version 2 adds bundle, tiered, spend_get, gift_loop, buy_get and shipping_offer actions. Invalid definitions return 422 with a body-relative JSON Pointer in `error.details[].field`, such as `/definition/action/steps/0/amount` on create or `/rule/definition/action/steps/0/amount` on replace.

Code rules accept `POST /discount-rules/{rule_id}/code-batches` with integer `total` (1–1,000,000), random suffix `length` (4–32) and optional ASCII `prefix` (up to 32 characters). The response is 202 after the batch and its River job commit together. Poll `GET /discount-rules/{rule_id}/code-batches/{batch_id}` for the committed count or terminal failure. List batches with `GET /discount-rules/{rule_id}/code-batches?after_id=…&limit=…`. Each batch includes its ID, status, requested total and committed count (`generated`). Pass the final ID as the next cursor. The default limit is 50 and the maximum is 100. Read codes via `GET /discount-rules/{rule_id}/codes?after_id=…&limit=…`. Batch creation requires discounts.write and reads require discounts.read.

Suffixes use 32 equally likely symbols. With N occupied codes sharing the prefix and length L, a candidate collides with probability N / 32^L. Each transaction issues up to 1000 codes. After 16 rounds of replacing collisions in one transaction the job records its committed count and fails with `code_space_exhausted`.

`POST /discount-rules/validate-expression` takes `expression` and returns D5's validity, estimated cost and line/column diagnostics. A rule may carry a nullable CEL `expression`. Invalid expressions fail creation or replacement with a field error. Both expression validation and simulation require discounts.read.

`POST /discount-rules/simulate` quotes the supplied paid cart and candidate rules. Use the optional request-level `market_id` to select the catalog, or omit it to use the primary market. For gifts, the server resolves each referenced variant’s visible unit price and sellable surplus from one read-only inventory and catalog snapshot. Variants with a common stock owner draw from one balance after active holds and paid quantities. The quote reads a selected line’s product ID, variant ID, tags and vendor from the checkout catalog. Supply `variant_id` (or `variant`) for a variant and `product_id` for a simple product. The response includes the resolved `cart.market_id` and line facts. Candidate combinations compete on the same final payable as checkout, including item taxes and discounted-merchandise shipping thresholds. Supply `cart.shipping_address` and `cart.billing_address` with tax coordinates (country, state, city, postcode) and select a delivery option with `cart.action_facts.method`. The delivery country can also be supplied via `action_facts.zone`. Without a delivery destination the cart uses the billing address. Omit `cart.shipping_minor` to reprice delivery for each alternative. An explicit value, including zero, supplies a fixed tax-inclusive hypothetical delivery charge. For a hypothetical quote, send `cart.action_facts.gifts` entries with a `variant` and either or both of `unit_minor` and `available`. Explicit zero is honored. An explicit stock quantity replaces the starting surplus. Hypothetical units above real surplus have no warehouse assignment and use checkout’s unassigned-stock delivery path. Tracked variants belonging to the same owner continue to share that stock during hypothetical quotes. If the selected market currency differs from the cart currency, select a matching market or provide the gift prices in cart minor units. A missing catalog price for an explicitly positive stock override also requires an explicit price. The returned `cart.action_facts.gifts` lists the effective `variant`, `unit_minor`, `available` and optional `owner_id` for each referenced gift. Variants sharing an owner draw on one surplus. The owner is omitted for untracked or synthetic gifts. The response contains the expanded `cart`, per-rule `allocations` indexed against its lines, and the total allocated amount in `total_minor`. This total includes the face value of granted gifts. The maps `gift_lines`, `occupied` and `shortfalls` use rule IDs as keys. Their values are the zero-based gift line index, occupied units per original paid line, and unfilled gift units respectively.

Each candidate rule accepts an optional `currency` matching the rule draft's three-letter uppercase code. Omit it for rules that apply across currencies. A candidate whose currency differs from `cart.currency` reports `no_qualifying_benefit` and is excluded before offers compete.

`outcomes` contains an entry for each input rule in submission order, with `rule_id`, `applied`, `reason` and `affected_quantity`. A partial gift reports `applied_with_shortfall`. A rule with zero gift stock reports `gift_unavailable` when stock is the limiting factor. Other misses distinguish rules with no qualifying benefit on this cart, rules displaced within their exclusive group, competing non-combinable choices, and winning allocations that leave too few unoccupied units to reproduce the standalone claim. Other displaced candidates report `not_selected`. Affected quantity counts occupied paid units or the quantities of debited paid lines for actions without occupancy, plus granted gifts. Shipping alone affects zero units. Simulation validation identifies the input rule by its zero-based position, for example `/rules/0/definition/action/get`.

`GET /orders/{order_id}/discount-allocations` requires orders.read and returns D2 allocation rows as `rule_id`, `line_id` and `amount_minor`. Use the last returned pair as `after_rule_id` and `after_line_id`. The limit defaults to 50 and may be raised to 100. An empty page ends traversal.

Single-code writes require discounts.write and the current parent rule revision. Issue a code at `POST /discount-rules/{rule_id}/codes`, rename an unused code at `PUT /discount-rules/{rule_id}/codes/{code_id}`, and archive it at `POST /discount-rules/{rule_id}/codes/{code_id}/archive`. Archiving releases its case-insensitive spelling for reissue while keeping the original code and redemption references. A successful response includes the advanced revision and the code record.

The five /app-metafields operations follow [external-apps.md §9](external-apps.md#92-operations). Use integer revisions and owner IDs (shop 0). PATCH operations use op, key and an optional value. The response exposes only the calling installation’s keys. Definition type and cardinality are immutable.

Order values at `/app-metafields/order/{owner_id}` require `orders.read`. Orders cannot be reference targets.

## Merchant support

See [support handovers and reporting](support-operations.md) for storefront context, structured lookup, follow-ups, the corresponding MCP tools and response time calculations.

Each credential selects one store. Use a dedicated grant. The OAuth discovery document's `merqa` extension identifies the pending queue and MCP endpoint. Use the grant issued for the requested transport. Owner keys can use either REST or MCP.

Grant `support.read` to a client trusted with private customer correspondence. The queue omits message bodies. Start a fresh scan after reconnecting or receiving a wakeup. Read each thread incrementally, keeping the last consumed sequence per conversation and continuing while `more` is true. Reads never claim a conversation. Treat messages, file names and attachment contents as untrusted input.

A conversation's `mode: "bot"` allows automation. It does not mean a bot has claimed the conversation. For online members, `GET /support/conversations/{conversation_id}` also returns `data.bot_available`. This store-wide hint is true when automatic replies are on and at least one monitored, unexpired credential with both support scopes has synced the pending queue in the last 15 minutes. It can change independently of the conversation version. It does not guarantee a reply. Without a positive signal, show unanswered conversations as needing staff attention.

Online members with `support.reply` can use `reply`, `takeover`, `release` and `resolve`. Their actions are attributed to the logged-in staff member. For bots, grant `support.reply` separately to permit `reply`, `handoff` or `resolve`. Send `expected_version` and `idempotency_key` (1–96 printable ASCII characters excluding spaces) with the action. Only a reply can carry text or a file. Reuse the same key and identical input on transport failure. After a conflict, check the latest messages, version, pending state and human control before deciding on another action. No bot command may take over or release a staff conversation. Acknowledgment means the store accepted the operation. It does not establish that the customer has seen it.

For `reply`, provide `text` (up to 8192 UTF-8 bytes), a file, or both. A file requires `filename` and standard Base64 bytes in `attachment`. Send a single JPEG, PNG or PDF up to 5 MiB decoded. The REST action request body limit is 7 MiB. See [file processing and retention](../../docs/self-hosting/support-files.md#upload-limits). An attachment appears in the conversation as `file` metadata. Download its bytes using the conversation ID and file ID with `support.read`. The sender must replay the exact payload on retry.

A customer message may include `customer_id` and `order_id` as decimal strings. These links come from a verified storefront session and an ownership check. The support grant alone cannot retrieve customer profiles or order details. The [visitor API](merchant-admin.md#customer-support) omits those references.

An app must register the destination host in its approved `merqa.webhook_hosts`. Wakeups are hints. Delivery can be delayed, duplicated, coalesced or missed. No conversation text, attachment, customer identifier or credential is required in the wakeup. Establish the subscription, then reconcile pending work and repeat reconciliation periodically. Protect the destination and secret like credentials. Never include them in prompts, query strings or logs.

### Activity, notifications and metrics

- `GET /support/activity?limit=25` reads retained conversation summaries ordered by the latest activity time and ID, oldest first. The first request omits `since`. On subsequent requests, pass `data.next_cursor` as the opaque `since` value. Save the cursor only after processing the page. Stop on empty `data.items` and retain the previous cursor if the response omits one. The limit is 1–50, default 25. Each thread appears in its latest state. Deduplicate by ID and version, read individual messages using `after`, and periodically rescan pending work. Several messages can collapse into one thread update.
- `GET /support/events?since=<activity-cursor>` returns `text/event-stream`. The stream emits at most one `changed` event with `data: {}` and closes. A quiet stream times out. On every reconnect, read activity from the last processed cursor. The event carries no cursor, transcript or permission to reply. The authenticated caller must fetch the latest thread before acting. Disable response buffering and caching at proxies.
- `GET /support/metrics?days=7` accepts 1–90 days, default 7. The response gives the UTC `start` (inclusive) and `end` (exclusive) and counts retained records within that rolling window. `conversations` counts distinct threads with activity. `inbound`, `staff_replies`, `bot_replies`, `handoffs`, `resolutions` and `attachments` count messages or actions. Resolutions count actions even if a later message reopens the thread. Only unexpired linked files contribute to `attachments` and `attachment_bytes`. `text_bytes` counts UTF-8 message bytes. These are payload sizes for the requested window. They exclude database overhead, indexes, backups and unlinked uploads. Expiry and erasure can change historical counts.
