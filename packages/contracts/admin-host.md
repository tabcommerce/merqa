# Shop routing and Admin sessions

The original Host selects the shop. On the canonical shop origin the request path selects the handler. The proxy must preserve Host. Unknown hosts receive 421. Health checks use `/healthz` and `/readyz`.

| Route | Handler |
|---|---|
| `/admin`, `/admin/*` | Admin console and assets. Signed-in uploads use `/admin/media/*`. |
| `/api/storefront/*` | Storefront API |
| Other `/api/*`, `/auth/host`, `/mcp`, Woo and OAuth endpoints | Admin API and integrations |
| `/f/*` | Feeds on the configured feed host |
| Store pages, checkout and customer accounts | Storefront |

Additional shop domains serve shoppers only. Review media uses its dedicated host. A `worker` role mounts no surface.

### External apps ([contract](external-apps.md))

| Path | What |
|---|---|
| `GET /.well-known/oauth-authorization-server` | The store's OAuth discovery document. Built from configuration alone: no cookie, no store data, no database query. `Cache-Control: public` |
| `GET /.well-known/oauth-protected-resource/mcp` | Public [MCP resource metadata](admin-mcp.md#oauth-for-mcp) on the canonical Admin origin. |
| `GET /oauth/authorize` | Redirects to `/admin/oauth/authorize` for consent. The console refuses framing. |
| `GET /api/oauth/jwks` | Public Ed25519 verification keys for embedded app login. Cache for up to 60 seconds. |
| `POST /api/oauth/token`, `POST /api/oauth/revoke` | Server-to-server. Online exchange requires the current offline bearer. No cookie is read and no CORS header is sent. Rate-limited in the process before any database lookup |
| `/api/v1/external-apps…` | Owner session required for management. Authorized employees can list entries and launch apps. Normal Admin origin checks apply. |

Rules that come with them:

- Additional storefront domains cannot serve OAuth or the Admin API.
- The issuer is the canonical shop origin (`ADMIN_ORIGIN`). The redirect back to an app carries it as `iss`.
- **Consent is a write from the Admin's own origin.** The existing rules cover it: the session counts only on the Admin's origin and on top-level `GET` navigations to it, and a cross-origin write is `403 cross_origin_request`.
- An app may declare an approved cross-origin Admin entry. Follow the [login protocol](app-session.md). A host must sandbox the content frame, verify the exact origin, frame window and nonce, and keep top navigation, consent and login under Admin control. Keep cookies and permanent credentials out of the frame. Legacy external links carry only untrusted routing hints. No CORS exception is required.


## Configuration

Set `MERQA_STOREFRONT_HOSTS` to the shop name. The canonical origin must name an exact entry. Additional storefront aliases can include one-level wildcards. Use the same origin for the editor and Admin.

## Admin cookies

The Admin's cookies are the session (`__Host-merqa_session`; `merqa_session` in development, which runs on plain HTTP) and the payment enrollment ceremony (`__Host-merqa_enrollment`).

- They are host-only (`__Host-` prefix: `Secure`, `Path=/`, no `Domain`), `HttpOnly` and `SameSite=Lax`.
- Only the Admin surface sets them. No response of the storefront surface carries one.
- The storefront surface does not accept them: they are removed from the request's `Cookie` header before the storefront, a theme or an app sees it. Other cookies pass unchanged.
- The session counts only on requests from the Admin's own origin and on top-level `GET` navigations to it. A request the browser marks `Sec-Fetch-Site: same-site` or `cross-site` that is not such a navigation is anonymous, whatever cookie it carries. On a shared hostname, a write carrying an Admin cookie without fetch metadata must supply the configured `ADMIN_ORIGIN` in Origin, or in Referer when Origin is absent. Otherwise the fallback listener returns `403 cross_origin_request`. This includes cookie-authenticated CLI writes. The ticket-only Host sign-in exception below still applies.
- A cross-origin write is refused with `403 cross_origin_request` ([admin-content.md](admin-content.md) "Admin API identity"). The one exception is `POST /auth/host`: the Merqa Host console posts a signed, single-use ticket from its own site, the route reads no cookie, and the ticket is the credential ([host-sso.md](host-sso.md)).
- The Admin API and the public API send no CORS headers: no other origin can read their responses. The app platform's session key set (`/api/apps/v1/session/keys`: public keys, no credentials) is the one exception until that platform is removed.
- The console refuses framing, including same-origin frames.
- The Admin console calls the API on its own origin with relative URLs and returns from sign-in to a path on that origin. It has no configurable API base.

## Executable content and previews

Published theme JavaScript, including code from approved app extension publishers, runs with the shop origin's authority. A signed-in member visiting the shop can expose their Admin permissions to that code. Publish only trusted themes. Load libraries and custom scripts from the theme's own `assets/*.js` files using `asset_url`. The response policy allows the platform runtime and immutable script URLs from the rendered theme snapshot. Public theme pages can also allow [signed asset directories for rendered app placements](app-placements.md#rendering). All scripts on the page share that policy. Inline code, arbitrary third-party hosts, object embedding and general workers remain blocked. Checkout, account and preview documents receive no extension script sources.

- Visual editing uses `themes.write`. Code changes, ZIP imports and developer write access require `themes.code`. The developer role includes code editing.
- Publishing a theme makes its scripts live. Immediate and scheduled publishing use the same theme permissions and revision checks, including for changes to JavaScript.
- Editor, shared previews and merchant previews with changed scripts use an opaque sandbox. An isolated merchant preview uses a separate, revocable resource handle to read native media and an empty guest cart without cookies. The handle grants no page access, cart writes or Admin actions. Exiting or replacing the preview invalidates it. Switching themes and leaving a preview use the normal Admin and shop paths.
- For a signed-in browser, creating or rotating an integration key and changing payment enrollment require the current account password on that request. A `403 reauth_required` response precedes execution. Admin retries over HTTPS with HTTP Basic username `confirm` and the password, without following redirects. The router consumes the credential and grants no subsequent elevation.

Admin prepares a theme selection with a same-origin POST to `/admin/preview`. The one-use selection and current authorized login are required to consume `preview_theme_id`. The redirect removes this parameter and retains other query values. An HttpOnly browser handle selects the revision for up to two hours, subject to the underlying session, authorization and server lifetime. Exiting the preview clears the selection. Never cache private previews.
