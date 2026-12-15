# Storefront password

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

SaaS stores serve on their platform subdomain from creation. Free stores require a password. An active or trialing paid subscription allows an owner to open the storefront. OSS stores use the same password settings without a subscription check.

## Setting

Platform configuration on the store row, never Woo data: `password_enabled`, `password` (1–100 characters, shared with visitors, so Admin shows it), `password_message` (at most 500 characters, shown on the password page) and `password_token` (32 random bytes). A new store starts with the password on and a generated ten-character password. Cloud Jobs re-locks legacy open free stores and stores confirmed to be free again. Unknown billing observations retain previous enforcement. Existing billing pause after grace continues to block access.

Admin `GET /api/v1/store/password` answers `{enabled, password, message, version}`; `version` is a digest of the token. The read also returns `can_disable`, based on current eligibility. `PUT /api/v1/store/password` takes `{enabled, password, message, expected_version}`; a stale version answers `409 password_changed`, an empty or over-long value `422 invalid_password`. Both need settings access (`settings.manage`), are private/no-store and are audited (`store.password_updated`, without the password). Every SaaS `PUT` with `enabled: false` requires an active or trialing paid subscription. Absent, unverified or no longer eligible subscriptions answer `402 subscription_required` and leave all settings unchanged. The provider read happens before the settings transaction. Enabling or editing an enabled password does not require billing. A custom domain is optional.

The settings read includes `order_email` with `code`, `status`, `message` and a warning `reason` (notifications.md). On a transition from protected to open, the API reads the current provider and requires `acknowledged_order_email_reason` equal to the current warning reason. A missing or stale acknowledgement answers 409 `order_email_acknowledgement_required` and leaves the password and access token intact. A verified provider, re-lock, or edit to an already-open store requires no email acknowledgement. Billing eligibility remains independent.

Every change to `enabled` or `password` replaces the token, which ends every earlier admission. An automatic re-lock preserves the merchant password and message and changes the token only on transition. Turning the password on also bumps the store's cache generation (edge.md "Purge"), so pages cached while the store was open are not served; that converges within seconds (RISK in plan 2026-11-13-storefront-password).

For an enrolled v2 store the first confirmed `paid → winding_down` transition revokes even sessions of an already password-protected store. Its existing password and message survive. The mode, token rotation and cache generation commit together; replay does not rotate again. An Admin token rotation also advances that store's cache generation. Enrolled Edge nodes bypass public and regional caches and check at the central origin, including when a host refresh is late. This does not select additional pilot stores or certify financial windows.

## Gate

The Storefront checks the password in front of every route, after host resolution. It does not apply to authenticated preview requests (including media, checked against an unexpired session on each request), on unknown hosts or on a host that redirects to the primary domain (the primary answers instead). With the password on and no valid access cookie:

- A live market’s enabled withdrawal page, its two exact JSON POST routes and the form challenge stay accessible after a merchant re-locks a store. The protected page dispatcher can render only the declaration form. The branded password page carries its market link. See [Withdrawal from a distance contract](withdrawal.md).
- Unsubscribing stays possible: the review emails' one-click route in its exact shape (edge.md "One-click unsubscribe"; GET, HEAD and POST; any other path under `/__merqa/unsubscribe/` is the store), the review and newsletter pages (`GET /reviews/`, `GET /subscriptions/`), the review page's token call (`POST /api/storefront/v1/reviews/unsubscribe`) and the subscription call only with `action: unsubscribe` (`POST /api/storefront/v1/forms/subscription`, which the existing newsletter page's unsubscribe link needs; confirming stays behind the password, like subscribing) answer without the access cookie. Those two pages show no store policy titles on a protected store (only the withdrawal link, which the password page carries too). Every other review and form API still asks for the password; when one of those pages gets `401` `password_required` (a review link opening the composer, confirming a subscription) it sends the visitor to `/password?return_to=<page path>`, without the token (the fragment is not carried: the password flow returns only to a path, and tokens never go in a query string), so the visitor opens the email link again after entering the password.
- Open: `/healthz`, `/robots.txt`, `/.well-known/*`, theme assets (`/assets/{sha}/{name}`, only where this Storefront serves them; elsewhere such a path is the store) and the platform's static scripts and styles (`/__merqa/*.js`, `/__merqa/*.css`).
- `GET`/`HEAD` of any other path answers the password page (below) with `401`, `private, no-store`, `X-Robots-Tag: noindex`. The page's form returns the visitor to the path they asked for.
- Any other method, and every `/api/*` path, answers `401` JSON `{"error":"password_required"}`, private and no-store. This covers the cart, account, checkout, reviews, forms and analytics APIs: nothing can be bought or posted.
- `POST /password` (same origin only, form fields `password` and `return_to`) compares the trimmed password in constant time. Wrong: the password page again with an error. Right: `303` to `return_to` when it is a path on the store (anything else, and `/password` itself, goes to `/`), with the access cookie.

The access cookie `__Host-merqa_storefront_access` (Path `/`, Secure, HttpOnly, SameSite Lax, 30 days; on plain HTTP, local only, `merqa_storefront_access` without Secure, like the cart cookie) holds `base64url(HMAC-SHA256(token, "merqa-storefront-access:" + store_id))`. With the password off the gate passes every request and `/password` redirects to `/`.

The Edge treats a request carrying the access cookie as private: it is not cached, not served from cache, and the cookie reaches the origin (edge.md). `POST /password` uses the AUTH rate-limit bucket with action `password`.

## Shop link

`/password#password=<percent-encoded password>` opens a protected store without typing. The self-hosted installer prints it as the Shop link, and Home in the Admin opens it for a store with sample content. The password page reads the fragment, removes it from the address with `history.replaceState`, fills the field and submits the ordinary form. A wrong password answers as a typed one does. `/password` itself redirects an admitted visitor, and every visitor of an open store, to `/#`: the empty fragment replaces the one a browser would carry along, so no store page, analytics or referrer ever sees the password. The server never receives the fragment and no log holds it. The plain address still asks for the password.

## Password page

The platform provides it, for every store and theme, as it does checkout: themes do not render or replace it. It is branded from the store's Brand, read with one Bridge page-data call for the shop alone: the logo (or the store name), the square logo as the icon, the primary colour for the button (with readable text; a missing or near-white colour falls back to ink) and the cover image, shown beside the form (above it on narrow screens). It shows the merchant's message as its heading ("Opening soon" without one), a line saying the store is password protected, the password field with Enter, a failed attempt's error under the field, the store name and "Store owner? Log in" (the admin origin). When the store's data cannot be read it renders unbranded rather than failing. Its form posts `password` and `return_to` to `/password`.

## Admin

Online Store › Preferences shows "Store access" with a status badge, an inline toggle, conditional password and visitor message inputs, and the page SaveBar; turning the password off asks once more before saving. Legacy `/themes?password` links redirect to `/online-store/preferences`. The ops console shows a store as Password protected or Live.

## Indexing

A protected SaaS platform storefront answers `X-Robots-Tag: noindex` even for password-admitted visitors. Its robots.txt does not advertise a sitemap and its sitemap index and pages do not return XML. An open platform storefront is indexable while it is the primary. The password page itself is never indexed.

## Regional authority

On a regional instance (`regions.md`) the password value, message, token and the pause state come from the store's published manifest, not a per-request PostgreSQL read. A change takes effect there after Jobs publishes the new manifest (within one 15-second sweep) and Edge host KV propagates the new pointer (up to about 90 seconds); it is an explicit, bounded window, not an instant global revocation. If the manifest cannot be published the store is routed to the central origin, which applies the change on its next request. Existing Edge cache invalidation still applies. A response that starts after its request capability expired is marked `private, no-store`.
