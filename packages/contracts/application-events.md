# Webhooks of an integration and store-topic event delivery

> **Transitional contract.** The [standalone baseline](README.md#standalone-baseline) governs data ownership, deployment and dependencies.

> Owner integrations and [external apps](external-apps.md#8-app-managed-webhooks) use the same delivery protocol.

A webhook is not a public app marketplace, an OAuth distribution system or a way around the public API's scopes. The platform delivers the events: it records each store topic as an ordinary platform event (`platform-events.md`) and fans it out to the webhooks that hold the topic. No Redis, message broker or separate queue service is involved.

## Webhooks

A webhook belongs to one integration and never moves to another. An integration has any number of them. Platform PostgreSQL stores each: UUID, its integration, creator, name (1–80 characters), topics, desired state, revision, timestamps, and its callback URL and signing secret sealed together with the platform's sealing key (one sealed value that names the webhook; never returned, logged or audited). It stores the deliveries (`app_event_deliveries`) with the exact body sent, which carries the identities and order discount summary described below. Decision 2026-12-10: the tables keep their names (`integration_tokens`, `application_installations`, `app_event_deliveries`) until the app platform is deleted; no rename in G1.

Only a current store owner manages owner integration webhooks and reads their delivery records, under `/api/v1/integrations/{integration_id}/webhooks`:

| Method and path | Operation | Behavior |
|---|---|---|
| PUT /{webhook_id} | `commandWebhook` | `{expected_revision, name, state, topics, callback_url, signing_secret}`; `expected_revision` 0 creates the webhook under the caller-chosen UUID |
| GET /{webhook_id} | `getWebhook` | One webhook; never its destination |
| POST /{webhook_id}/pause, /resume, /remove | `pauseWebhook`, `resumeWebhook`, `removeWebhook` | `{expected_revision}`; the state change alone, with the recorded name, topics and destination |
| GET /{webhook_id}/deliveries?cursor= | `listWebhookDeliveries` | A page of delivery records, newest first |
| POST /{webhook_id}/test | `testWebhook` | `{event_id}`; queues an `app.test` notification |
| POST /{webhook_id}/deliveries/{delivery_id}/retry | `retryWebhookDelivery` | Starts one new round for a failed or expired delivery |
| POST /{webhook_id}/deliveries/{delivery_id}/deliver | `runWebhookDelivery` | Makes a pending or retrying delivery due at once |

A webhook reads as `{id, integration_id, name, topics, desired_state, status, revision, created_at, updated_at}`; an integration's read lists its webhooks that are not removed (`getIntegration`). A webhook addressed under an integration it does not belong to, or one that does not exist, is 404 `webhook_not_found`; a stale revision or a removed webhook is 409 `webhook_conflict`; a command the rules below refuse is 422 `invalid_credential_request`, and one whose topics the integration's scopes do not cover is 422 `application_scope`.

**A webhook and its integration's key are independent.** Pausing, resuming or removing a webhook never changes the admission of the key. The key's expiry does not stop the webhooks: they deliver until they are paused or removed or the integration is revoked. Revoking the integration removes every webhook of it (`public-admin-api.md` "Integrations"). The key is never sent to a callback.

Payloads carry an event UUID, version, type, store ID, time and the native resource identity (plus a parent identity where needed), not customer information, order data, product snapshots or secrets (order topics include the bounded discount summary described below; `store_id` stays in it, as in `GET /identity`). Consumers deduplicate event IDs and read the current state through the public API with the integration's key, which is why a topic needs a scope ("Topics"). They must tolerate coalescing, duplicates and out-of-order notifications and reconcile periodically: a webhook is a change notification, not a transaction log. A capture that could not be recorded is reported later as `catalog.sync_required`.

### Discount allocations on order events

External apps receive only the identity envelope and use `orders.read` for details. For owner webhooks on order.created, order.paid, order.fulfilled, order.cancelled and order.refunded, delivery captures persisted allocations at fan-out time. When the order has allocations, `discount_allocations` lists summaries in ascending rule ID order. Each entry contains `rule_id`, the redeemed `code` (null for automatic rules), `amount_minor` summed in the order currency, and `line_count`. The stored delivery body is limited to 16 KiB. If only a prefix of the summaries fits, `allocations_truncated` is true. The `allocations_path` field identifies the order's paged public allocation resource. Retries reuse the captured body. Discount change events carry only identities.

## Lifecycle

Owner commands carry the expected revision and run in one short store-serialized PostgreSQL transaction; no network call is made. Every accepted command raises the revision.

States: `desired_state` is `active`, `paused` or `removed`; `status` is the same, except that a paused webhook without a destination reads `setup_required`. A removed webhook is never reactivated.

- **Destination.** Creating a webhook active, activating one, or a command that supplies a callback URL or a signing secret requires both (a URL alone or a secret alone is refused). The URL must be HTTPS on the default port, at most 2048 characters, without userinfo or fragment, and a literal IP host must be a public address; the secret is 32–256 URL-safe characters. A command that supplies neither keeps the recorded destination. What a host name resolves to is judged when the delivery is sent ("Delivery protocol and network boundary").
- **Topics.** At least one published topic, each once. The integration's scopes must include the scope of every topic, in any state but `removed`.
- **Pause, resume, remove.** The three state routes change the state only. Resume needs a recorded destination. Removal clears the sealed destination.
- **Queued deliveries.** Any command (reconfiguration, rename, topic change, pause, resume, removal) cancels, in the same transaction, the webhook's deliveries that were queued under an earlier revision (`grant_changed`); resume admits new events, not the cancelled backlog. A send already in flight may finish.
- **Limits.** At most 50 webhooks created by the owner are active with a destination at once; activating one more is refused. The owner keeps at most 200 webhook identities, removed ones included; removed webhooks are deleted, with their delivery records, 90 days after removal when the store next creates a webhook or an integration.

Commands are audited without the destination: `webhook.command` for every configuration or state command, and `webhook.test`, `webhook.retry` and `webhook.deliver` for the delivery actions.

## Topics

`getIntegrationCatalog` lists the topics a webhook may hold and the scope each needs:

| Topics | Scope |
|---|---|
| `product.changed`, `product.deleted` | `products.read` |
| `inventory.changed` | `inventory.read` |
| `collection.changed`, `collection.deleted` | `collections.read` |
| `discount.changed`, `discount.deleted` | `discounts.read` |
| `order.created`, `order.paid`, `order.fulfilled`, `order.cancelled`, `order.refunded` | `orders.read` |
| `withdrawal.received` | `orders.read` |
| `product.viewed`, `cart.added` | `subscriptions.read` |
| `checkout.abandoned` | `recoveries.read` |
| `purchase_contract.activated`, `purchase_contract.renewed`, `purchase_contract.attention`, `purchase_contract.skipped`, `purchase_contract.paused`, `purchase_contract.cancelled` | `purchase_contracts.read` |
| `subscription.changed` | `subscriptions.read` |
| `support.alert` | `support.read` |

An active webhook can opt in to inbox duty alerts. Use a destination that
can reach staff independently of the bot. An alert carries
`"resource":{"id":0,"reason":"overdue"}`. The reason is one of `overdue`
(a customer has waited 15 minutes for a reply), `offline` (a monitored bot
has not checked pending work for 15 minutes), `expiring` (its credential
expires within 10 minutes), or `expired`. A single notification can cover
multiple incidents of the same kind in one sweep. Jobs records the alert
and queues signed deliveries in one transaction. Deduplicate by event ID.
No transcript, credential, conversation or customer ID is sent. Review current
status in the store before acting. An alert can arrive after recovery.

`catalog.sync_required` goes to every active webhook and `app.test` to the one its owner tests; neither is chosen. An owner's webhook receives the order, checkout and subscription topics because the owner configured it: there is no further marketing-consent check on these identity-only notifications, and what the receiver may do with the data it then reads is the owner's responsibility. Storefront observations carry product and subscription IDs and require marketing permission at intake. App-private row events belong to the owning installation.

## Which events are delivered

A store topic is delivered to a webhook only when all of these hold when the platform consumes the event:

- **Origin.** The event's `origin` is `platform` (`platform-events.md` "Envelope"). `catalog.sync_required` is delivered whatever the origin.
- **Subscription.** The webhook is active, has a destination and holds the topic.

There is no plan or edition check on an integration's webhooks. The `apps` consumer of the registry (`platform-events.md` "Consumption and cleanup") inserts, in one transaction with its receipt, one delivery per receiving webhook with a stable delivery ID; redelivery of the bus message adds nothing. Where the app platform still exists, installed apps are added as subscribers through the same seam with their own rules (`apps.md`).

## Delivery protocol and network boundary

The body is `{id, version:1, type, store_id, time, resource}` where `id` is the platform event's ID, `time` its RFC3339 UTC time and `resource` the native identities as integers: `{id}` (`parent_id` added for a variation's product, `refund_id` for `order.refunded` from a refund) and `{id: 0}` for `catalog.sync_required` and `app.test`. Header `X-Merqa-Event-ID` identifies the event, `X-Merqa-Delivery-ID` this webhook's delivery, `X-Merqa-Topic` the topic, and `X-Merqa-Signature` contains `t=<unix seconds>,v1=<hex HMAC-SHA256>` over `<timestamp>.<exact body>` with the webhook's signing secret. Every attempt of a delivery, and an owner's retry of it, sends the same body, event ID and delivery ID with a fresh timestamp. Receivers verify the signature and a short timestamp tolerance, then durably deduplicate by event ID before performing work. A 2xx receipt means accepted by the endpoint, not successful downstream processing.

Jobs sends webhooks' deliveries in its `application_events` round. A round takes due deliveries in turns over (store, webhook) pairs, at most two of a pair per turn, and repeats turns for up to 45 seconds, so one store's backlog or one slow endpoint holds the others back by at most one send per turn. A round that gets no answer in time from an endpoint host sends nothing more to that host until the next round: its other deliveries stay as they were, with no attempt counted. A webhook's deliveries are attempted oldest first, and a pair with a delivery in flight is not claimed again until that attempt ends.

**Network boundary.** Deliveries leave through the platform's public-egress client: HTTPS on the default port, every address the host name resolves to must be public (loopback, private, link-local, carrier-grade NAT, metadata and other reserved ranges are refused, IPv4 and IPv6), the resolved address is pinned for the connection, TLS is verified, redirects are not followed, no proxy is used, and connection time, response time and response size are bounded. A destination that is not admitted fails the delivery at once without a request and without retries (`destination_refused`); the owner corrects the callback URL and retries.

States: `pending` → `sending` → `accepted`, `retry`, `failed` or `expired`; `cancelled` when it no longer applies. A sending claim has a two-minute lease; a crash reuses the same body and IDs. No answer, 408, 429 and 5xx retry after 1 min, 5 min, 30 min, 2 h, 6 h; other answers, redirects included, fail (`endpoint_rejected`). Six attempts end the round as `failed` (`attempt_limit`), the 24-hour round deadline as `expired` (`deadline`); there is no infinite retry. An owner retry of a failed or expired delivery starts one new bounded round with the same body and identity, for an active webhook at its current revision, within 30 days of the delivery's creation; accepted and cancelled deliveries cannot be replayed. "Deliver now" makes a pending or retrying delivery due at once; the next delivery round (every 15 seconds) sends it.

**Delivery records.** `listWebhookDeliveries` returns `{items, next_cursor, capture_warning}`: up to 100 records per page, newest first, behind an opaque keyset cursor over the immutable creation time and delivery ID, so retained failures stay reachable behind any number of newer successes. A record is `{delivery_id, event_id, topic, state, attempts, round_attempts, created_at, updated_at, due, http_status, reason}`: RFC 3339 date-time strings for `created_at`, `updated_at` and the next attempt (`due`, null outside pending/retry). The optional warning value is null when absent and otherwise contains `event_id`, RFC 3339 `at` and `reason`. Records contain bounded status, attempt, time and reason metadata, never a response body. At most 1000 unresolved deliveries per webhook are kept; an event arriving at a full queue is not queued for it and the webhook shows a capacity warning naming that event (`capture_warning`); nothing unresolved is deleted to make room. Finished deliveries are kept 31 days.

`app.test` is queued by the owner's test command with a caller-chosen event UUID (repeating it queues nothing more) and delivered like any other.


## Native store writes

Native product and variant writes, stock changes, collection edits and membership changes, and order lifecycle transitions publish identity-only events in the transaction that changes the resource. Creating and updating a product both publish `product.changed`. Deleting it publishes `product.deleted`. A replay of a completed creation command returns its saved result. For provider payments and refunds the payment outbox supplies the corresponding order facts.

An abandoned native cart is identified by its recovery resource ID. A matching owner webhook can receive its abandonment event when the due cart is marked abandoned and has no subsequent order. A customer's profile, address, tags or notes have no published change topic.

## Support alerts

Subscribe to `support.alert` with `support.read` to notify an operator. The resource contains `id` zero and `reason` of `overdue`, `offline`, `expiring` or `expired`. No message, customer ID or token is included. An incident batch can represent many conversations. Deduplicate deliveries by event ID and recheck [current duty](merchant-admin.md#support-duty) before acting. This subscription is separate from the pending-work wakeup.

## Store topics recorded by the Bridge

The Bridge (`ApplicationEvents.php`) records these platform events with the same triggers it used before; each carries the identities above in its envelope (`platform-events.md` "Envelope"). A store without a configured event endpoint records nothing.

- `withdrawal.received` (scope `orders.read`, kind `withdrawal`): the receipt ID, with the order ID in `parent_id` when matched. The statement and contact details stay in Woo.
- `product.changed`, `product.deleted` (kind `product`, `parent_id` for a variation's product): Woo creates or saves a product or variation, changes its collection membership or its `_merqa_` metadata, restores it from the trash; trashing and permanent deletion record `product.deleted`. `inventory.changed`: stock set on a product or variation.
- `collection.changed`, `collection.deleted` (kind `collection`): a collection is created, edited, deleted, its metadata changes, or a product joins or leaves it (at most 200 collections per membership change).
- `discount.changed`, `discount.deleted` (kind `discount`, below).
- Order topics (kind `order`) and `checkout.abandoned`, `subscription.changed` (below).
- `app_data.row_created`, `app_data.rows_deleted` (kind `app_data`, id = the owning installation, with `collection` and `ids`; `app-data.md` "Row events").
- `catalog.sync_required` (kind `catalog`, id `0`): an earlier store-topic capture could not be recorded; it is recorded with the next capture that succeeds, or by the next tick.

One request recording the same change twice records it once while the first is unsent (`platform-events.md`). The types above are recorded by `ApplicationEvents` only; `EventSources` does not record them again. The `order.created` marketing topic is recorded by `EventSources` as described below.

### Discount topics

The catalog reserves these topics for successful discount writes. Admin and public REST currently expose read-only native discount rules. Write requests return `discount_writes_unavailable` and produce no event.

### Marketing topics

A webhook whose integration holds the scope ("Topics"), and an installed app (`apps.md`), may hold `checkout.abandoned`, `order.created`, `order.paid`, `order.fulfilled`, `order.cancelled`, `order.refunded` and `subscription.changed`. Payloads are identities only: `{id}` (the recovery, order or subscription ID), and `order.refunded` from a refund adds `refund_id`.

- `order.created`: an order exists outside the draft states, once per order, whoever creates it (checkout, wp-admin, Woo REST, an ERP): a new order in another status, or a status change out of `checkout-draft`, `draft` or `auto-draft` (`EventSources::order_created`). A test order carries `changes.field=test` in the internal envelope. The app receives only the order identity. The separate billing event `order.counted` is outside the app topic catalog.
- `order.paid`: a status change into a paid status (`wc_get_is_paid_statuses()`, `processing` and `completed` by default) from a status that is not.
- `order.fulfilled`: a status change to `completed`. `order.cancelled`: to `cancelled`.
- `order.refunded`: every refund Woo records (`woocommerce_order_refunded`, with `refund_id`) and a status change to `refunded`.
- `checkout.abandoned` (kind `checkout`; recovery records exist only for the platform checkout, so its origin is `platform`): abandonment is time-derived (a recovery record left without a cart change for an hour, `checkout-recovery.md`), so the Bridge's platform event tick, at most every five minutes, records open records whose last change is between one and 24 hours old and was not yet announced, at most 50 per tick, and marks the announced change on the record (`_merqa_abandon_announced`). A new cart change makes the record announceable again after its own hour. A failed capture leaves it unannounced for the next tick.
- `subscription.changed`: a newsletter subscription is confirmed or unsubscribed through its links (`Subscriptions.php`). A pending request is not announced.

The consumer reads the current state through the public API (`GET /recoveries/{id}`, `GET /orders/{id}`, `GET /subscriptions/{id}`) and tolerates duplicates and order changes; an order event says that something happened to the order, not which state it is in now.

### Commerce v2 ledger facts (P4 integration contract)

For ledger-managed orders the payment process writes an immutable, consent-eligible order fact in the **same transaction** as the financial transition, unique by `(store_id, topic, stable_business_identity)`. A replay uses the original event UUID, event time and digest. Projecting that transition into Woo must not emit a second `order.*` topic. Native orders are unchanged. The outbox is not a payment command, a public event intake or a way to grant an app access. Existing fan-out, entitlement and consent checks still apply.

For a refund the public `order.refunded` fact is due when the verified native refund has both Woo IDs. The order ID must match the original order recorded with the capture's native lines. Commit that order/refund pair to the outbox with the change from `confirmed` to `projected`; a provider confirmation alone has no native refund ID and publishes nothing. A conflict appending the fact leaves projection unacknowledged. A replay of the same verified projection must not allocate a new fact.

Jobs takes one due fact per scheduling turn, rotating stores by least recently served and skipping stores with active work. In one short transaction it inserts a River job and records its job ID on the fact. After a claim expires, replace a missing or terminal job, or a worker that failed to finish; do not supersede a still-runnable job just because the queue is slow. Use PG time for expiry and fence stale workers by job ID. River carries **only** store ID, event ID and lowercase SHA-256 of the immutable version-1 envelope bytes. Jobs reloads the bound fact; the platform event log receives only its `origin=platform` envelope and native resource IDs. Its durable `(store_id,event_id,consumer)` receipt binds that digest and commits with publication and acknowledgement, independently of River job retention. A duplicate with a different digest is not a successful receipt.

Jobs can acknowledge an existing completed fact, not write event payloads. A database receipt trigger publishes only that fact's identity envelope from immutable ledger data; an unknown reference, wrong digest or unfinished fact cannot publish. Jobs has no INSERT on the general event log.

Internal `payment.recheck` work is never published to apps. The authenticated payment process resolves the original checkout/command from the trusted fact, recovers a missing Woo identity by one `status` lookup, and checks drift with bounded `state`; only that process may interpret funds. Jobs requests recheck using the same three-part reference on every attempt. The receiver must deduplicate or look up that reference even after losing the reply. No credentials, amounts, shopper data or authority to charge/refund travel with the job. Transient failures persist a backoff with no attempt-based discard. Malformed facts are isolated and alerted by identity only; after correcting the cause, re-drive the same immutable fact and digest. Downgrade and mirror removal do not stop this drain.

For each Jobs→payments refund recheck, Jobs creates a fresh one-use secret outside River and binds its SHA-256 to the working outbox lease. Only the loopback `POST /internal/jobs/refund-recheck` consumes it, against the original store, event, digest, refund command and unexpired PG lease. The request cannot select a receipt, provider or operation. A repeat after a lost response needs a fresh lease. Only the payments process can attest completion in PG, and only after a failed refund or a confirmed native projection. An HTTP success alone cannot acknowledge a pending refund.

## Acceptance

Tests against real PostgreSQL prove: a webhook belongs to its integration and is not reachable under another; the sealed destination is never returned and opens only for its webhook; unsafe destinations and stale revisions are refused; every lifecycle command cancels what was queued; pause and resume leave the integration's key admitted; revoking the integration removes its webhooks and cancels their queue; fan-out once per receiving webhook with the signed body and a stable event ID; bounded retries, deadlines and the owner's retry; a destination on a private network is refused at dial time without a retry; delivery records page by cursor.

## Withdrawal topic

See [Withdrawal from a distance contract](withdrawal.md) for the market setting, request and response fields, storage and delivery rules.


For Merqa checkout orders, order marketing topics use the purpose decision accompanying placement. Withdrawal with the originating browser disables later marketing status events in Woo. Captured provider deliveries cannot be recalled. Native merchant changes, order-volume accounting and subscription-specific consent remain independent. See [Storefront tracking consent](./storefront-consent.md).

## Consented storefront observations

The same-origin collector accepts `{"topic":"product.viewed","product":19}` on product views and `cart.added` after successful cart additions. A public page advertises only store-level interest. The consent script reads cookie presence from the request. On a possible product view or successful cart addition, a consenting browser with that hint checks `GET /__merqa/consent.js?shopper=1`. Its private JSON boolean says only whether Woo knows an email for the shopper. Anonymous browsers send no observations. The collector verifies origin, referring market and marketing permission on every request and uses the same private lookup. Capture requires a confirmed Woo subscription reference. At delivery the app reads its current state and checks provider suppression. GPC vetoes marketing in required markets. In legacy markets marketing is allowed until the shopper opts out, and GPC counts as that opt-out while the shopper has made no choice on the store (storefront-consent.md "Two kinds of market"). Previews and foreign origins cannot emit.

Each Storefront process caches both Woo answers for ten minutes, keyed by store and a SHA-256 digest of the active customer or cart credential. Concurrent reads of one key share one request. Each store can start 30 subscriber reads per rolling minute. A 750 ms timeout or a failed read returns unknown for one minute. Cache or admission exhaustion also returns unknown. Successful same-session newsletter and checkout identity changes invalidate the local entry. Other processes and external changes can take ten minutes to age out.

A store has a separate per-process ceiling of 120 eligible submissions per minute. Each fixed UTC half-hour admits one receipt per store, Woo subscription, product and topic, including across tabs and guest-to-account transitions. The platform bus carries `resource: {"kind":"subscribed_product","id":"19","parent_id":"77"}`. Jobs signs `"resource":{"id":19,"subscription_id":77}`. The app resolves the email with its existing subscriptions.read grant and checks provider suppression before sending. Old anonymous events are retired at Jobs and the receiver. No credentials, email address, customer record or browsing history beyond these event references enter the platform database or logs. Raw Bridge ingress and custom webhooks cannot claim these topics.

## Webhooks of an external app

An app must supply both destination fields at creation, including for a paused webhook. On reauthorization the same transaction trims unauthorized topics and removes any subscription whose destination host is no longer registered. Queued deliveries of affected subscriptions are cancelled.

- **An app manages its own webhooks with its token.** The public API provides `GET /webhooks`, `GET|PUT /webhooks/{webhook_id}`, `POST /webhooks/{webhook_id}/pause|resume|remove`, `GET /webhooks/{webhook_id}/deliveries` and `POST /webhooks/{webhook_id}/deliveries/{delivery_id}/retry`, with the command shape, lifecycle, limits and delivery protocol of this contract. They call the same service methods as the owner's routes; the caller is the app's own integration instead of an owner.
- **Ownership.** An app sees and changes only the webhooks of its installation; every other webhook is 404 `webhook_not_found`. An owner's `mq_api_` key gets 403 `app_credential_required` on these routes: an owner integration's webhooks stay managed in the Admin. The owner sees an app's webhooks and their delivery health in the Apps page, read-only; they are not reachable under `/api/v1/integrations/…`.
- **Callback hosts.** The host of an app webhook's `callback_url` must be one of the `webhook_hosts` in the app's stored metadata snapshot (422 otherwise). The network boundary is unchanged: public addresses only, for self-hosted instances too (decision 2026-12-11: no switch for private destinations).
- **Limits.** Each installation has its own allowance of 5 non-removed subscriptions and 20 identities including retained removals. Uninstall releases the allowance. Owner quotas are independent.
- **Signing secret.** Supplied by the app when it creates the webhook, as today. There is no other channel for secrets.
- **`app.uninstalled`.** Not a topic an app chooses. When an app is uninstalled, the transaction removes its webhooks and cancels their queue, except that the oldest active webhook with a destination receives exactly one `app.uninstalled` delivery (`resource: {id: 0}`), signed and retried like any other for at most one round; that webhook accepts no other event and is removed, with its sealed destination, in the transaction that records the delivery's final state. The notification is best effort: the app's next API call answering 401 is authoritative.
  The only eligible paused destination belongs to an uninstalled app and holds exactly that topic. It cannot be resumed. Reinstalling retires the old destination, and the archive excludes these transient destinations alongside the delivery queue.
- **Reduced scopes.** When the owner takes a scope away from an app, the topics that scope covered leave the app's webhooks in the same transaction, and a webhook left without topics is removed (for an owner's integration the rule stays 422 `application_scope`).
- **Revoked credentials are not an uninstall.** An app whose tokens were revoked after a detected reuse keeps its webhooks; deliveries continue and carry identities only.
- **Not in the approved direction:** dual signing secrets for rotation, automatic pausing of a failing endpoint, a topic for customer profile changes.


## Physical purchase contracts

The resource contains the contract UUID as `id`, the integer `version` and, when applicable, `cycle` and `order_id`. Deduplicate by the delivery event ID. If versions are missing or arrive out of order, read the latest contract. Record revenue only on `order.paid`, using the order ID to correlate a renewal. These events carry no payment references, staff notes, addresses or email. The store must enable extensions and grant the separate read scope.
