# Abandoned checkout recovery

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

## Commerce v2: P5 capture and lifecycle (not routed)

The PG authority is scoped by authenticated store, verified Woo source UUID (server-resolved `woo_connections.source_id` at integration) and a digest of an opaque session. Only committed cart mutations supply a monotonic revision, authoritative mutation time, accepted email and product/variation IDs and quantities. Neither raw session credentials nor payment data, buyer identity, consent, addresses or historical prices are restoration inputs. The generation ID is not an access credential. A separate session watermark fences stale and duplicate delivery even after dismissal or a clear that arrives before the first capture. No private Woo posts are migrated or dual-written.

A generation becomes abandoned one hour after the **last successful mutation**, expires 30 days after creation, and cannot outlive that deadline even when cleanup is late. Newer activity clears all issued capabilities; clearing the email or cart dismisses the record. A replacement after dismissal/expiry gets a new ID. Links are random, kept only as digests, valid at most three days and never beyond retention; rotation and revocation take effect immediately. A single confirmation claims the current token. An expired restoration lease is *interrupted*, never evidence that the cart write failed. A new link requires a definitive negative transaction outcome; an unknown outcome cannot be retried as a fresh restoration. Retention cleanup is bounded per tenant and does not contact Woo.

No P5 public/Admin/App issuance, confirmation, capture callback, Jobs schedule or marketing delivery is wired. Before exposing v2, bind the session and mutation to the real P3 cart, verify store/source, re-read P4 order suppression (including pending and missed events) at both issue and redeem, and consult live J consent/withdrawal for marketing. Redemption must enforce same-origin explicit POST, nonempty target refusal and a single current-price P3 cart commit with no identity transfer. The PG claim alone proves none of these.

For Exit Bundle integration:

| Table | Merchant data and restore boundary |
| --- | --- |
| `commerce.recovery_generations` | Authoritative, not a rebuildable mirror. The owner archive includes `store_id`, `source_id`, `id`, `email`, `lines`, `state`, `version`, `created_at`, `mutated_at`, `expires_at`. On clean restore leave `session_hash`, `token_hash`, `token_until`, `attempt_id` and `lease_until` NULL. Detached rows keep the historical state and retention deadline; they cannot mint a link or resume a cart write. |
| `commerce.recovery_sessions` | Short-lived private mutation replay fence. No portable members, no session digest export; start empty on clean restore. |

The API role needs `commerce` schema usage and scoped SELECT/INSERT/UPDATE/DELETE on these tables, including DELETE for bounded retention. The lifecycle queries do not read `email` or `lines` back. No sequence, mirror FK, new public or App grants, or Jobs/Storefront role writes are required for this unrouted slice.

## Existing v1 workflow (unchanged)

The following public surfaces still use the merchant Woo database. The v1 platform path proxies authorized Admin reads/writes and uses native Woo checkout for recovery. Marketing delivery is a separate Klaviyo adapter slice, disabled until explicitly configured.

## Capture and privacy

`CheckoutRecovery.php` owns private `merqa_recovery` posts with a session hash, normalized email, cart lines (product/variation IDs, chosen variation attributes, supported customization), observed names/total/currency, creation/update timestamps and lifecycle metadata. No address, payment details, customer password, authentication cookie, original Cart-Token or order key is copied. Capture only successful Store API cart mutations with a known valid billing email and nonempty cart; classic checkout review uses the current Woo session. A billing email never implies marketing consent. Consent is read from existing confirmed `merqa_subscription` records at use time.

Records remain active for one hour since last cart mutation, then appear abandoned. Capturing a changed cart/email invalidates an issued link. Emptying the cart or clearing its accepted email dismisses its open record. New activity after a terminal record creates a new generation. Records expire after 30 days; native daily cleanup deletes expired records in bounded batches. The post type has no public query/REST surface and no wp-admin editor capable of minting tokens.

## Suppression

Native Woo order creation/status hooks suppress matching email records once an order is placed (pending, on-hold, processing, completed); conservative suppression includes a different cart with the same email. Before link issue or redemption, query native orders again so missed hooks do not bypass suppression. Never send a recovery prompt simply because a customer's order is awaiting payment. A new cart generation after an earlier order can be recovered. List/detail show live consent and suppression state; no platform replica or guessed subscription state.

## Recovery link

Merqa issues `/checkouts/recover/<id>#token=<capability>` on the store domain. Woo uses the registered store-specific platform endpoint host when generating automated follow-up links. Admin uses its own store directory. The legacy Woo checkout address with `merqa_recover` redirects to Merqa and preserves the fragment. Opening a link loads only the trusted checkout shell. The page removes the fragment before displaying its confirmation. The buyer explicitly confirms restoration. No theme or analytics script runs there.

Same-origin JSON POST `cart/recover` calls the Store API cart extension under the recipient’s cart token and signed shopper context. Woo’s record and cart locks enforce expiry, nonempty-cart refusal, single use and rollback. No identity, email or addresses move from the abandoned checkout to the new session. Success navigates to the same market’s clean Merqa checkout.

## Admin API and UI

`GET /api/v1/recoveries` accepts page/per_page (maximum50), query and state (all,active,abandoned,restoring,interrupted,restored,converted,dismissed,expired). `GET /api/v1/recoveries/{id}` returns native detail, version, current consent, live state and link-active/deadline metadata, never the secret. `POST /api/v1/recoveries/{id}/{issue-link,revoke-link,dismiss}` carries expected_version; issue returns URL only in a private/no-store response. Reads require orders.read; writes require orders.write. Every write has a sanitized audit with ID/action only, no email/cart/link. Server constructs the link with the store directory; no caller-chosen callback destination.

Orders → Abandoned checkouts supplies paginated filtering/detail, live consent, suppression reasons and versioned recovery actions. A link is kept only in component state, removed on navigation/dismissal and never cached in a query or browser storage. Failed or ambiguous issue responses tell the operator to refresh and rotate; link tokens never appear in list/detail/logs.

## Acceptance boundary

Native Woo tests own disposable products, recovery posts, subscriptions, sessions and orders; disable outbound mail for their fixtures, backup affected options/session state and restore in finally. Test capture/update/empty/terminal generation, invalid/expired/stale/rotated tokens, consent withdrawal, order suppression including missed-hook reconciliation, current-price rebuilding, nonempty-cart protection and unavailable-item cleanup. Local browser acceptance covers the running Admin desktop/mobile plus Merqa checkout confirmation and a disposable basket. No Klaviyo call or email delivery is claimed by this slice.

## Klaviyo

Klaviyo is the first-party App (`klaviyo-app.md`): it hears `checkout.abandoned` and reads records and issues links through the restricted public API. The earlier native follow-up cron, its encrypted payloads and its Admin settings are retired; the Bridge removes their schedule, option and record metadata once.
