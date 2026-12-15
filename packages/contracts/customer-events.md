# Customer events

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

Where a store's customer events go: the merchant's own Google Tag Manager container on the storefront, and Meta Conversions API events sent from the server. The Admin shows both under Settings › Customer events (`/settings/customer-events`), with a read-only list of which markets ask visitors before tracking (set in Markets). Both are store-scoped; neither needs a platform account with Google or Meta. Products reach ad platforms by product feed links, not through these settings.

The market and visitor purpose gates in [Storefront tracking consent](./storefront-consent.md) govern visitor collection on Merqa surfaces. Legacy-mode behavior is described below.

## Google Tag Manager

GET /api/v1/customer-events/google-tag-manager returns `{"data":{"container_id":"GTM-AB12CD"}}`, an empty string when none is set. PUT takes `{"container_id":"…"}` and returns the saved value; an empty string clears it, case and surrounding spaces are normalized, and anything other than a `GTM-` web container ID (4–20 letters or digits) is refused with 422 `google_invalid_input`. A change invalidates the store's cached pages. The Admin page is Settings › Customer events › Google Tag Manager.

A store may separately save or clear one public GTM web container ID. Both analytics and marketing permissions enable its isolated storefront tag frame. A required market needs both granted; a legacy market has both until the shopper opts out (storefront-consent.md "Two kinds of market"). Previews do not load it. Only allowlisted commerce fields cross into the frame. A saved ID configures loading of the merchant's published container, without editing its tags or publishing a Google workspace.

Migration can fill an empty Google Tag Manager setting from an unambiguous active Woo plugin source. Settings › Customer events › Google Tag Manager displays the saved web container. There is no further setup for this setting. The conditional write invalidates the same storefront cache as a manual save, and the frame still follows the visitor's consent as the market defines it (storefront-consent.md "Two kinds of market").

## Conversions API

The store member needs the settings capability. GET /api/v1/customer-events/meta returns a data envelope with configured,
pixel_id, enabled, test_event_code, state, last_error and counts by delivery state for the last 30 days.
An absent configuration has empty strings, disabled and zero or historical counts. PUT takes pixel_id,
enabled, optional access_token (omission keeps the current token) and optional test_event_code (omission
clears it). PUT and DELETE succeed with 204. A refused credential check rejects the save with 422.
The Pixel ID has 1–25 decimal digits and starts with a nonzero digit. The optional test code uses up to 128 letters, digits, underscores or hyphens. A matching dataset read sets active. An unknown or transient response permits saving as unverified.
Token revocation sets needs_token. Credentials are sealed with SEALING_KEY. Only the enabled flag
travels to regional configuration. Changing it invalidates cached pages.

Checkout requires a store-bound marketing grant in required mode. In legacy mode marketing is allowed until the shopper opts out (storefront-consent.md "Two kinds of market"); the old merqa_tracking cookie is read only there. On a published store with conversion settings
enabled the first-party script manages host-only _fbp and _fbc. Withdrawal deletes them. Checkout
passes the validated identifiers and the canonical checkout URL through the signed storefront request
to the Woo order. Woo stores the context and the shopper IP/user agent it captured in the protected order metadata
`_merqa_meta_marketing`. An HMAC binds this record to the Woo installation, connected store and order.
`_merqa_meta_conversion_paid` marks the recorded first paid transition. Disconnect and uninstall retain
order metadata. Consent is evaluated at order placement, including for deferred payments. A first
paid transition with this context records order.conversion. The channels consumer atomically receipts it
and creates a delivery and job. The signed admin purchase read returns only the fields below.
Merchants handling sensitive categories must keep conversions disabled.

The signed read is POST /admin/meta/purchase with integer order_id. The hashed fields are scalar
lowercase hex strings. The regional manifest and page expose only the enablement bit. A replay uses
the same event_id, formed from the store UUID, a hyphen and the decimal Woo order ID.

A delivery starts pending. Transient failures retry with backoff. A disabled setting or invalid token
holds deliveries. Re-enabling with a usable credential resumes eligible work. Removal, a missing order
or reaching the age limit skips it. A definitive rejection fails it. Acceptance marks it sent.
Delivery records contain store, event identity, order reference, attempts, state, error class and times.
Changing datasets skips outstanding deliveries for the previous dataset. After an invalid token a
transient replacement check keeps needs_token until a successful check. At most four purchase jobs
run per Jobs process, one external delivery per store. Backlogged stores yield to new work from
other stores. Held jobs recheck within five minutes. A request already dispatched can finish after a
settings change. Sent records expire after 30 days. The platform neither stores nor logs Purchase payloads.

### Meta wire details from documentation, not yet seen on a real account

1. Read GET /v27.0/{pixel_id}?fields=id using the merchant's Events Manager system-user bearer token.
   A matching ID confirms access. Dataset requests omit appsecret_proof.
2. POST https://graph.facebook.com/v27.0/{pixel_id}/events takes JSON with data containing one event
   and optional top-level test_event_code. Success includes events_received, messages and fbtrace_id.
3. Error objects contain message, type, code and optionally error_subcode, is_transient and fbtrace_id.
   Code 190 indicates an invalid token. Rate limits, network errors, server errors and is_transient retry.
4. Website events require event_name (Purchase), UTC event_time in Unix seconds within seven days,
   action_source (website), event_source_url, event_id and user_data with the shopper's real user agent
   and matching keys. client_user_agent, client_ip_address, fbp and fbc travel unhashed.
5. Woo normalises matching fields before SHA-256 hex hashing. Trim and lowercase em; ph uses digits
   with country code, without leading zeros. Lowercase fn and ln, remove punctuation and retain UTF-8.
   Lowercase ct without spaces or punctuation; st uses the lowercase two-letter code where available.
   Lowercase zp without spaces or dashes, first five digits for US. country is lowercase ISO alpha-2.
   external_id is the normalised merchant customer ID. Absent identifiers are omitted.
6. Purchase custom_data requires numeric value and ISO 4217 currency. contents holds catalog retailer_id
   as id, quantity and numeric item_price. content_type is product. order_id is optional.
7. Host-only _fbp is fb.1.<creation time ms>.<random number>. _fbc is fb.1.<first seen time ms>.<fbclid>,
   preserving case. Retain for 90 days, reuse identifiers, and replace _fbc only on a different click.
8. Sensitive information is forbidden, including in URLs. Send a checkout URL without query/fragment,
   catalog identifiers only, and omit product names, coupon codes and order notes.
9. Meta deduplicates browser/server events by event_name and event_id. Merqa sends server purchases only
   and reuses a store-and-order-specific event_id on retries, including an ambiguous HTTP outcome.

Migration may fill an absent conversion setting with a public Pixel ID. GET then returns configured true, the pixel_id, enabled false, state needs_token and last_error missing_token. No sealed credential or queued purchase is created. Settings › Customer events › Meta Conversions API shows the Pixel and asks the merchant to create a new Events Manager token, enter it and choose whether to enable sending. The existing PUT verifies the merchant's credential; an empty token cannot activate the imported setting. Existing conversion rows are preserved.

## Server-side browsing and shopping events

Enabling purchase reporting also enables PageView, ViewContent, AddToCart and InitiateCheckout by default. Each can be switched off independently. All four require marketing permission under the storefront consent contract: an explicit grant in a required market, no opt-out in a legacy market. Analytics permission is independent. The browser contacts the storefront and Jobs sends the events to the merchant's dataset.

| Event | Observation | Catalog and monetary fields |
| --- | --- | --- |
| PageView | Existing private consent bootstrap on successful public theme page loads | No custom data |
| ViewContent | Same request on a product page | Selected Woo variation, first available variation, first variation or simple product, in that order. Display price in major currency units |
| AddToCart | First-party cart observer sees a successful same-origin answer adding quantity | Added nongift lines, quantities and their proportional subtotal |
| InitiateCheckout | Checkout announces begin_checkout with a nonempty cart | Nongift lines and quantities, cart total and currency |

The public page supplies market and public item/price attributes to the immutable first-party script. Its private bootstrap can observe each eligible navigation even during a live analytics session. The session-start beacon alone misses those navigations. With or without permission, a page view adds **zero requests**. The bootstrap never varies the shared page or cache key. It resolves store and market from the host and same-origin referrer, checks fetch metadata and applies the existing marketing/GPC gate. Cart and checkout reuse the cart observer, checkout announcement and private POST /__merqa/v endpoint with funnel=1. No observations are buffered before a grant. A path-scoped HttpOnly ticket allows the existing withdrawal endpoint to remove outstanding events for this store and browser. An already dispatched network call can finish.

Jobs sends a data array to the existing dataset endpoint. Every event carries event_name, server observation time in UTC Unix seconds, event_id, action_source website, and the same-origin page URL stripped of query and fragment. Account, payment, recovery and receipt URLs are excluded. The only matching fields are shopper client_ip_address and client_user_agent, valid fbp, and fbc when a genuine click identifier or cookie is available. Each product ID is the Woo variation ID when present, otherwise the Woo product ID, with content_type product. Commerce events include content_ids and, when lines are observed, contents with id and quantity. Value and ISO currency are sent together. Neither browser ingress nor the provider payload takes names, email, account or order IDs.

The event ID is a digest of store, browser identifier, event name, canonical source, item IDs and UTC half-hour bucket. An add uses the mutation observation's UUID in place of the bucket. Tabs sharing the browser identifier and reloads collapse identical page/product/checkout observations in the bucket. Repeated genuine additions count independently. Retries preserve the original ID, time and payload. A browser without a usable same-origin referrer or accepted identifier can miss an observation.

Migration 146 sets a hard limit of 2,048 pending rows per store and 16 KiB per payload. A higher-priority arrival can evict the oldest available event of the lowest rank. The order is PageView, ViewContent, AddToCart, InitiateCheckout. A full queue with no lower-ranked available row discards the arrival. Purchase has a separate queue and worker capacity. A five-second sweep considers up to 32 stores, serves four concurrently, sends up to 1,000 events per request and times out each Graph call after ten seconds. Transient and ambiguous outcomes retry with exponential minute delays, up to five attempts. Delivery eligibility ends at the earlier of consent expiry and 24 hours. Permanent payload refusal, complete acknowledgement, withdrawal, expiry, disablement and deselection remove affected payloads. Dataset token rejection stops further intake and clears that store's queue. In-flight requests use the credential revision. After acceptance only a bounded set of up to 2,048 recent event digests (30 minutes) and one count per UTC day (30 dates) remain. A partial or permanently refused batch can yield a lower merchant count than Meta's own total.

### Merchant API

GET /api/v1/customer-events/meta returns the effective list and the total number of acknowledged browsing and shopping events alongside the existing purchase counts. It returns the optional funnel_events only when the merchant saved an explicit override. Example with an inherited default:

```json
{"data":{"configured":true,"pixel_id":"123","enabled":true,"test_event_code":"","state":"active","last_error":"","counts":{"pending":0,"held":0,"sent":2,"failed":0,"skipped":0},"effective_funnel_events":["PageView","ViewContent","AddToCart","InitiateCheckout"],"funnel_sent":37}}
```

PUT accepts the same credential fields as before. For example, select only cart and checkout with `{"pixel_id":"123","enabled":true,"funnel_events":["AddToCart","InitiateCheckout"]}`. An empty array explicitly disables all four. Omit both selection fields to retain the choice. Clear an override with `{"pixel_id":"123","enabled":true,"reset_funnel_events":true}`. A successful PUT or DELETE returns HTTP 204. Reset and an explicit list are mutually exclusive.

Verified against Meta's [server event fields](https://developers.facebook.com/documentation/ads-commerce/conversions-api/parameters/server-event), [website standard events](https://developers.facebook.com/documentation/meta-pixel/reference), [custom data](https://developers.facebook.com/documentation/ads-commerce/conversions-api/parameters/custom-data), [click and browser identifiers](https://developers.facebook.com/documentation/ads-commerce/conversions-api/parameters/fbp-and-fbc), [catalog events](https://developers.facebook.com/docs/facebook-business-extension/fbe/guides/pixel-events) and [batching, acknowledgements and age](https://developers.facebook.com/documentation/ads-commerce/conversions-api/using-the-api). The repository Graph double verifies the request shape and failures. Account permissions, Events Manager ingestion, attribution, live catalog match rate and campaign performance require a real account and were outside this verification.
