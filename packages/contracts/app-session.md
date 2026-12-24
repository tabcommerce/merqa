# External app login

An app installed through [OAuth](external-apps.md) can declare a protocol 1
[Admin entry](app-extensions.md#admin-entry). The store signs a short-lived ID
token for the current member. An app server can verify it locally and exchange
it for an online access token to make API requests on that member's behalf.
Background work continues under the installation's independent OAuth grant.

## Launch

An owner or a custom role with `external_apps.use` can call
`GET /api/v1/external-apps/entries`. The response lists the ID, name and
revision of active cross-origin entries with at least one usable scope.
Only owners manage installations, releases, extensions and consent.

Send an authenticated `POST /api/v1/external-apps/{id}/launch` with the
observed `expected_revision` and a fresh `nonce` in the JSON body. Encode 32
random bytes as unpadded base64url. The no-store response includes `url`,
`protocol`, `issuer`, `client_id`, `store_id`, `installation_id`, `nonce`,
`id_token` and `expires_at`. The token lasts up to 60 seconds, capped by the
Admin login expiry.

Use the approved URL unchanged. A host implementing the handshake must check
the exact origin, frame window, protocol and challenge before delivering the ID
token to the app. Match the challenge to the current launch on the app side.
Keep credentials out of URLs, persistent browser storage, logs and analytics.
Keep access and refresh tokens on the app server. No third-party cookie is needed.

A missing login or permission returns 401 or 403. A missing binding returns
404. On 409 refresh the entry and check its revision and approved origin.
Correct invalid input on 422. Fail closed on 503.

## Local verification

Start from the trusted issuer stored during installation. Obtain its
`jwks_uri` from `/.well-known/oauth-authorization-server`. Check the issuer
and same origin before fetching `GET /api/oauth/jwks`. Never select an
endpoint from the incoming JWT. Cache the public key set for up to 60 seconds
and refresh once on an unknown `kid`, with rate limiting. Reject unknown keys.

1. Require type `merqa-id+jwt`, algorithm `EdDSA` and the matching Ed25519
   signing key. Verify the signature before using the claims.
2. Check `iss` exactly and require a single `aud` matching the app's client ID.
   Require `nbf = iat`, `iat <= now < exp` and a lifetime of at most 60 seconds.
3. Match `store_id`, `installation_id` and `nonce` against trusted app state.
   Bind the user to this shop and installation. The UUID `sub` identifies the
   member. The opaque `sid` identifies this login for this installation.
   `jti` identifies the assertion. The store also signs `role`, `member_revision`,
   `role_revision` and `installation_revision`.

The Go helper `identity.VerifyIDToken` in `tabcommerce.io/platform/externalapp/identity` checks the signature, issuer,
audience, times and claim format. The caller performs the contextual matches
in step 3. Consume each launch challenge once. Local verification proves identity
at issuance. It cannot detect a later logout, role change or uninstall.
An ID token cannot authorize the public API.

## Online access

The app server sends `POST /api/oauth/token` with
`Authorization: Bearer <current mq_at_ access token>` and exactly these
`application/x-www-form-urlencoded` fields. Cookies cannot supply credentials.
Query strings, duplicate fields and extra fields are rejected.

| Field | Value |
| --- | --- |
| `grant_type` | `urn:ietf:params:oauth:grant-type:token-exchange` |
| `client_id` | Exact installed OAuth client ID |
| `subject_token_type` | `urn:ietf:params:oauth:token-type:id_token` |
| `subject_token` | Signed ID token |
| `requested_token_type` | `urn:ietf:params:oauth:token-type:access_token` |

A successful exchange confirms the presented offline credential pair. It
returns `access_token` (prefix `mq_on_`), `token_type` (`Bearer`),
`issued_token_type`, `expires_in` in seconds, space-separated `scope`,
`store_id`, `installation_id` and `user_id`. Each assertion permits one
successful exchange across replicas. Store the result on the app server,
scoped to the member and login. Reuse it until expiry or refusal. Never
fall back to the offline token for a denied member operation.

- Online grants expire at the earlier of 24 hours and the original login
  expiry. Obtain a fresh launch to renew. There is no online refresh token.
- Each [public API](public-admin-api.md) admission checks the login,
  membership, role revision, installation revision, status and scopes.
  Logout, suspension, role or installation revision changes, uninstall and
  credential revocation invalidate access on the next request.
- Owners can use the installation's resource scopes. Custom roles need
  `external_apps.use`. Product and collection reads follow base product
  access. Orders, customers, markets, discounts, forms and support reads
  require their corresponding permissions. Support replies require both
  support permissions. Other employee operations are denied.
- Online calls share installation quotas. Webhooks, app metafields and
  wakeup registration require offline authority. MCP requires an owner key
  or a separate [MCP OAuth grant](admin-mcp.md#oauth-for-mcp).
  Online support actions record the actual member and can take over or
  release a conversation.
- Revoke a single online grant with `token` and `client_id` at
  `POST /api/oauth/revoke`. The installation and its background work remain
  active. Rotating the offline credential leaves existing online grants valid.

Malformed exchanges return 400 `invalid_request`. Invalid credentials,
expired assertions and replay return 400 `invalid_grant`. Start a new launch
if the successful exchange response is lost. Honor 429 `Retry-After` and
fail closed on service errors. OAuth limits apply. Responses use `no-store`.

## Deployment

Replicas share the persistent store database, Admin origin and sealing keyring.
Signing keys are derived separately for each shop and issuer. Publish the
previous verification key through rotation until outstanding ID tokens have
expired on every replica. Keep clocks synchronized. Missing key material
disables signing. The database retains the online token digest, assertion ID,
login and installation references, revisions and expiry. Expired records are
pruned in bounded batches during exchange. Session deletion cascades to grants.
No process affinity or extra app login service is required.
