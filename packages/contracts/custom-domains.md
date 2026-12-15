# SaaS custom storefront domains

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

"Domains of a store" below is the current contract of the standalone engine (2026-12-11) and overrides the transitional sections after it wherever they differ: the engine has no `/api/v1/domains` routes, no reservation, provider or activation state, and no plan condition.

## Domains of a store

The `domains` table of the store database lists the host names the storefront answers on. One row is the **platform domain** (`kind = platform`): the address the installation gave the store, `<slug>.<platform domain>` on Merqa Host and `SHOP_HOST` when self-hosted, written by `merqa-server store init --primary-domain` ([onboarding.md](onboarding.md)). Every other row is a **custom domain** (`kind = custom`). Exactly one row is the **primary domain**; it is the platform domain until the owner chooses a custom one.

Routing a host name to the instance, its certificate and its place in `MERQA_STOREFRONT_HOSTS` belong to the hosting environment (Merqa Host's control plane, or the operator's proxy and Compose file). A host that is in `domains` but not in `MERQA_STOREFRONT_HOSTS` is refused with `421` before the storefront sees it; a host that is allowed but not in `domains` answers `404`.

### Primary domain

- The primary domain serves the storefront. Every other domain of the store redirects to it with the same path and query: `301` for GET and HEAD, `308` for other methods, `Cache-Control: no-store`. A browser must recheck the alias on each visit so a switch back cannot loop through a cached redirect. A custom domain a market is served on (`serves_market`, recorded whenever Markets are saved, [market-inheritance.md](market-inheritance.md)) keeps serving that market instead. A pause takes precedence over the redirect.
- Links the store generates use the primary domain, read when the link is built: `shop.url` and the order, account and review links in emails, product feed item links, the Admin's storefront links (`storefront_url`, the launch URL, the live storefront origin for checkout recovery and the theme CLI). The address is the platform origin's scheme and port for the platform domain and `https://<host>` for a custom domain. Storefront pages are rendered with the origin of the request, which after the redirect is the primary domain: canonical links, `robots.txt`, the sitemap, and the checkout, payment-return and order pages, whose links stay on the host the shopper is on. Emails already sent and feed files already generated keep the former host; it redirects, and feeds carry the new host from their next generation.
- A change takes effect with the commit: the serving process reads `domains` on every request and holds no copy of it. Nothing is restarted.
- The primary domain serves the store's primary market. A custom domain that is primary cannot be chosen as a market's own domain (`422 invalid_market_domain`), and a domain a market is served on cannot become primary (`409 domain_serves_market`): take it out of the market first.
- The primary custom domain cannot be removed. Make another domain primary first. The command refuses with status 8, and a trigger on `domains` (`domain_primary_guard`, migration 27) refuses the `DELETE` for every writer of the table with SQLSTATE `23001` and a message that starts with `primary_domain:`.
- Running `store init --primary-domain <platform host>` again after the owner chose a custom primary reports `primary_domain` as unchanged and leaves the choice alone. With a host the store does not have, that flag renames the platform domain; it is not the way to switch.
- CDN: inside the serving process a change of `domains` enqueues a whole-shop purge like any other storefront change ([cdn-cache.md](cdn-cache.md)). The command connects as the database owner and enqueues nothing: a control plane that runs it purges the shop itself.

Each change is recorded in the activity log: `store.primary_domain_changed` (`from`, `to`), `store.domain_added` and `store.domain_removed` (`host`); without a user when the command made it.

### Command

`merqa-server store domain <command>` runs against a provisioned store with `POSTGRES_DSN` (the database owner) and the expected `MERQA_STORE_ID`, while the store is serving or stopped.

| Command | Effect | Line on standard output |
|---|---|---|
| `list` | Reads the domains | `{"primary":"<host>","domains":[{"host","kind","primary","serves_market"}]}` |
| `add <host>` | Records a custom domain; it redirects to the primary | `{"primary":"<host>","changed":true}` |
| `remove <host>` | Forgets a custom domain | same shape |
| `set-primary <host>` | Makes one of the store's domains primary; the platform domain may be named | same shape |
| `reset-primary` | Makes the platform domain primary | same shape |

`primary` is the primary domain after the command. Every command is idempotent: repeating it, adding a domain the store has, removing one it does not have, or choosing the current primary succeeds with `"changed":false`. `<host>` is one lower-case host name without scheme, port or path; an IP address is refused.

| Exit status | Meaning |
|---|---|
| 0 | Done, or nothing to change |
| 1 | Operational failure (database unreachable and the like); safe to repeat |
| 2 | Invalid input: unknown command, missing or malformed host, or the platform domain named for `add` or `remove` |
| 3 | Missing or mismatched store identity |
| 7 | `domain_not_found`: `set-primary` named a host the store does not have |
| 8 | `primary_domain`: `remove` named the primary domain |
| 9 | `domain_serves_market`: `remove` or `set-primary` named a domain a market is served on |

A refusal changes nothing, writes nothing to standard output, and logs one line on standard error whose `error` begins with the code in the table.

### Host operations

Run the following commands with the store's release of `merqa-server`. Dispatch on process exit status. Parse stdout as JSON on the statuses listed below. Diagnostics go to stderr.

| Command after `merqa-server` | Inputs and successful result | Exit statuses |
|---|---|---|
| `store domain list` | Owner `POSTGRES_DSN` and expected `MERQA_STORE_ID`. Returns the primary and domain list above. | 0 success, 1 operational failure, 2 invalid arguments or missing expected ID, 3 database identity missing or mismatched |
| `store domain add HOST`, `remove HOST`, `set-primary HOST`, `reset-primary` | Same environment. Returns the resulting primary and a boolean `changed`. Host manages DNS, TLS, allowed hosts and CDN invalidation. Retry after an uncertain result. | Same as list, plus 7 unknown switch target, 8 removal of primary custom domain, 9 removal or promotion of a market domain |
| `store release-lease` | Migration login, expected store ID and original witness directory. Returns `{"changed":true,"released":[{"slot":"web","holder":"…","epoch":7,"proof":"witness"}]}` or an empty list with `changed:false`. | 0 success, 1 operational failure, 2 invalid arguments or missing expected ID, 3 identity failure, 10 missing exit evidence, 11 connected runtime session or locked witness |
| `migrate check-down [--from VERSION] (STEPS or --to VERSION)` | Use the image and migration files that applied the upgrade. By default reads the clean version from `POSTGRES_DSN`. Explicit `--from` checks offline. Returns `from`, `to`, `verdict`, `lossless` and descending `migrations` on 0, 12, 13 and 14. | 0 lossless, 1 operational failure or dirty database, 2 invalid range or arguments, 12 possible data loss, 13 missing down, 14 unknown migration |

On release refusal every lease stays intact. A copied database without its original kernel witness must wait for expiry. For rollback, only 0 allows Host to consider the down path. Verify the target image against the migration prerequisite. For 12–14 use the pre-upgrade backup or point-in-time recovery. [Runtime lease contract](runtime-quiescence.md) · [Rollback report](../../db/README.md#rolling-a-version-back)

### Admin

`GET /api/v1/store` returns each domain with `primary` and `serves_market`. `PUT /api/v1/store/primary-domain` with `{"host":"<host>"}` (owner; team permission `settings.manage`) makes that domain primary and returns the store; the platform domain's host switches back. It answers `404 domain_not_found` for a host the store does not have, `409 domain_serves_market`, and `422` for a malformed host. Settings › Domains lists every domain with what it does (Primary, Redirects to primary, Serves a market) and offers **Set as primary** on each domain that can take it, behind a confirmation that says where shoppers and links go. Domains are added and removed where the store is hosted, not in the Admin.

## Transitional text

Owners use `/api/v1/domains` (GET/POST) and `/api/v1/domains/{host}/{check,activate,remove,primary}` (POST). Store identity always comes from the authenticated context. OSS has no Cloudflare provisioning routes.

## Boundary

Woo, native checkout and original media retain independent public HTTPS addresses. The independent-origin flow rejects the Woo host, platform zone hosts, IPs, wildcards, URLs, public suffixes and already reserved hosts. A verified live theme/store is required before activation. The explicit in-place flow below adds origin IP/SNI pinning and Woo path proxying. Domain Connect provider registration and automatic apex/www redirects remain separate. Apex requires provider CNAME flattening; otherwise connect www. DNS records are instructions; the app never edits merchant DNS.

## Lifecycle

A unique hostname reservation is created with random `_projectw.<host>` TXT proof. No storefront binding exists yet. A reservation that has not proved ownership (still pending, no provider hostname) expires after 72 hours: another store's Add or in-place Prepare of the same host then reclaims it, unless the host has a live operation lease. Expiry is lazy; an unclaimed reservation stays with its store. The plan's domain allowance is read outside any transaction and recounted under the store lock before reserving, so concurrent adds cannot exceed it. Check verifies that proof before creating a Cloudflare SSL custom hostname. Persist create intent before the external call. A pre-existing provider hostname is a conflict; an interrupted create intent is reconciled against exact hostname under the exclusive local reservation. This SaaS zone's matching resources must have a single provisioner; operators must not concurrently create matching hostnames outside the application.

Cloudflare ownership/certificate DNS records are returned separately from the CNAME traffic target. Provider hostname and certificate must both be active, and a public HTTPS request must reach the platform's exact no-store routing probe. No redirect is accepted. Check is explicit and retryable; reopening the page loads the durable operation. Check, Activate, Remove, Arm, Rollback and FinishRollback claim the reservation for 120 seconds. The operation has a 100-second deadline. Each external call runs outside the database connection pool. Short transactions fence every write by store, host, reservation token, live deadline and lease revision. Concurrent operations return a retryable conflict. A crashed holder can be replaced after expiry.

Activate rechecks ownership/TLS/route and runs fresh source, compatibility, checkout and sampled-image preflight. Warnings require explicit acknowledgement. A short transaction locks the store, checks connection identity/update time, exit, billing/manual pause and main theme, then inserts domains. Existing Jobs projects KV; show publishing until the exact revision is acknowledged. Pauses remain authoritative and are never lifted by domain activation. After activation, a failed owner Check persists an attention state across refreshes without silently withdrawing the live binding; a successful retry clears it.

Check, in-place preparation, arm and activation include the platform’s `order_email` check (notifications.md). Arm and activation recompute readiness. When the check is a warning, send both `acknowledge_warnings: true` and `acknowledged_order_email_reason` equal to its current reason. A missing or stale reason returns 409 `order_email_acknowledgement_required`. A verified provider needs no email acknowledgement. All other source and entitlement checks still apply.

Remove first deletes the authoritative binding and records deleting in one transaction. Jobs emits the existing paused tombstone. Only then remove the owned provider hostname. Provider errors preserve deleting so Remove can retry; confirmed not-found is success. The reservation is retained until cleanup succeeds. Store deletion must not orphan pending provider resources; remove custom domains first. Never delete a foreign provider hostname.

## Primary domain

As on Shopify, a store has exactly one platform domain (`<store>.<platform domain>`, created with the store) and exactly one primary domain. The platform domain is primary until the owner makes an active custom domain primary with `POST /api/v1/domains/{host}/primary` (owner only; team permission `settings.manage`); choosing the platform domain again is allowed. Unknown hosts, another store's hosts and custom domains that are not active answer `404 domain_not_found`. Removing the primary custom domain answers `409 primary_domain`; choose another primary first. `GET /api/v1/domains` returns `platform`, `primary` and per domain `primary` and `serves_market` flags; `primary` answers the same list. Settings › Domains shows the primary in its own card (with *Change primary domain*), every domain in one table (Primary, Redirects to primary, Serves a market, or its setup state; row actions Set as primary, Check connection, Remove), and a setup card only for a domain that still needs steps.

Every other domain of the store redirects to the primary with the same path and query: `301` for GET/HEAD, `308` for other methods, `Cache-Control: public, max-age=3600`. Exceptions keep working on their own host: the Bridge event endpoint, `/.well-known/merqa-domain`, in-place WordPress source routes, and a custom domain a market is served on (market-inheritance.md; the API records it in `domains.serves_market` whenever markets are saved). Pause takes precedence over redirects. The edge answers redirects from the host record (edge.md "Primary domain"); Storefront answers page requests that reach it directly the same way.

Links the platform and the Bridge generate use the primary domain: thank-you, pay and recovery pages, the order and account links in emails, `shop.url`, product feeds and review links. So do the Admin's storefront links (`storefront_url` in the store list behind "View store", the launch URL and its preflight, and the live storefront origin for checkout recovery and the theme CLI): the platform domain's origin (scheme and port) for the platform domain, `https://<host>` for a custom domain. Jobs configures the Bridge with the event endpoint on the platform domain and the primary as `storefront_origin` (notifications.md). PostgreSQL holds the model: a unique index allows one platform domain per store and one primary per store; a trigger makes a store's first platform domain primary, and a change of primary republishes every host of the store. Migration 48 kept each store's earliest platform domain and removed the others through the existing edge tombstones.

## Paid feature (2026-11-12)

Custom domains need an entitled subscription (billing.md "Free plan and custom domains"). Add, in-place Prepare and Activate check it first, before any reservation, lock or provider call, and answer `402 subscription_required` on the free plan, in grace or expiry, or when billing cannot be read. Check, Remove and rollback stay available, so a lapsed store can always clean up. The platform domain can always be made primary again (there is no publish step, storefront-password.md); removing the primary custom domain is refused (`409 primary_domain`).

Jobs retains provider hostnames for 30 days from the billing policy’s grace end. Throughout retention the paused storefront keeps its custom bindings and primary host. Renewal resumes the same domain without a hostname provider call. A fresh expired observation after retention authorizes reclamation. It preserves active and trialing subscriptions, grace, uncertain billing observations, and in-place source routing until DNS rollback is proved. A prepared profile has not switched traffic. A confirmed deletion withdraws the custom binding, returns its primary status to the platform host if necessary, and returns the reservation to pending with its original TXT token and creation time. The same 72-hour unproven reservation rule applies. An interrupted merchant Remove remains deleting. While billing is paused, Check cannot provision a replacement. Provider deletion uses the exact verified ID and hostname, shares the API lease and can retry after an unknown outcome. When the provider has not acknowledged a previous Create, an empty listing keeps the provisioning intent for a later exact-host lookup. A confirmed renewal before the deletion decision cancels it. A deletion already authorized for dispatch is reconciled by reading the provider.

Reclamation errors are logged by store and hostname. They do not count as billing reconciliation failures or delay the next subscription read.

## Edge and security

`GET /.well-known/merqa-domain` returns only the requested hostname and a fixed protocol version, no cookies/store IDs/secrets, no-store, independently of KV bindings. All commerce paths keep normal host validation and pause controls. API probes use publichttp SSRF controls. CF credentials remain server-only. Limit reservations per store and reject concurrent duplicate claims.

## Operations

When migrating from session locks, drain requests on the previous API before admitting domain operations on the lease-aware API or enabling Jobs reclamation. Set CUSTOM_DOMAIN_ZONE_ID and CUSTOM_DOMAIN_API_TOKEN on Jobs for the same SaaS zone.

Configure CUSTOM_DOMAIN_ZONE_ID, CUSTOM_DOMAIN_API_TOKEN and CUSTOM_DOMAIN_CNAME_TARGET together. Token requires SSL and Certificates Edit for only that SaaS zone. SaaS fallback origin and matching Worker routing are operator prerequisites. Cloudflare manages certificate orders. Keep the traffic CNAME in place for eligible automatic HTTP renewal; manual TXT tokens can change on renewal, so Check returns the current validation records when intervention is needed. This slice does not claim a completed 90-day renewal or delegated DCV automation. Check reports provider failures honestly. Existing Jobs remains the sole automatic KV writer.

## Storefront challenge

With `STOREFRONT_POW=true` on API, Worker and Storefront, the same-origin challenge supports every activated domain. Activation retains ownership proof, TLS readiness, traffic routing and existing store checks.

During rollout, deployments using the legacy widget require enrollment. `CUSTOM_DOMAIN_TURNSTILE_HOSTS` matches the widget settings and a registered parent covers children. Keep the list and widget in sync while using that mode.

## In-place source handoff (FR-01)

An explicit in-place reservation may use the exact verified Woo HTTPS hostname (root installation, port 443). It is separate from the independent-origin default above. Owner supplies a public origin IP, an independent HTTPS media base and a supported certificate renewal method. Preparation proves the existing Bridge identity through that IP with the original HTTP Host and TLS SNI and normal certificate validation. Private, reserved, metadata and translation IP ranges are rejected. Signed calls never follow redirects. Connection rotation is refused while a profile exists; rollback and remove it first. Key rotation keeps the connection and its site URL, so a promoted key rotation keeps the profile valid. Out-of-band connection changes invalidate the preparation. No WordPress home/siteurl/theme or commerce data is rewritten.

`prepared` retains the verified pin for API, Storefront and Jobs. `arm` reruns source/scanner/custom-checkout/media checks and requires active provider TLS and checks the configured storefront challenge before binding the host. While `armed`, all public traffic proxies the original WordPress site so the DNS switch does not expose a half-enabled storefront. Owner `activate` checks the public platform route again and changes to `live`. Live source forwarding is restricted to WordPress admin/login, REST including rest_route, gateway wc-api callbacks, admin static assets and certificate challenges. Source traffic is private/no-store, has a bounded upload and deadline, preserves required authorization/cookies, and never forwards platform secrets or spoofed forwarding headers. Independent-origin domains never gain this proxy route.

`rollback` switches all traffic back to WordPress through the retained pin before asking the owner to restore recorded DNS. It does not change DNS automatically or delete media configuration. `finish` proves public DNS resolves only to the recorded origin (or a replacement public source address with direct Woo identity proof and no platform routing probe) and directly verifies Woo before recording `restored`; then ordinary domain removal may clean up provider resources. Failed checks remain retryable. Removal is refused while armed/live/rollback. Partial provider cleanup continues through the existing deleting state. Manual/store/billing pauses must never be lifted by handoff actions, and they never cut the source routes either: a paused store's platform storefront answers 503, while WordPress keeps being forwarded through the pin (all traffic while armed/rollback/restored, the source routes while live; edge.md "Cloud host KV"). Store disconnection is refused while any profile is armed, live or in rollback (merchant-admin.md "Store disconnection and deletion"): finish the rollback first.

Images map only the known original WordPress uploads base to the verified delivery base in platform output, including JSON strings, content HTML and srcset. Original path suffixes and query signatures are preserved; third-party CDN URLs are unchanged. Source WordPress HTML remains untouched during handoff. No image bytes are proxied for storefront delivery. The media hostname and its certificate must remain valid while old responses reference it, including after rollback.

This workflow requires custom checkout; native checkout keeps the independent-origin flow. Domain Connect provider registration, private WordPress draft preview, long-lived caching of wp-admin assets and automated DNS-provider changes are excluded from this slice. Source assets deliberately use no-store until a separate safe cache policy is verified. Certificate renewal needs a supported host configuration and actual renewal-path evidence; initial TLS success alone is not renewal proof.

## Site verification

With the Domains permission (`settings.manage`), GET `/api/v1/site-verification` lists this store’s tags as `{"data":{"tags":[],"per_platform":5}}`. POST accepts `{"value":"<meta name=\"google-site-verification\" content=\"abc\">"}` or `{"platform":"google","value":"abc"}` and returns 201 with `{"data":{"id":"<uuid>","platform":"google","name":"google-site-verification","content":"abc"}}`. DELETE `/api/v1/site-verification/{id}` returns 204, or 404 for an absent ID. A tag contains only name and content. Allowed platforms are google, meta, pinterest and microsoft. Each has up to five distinct values of 1–256 ASCII token characters. A duplicate or a full platform returns 409. Invalid input returns 422. Successful changes are audited and invalidate the store’s cached pages.
