# External apps

This contract covers the store side of authorization, events, app-owned data
and directory lookup. For a working example see [Build an external app](../../docs/api/external-apps.md).
The [public API contract](public-admin-api.md) defines the shared scope catalog,
request receipts and resource operations.

## 1 Model

An external app runs on its own server. Its `client_id` is the exact URL of its
metadata document. Each store is an OAuth issuer at its Admin origin (`iss`).
No central registration or client secret is needed. The app must be able to
reach that origin. Metadata and callback destinations must be public in production.

Only a current owner can approve installation or scope changes. An installation
belongs to the store. The installing owner is recorded for audit only. Owner keys
remain tied to their creator. App grants use ordinary scopes, quotas and audit
rules. Directory membership grants no privileges. The engine performs no app
billing, subscription or entitlement checks.

Use server-to-server calls. Keep access and refresh tokens off the browser. The engine runs
no app process. A shared release task checks owner-approved registries. Only
the app server holds store OAuth credentials. The catalog is optional, and an
independent publisher can use the same installation and update protocols.

## 2 Client metadata

The schema below applies to Merqa app manifests. Standard public clients can also use [MCP client metadata](admin-mcp.md#oauth-for-mcp) for an MCP authorization. Keep separate client IDs for independent REST and MCP grants. Reauthorizing an existing installation replaces its credentials.

Optional `merqa.embed` and `merqa.registry` are defined in
[external app capabilities](app-extensions.md).

```json
{
  "client_id": "https://apps.example.com/hello/client.json",
  "client_name": "Hello World",
  "client_uri": "https://apps.example.com/hello",
  "redirect_uris": ["https://apps.example.com/hello/oauth/callback"],
  "grant_types": ["authorization_code", "refresh_token"],
  "response_types": ["code"],
  "token_endpoint_auth_method": "none",
  "scope": "orders.read products.read",
  "merqa": {
    "manifest_version": 1,
    "handle": "hello_world",
    "app_url": "https://apps.example.com/hello/open",
    "webhook_hosts": ["apps.example.com"]
  }
}
```

### 2.1 Client identity

Use at most 2,048 bytes of HTTPS URL with a lowercase DNS hostname, default port
and a path beyond `/`. Reject IP literals, user information, query, fragment and
dot segments. Compare bytes exactly without normalization. Only
`APP_ENV=development` allows loopback HTTP for local testing.

### 2.2 Fetch

Authenticate the owner before lookup or consent. Fetch outside transactions with
the [public network client](application-events.md). Pin public addresses at dial
time, validate TLS and disable redirects and proxies. Send GET with
`Accept: application/json` and no credentials, cookies or store identifiers.
Require 200, JSON content type, at most 32 KiB and five seconds total. Never
truncate. Cache up to 32 clients for five minutes and limit fetches to ten per
store per minute (429). Failed validation creates no installation or redirect.

### 2.3 Validation

| Field | Required behavior |
|---|---|
| `client_id` | Exact match for the URL fetched |
| `client_name` | 1–80 characters with visible text. Reject Cc, Cf, Zl and Zp except ZWJ/ZWNJ between letters. Apply this to directory app and publisher names too. |
| `client_uri`, `merqa.app_url` | Optional HTTPS URLs on the client host |
| `redirect_uris` | 1–5 HTTPS URLs on the same host, no fragments |
| `grant_types` | If supplied, exactly `authorization_code` and `refresh_token` |
| `response_types` | If supplied, only `code` |
| `token_endpoint_auth_method` | If supplied, `none` |
| `scope` | Nonempty, unique, space-separated published scopes. This bounds future requests. |
| `merqa.manifest_version` | Required integer 1 |
| `merqa.handle` | Optional `^[a-z][a-z0-9_]{1,31}$`. Omission means no app namespace. |
| `merqa.webhook_hosts` | Up to five lowercase DNS names. Development loopback clients may register localhost or 127.0.0.1 with a port. |

Require a UTF-8 JSON object. Reject duplicate keys and nesting beyond 16 levels
including the root and unknown members. Ignore unknown fields after validation.
Never display app-supplied icons. Invalid metadata returns 422 `app_metadata_invalid`.
Report only the first error using `error.details[0].field` with zero-based indexes
or `$` for the document, a safe message and `details.reason`. Do not echo remote
values, untrusted key names or parser output.

Document reasons include `invalid_json`, `invalid_content_type`, `too_long` and
`invalid_type`. Field reasons also include `missing`, `invalid_format`, `mismatch`,
`unsupported`, `duplicate`, `too_many`, `invalid_url`, `not_https`, `host_mismatch`
and `invalid_host`.

### 2.4 Snapshot

Keep validated known fields and `manifest_digest`, the SHA-256 of the original
bytes. Bind approval and the code to that snapshot. Installed callback hosts,
namespace and open URL change only through new owner consent. A registered handle
cannot change while its data remains.

## 3 Discovery

`GET /.well-known/oauth-authorization-server` on the Admin origin returns
configured endpoints and published scopes without querying the database, setting
cookies or disclosing store identity. Use `Cache-Control: public, max-age=3600`.
Include any fallback Admin port in `issuer`. The storefront returns 404.

```json
{
  "issuer": "https://admin.example.com",
  "authorization_endpoint": "https://admin.example.com/oauth/authorize",
  "token_endpoint": "https://admin.example.com/api/oauth/token",
  "revocation_endpoint": "https://admin.example.com/api/oauth/revoke",
  "response_types_supported": ["code"],
  "grant_types_supported": ["authorization_code", "refresh_token", "urn:ietf:params:oauth:grant-type:token-exchange"],
  "jwks_uri": "https://admin.example.com/api/oauth/jwks",
  "id_token_signing_alg_values_supported": ["EdDSA"],
  "code_challenge_methods_supported": ["S256"],
  "token_endpoint_auth_methods_supported": ["none"],
  "scopes_supported": ["…"],
  "client_id_metadata_document_supported": true,
  "authorization_response_iss_parameter_supported": true,
  "merqa": {
    "manifest_version": 1,
    "api_base": "https://admin.example.com/api/public/v1",
    "support_pending": "https://admin.example.com/api/public/v1/support/pending",
    "owner_mcp": "https://admin.example.com/mcp"
  }
}
```

## 4 Authorization

### 4.1 Request

Navigate at top level to `GET <iss>/oauth/authorize`. Send `response_type=code`,
`client_id`, an exact registered `redirect_uri`, a nonempty subset of declared
scopes in `scope`, printable ASCII `state` (1–512 characters), a 43-character
base64url `code_challenge` and `code_challenge_method=S256`. Sign-in may resume
only at a same-origin path. Nonowners cannot trigger outbound requests.

For MCP include `resource=<iss>/mcp` in the request and code exchange. The store binds the approved resource to the installation. The refresh request may omit the resource or repeat it unchanged. A different audience requires new consent. The REST flow omits `resource`.

### 4.2 Consent

POST the request parameters to `/api/v1/external-apps/authorizations/preview`.
The response supplies consent information and `manifest_digest` without a write.
When `trust_digest` is present, display the embedded origin, registry URL and
publisher key as applicable. Explain that the publisher controls future code,
including scripts with the shop origin's authority. The publisher can serve
these scripts from the [asset directory](app-extensions.md) of a signed
release on pages that render the extension. Echo `trust_digest` only
after the owner accepts this trust. Omission or change during approval returns
409. Old clients can still deny. The directory badge never grants trust.
Emphasize the hostname. Show the name, directory status, requested permissions
and changes, callback hosts, namespace and redirect destination. Require 600 ms
of continuous focus and visibility before keyboard or pointer approval. Reset
on focus, visibility or manifest changes. Denial is always available.

POST the same parameters with digest and `decision` (`approve` or `deny`) to
`/api/v1/external-apps/authorizations`. Follow `redirect_to` at top level.
Enforce [Admin origin checks](admin-host.md). A changed digest returns 409
`manifest_changed` and requires a fresh preview.

Show invalid metadata, unsafe or unregistered redirects, namespace conflicts and
installation limits locally. Only after validating the redirect return OAuth
errors such as `unsupported_response_type`, `invalid_scope` or `invalid_request`
with `state` and `iss`.

### 4.3 Code

Approval returns `code`, `state` and `iss`. Denial returns `error=access_denied`
with state and issuer and writes nothing. Check both issuer and state. Generate
256 random bits encoded as unpadded base64url and store only SHA-256. Bind the
code to client, redirect, challenge, scopes, owner and snapshot. It expires in
five minutes. Remove expired codes and prior unredeemed codes for that client
before issuance. At 20 outstanding records return 429 `authorization_busy`.
Keep redeemed records until expiry to detect replay.

### 4.4 Installation

Successful exchange creates the installation, app integration and namespace in
one transaction. Limit installations to 25, independently of the 50 owner
integrations. Owner integration routes cannot manage app rows and return 404.
Audit `external_app.install`, `external_app.reauthorize`, `external_app.uninstall`
and `external_app.credentials_revoked` with client and scope changes. Exclude secrets.

### 4.5 Changes

New consent replaces scopes, snapshot and credentials on exchange. Adding scopes
requires new consent. An owner can reduce scopes immediately. Invalidate unredeemed
codes, remove affected topics and remove subscriptions that lose their last topic.
Reinstallation by the same client during retention creates fresh credentials and
recovers retained fields. Recreate webhooks explicitly.

## 5 Token endpoint

POST form-encoded requests to `/api/oauth/token` or `/api/oauth/revoke` on the
Admin origin. Send `client_id`. Use JSON with `Cache-Control: no-store`, no cookie
authentication and no CORS. OAuth errors follow RFC 6749 with `error` and
`error_description`. These endpoints are exceptions to the REST envelope.

### 5.1 Admission

Reject malformed requests with 400 before database access. Limit requests in
memory to 30 per source address and 120 per store per minute (429 with
`Retry-After`). Look up hashes only after admission. Use `invalid_grant` without
distinguishing unknown, expired and used credentials.

For a signed member ID token use the [online exchange](app-session.md#online-access).
Only this grant accepts the installation access token in the Authorization header.

### 5.2 Exchange

For `grant_type=authorization_code` supply `code`, `redirect_uri`, `client_id` and
`code_verifier` (43–128 characters). Lock by code hash, verify expiry, client,
redirect and `BASE64URL(SHA256(code_verifier))`, mark redeemed, install and issue
the pair atomically. A valid-verifier replay before expiry revokes only the family
issued by that exchange. An invalid verifier cannot revoke credentials.

```json
{
  "access_token": "mq_at_…",
  "token_type": "Bearer",
  "expires_in": 3600,
  "refresh_token": "mq_rt_…",
  "scope": "orders.read products.read",
  "store_id": "5f0c…",
  "installation_id": "9b2e…",
  "api_base": "https://admin.example.com/api/public/v1"
}
```

### 5.3 Credentials

Encode random bytes as unpadded base64url. Access tokens start with `mq_at_` and
contain 256 random bits. Use as bearer credentials for one hour. Refresh tokens
start with `mq_rt_` and contain a 128-bit family identifier plus 256 random bits.
They rotate on use and do not expire through inactivity. Store only SHA-256 hashes
of credentials and family identity. Return plaintext only at issuance. Access
expiry does not stop event delivery.

### 5.4 Rotation

Send `grant_type=refresh_token`, `refresh_token` and `client_id`. Reject `scope`.
Serialize rotation and API admission on the same store lock. Each installation
has one current family. Confirm a pair on first admitted use of its access token
or use of its refresh token.

| Presented refresh token | Result |
|---|---|
| Current | Replace both tokens on commit. Remember the consumed hash and mark the pair unconfirmed. |
| Previous, new pair unconfirmed and less than 60 seconds since rotation | Allow one lost-response retry. Replace the unconfirmed pair and clear the previous hash. |
| Any other consumed token in the current family | Revoke the entire family and return `invalid_grant`. |
| Unknown family, wrong client or invalid token | Reject without changing credentials. |

### 5.5 Revocation of a family

Clear access, current and previous refresh hashes and family identity atomically.
Set `reauthorization_required` and audit `refresh_token_reuse` or
`authorization_code_replay`. Keep the installation, scopes, subscriptions,
namespace and data. Identity-only deliveries continue without discount allocations.
Only a new owner-approved exchange creates a fresh family.

### 5.6 App revocation

Send `token` and `client_id` to `/api/oauth/revoke`. A valid matching offline access or
refresh token uninstalls with retention. An online token revokes only its own grant. Return 200 regardless of token validity.

## 6 Scopes and quotas

Use explicit [published scopes](public-admin-api.md). No wildcard or implicit
grant exists. Limit each integration to 120 requests per minute and two concurrent
requests, and each store to 300 per minute and four concurrent requests.
`GET /identity` includes `installation_id` and `client_id` for apps, null for
owner keys. Unknown, expired, rotated, uninstalled and revoked tokens return 401
`invalid_credential`. Owner keys on app-only routes receive 403 `app_credential_required`.

## 7 Lifecycle

### 7.1 Uninstall

Owners POST `{expected_revision,data}` to `/api/v1/external-apps/{id}/uninstall`.
Use `retain` by default or `delete` for immediate withdrawal. Stale revisions
return 409. App revocation always retains data. Repeated uninstall returns the
current state.

In one transaction revoke admission, clear refresh hashes and unused codes,
cancel queued deliveries, remove subscriptions and sealed callbacks except for
the final notice, mark `uninstalled` with purge time and audit. Perform no network
calls. Already admitted requests may complete.

### 7.2 Final notice

Use the oldest active subscription with a callback for one `app.uninstalled`
delivery, resource `{"id":0}`. Pause other activity on this subscription. Sign
and retry up to six times within 24 hours. Clear the temporary subscription and
address when terminal or on reinstall. Exclude them and pending deliveries from
exports. Without an eligible callback there is no notice. Treat 401 as authoritative.

### 7.3 Retention

Retained definitions and values are read-only in Admin and included in exports
for 30 days. Reserve the namespace for the same client. At expiry or immediate
deletion hide the data and exclude it from exports. Release the namespace only
after physical removal. Use bounded on-demand cleanup and the existing six-hour
`data_retention` sweep. Finish within 24 hours of expiry. Retry failures and
flag `purge_delayed` if overdue.

### 7.4 Restore

Restoring with the original identity preserves installations and hashes. A new
identity uninstalls apps with retention and invalidates credentials. Store destruction
does not send notices.

## 8 App-managed webhooks

Use app bearer credentials under `/api/public/v1`. Follow the shared
[delivery, signing and retry contract](application-events.md).

| Route | Operation |
|---|---|
| `GET /webhooks` | List this installation's remaining subscriptions |
| `GET /webhooks/{webhook_id}` | Read without callback URL or secret |
| `PUT /webhooks/{webhook_id}` | Send `expected_revision`, `name`, `state`, `topics`, `callback_url` and `signing_secret`. Create with caller UUID and revision 0. |
| `POST /webhooks/{webhook_id}/pause`, `/resume`, `/remove` | Send `expected_revision` |
| `GET /webhooks/{webhook_id}/deliveries?cursor=` | Newest first |
| `POST /webhooks/{webhook_id}/deliveries/{delivery_id}/retry` | Retry failed or expired delivery |

Other subscriptions return 404 `webhook_not_found`. Require a snapshot-listed
host and recheck public HTTPS at delivery. Only declared development loopback
clients may use matching loopback HTTP. Missing topic scopes return 422
`application_scope`. Seal the 32–256 character signing secret with the callback.
Limit each installation to five active or paused subscriptions and 20 identities
including retained removals. Uninstall releases capacity. Owner limits are
50 and 200 separately. The uninstall topic cannot be subscribed to directly.

## 9 App metafields

### 9.1 Ownership

Reserve `app_<handle>` for one exact client ID until purge completes. Check
`namespace_taken` during consent and exchange. Directory listings cannot transfer
ownership. Other namespaces belong to merchants.

### 9.2 Operations

Under `/api/public/v1` derive the namespace from the app token. Use integer
revisions and owner IDs, with shop ID 0.

| Route | Operation |
|---|---|
| `GET /app-metafields/definitions` | List owned definitions |
| `PUT /app-metafields/definitions/{owner_type}/{key}` | Send `expected_revision` (0 to create), `name`, `value_type`, `is_list` and `merchant_editable` |
| `DELETE /app-metafields/definitions/{owner_type}/{key}?expected_revision=` | Remove definition and values |
| `GET /app-metafields/{owner_type}/{owner_id}` | Read owned fields and document revision |
| `PATCH /app-metafields/{owner_type}/{owner_id}` | Send `expected_revision` and keyed `set` or `unset` operations |

Require `products.read` for products and variants, `customers.read` for customers
and `orders.read` for orders. Shop needs no resource scope. Referenced targets
also require read scope. Pages and articles are unavailable to apps. Missing
owners return 404. Use supported [native field types](custom-data.md). Limit
each app to 50 definitions and 32 KiB per resource within the 256 KiB document.
Owner edits advance the revision. Reread on 409. Writes emit no event.

### 9.3 Visibility and erasure

Owners can see values and edit only where `merchant_editable` allows. Only apps
manage their definitions. Keep secrets off-store. Exclude app fields from themes,
public queries, search and filters. Customer erasure and order anonymization
clear app and owner fields together. Match guest orders by exact trimmed,
lowercased billing email. Preserve accounting records.

### 9.4 Export

Include retained definitions, values and client identity in the
[store bundle](merchant-admin.md). Omit data once purge is due.

## 10 Signed directory

### 10.1 Format

```json
{
  "payload": "<base64url, unpadded>",
  "signatures": [
    { "key_id": "merqa-directory-2026a", "alg": "ed25519", "sig": "<base64url, unpadded>" }
  ]
}
```

Sign the exact decoded payload bytes. A decoded payload looks like this.

```json
{
  "version": 1,
  "sequence": 42,
  "issued_at": "2026-12-11T00:00:00Z",
  "expires_at": "2027-01-10T00:00:00Z",
  "entries": [
    {
      "client_id": "https://apps.example.com/hello/client.json",
      "handle": "hello_world",
      "name": "Hello World",
      "publisher": { "name": "Merqa", "url": "https://merqa.example" },
      "category": "utilities",
      "summary": { "en": "…", "zh-CN": "…" },
      "pricing_note": { "en": "Paid add-on" },
      "listing_url": "https://merqa.example/apps/hello-world",
      "icon": { "media_type": "image/png", "data": "<base64>" }
    }
  ],
  "revoked": ["https://apps.example.com/old/client.json"]
}
```

Require version 1, a positive increasing sequence and RFC 3339 UTC timestamps
spanning at most 45 days. Allow up to 500 entries with unique client IDs and
handles, 500 revoked IDs and 200 optional [themes](theme-catalog.md). Reject
the whole file on malformed themes. Bound the envelope to 2 MiB and each JSON
tree to 16 levels. Check unknown members for depth and duplicate keys.

Use plain localized summaries and pricing notes up to 280 characters. Map
unknown categories to `other`. Optional PNG or WebP icons may use 32 KiB and
256 pixels per side. Re-encode them as PNG before serving with nosniff.

### 10.2 Verification

Require at least one valid Ed25519 signature from a compiled trusted key.
Skip unknown key IDs and algorithms. Require unexpired content issued no more
than five minutes in the future. Reject sequences below the persisted high-water
mark and advance it on acceptance.

`MERQA_DIRECTORY_KEYS` accepts comma-separated `key_id=base64` entries without
spaces, using padded standard Base64 of 32-byte Ed25519 public keys. Use unique,
case-sensitive IDs with ASCII letters, digits, dot, colon, underscore or hyphen.
Trust both IDs during rotation before retiring the old key. Never ship private keys.

### 10.3 Fetch

An unset or empty `MERQA_APP_DIRECTORY_URL` disables browsing. Only the
guided setup for a new production server preselects the official directory.
The installer saves the operator's choice separately from the generated
environment. Clearing the checkbox saves an empty URL. Upgrades preserve
missing, disabled and custom settings. The app and theme directory share
this URL, signing keys and sequence high-water mark.
Changing the URL does not reset trust. Setting `THEME_CATALOG_ENABLED=false`
disables theme discovery independently. Fetch only on authorized
browse, consent preview, app list/detail and theme catalog or library actions.
Share concurrent requests outside transactions and bound waiting to five seconds.
Cache successes for one hour and failures for five minutes. Lookup, icon reads and
permission changes never trigger refresh.

### 10.4 Verification status

Use exact client IDs in a current signed directory. Revocation sets `revoked`,
clears `verified` and hides the icon. Warn owners without automatic uninstall.
Preserve install-time status for audit. If unavailable, allow installation by
URL and existing app use with unverified status. Theme catalog requests report
unavailability.

## 11 Opening an app

Discovery, approval and login are separate operations. The local workspace
works when the directory is unavailable. For an approved `embed` use
[app login](app-session.md) and the exact app origin. Keep OAuth consent and
Admin login at top level. Never put a credential in a URL.

For an explicit external link, use the approved `app_url`, `noopener noreferrer`
and the routing hints `iss` and `store_id`. Preserve unrelated parameters. Both
hints are untrusted. Legacy apps authenticate visitors independently.

## 12 Admin API

Routes under `/api/v1/external-apps` require an owner session except for entries and launch, which also accept [authorized team members](app-session.md). Keep grant secrets server-side.

| Relative route | Behavior |
|---|---|
| `GET /workspace` | Local installations, built-in connection status, settings links and optional directory path |
| `GET /entries` | List the current member's available app IDs, names and revisions |
| `POST /{id}/launch` | Issue a signed member ID token valid for up to 60 seconds |
| `GET /{id}/release` and `POST /{id}/release` | [Version and update controls](app-extensions.md#local-activation) |
| `GET /extensions` and `/placements/{slot}` operations | [Theme and checkout placements](app-placements.md) |
| `POST /lookup` | Resolve `client_id` to name, host, verification and revocation flags, icon, installation ID and open URL |
| `GET /` and `GET /{id}` | Installed and retained apps, scopes, installer, credential and subscription health, last use and purge time |
| `PUT /{id}` | Reduce `scopes` with `expected_revision` |
| `POST /{id}/uninstall` | Apply section 7 |
| `GET /directory` | Current entries or an empty list with `available: false` |
| `GET /directory/icons/{digest}` | Cached PNG or 404 |
| `POST /authorizations/preview` and `POST /authorizations` | Apply section 4 |

List installed apps first, then case-insensitive name and installation ID.
Use installed snapshots for open URLs. Uninstalled apps have no open URL or
subscriptions. Details count calls over 24 hours and seven days. When all 1,000
receipts are within seven days, `truncated` marks both counts as lower bounds.

## 13 App responsibilities

Confirm unfamiliar issuers with the user before fetching discovery. Validate
public HTTPS, exact issuer and same-origin endpoint paths. Bind state and PKCE
to the session. Identify a store by `(iss, store_id)`. Verify webhook signatures
and timestamps before deduplicating events. Seal tokens and keep them server-side.
Refresh on demand. Read after events, backfill slowly, respect `Retry-After` and
limit full reconciliation to once daily. Stop on 401 until reauthorization.

## 14 Storage

`external_apps` holds installation snapshots, scopes, namespace, audit identity,
revision, purge time and refresh-family state. `external_app_codes` holds code
hashes and bindings. `integration_tokens` separates owner and app credentials.
App definitions require installation ownership. Enforce unique unpurged clients
and namespaces. Reject active credentials on revoked or uninstalled records.
Export installations in `integrations.json`. Exclude codes and directory sequence.

## 15 Security boundaries

Check issuer isolation, exact redirects, PKCE replay, focus and origin checks,
cross-installation access, callback changes, namespace retention and directory
rollback at the composed server boundary. Keep outbound calls outside transactions.
The storefront exposes no Admin discovery or token endpoints. Namespaces are
first-come, first-served. Show the claim before consent so an owner can review it.

## 16 Related contracts

See [Admin origins](admin-host.md), [integration scopes](public-admin-api.md),
[delivery](application-events.md), [custom data](custom-data.md) and
[theme catalog](theme-catalog.md) for shared rules.
