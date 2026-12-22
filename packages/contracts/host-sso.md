# Merqa Host sign-in

How a merchant goes from the Merqa Host console straight into their store's Admin without signing in again. The control plane is not in this repository; this is the engine's half and the wire format both halves share.

A self-hosted store has none of this: with no control plane key in its database, the route below answers `404`.

## Trust

- The engine never calls the control plane. It only checks what a browser brings against a public key.
- The control plane makes one Ed25519 key pair per store. It keeps the private key; the store gets the public key through `merqa-server store init --host-sso-public-key` ("Provisioning" below).
- The key lives in the store database (`host_sso_keys`, at most one row). Only `store init`, which connects as the database owner, writes it: the serving process's database role can read the key and cannot change it.
- The key belongs to the deployment, not to the store's data. A store export leaves it out, so a store restored anywhere trusts no control plane until one gives it a key again.
- The instance must also name its Admin origin (`ADMIN_ORIGIN`). Without it no ticket's audience can be checked and the route answers `404`.

## The ticket

Two segments joined by a dot, at most 2048 bytes:

```
<payload>.<signature>
```

- `payload`: base64url without padding of the claims as UTF-8 JSON.
- `signature`: base64url without padding of the 64-byte Ed25519 signature over the ASCII bytes of the `payload` segment exactly as sent.

There is no header segment and no algorithm field: the only algorithm is Ed25519.

| Claim | Value |
|---|---|
| `v` | The number `1` |
| `iss` | `"merqa-host"` |
| `aud` | The store's Admin origin, exactly as the instance's `ADMIN_ORIGIN` in the form `scheme://host[:port]`: lower case, no path, no trailing slash |
| `sub` | The merchant's email, lower case, or the reserved support subject below |
| `store_id` | The store's UUID (`MERQA_STORE_ID`) |
| `iat` | Issue time, integer Unix seconds |
| `exp` | `iat + 60` |
| `jti` | 128 random bits, as 22 to 64 characters of `A-Z a-z 0-9 _ -` (base64url or hex) |

Claims the engine does not know are ignored.

## Merchant-approved support

Host signs a support ticket only for an active merchant grant and stops issuing tickets on revocation. In addition to the checks below it requires all four claims together, `role: "support"`, `sub: "support@merqa.invalid"`, `scope: "view" | "edit"` and `act` (nonblank staff display name). Other roles and partial grants are refused. The reserved subject never enters the merchant lookup or provisioning path.

Support uses the same cookie attributes and sign-out endpoint. Only a token hash lives in the store process, with a fixed one-hour deadline. Restart, sign-out or removal/replacement of the trusted key ends access. No user, membership or ordinary session is created. `GET /api/v1/account` returns the display name, reserved address, nil UUID and a support-only `support_scope`. The console keeps the name and End session action visible.

Only explicitly listed Admin methods and route templates are available. The [reviewed matrix](../../services/api/internal/bootstrap/testdata/support-routes.txt) classifies every Admin operation. View includes order, customer, catalog, content, reporting, shipping, tax, market and settings reads, installed app summaries, provider state, the public theme catalog and its covers, and ephemeral theme preview. Support cannot install catalog releases. Edit also permits catalog and inventory changes, content, menus, files, discounts, market and translation work, shipping options, taxes, JSON theme settings/templates and private order notes and tags. Support can only create editor previews. These expire within 30 minutes and no later than the session deadline. Overlay edits require the same grant that created the preview and cannot extend it. Dynamic parameters and mixed-purpose bodies have additional checks. Whole-list replacements check removed IDs under the write lock. Support can remove at most one market, catalog, tax rate or visual theme document in a request. Neither scope grants staff, credentials, data exports, money movement, outbound mail, domain changes, launch or publication. Activity omits raw changes and errors for support, installed apps omit installer and launch links, payment accounts expose provider state without account identifiers and manual methods show only enablement. All support changes identify the staff member in the store activity log. Product changes and their attribution commit together.

## Delivery

"Open Admin" in the console asks the control plane, which checks that the signed-in merchant owns the store and that the store can be entered, signs a ticket and answers a page that posts it at once:

```
POST <Admin origin>/auth/host
Content-Type: application/x-www-form-urlencoded

token=<ticket>
```

The ticket travels in the form body only. A ticket in the address is ignored: it would reach access logs and `Referer`.

## What the engine checks

`POST /auth/host` is handled on the [canonical shop host](admin-host.md). Additional storefront domains do not expose this route. The checks run in this order.

1. No `ADMIN_ORIGIN`: `404`, without a database query.
2. More than 20 requests from one client address in 10 minutes, per process (behind trusted proxies the forwarded address counts): refused, before the database is asked anything.
3. No key in the database: `404`.
4. The signature verifies with the store's key. A ticket that does not verify is refused and writes nothing to the database, only a line in the process log.
5. `v` is 1, `iss` is `merqa-host`, `aud` equals the Admin origin, `store_id` is this store, `jti` and `sub` have their forms, `exp` is after `iat` by at most 60 seconds, `iat` is at most 30 seconds ahead of the store's clock and `exp` at most 30 seconds behind it.
6. The ticket's `jti` has not been presented before. It is recorded (`host_sso_tickets`) in the same transaction that starts the session, so of several requests presenting one ticket at the same moment exactly one gets a session. A ticket that passes step 5 is spent whether or not it names an account that may enter.
7. For merchant tickets, `sub` is the email of an account that may enter: the store's active owner, or, while the store has no owner yet, an existing account with that address ("Provisioning"). A suspended owner, a team member who is not the owner and an unknown address are refused. Where sessions count only for verified addresses ([account-recovery.md](account-recovery.md)), an unverified account is refused.

A spent `jti` is kept until 30 seconds after the ticket's `exp`; Jobs' data retention run (`data_retention`, every six hours) deletes older ones. No task exists for this table alone.

## Answers

| Result | Answer |
|---|---|
| Entered | `303` to `/admin`, with the session cookie |
| Refused, for any reason in steps 2 and 4 to 7, or the request is not a form or carries no ticket | `303` to `/admin/sign-in?host=failed`, no cookie |
| Not configured (steps 1 and 3) | `404` |

- Every refusal is the same response. The sign-in page shows one notice that tells the merchant to open the Admin from Merqa Host again or sign in there; it does not say why.
- The merchant session is an ordinary one: the same `sessions` row, lifetime, cookie name and attributes as a password sign-in ([admin-host.md](admin-host.md) "Admin cookies"), ended by the same sign-out.
- Responses carry `Cache-Control: no-store` and `Referrer-Policy: no-referrer`.
- The route reads no cookie and is the one Admin write a browser may make from another site: the signed, single-use ticket is the credential. Every other cross-origin write stays `403 cross_origin_request`.

## Audit

Every ticket the control plane signed leaves an audit event `account.host_sign_in` (resource `host_ticket`, id the ticket's `jti`): `succeeded` with the account or support name, or `failed` with the reason (expired, another audience, already used, unknown account…) and no account. The reason is for the owner's activity log; the browser never sees it. The event does not store the email address.

Requests that carry no validly signed ticket can come from anyone, so they write no row: the reason goes to the process log.

## Provisioning

Both settings are flags of the idempotent `merqa-server store init` ([onboarding.md](onboarding.md) "Native setup command and wizard API"), alone or with the other settings. Their names in the command's JSON line are `owner_email` and `host_sso_public_key`.

| Flag | Effect |
|---|---|
| `--host-sso-public-key <key>` | Stores the control plane's public key: the 32 raw bytes in base64, standard or URL alphabet, padding optional. The same key again is `unchanged`; another key replaces it. An empty value removes the key and turns Host sign-in off |
| `--owner-email <email>` | Creates the merchant's account if no account has that address: no password, the address marked verified (the control plane verified it). An existing account is left as it is (`unchanged`): no second account, and its password is not touched |

- A value that is not a 32-byte key or not an email address exits `2` and changes nothing, the other settings of the same invocation included.
- If the store already has an owner with a different address, `--owner-email` exits `2`. Changing the merchant's email in the console and transferring a store are not part of this contract.
- The new account has not claimed the store. Claiming also installs the store's first theme, which needs the running server, so it stays where it was: the account's first visit to the Admin opens the setup wizard, whose first step claims the store ([onboarding.md](onboarding.md)). Until then the account is the only one on the instance and registration is closed.
- An account without a password cannot sign in with one: every password answers `401 invalid_credentials`, as for an unknown address. The merchant sets a password through "Forgot your password?" where account email is configured ([account-recovery.md](account-recovery.md)); account email has codes, not links.
- A restore needs an empty database ([merchant-admin.md](merchant-admin.md)), so the control plane runs these flags after `store restore`, not before. The restored owner account is then `unchanged`.

## Threats considered

| Threat | Answer |
|---|---|
| A ticket leaks (log, history, shoulder) | It is never in a URL, lives 60 seconds and works once |
| A ticket for one store is replayed at another | `aud` and `store_id` name one store, and each store has its own key |
| The same ticket is posted twice at the same moment | The `jti` insert is in the session's transaction; one request wins |
| Someone posts forged tickets to fill the audit log or the database | An unsigned ticket writes nothing; requests are limited per address before any query |
| A compromised serving process replaces the trusted key | Its database role has no write on `host_sso_keys` |
| The response tells an attacker which check failed | One answer for every refusal; reasons only in the audit and process logs |
| Sign-in is forced on someone else's browser with the attacker's ticket | Possible only for a merchant who owns this store, into that store; the same exposure as any sign-in link, and the Admin acts on nothing from the address |
| A store leaves Merqa Host and still trusts it | The key is not exported; `--host-sso-public-key ""` removes it in place |
| The control plane's clock drifts | 30 seconds of allowance each way; tickets are judged by the store's clock |

## Verification

| Rule | Test |
|---|---|
| A ticket gives the session a password sign-in gives; expired, other audience, other store, wrong key, replayed, unknown account, suspended owner are refused; signed refusals are audited and unsigned ones write nothing | `services/api/internal/modules/accounts` `TestHostTicketStartsAnOrdinarySession`, `TestHostTicketRefusals`, `TestHostTicketWorksOnce`, `TestSuspendedOwnerAndUnverifiedAccountDoNotEnterFromHost` |
| Concurrent replay enters once | `TestConcurrentReplayOfAHostTicketEntersOnce` |
| Without a key or an Admin origin the feature is off | `TestHostSignInIsOffWithoutAKeyOrAnOrigin`, `services/api/internal/bootstrap` `TestHostSignInDoesNotExistWithoutAKey` |
| The same cookie as a password sign-in; one answer for every refusal; only the form's ticket counts; the cross-site exemption is this route's alone; the limit per address | `services/api/internal/bootstrap` `TestHostSignInGivesTheSessionAPasswordSignInGives`, `TestHostSignInRefusalsAllLookAlike`, `TestHostSignInIsLimitedPerClientAddress` |
| Provisioning is idempotent and refuses a second owner | `accounts` `TestProvisionHostIsIdempotent`, `services/api/internal/modules/stores/initcmd` `TestStoreInitProvisionsHostSignIn` |
| An account without a password matches none and gets one through recovery | `accounts` `TestHostAccountHasNoPassword` |
| The serving role reads the key and cannot write it; Jobs deletes spent ids | `services/api/internal/persistence/postgres` `TestAPIRoleRunsEveryQueryAndNothingElse`, `services/jobs/internal/modules/dataretention` `TestRetentionDropsSpentHostTicketIDs` |
| The canonical shop routes `/auth/host` to the API | `services/server/internal/bootstrap` `TestCanonicalShopRoutes` |
