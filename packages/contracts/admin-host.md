# Admin host split

Which host answers which routes, where the Admin's cookies count, and the fallback for instances with one hostname. Baseline rule 10 of [README.md](README.md) states the principle; this is its contract.

Merchant theme code runs on the storefront's origin. The Admin therefore never shares that origin: a script there must not be able to call the Admin API with the owner's session.

## Surfaces

`merqa-server` (`services/server`) sends each request to one surface by its `Host`, or by the listener it arrived on. It never dispatches between surfaces by path.

| Surface | Hosts | Answers |
|---|---|---|
| Storefront | `MERQA_STOREFRONT_HOSTS`; theme previews on a third origin (see Theme previews) | Storefront pages, checkout, customer account pages and the Storefront API (`/api/storefront/*`) |
| Admin | `MERQA_ADMIN_HOSTS` | [Admin MCP](admin-mcp.md) at exactly `/mcp`, the Admin console at the root of the host, and every API of `services/api` under `/api/`: the Admin API (`/api/v1`), the public API (`/api/public/v1`), and until they are removed the app platform's endpoints (`/api/apps/v1`), the operator API (`/api/ops`) and `/api/internal/customer-code`; and `GET`/`HEAD` `/media/<sha256>/<filename>`, the address of an upload on the local media volume, to signed-in members only (`401` otherwise), sandboxed (`Content-Security-Policy: default-src 'none'; sandbox`, `nosniff`) and `Cache-Control: private`; and `POST /auth/host`, the Merqa Host sign-in ([host-sso.md](host-sso.md)), which answers `404` on an instance without a control plane key |
| Feeds | Storefront host by default, or the host of `FEEDS_PUBLIC_ORIGIN` | Product feed files under `/f/` |
| Review media | `MERQA_UGC_HOST` | GET and HEAD on `/reviews/<store UUID>/<media ID>` for approved media of public products in an unlocked store. The response is sandboxed and private/no-store. |
| None | Every other host | `421 Misdirected Request` |

- The host is the request's `Host` as received, compared case-insensitively without its port. `X-Forwarded-Host` is not read: a reverse proxy must pass `Host` through.
- A storefront host answers `404` for `/mcp`, `/admin`, `/admin/*`, `/auth/host` and every `/api/*` path other than `/api/storefront/*`, before the storefront is consulted.
- An Admin host never renders a storefront page and does not serve the Storefront API.
- The storefront serves the same `/media/` addresses to shoppers behind its password; the Admin serves them itself so that its console, which loads them relative to its own host, shows uploads in a closed store too.
- `/healthz` and `/readyz` answer on every host and listener. They carry no cookie and no store data.
- A `worker` role mounts no surface.

### External apps ([contract](external-apps.md))

| Path | What |
|---|---|
| `GET /.well-known/oauth-authorization-server` | The store's OAuth discovery document. Built from configuration alone: no cookie, no store data, no database query. `Cache-Control: public` |
| `GET /oauth/authorize` | The consent page: a page of the Admin console, behind the owner's session, with the console's `frame-ancestors 'self'` |
| `POST /api/oauth/token`, `POST /api/oauth/revoke` | Anonymous, server-to-server. No cookie is read and no CORS header is sent. Rate-limited in the process before any database lookup |
| `/api/v1/external-apps…` | Admin API for the Apps page; the owner's session, the same cross-origin write refusal as every Admin API route |

Rules that come with them:

- **The storefront surface answers none of these.** A storefront host returns `404` for `/.well-known/oauth-authorization-server`, `/oauth/*` and, as today, every `/api/*` path other than `/api/storefront/*`. No discovery file pointing at the Admin is placed on the storefront host.
- **The issuer is the Admin's origin** (`ADMIN_ORIGIN`), with its port in the one-hostname fallback. The redirect back to an app carries it as `iss`.
- **Consent is a write from the Admin's own origin.** The existing rules cover it: the session counts only on the Admin's origin and on top-level `GET` navigations to it, and a cross-origin write is `403 cross_origin_request`.
- **Nothing is embedded and nothing is shared.** "Open" in the Apps page is a new-tab navigation to the app with `rel="noopener noreferrer"` and the two query parameters `iss` and `store_id`. The Admin's cookies are host-only and do not travel to the app; no token, no `postMessage` channel, no frame. The CORS exception for the removed app platform's session key set is not reintroduced.
- **Fallback port.** The flow works in the one-hostname layout, with the weaker isolation that section already states.


## Configuration

| Variable | Meaning |
|---|---|
| `MERQA_STOREFRONT_HOSTS` | Comma-separated host names. `*.example.com` matches exactly one more label |
| `MERQA_ADMIN_HOSTS` | Comma-separated exact host names |
| `MERQA_UGC_HOST` | Optional exact DNS name dedicated to review media, outside all storefront, preview, feeds and Admin hosts. Requires the private `REVIEW_R2_*` configuration. When unset, product pages and the Storefront API show review text and ratings with empty media lists. |
| `MERQA_ADMIN_LISTEN_ADDR` | Optional: a listener of the Admin's own (the fallback below) |

- Entries are host names: no scheme, port or path. An IPv6 literal is written in brackets.
- Outside `APP_ENV=development` both lists are required; the instance refuses to start without them. Development defaults to `localhost`, `127.0.0.1` and `*.localhost` for the storefront and `admin.localhost` for the Admin.
- With one listener a host belongs to one surface: a name in both lists, or an Admin host equal to the feeds host, refuses to start. An exact Admin host wins over a storefront wildcard.
- Standard self-hosting is `<store domain>` and `admin.<store domain>`. Merqa Host gives each store its own Admin domain.
- `ADMIN_ORIGIN`, the first-party apps' `MERQA_ADMIN_ORIGIN` and `MERQA_API_ORIGIN`, and `CUSTOMER_CODE_API_ORIGIN` name the Admin's origin.

### Fallback: one hostname

When only one hostname is available, `MERQA_ADMIN_LISTEN_ADDR` (for example `:8443`) gives the Admin its own listener. The main listener then serves the storefront surface only and the Admin's listener the Admin surface only; `MERQA_ADMIN_HOSTS` may repeat the storefront's host. A reverse proxy that maps a separate site or host onto that listener works the same way.

Browsers isolate cookies by host name, not by port. In this layout the browser sends the Admin's cookies to the storefront listener too, and a storefront script can write cookies for the shared host name. The rules under "Admin cookies" are what protect the Admin here; separate host names are the standard and the fallback is not equivalent to them.

## Admin cookies

The Admin's cookies are the session (`__Host-merqa_session`; `merqa_session` in development, which runs on plain HTTP) and the payment enrollment ceremony (`__Host-merqa_enrollment`).

- They are host-only (`__Host-` prefix: `Secure`, `Path=/`, no `Domain`), `HttpOnly` and `SameSite=Lax`.
- Only the Admin surface sets them. No response of the storefront surface carries one.
- The storefront surface does not accept them: they are removed from the request's `Cookie` header before the storefront, a theme or an app sees it. Other cookies pass unchanged.
- The session counts only on requests from the Admin's own origin and on top-level `GET` navigations to it. A request the browser marks `Sec-Fetch-Site: same-site` or `cross-site` that is not such a navigation is anonymous, whatever cookie it carries. On a shared hostname, a write carrying an Admin cookie without fetch metadata must supply the configured `ADMIN_ORIGIN` in Origin, or in Referer when Origin is absent. Otherwise the fallback listener returns `403 cross_origin_request`. This includes cookie-authenticated CLI writes. The ticket-only Host sign-in exception below still applies.
- A cross-origin write is refused with `403 cross_origin_request` ([admin-content.md](admin-content.md) "Admin API identity"). The one exception is `POST /auth/host`: the Merqa Host console posts a signed, single-use ticket from its own site, the route reads no cookie, and the ticket is the credential ([host-sso.md](host-sso.md)).
- The Admin API and the public API send no CORS headers: no other origin can read their responses. The app platform's session key set (`/api/apps/v1/session/keys`: public keys, no credentials) is the one exception until that platform is removed.
- The console may be framed by the Admin's own origin only (`Content-Security-Policy: frame-ancestors 'self'`).
- The Admin console calls the API on its own origin with relative URLs and returns from sign-in to a path on that origin. It has no configurable API base.

## Verification

| Rule | Test |
|---|---|
| A storefront host refuses `/admin` and every Admin and public API path; an Admin host reaches no storefront; other hosts get 421; only the Admin surface sets the session cookie | `services/server/internal/bootstrap` `TestHostsReachOneSurface` |
| The fallback listener serves the Admin alone, the main listener the storefront alone | `TestAdminListenerServesTheAdminAlone` |
| The storefront never sees an Admin cookie | `TestStorefrontNeverSeesAdminCookies` |
| Host lists are required and unambiguous | `TestHostPolicyConfiguration` |
| The composed process, by host and by listener, including cross-origin writes and CORS | `services/server/cmd/merqa-server` `TestRolesAndSignalDrain` |
| The session counts only from the Admin's origin | `services/api/internal/http/identity` `TestSessionCountsOnlyFromTheAdminOrigin` |
| OAuth paths stay off the storefront, discovery needs no database, and cross-origin consent is refused | `TestExternalAppEndpointsAnswerOnAdminHostOnly`, `TestDiscoveryDocumentNeedsNoDatabase`, `TestConsentRefusesCrossOriginWrite` |
| `/auth/host` is the Admin's alone, and its cross-site exemption covers no other route | `TestHostsReachOneSurface`; `services/api/internal/bootstrap` `TestHostSignInRefusalsAllLookAlike` |

## Theme previews

Self-hosted previews use PREVIEW_ORIGIN with an exact DNS name or a dedicated MERQA_PREVIEW_LISTEN_ADDR. The latter serves only the configured preview authority. The public listener never grants access by port. For fixed origins the session returns the bare origin and a URL ending in /__preview/<token>/. Hosted wildcard mode requires matching PREVIEW_DOMAIN and a leading {token} label and uses the origin root. The URL is a bearer credential. Logs, referrers and editor messages must omit it.

Fixed drafts share browser storage. Disable workers, restrict framing to ADMIN_ORIGIN, isolate openers and keep requests private, unindexed and uncached. Only the URL capability selects a session. Reject Admin and live credentials, allow only a signed session-specific guest cart cookie and refuse order/payment operations even without a token. The editor exchanges logical paths with the exact frame origin, source and session. The response schema stays the same.

Native media in a preview (product, variant, collection, article and cart images, and images in rich text) is addressed by its absolute URL on the preview origin with the session's prefix. A theme may hand it to its stylesheet through a custom property, where a bare path would resolve on the theme assets' origin. Preview markup carries no `autofocus`: browsers refuse it in the editor's cross-origin frame.
