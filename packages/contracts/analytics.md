# First-party analytics and attribution

> **Transitional contract.** The [standalone baseline](README.md#standalone-baseline) governs data ownership, deployment and dependencies.

The market and visitor purpose gates in [Storefront tracking consent](./storefront-consent.md) govern visitor collection on Merqa surfaces. Legacy-mode behavior is described below.

Built-in GA4 is retired. On the live Woo path the platform stores only undelivered session aggregates. The following P5 read model is independent of that path; defining it does not switch traffic.

## Commerce v2: anonymous session facts (P5 F)

The only session input is the Storefront collector **after** its preview, origin, analytics-purpose, bot and rate checks. Guests and signed-in visitors use the same rules. Consent withdrawal stops new observations; a later grant does not replay earlier ones. The separate `consent_daily` rows count banner interactions by UTC date and market: an acceptance can mean marketing only, not a visit or even an analytics grant. They remain in the existing consent report and must not be joined to channel counts or shifted to shop-local dates.

For a verified store on the v2 source path, Jobs freezes settled `session_buffer` rows for PG **instead of** Woo. The destination is recorded on the rows when they are claimed and is not changed on retry. The PG path does not open the Bridge admin key or contact WordPress. Removal of a PG batch by `(store_id, batch_id)`, addition to `commerce.analytics_session_buckets`, and advancement of `session_delivery.activity_at` to the greatest of its prior value and the newest acknowledged bucket end are one database statement. An aborted move leaves the batch intact, with no activity advancement, for another PG attempt; replay of a committed move adds nothing and does not advance activity. A separate batch for the same UTC bucket adds its own counts.

Unmarked claims from older workers are Woo claims: an unknown response does not prove Woo did not apply them. If the oldest frozen batch belongs to the other sink, the sweep fails closed for that store: it neither delivers that batch nor claims fresh work. There is no automatic fallback, retagging, cross-sink replay or backfill. The existing expiry and drop accounting still apply.

**Cutover:** Deploy the claim-marker schema and compatible Jobs code before first enabling PG delivery. Stop the old Jobs workers and let their in-flight session sweeps finish before replacing them. Keep unresolved Woo claims on the legacy path. For the final cutover, stop and drain all legacy sweeps for the stores being enrolled, then verify those stores have no frozen Woo batches before enabling PG on every worker. Do not run mixed sink configurations. Before changing back to Woo, drain PG claims with compatible workers still configured for PG and stop those sweeps before changing the configuration; never restart a pre-marker worker while PG delivery is enabled or any PG claims remain. If an older binary was already allowed to use PG delivery, hold cutover until any unmarked claims are reconciled; the marker migration cannot recover their original destination.

The `session_delivery` sweep uses the same verified-connection eligibility, per-store timeout, failure backoff and buffer retention for both sinks.

Native stores retain session starts, first cart additions, checkout starts and converted sessions per UTC quarter-hour, channel, classified source, sanitized landing path, device class and verified country (empty if unavailable). Aggregate buckets contain no session, customer or order keys, IPs, raw user agents or raw events.

At checkout with analytics consent, the native store validates the current visit as described under Converted sessions. It links the pending order to the start time, dimensions and SHA-256 digest of the nonce (or start and dimensions for older visits). First placement consumes that link and atomically increments the start bucket once per digest. Test payments and preview visits are excluded. Session delivery preserves conversions already counted. Jobs expires outstanding links and deduplication markers after 31 days. Only aggregate buckets travel in store exports. Stop old workers before migrating and restart with matching service roles and binaries.
 Milestones are counted in the bucket in which they occurred, not forced into the start date. The bucket rows, not a copy of the report, are merchant data for Exit Bundle export/restore; store deletion deletes them. Local-day and channel reports can be recomputed from these rows without a delivery receipt, event log or Woo read. See [commerce analytics](./commerce-analytics.md#commerce-v2-non-order-read-model-p5-f).

## First-party sessions (2026-10-25)

### Browser

Session counting keeps `localStorage.merqa_visit` on the store origin (source history is separate, below):

```json
{"s": 1793000000000, "a": 1793000420000, "c": 0, "k": 0, "n": "0f8fad5b-d9cb-469f-a165-70867728950e", "d": {"p": "/products/tee", "r": "google.com", "us": "", "um": "", "uc": ""}}
```

| Key | Meaning |
|---|---|
| `s`, `a` | Session start and last activity, epoch ms |
| `c`, `k` | Whether this session already sent its cart or checkout milestone |
| `n` | A random session nonce, like GA4's session id: `crypto.randomUUID()`, else 16 `getRandomValues` bytes in hex, else `Math.random`. Generated when a session opens; a new session gets a new one |
| `d` | The session's landing context: path, external referrer host, `utm_source`, `utm_medium`, `utm_campaign` |

Session counting writes no session cookie, and nothing in this entry identifies a person or device. The nonce `n` names one session only: it does not persist across sessions and is never part of a beacon body. As part of `cur` it rides in the host-only `merqa_attribution` cookie, which the browser sends with same-origin requests, `/__merqa/v` included; the collector reads no cookie. The platform never stores it. In Woo it exists only as the hashed once-per-session marker (pruned after 31 days) and in the session context of that session's order snapshots. Attribution and the consent preference use the separate host-only cookies described below.

- **Session.** A session is live while `now - a < 30 min`. Every page load and every cart change refreshes `a`.
- **Session start.** A page load with no live session starts one. The runtime saves `d` and sends `{"e":"s", "p", "r", "us", "um", "uc"}`.
  - `p` is `location.pathname`.
  - `r` is the referrer host, but only when it is neither the store host nor a subdomain of the store host without a leading `www.`. This keeps `checkout.<domain>` internal. Otherwise `r` is `""`.
  - The `u*` fields come from the query string, each trimmed to 100 characters.
  - Reloads, internal links and returns from checkout inside 30 minutes therefore never start a session. After 30 idle minutes any load starts one, a reload included.
- **Milestones.** The cart milestone `{"e":"c", …d}` is sent once per session, on the first same-origin cart answer that adds quantity: the same detection as GA4's `add_to_cart`. The checkout milestone `{"e":"k", …d}` is sent once per session:
  - on the platform checkout page, when `checkout.js` reports `begin_checkout` (an empty cart does not count);
  - on native checkout, on the click or submit, before the browser leaves, of a storefront link or form that goes to checkout: its host is `checkout.` plus the store host without a leading `www.`, or it is same-origin with a `/checkout` path under at most two prefix segments (the starter's link, which the server redirects to native checkout). `order-received` paths and `aria-disabled` links do not count.
  - If no session is live at that moment, one starts first, with the current path as landing and no referrer.
- **No storage.** If `localStorage` throws, only a navigation (not a reload, not back/forward) whose referrer is external sends `s`. No milestones are sent.
- **Automation.** Nothing is sent when `navigator.webdriver` is true.
- **Transport.** `navigator.sendBeacon('/__merqa/v', Blob(text/plain JSON))`, falling back to `fetch(…, {method: 'POST', keepalive: true})`. Failures are ignored. The beacon never carries GA ids, Cart-Token, emails, names or order data.

### Collection: `POST /__merqa/v`

Served by Storefront on every store host, directly and through the Edge Worker. `/__merqa/*` is private there and goes to origin uncached. The answer is always `204 No Content`, `Cache-Control: no-store`. A beacon is counted only when every rule below holds; otherwise it is silently dropped.

| Rule | Detail |
|---|---|
| Method and size | `POST`, body ≤ 1024 bytes |
| Same origin | `Origin` equals the request's scheme and host |
| Body | Strict JSON. `e` ∈ `s`, `c`, `k`. `p` starts with `/`. `r` is a host name or `""`. The `u*` fields are ≤ 100 characters. No field holds a control character (U+0000–U+001F, U+007F). Unknown fields are rejected |
| Not a bot | The UA does not match the bot list (crawlers, `HeadlessChrome`, preview fetchers, HTTP libraries); an empty UA is rejected |
| Rate | At most 60 beacons a minute per store and client IP, per Storefront instance. The IP comes from `X-Merqa-Edge-IP` behind the Edge, otherwise the connection address. It is used only in memory for this |

Storefront then derives the dimensions and discards the UA, IP and raw body:

| Dimension | Rule |
|---|---|
| `channel` | Paid medium (cpc/ppc/cpm/display/paid*/…) is `paid_social` for social source or paid_social, `paid_search` for search source or paid_search, otherwise `paid_other`. Then email, organic_social, organic_search, referral and direct. Webmail is checked before search. Legacy `paid`/`social` counts remain distinct; Go/PHP share classification fixtures. |
| `source` | `utm_source` (lower case), otherwise the referrer host without `www.`; `""` for direct |
| `landing` | `p` without query or fragment, at most 200 characters |
| `device` | `tablet`, `mobile` or `desktop`, from the UA |
| `country` | `X-Merqa-Edge-Country` when it is two letters A–Z (`XX`/`T1` excluded), otherwise `""`. The Worker sets it from `request.cf.country` after discarding any client value |

Each instance adds counts per `(store, 15-minute UTC bucket, channel, source, landing, device, country)`. Beyond 500 distinct keys for a store and bucket, `source` and `landing` become `(other)`. Every 30 seconds, and on shutdown, it adds them to the platform table `session_buffer`. Rows the database rejects as invalid data (SQLSTATE class 22 or 23) are dropped and the rest are written; after any other failure the counts wait for the next flush. Event `s` counts `sessions`, `c` counts `cart_sessions` and `k` counts `checkout_sessions`. A crash loses at most one interval.

### Delivery to Woo

Jobs claims buffer rows whose bucket ended more than two minutes ago, at most 2,000 per batch. Each claimed row is in exactly one batch. Jobs sends the batch to signed admin Bridge `POST /admin/analytics/sessions/ingest`:

```json
{"batch_id": "uuid", "rows": [{"bucket": "2026-10-25T13:15:00Z", "channel": "direct", "source": "", "landing": "/", "device": "mobile", "country": "US", "sessions": 3, "cart_sessions": 1, "checkout_sessions": 0}]}
```

- **Bridge.** Bridge validates every row first. A bad row rejects the whole batch with `merqa_invalid_sessions` (400). In one transaction it records `batch_id` and adds each row to the shop-local day and hour of its bucket (`wp_timezone()`, per bucket, so DST and odd offsets are exact). It answers `{"applied": true, "duplicate": false}`. A `batch_id` it already holds answers `duplicate: true` and changes nothing.
- **Jobs.** After any `applied` answer Jobs deletes the batch's rows. On an error or an unknown outcome it keeps the batch and later resends the same id and rows.
- **Retention.** Rows still undelivered 30 days after their bucket are deleted. Their sessions are added to `session_drops` per store and shop-local day (UTC day when the timezone is unknown), which the report discloses.
- **Merchant exit and store deletion** remove the store's buffer and drop rows.

Woo keeps the counts in `{prefix}merqa_sessions`, one row per day, hour and dimension set, with `sessions`, `cart_sessions`, `checkout_sessions` and `converted_sessions` (schema v2; see "Converted sessions"). Applied batch ids are kept in `{prefix}merqa_session_batches` for 90 days. The option `merqa_sessions_since` holds the first shop day that received counts. The tables stay when the plugin is removed: the counts belong to the merchant.

### Converted sessions (2026-11-03)

Conversion rate is Shopify's: **sessions that converted ÷ sessions**. A session converts when an order is placed from it, and it counts once, however many orders it produces. As on Shopify, placement counts, not payment settlement: an order paid by bank transfer converts when it is placed. Orders never enter the rate.

- **Browser.** The `merqa_attribution` cookie and localStorage entry (below) also carry the current session as `cur: {"s": <merqa_visit.s>, "n": <merqa_visit.n>, "d": <merqa_visit.d>}` (`n` is absent for a visit opened before nonces existed). The runtime rewrites it whenever the page load or a milestone opens a session, so it always names the live `merqa_visit`. Without `localStorage` there is no `merqa_visit` and no `cur`. If adding `cur` pushes the encoded cookie past 3800 bytes, `cur` is left out and the touches stay. Beacons are unchanged.
- **Storefront.** On the same requests that read attribution (native handoff and platform checkout), Storefront validates `cur`:
  - `s` must be a positive integer between 0 and 30 days old;
  - `n`, when present, must be a UUID or 32 lowercase hex characters;
  - `d` must follow the beacon body rules;
  - unknown fields are rejected.

  An invalid `cur` is dropped and does not drop valid touches. Storefront then resolves `cur` to the dimensions its start beacon was counted under, with the collector's own rules: `channel` and `source` from `d.r`/`d.us`/`d.um`, `landing` from `d.p`, `device` from this request's UA, and `country` from this request's `X-Merqa-Edge-Country` (only behind the verified Edge). It hands Woo the result next to the attribution, never inside it:

  ```json
  {"s": 1793000000000, "n": "0f8fad5b-d9cb-469f-a165-70867728950e", "channel": "email", "source": "newsletter", "landing": "/", "device": "mobile", "country": "US"}
  ```

  It goes as `session` in the signed native handoff body, and as `extensions["merqa"].session` on platform checkout, which is an explicit `null` when absent so that an earlier native session is not reused. A Bridge older than 0.9.2 ignores it.
- **Bridge, snapshot.** Bridge validates the session again:
  - exact keys (`n` optional, with the same format);
  - `s` 0–30 days old;
  - the dimensions pass the ingest row rules (`landing` must start with `/`).

  Bridge freezes the result as `session` in the order's `_merqa_attribution` snapshot, with the same first-attempt rules as attribution: pay-order requests and pre-existing orders freeze `null`, and existing snapshots win. Native checkout keeps it in the WC session key `merqa_session`, which Bridge sets and clears together with `merqa_attribution`. On a Store API checkout only the `merqa` keys present in the request body count as sent; otherwise the WC session copy applies. This rule covers `attribution` too, because Woo fills a registered namespace's declared properties with `null` when Blocks native checkout sends none.
- **Bridge, counting.** When an order is first placed, that is when it first enters `processing`, `on-hold` or `completed` (Woo's paid statuses plus `on-hold`), Bridge adds one to `converted_sessions` of the session's row: its shop-local day and hour (from the 15-minute UTC bucket of `s`, as ingest does) and its dimension set. It does so only when:
  - the order is not a test-gateway order (`merqa_test` or `_merqa_test_payment=yes`); the commerce report discloses how many it left out (commerce-analytics.md `test_orders`);
  - its snapshot holds a valid session;
  - `s` is under 30 days old at placement (the session's natural lifetime);
  - that day is on or after `merqa_sessions_since` (or no day is set yet).

  Pending, failed, cancelled and `checkout-draft` orders were never placed and do not count. Neither do orders created in wp-admin, over REST or by imports, because they have no snapshot.
- **Once per session.** `{prefix}merqa_session_conversions(session_hash, started)` is a primary-key marker. `session_hash` is `md5('n|' + n)`, the hash of the session's nonce, as GA4 keys a session by its id. A visit without a nonce (a cookie set before nonces existed) falls back to `md5(s | dims)`. Bridge inserts it with `INSERT IGNORE` before adding, and only the insert that created the marker adds. Retries, repeated placed or paid transitions, pay-order completion, concurrent copies and further orders from the same session therefore add nothing. If the add fails, the marker is removed so a later transition can count. Markers whose `started` is more than 31 days old are pruned. A session over 30 days old is never counted, so a pruned marker is never needed again. No explicit transaction is opened, so the statements join any transaction Woo already holds.
- **Never above 100 %, capped where reported.** As GA4 and Shopify aggregate a rate, the report caps `converted_sessions` by `sessions` at the level it reports: each day, each hour, each breakdown group, and the totals (`LEAST(SUM(converted), SUM(sessions))` over the counted days). It never caps per stored (day, hour, dims) row. A conversion that arrived before its session's batch (delivery lag), or whose country changed inside the session, therefore still counts in the totals and in every group whose sessions it matches. Channel, source and landing are exact by construction, and device too, because it comes from the same browser's UA. Only the country group of a drifted conversion can lack the session. Ingest never changes `converted_sessions`.
- **Start.** The first migration to schema v2 writes option `merqa_conversions_since` once: the shop day after the upgrade, the first complete day. The upgrade day itself holds sessions that started before conversions were watched, so it reports `null`, never an understated rate. Repeated migrations never move the option. Conversion figures start on the later of `merqa_sessions_since` and `merqa_conversions_since`, and earlier days are unknown.

### Always on (2026-11-25)

The runtime is available on every plan. In required markets an analytics grant enables sessions, converted sessions, discovery and attribution. In legacy markets analytics and marketing both start enabled and stop when the shopper opts out. The market read, compatibility signals and expiry are specified in [Storefront tracking consent](./storefront-consent.md).

## Attribution (2026-10-25)

Runtime always ignores legacy measurement_id/consent_mode; never creates gtag/dataLayer or loads Google. It observes cart additions and begin_checkout only. No purchase beacon: qualifying Woo orders are the fact.

`merqa_attribution` localStorage and same-name host-only SameSite=Lax, Path=/ cookie contain `{v:1,first:Touch,last:Touch}` and, while a session is known, `cur` ("Converted sessions"). Touch is `{t,p,r,us,um,uc}`: timestamp in milliseconds, landing path (200 chars, no query/fragment), external referrer hostname (253), UTM source/medium/campaign (100 ASCII safe campaign characters each). Cookie value is percent-encoded JSON, maximum 3800 encoded bytes. No client/cart/user/order identifier. Values are untrusted source hints, never authentication or affiliate payment evidence.

30-day fixed age is measured per touch, not sliding on direct visits. A new external/UTM arrival updates last touch, direct preserves valid non-direct; first is the first valid touch remaining in the window. Refresh/internal navigation does not refresh last touch. Expired/future/malformed context is discarded; no browser storage means no attribution. Browser context cannot reconstruct cross-device paths. `MerqaAnalytics.consent(false)` and document `merqa:consent` detail `{granted:false}` stop collection immediately, clear context/cookie/session storage and remember host-only `merqa_tracking=denied`; `consent(true)` resumes a new session. A theme/CMP may set `window.MerqaAnalyticsConsent=false` before runtime to start denied. No Google consent API dependency.

Storefront reads the cookie on same-origin platform checkout, validates schema/length/age, then forwards the normalized context as Store API extension `merqa.attribution`. Invalid optional context is dropped and does not block payment. Woo's own classic and Blocks checkout carry no context and record unknown. Bridge validates again. Order snapshot is set at first checkout attempt, including explicit unknown if absent. Retries, ERP/wp-admin changes and later payment/refund transitions do not change it. Old orders remain unknown, including orders with only Woo/GA legacy metadata. The Store API hook accepts new checkout-draft orders; pay-order requests and existing non-draft retries without a snapshot freeze unknown. Classic checkout accepts the not-yet-saved new order; a reused pending/failed order without a snapshot freezes unknown. Existing snapshots always win.

Woo `_merqa_attribution` snapshot contains version/model/window/first/last and derived channel/source/medium/campaign; flat `_merqa_attribution_channel`, `_merqa_attribution_source`, `_merqa_attribution_campaign` support set-based reports. Private meta is available through Woo admin order reads without a platform copy. Channel rules match the Go session classifier. Valid direct is `direct`; absent/denied/invalid is `unknown`. The identity of a source is not proof an ad was paid: fbclid alone never implies paid.

## GA retirement and rollout

Remove all platform GA routes, read/write adapters, cached reports, UI, config and Bridge sends. Storefront API legacy optional `analytics` input is ignored for v1 compatibility, never persisted or forwarded. New migration drops GA connections/attempts/report/quota tables and their credentials; old migration history remains. Bridge runs idempotent retirement at init: clears GA options/vault and unschedules `merqa_ga4_purchase`; no old sender is registered. Leave historical order metadata and third-party scripts untouched; no Google grant revocation or property deletion. Merchant Center stays independent. Coordinated deployment stops old processes, upgrades Bridge and platform/schema together and invalidates cached HTML. Rollback cannot recover removed credentials; requires reconfiguration. This plan does not authorize production deployment.

The optional Google channel tag frame is independent of first-party counting. It receives bounded commerce events while the visitor's analytics and marketing permissions both hold (an explicit grant where the market asks, no opt-out where it does not; storefront-consent.md "Two kinds of market"); revocation removes the frame. It cannot read the parent checkout DOM, cookies or order credentials. The merchant configures destinations in their published GTM web container.

### Google tag purchase

Only the two receipt pages (platform receipt and theme `thank-you` template) download the purchase observer: it is part of `/__merqa/google-tag.js`, not of the every-page analytics runtime. The receipt API decides the purchase. On `POST /api/storefront/v1/orders/receipt` and the older `POST /api/storefront/v1/orders/{id}/receipt`, an answer with `state` `order`, status `processing` or `completed` and an order created less than 24 hours earlier by the storefront's clock (`order.created_at`; missing or unreadable carries nothing) carries `Server-Timing: merqa-purchase;dur=<age in ms>;desc="<number> <currency> <total in minor units> <decimals>"`. Nothing else from the order, the request body, key, buyer or addresses is in it. The observer reads these entries from the page's resource timeline (`performance.getEntriesByType('resource')`, then a `PerformanceObserver`), which the browser records for every same-origin request the page makes, whoever made it (`fetch`, `XMLHttpRequest`, a library) and whenever it finished, also before the observer ran (a `fetch` read is recorded once its body has been read, which a page that shows the receipt does). The receipt answer that arrived last decides: its purchase entry, or none, is the order the page currently shows. The page keeps in memory only that order (number, currency, total and until when it may count). Before analytics and marketing are both granted nothing is stored and nothing is posted to the frame.

Not seen: a `fetch` whose body is never read, a read from a worker or a frame (their requests are in their own timelines), a read after the page's resource timing buffer (250 entries by default) filled up before the observer ran, and browsers without `serverTiming` on resource entries (Safari before 16.4, pages not served over HTTPS). These send no purchase.

When the frame is ready after both grants and that order is still current and fresh, the adapter inserts the order number into the IndexedDB store `sent` of database `merqa_gtm_purchases` (value: insertion time in milliseconds, markers older than 7 days are pruned in the same transaction). The insert is atomic across tabs; only the tab that inserts posts `{event:"purchase",ecommerce:{transaction_id,currency,value}}`. A browser without IndexedDB sends no purchase. So the purchase is sent once per order per browser whichever comes first, receipt or grant, including a grant given in another tab, two open tabs and reloads. A withdrawal removes the frame, the queue and the marker database. A page that sent the order, or found it already sent from another page, never sends it again, also after a withdrawal and a new grant; a page loaded after that withdrawal no longer has the erased marker, so a fresh order is then sent once more. A receipt opened 24 hours or more after the order (from the confirmation email, or a bank transfer marked paid later) sends nothing: Google would count it on the wrong day, and earlier the browser may already have sent it.

Meta conversion identifiers and the checkout marketing context require an enabled Meta conversion
setting and a marketing grant. In legacy mode marketing is allowed until the shopper opts out. Revocation clears _fbp and _fbc.
Preview pages do not create identifiers. See customer-events.md for their formats and lifetime.

The same runtime observes the four optional Meta funnel events. Public theme pages reuse the immutable analytics script and the private consent bootstrap for each navigation, at zero additional page requests. The cart observer and checkout announcement also serve marketing-only visitors. A marketing-only cart comparison lives in page memory and clears on withdrawal. The private Meta event body has its own allowlist, consent check and delivery lifecycle. See [Customer events](customer-events.md#server-side-browsing-and-shopping-events).

Consent interactions share 2,400 accepted observations per store per PostgreSQL clock minute across markets, events and replicas. Exhaustion answers 429 with Retry-After and leaves daily totals unchanged. This permits 1,200 new visitors per minute each showing and responding to a banner (estimated headroom).
