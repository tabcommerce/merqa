# Background jobs

Run the combined [server](../server/README.md) or select the worker role.
The default Jobs pool has four connections and a 12-minute statement timeout.
[Scheduling and leases](../../packages/contracts/runtime-quiescence.md) describe
idle behavior, commit notifications and recovery.

## Queues and delivery

River handles unique active jobs, retries and rescue. Each job reports its own
timeout plus one minute. Rescue waits at least two minutes. Notification consumers
commit the event and queued work together. Workers load native orders, render
templates and send through verified SMTP or Resend settings. Uncertain sends are
recorded as `unknown`. Prune up to 1,000 messages acknowledged by all consumers
and older than seven days at a time.

Consumers have a 45-second handling deadline. Retry transient failures. Quarantine
malformed payloads and PostgreSQL data or integrity violations with the consumer,
event ID, category, truncated error and payload digest. Omit payloads. Suspend
quarantine after ten consecutive quarantines without success. Retention is 30 days.
Replay locks the row, rechecks the original digest and skips missing, changed or
superseded messages. Success removes the quarantine record.

Webhook delivery claims up to two events per target per turn in order, within a
45-second budget. Skip targets with live leases. A timed-out host sits out the rest
of the sweep. Release unstarted deliveries without consuming attempts.

## Media

`merchant_media_publish` claims a staged upload every five seconds. Configure
separate `MEDIA_R2_STAGING_` and `MEDIA_R2_PUBLIC_` settings for `ENDPOINT`,
`BUCKET`, `ACCESS_KEY_ID` and `SECRET_ACCESS_KEY`. The private staging endpoint
must match the API. Use absolute paths for `MEDIA_PDF_VALIDATOR` (qpdf 12.4.2)
and `MEDIA_RASTER_TOOL` (ImageMagick 7.1.2-36 supporting JPEG, PNG, WebP, GIF and
AVIF). An entirely empty configuration disables publishing. Partial or incompatible
settings fail startup. Publication records the file and settles capacity atomically.

Review photos are limited to 5 MiB, 8,192 pixels per side and 16 Mi pixels.
Go re-encodes JPEG and PNG. Static WebP needs ImageMagick with WebP support.
Limit processing to 20 seconds, 256 MiB pixel cache, no mapped or disk cache
and a 1 GiB address-space limit via `prlimit` on Linux. Videos allow 20 MiB,
60 seconds, one video and at most one audio track. Validate unfragmented MP4
(H.264 avc1) or WebM (VP8/VP9 with Opus or Vorbis) structure within 20 seconds.
Keep the original bytes. Structural validation does not guarantee playback.

## Market and storefront work

Hourly `market_fx` fetches Frankfurter daily USD rates. Reject future quotes,
quotes older than seven days, missing currencies and changes over 20%. Retain
the previous rate and failure reason. `session_delivery` releases settled session
buffers after persisting delivery to analytics buckets.

## Review invitations

The hourly review sweep reads completed native orders, excludes refunded quantities and reviewed products, and checks the invitation policy. Up to five pages of 50 orders are processed per store. The worker signs order-bound links and uses the store’s verified email provider.

A store-scoped claim reserves each operation before sending. An existing one-click opt-out suppresses the invitation. A temporary pre-acceptance failure may retry. An ambiguous send remains unknown.

## Theme development cleanup

Core `theme_gc` runs every minute under the existing PostgreSQL scheduler, with a 30-second lease and 20-second run deadline. Set `ASSETS_DIR` to the same shared directory as API/Storefront; without it, metadata expires but bytes and staging remain pending. Batches handle at most 100 metadata identities, 100 legacy asset deletions, 1,000 asset directory entries and 100 staging traversal steps. Streaming cursors close at worker shutdown and restart safely. Grace starts at the first observation without a reference and resets when any writer attaches that hash; deletion waits 48 hours. The global body advisory lock serializes reference changes against collection. Private content generations are claimed in pages until the deadline or an empty page. A failed deletion remains retiring and is skipped for the rest of the run. Errors retain candidates and retry next minute. Logs contain only operational identifiers and error classes, never theme or Woo content.

History keeps the latest 50 revisions and protects live, preview, upload and
publication references. See [theme storage](../../packages/contracts/theme-catalog.md).

Product feeds retry after 2, 4, 8 and then 15 minutes. Success clears the delay.
For each immutable feed version, generation consumes its unexpired upload ticket
in the publication transaction. Collection rotates due tickets to a 30-second
delete lease and rechecks links before releasing the database connection.
Only the new ticket can acknowledge a DELETE. A lost acknowledgement expires
for retry. Generated files always use fresh physical keys unless an unchanged
link still references the version.

### Native Meta Purchase delivery

The producer commits a private row in `commerce.order_operation_receipts` for the
paid order and emits `order.conversion`. The event contains only its UUID, store
UUID, time and an order resource with the decimal order ID. The receipt uses
the same store and order, the event UUID as `intent_key`, action
`order.conversion` and status `completed`. Its JSON response carries the
checkout snapshot: boolean `marketing_consent`, canonical `event_source_url`
and `user_data` with the shopper's real `client_user_agent` and at least one
allowed matching field. Supply normalized SHA-256 digests for hashed contact
fields. Jobs reads payment time, value and currency from `commerce.orders`
and reads product, variant, quantity and unit price from `commerce.order_lines`.
Missing consent or matching context skips the delivery. Keep shopper data out
of event envelopes and delivery rows.

Storefront is the producer (`modules/cart/order.go`). Consent is evaluated once,
at placement: with the shopper's marketing consent, a browser user agent of at
most 512 bytes, conversions enabled and one valid matching field it writes the
receipt in the order's transaction; otherwise it writes nothing, so nothing can
be sent later. An order paid as it is placed gets status `completed` and its
event in that same transaction. An order paid later gets status `pending` and
no event: the code that records the order's first paid transition sets that
receipt to `completed` (`WHERE status='pending'`, so it happens once) and, in
the same transaction, publishes `order.conversion` with the receipt's
`intent_key` as the event UUID. A `pending` receipt is never delivered.

### Payment executor contract

Payments gives Jobs a one-use loopback permit bound to the exact checkout request,
store, command UUID and active lease. The native executor must commit the order,
stock effects and a single `commerce.order_operation_receipts` row together.
Use the command UUID as `intent_key`, the native order ID as `order_id`,
`checkout.<operation>` as `action`, `completed` as `status`, and the serialized
`CheckoutWitness` as `response`. Its command, order and version identify the
committed transition. The order's checkout UUID must match the checkout command.
Prepare and renew need the actual reservation, expiry and native line IDs.
Settlement needs the actual paid or accepted state and stock deduction. Release
and failed settlement need the committed reservation release. Replays use the
same identity without repeating any inventory movement.

The relay returns 200 with the recorded witness, 503 for absent or stale proof,
403 for an invalid or expired permit and 400 for malformed input. The executor,
including stock reservation and settlement, belongs to the native checkout and
payment-ledger integration.

Refund and dispute work must supply the original checkout ID, funds reference
and expected native version under an active event/digest/wake lease. Jobs verifies
the order version, applies each operation once and persists the resulting
witness and timeline in PostgreSQL. Payments authorizes each new hold write and
rotates the wake credential. The ledger must allocate and attest native versions
independently of Woo credentials. Native fulfillment publication must replace
the pairing checks in `checkout_fulfillment_source` and
`record_checkout_fulfillment` with store, checkout, order, capture, lease and
native completion evidence before publishing an idempotent fulfillment event.

The [replenishment contract](../../packages/contracts/replenishment.md) distinguishes
offline projections from persisted store purchases. Purchase plans, versions,
customer contracts, authorization evidence, cycle history and action records
travel with the store. Reusable method references remain restricted to the
owner archive. Opening ordinary outbound work after restore does not authorize
new recurring charges.
