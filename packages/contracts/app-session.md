# External app login

An installed app can declare a protocol 1 [Admin entry](app-extensions.md#admin-entry).
Only the current store owner may launch it. An app login identifies that owner
for an interactive session. It grants no additional API scopes. Scheduled work
continues to use the app's independent OAuth grant.

## Launch

Send an authenticated Admin request to
`POST /api/v1/external-apps/{id}/launch` with the
observed `expected_revision` and a fresh `nonce` in the JSON body. The nonce
is 32 random bytes encoded as unpadded base64url. The installation UUID goes
only in the path. The response's `data` contains `url`, `protocol`, `issuer`,
`client_id`, `store_id`, `installation_id`, `nonce`, `ticket` and `expires_at`.
A ticket is valid for at most 60 seconds. A new launch issues a new ticket.

Use the approved URL without appending credentials. A future Admin client must
verify the exact origin, sending window, protocol and challenge before passing
the ticket to the embedded app. Never put credentials in URLs, persistent browser
storage, analytics or logs. An app without an approved cross-origin entry cannot
launch this way. Refresh the installation after a conflict and start a new
handshake. Keep external links separate from login.

| Launch response | Meaning |
| --- | --- |
| 401 or 403 | A live owner login is required |
| 404 | No matching active installation or login |
| 409 | The installation changed or has no approved cross-origin entry |
| 422 | Invalid revision, installation UUID or challenge |
| 429 | The process has reached its login capacity |
| 503 | The service could not check the login |

## Server exchange and validation

The issuer advertises the endpoint in `merqa.app_session` in its OAuth
discovery document. The app server uses the trusted shop issuer from
installation and sends
`POST /api/oauth/app-session` with `Authorization: Bearer <current app access token>`.
Send exactly four fields in an `application/x-www-form-urlencoded` body.
Query parameters and repeated fields are rejected. Cookies provide no authority.

| Field | Value |
| --- | --- |
| `action` | `exchange` to consume a ticket once or `introspect` to validate a session |
| `credential` | Launch ticket for exchange or session token for introspection |
| `client_id` | Exact approved OAuth client ID |
| `nonce` | Original launch challenge |

Both actions return JSON containing `issuer`, `client_id`, `store_id`,
`installation_id`, `user_id`, `role` (`owner`), `nonce` and `expires_at`.
Exchange also returns a private `session_token`. Check the identifiers and
challenge against the expected shop and launch. Keep the token on the app
server. Validate it before each member action, including each private read.
A session expires within five minutes and introspection does not renew it.
There is no requirement for a third-party cookie.

Each call checks the original Admin session and active owner membership,
current installation, credential family and current access token. Refreshing
access within the same family requires using the new access token. Logout,
membership changes, uninstall, scope revisions and credential revocation
invalidate access. Tickets and sessions share an in-process cache of up to 1,024 entries.
For deployments with multiple web replicas, route a shop's Admin launch and
server-to-server calls to the same process. Browser cookie affinity alone
cannot do this. A different replica or a restarted process will reject the
credential and require a fresh launch.

Malformed requests return HTTP 400 `invalid_request`. A rejected credential,
expired session or replay returns HTTP 400 `invalid_grant`. Request a new launch
after losing a successful exchange response. Respect HTTP 429 `Retry-After`
and fail closed on service errors. The session endpoint shares the OAuth
budget of 30 requests per source and 120 per shop per minute. Credential
responses are never cacheable.
