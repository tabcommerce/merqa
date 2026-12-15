# Merchant account email

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

The platform uses Resend for its own account emails, never Woo customer data. Configure `RESEND_API_KEY` and `RESEND_FROM` together. Every account email carries a 6-digit code typed on the page that asked for it; there are no account links.

With account email configured, only accounts with a verified email have sessions:

- `POST /api/v1/account/sign-up` creates the account and answers `202` with `verification_required: true`, no cookie, and emails a code. A delivery failure is logged and recoverable by resending.
- `POST /api/v1/account/sign-in` with the right password for an unverified account (including accounts created before codes) answers `202` the same way and emails a new code. A wrong password sends nothing.
- `POST /api/v1/account/verify-email {email, code}` verifies the email and starts a session (`200`, cookie).
- `ResolveSession` ignores sessions of unverified users, so sessions issued before verification was required stop working until the user signs in with a code.
- `POST /api/v1/account/verification {email}` sends another sign-up code. It answers the same for unknown, verified and throttled addresses and failed deliveries.
- `POST /api/v1/account/recover {email}` sends a reset code with the same indistinguishable answer. For both, the code is issued in the request (database only) and emailed in the background, so the answer does not wait on Resend for a real account. `POST /api/v1/account/reset-password {email, code, password}` (10–128 characters, checked before the code is consumed) checks the code first, computes the Argon2id hash only once it is right (outside any transaction), then in one transaction sets the hash, verifies the email, clears sign-in lockout, deletes every session and code of the user, and starts a new session.

Codes:

- 6 random digits, stored only as SHA-256 of user, purpose and code (`account_codes`, one per user and purpose; a new code replaces the previous one). They expire after 10 minutes and are single-use. A user-row lock serializes issuance, attempts, reset and sign-in; concurrent use has one winner. Unknown emails get the same `400 account_code_invalid` as wrong codes.
- Wrong codes share one failure budget per account and purpose: five wrong entries within 24 hours, counted across reissued codes (the `account_codes` row keeps `attempts` and the window start in `created_at`; a new code does not reset them). Once it is spent even the right code fails and no new code is issued until the window passes; a correct code resets it.
- Issuance is limited per account and purpose to one per minute and five per day in PostgreSQL (`account_mail_limits`); past that the answer stays the same and nothing is stored or sent. The anonymous endpoints (sign-up and the four above) share a per-peer limit of 20 requests per 10 minutes in each API process.
- Responses are private/no-store. Resend requests carry a unique idempotency key, have a bounded timeout, disallow redirects and never log email contents, codes or provider bodies.

Open registration (the cloud edition) always requires a verified email: without working account email, sign-up and an unverified account's sign-in answer `503 account_email_unavailable` and create no session, and unverified sessions never resolve. Self-hosted installs (setup-token registration) without account email sign the owner in at once, unverified sessions work and recovery answers `503 account_email_unavailable`.

Sign-in:

- Argon2id runs outside any transaction or row lock, under a process-wide limit of concurrent hashes.
- Limited per client address (30 attempts per 10 minutes, behind trusted proxies only the forwarded address counts) and per email whether or not it exists (10 per 10 minutes), in each API process: `429 sign_in_throttled`.
- Five consecutive wrong passwords are free; each further one makes the account wait 30 seconds, doubling up to 15 minutes, and attempts while it waits do not count. A success or a password reset starts over. A waiting account answers `401 invalid_credentials` exactly like an unknown email or a wrong password, after the same Argon2id work, even for the right password.
- An account Merqa Host created has no password until its owner sets one with a reset code ([host-sso.md](host-sso.md) "Provisioning"). Until then every password answers `401 invalid_credentials` after the same Argon2id work, and failures count toward the wait above like any other.
- Sign-up still answers `409 email_taken` for a registered email: answering alike would need an "account exists" email the purposes above do not have. The per-peer limit bounds probing.

## Hosted mail and signup budgets

The platform reserves one unit per recipient before each provider attempt, including retries and operator test mail. PostgreSQL sets the UTC day for both API and Jobs. Set the same limits on all replicas. Defaults are 15 signup and unverified-account code recipients per day (`PLATFORM_MAIL_SIGNUP_DAILY`) and 85 verified-account, billing and operations recipients per day (`PLATFORM_MAIL_RESERVED_DAILY`). Zero closes that share. An ambiguous delivery keeps its reservation. A signup that cannot reserve answers `503 account_email_unavailable` and creates no account or session. Recovery and verification retain their uniform public response. A blocked resend keeps the current code valid and requires a fresh request after capacity returns.

Backlog digests also spend from a fixed six-recipient UTC-day sublimit of reserved. Both reservations commit together per provider attempt, including retries. At the default limit, 79 reserved units remain available to other purposes even when backlog uses its entire allowance.

After proof verification and the local mail limiter, open sign-up admits five requests per client address per UTC hour and twenty per UTC day across replicas (`SIGNUP_ADDRESS_HOURLY`, `SIGNUP_ADDRESS_DAILY`). IPv6 addresses share a /64 key. Every request reaching shared admission counts, including invalid input and duplicate emails. Exhaustion returns 429 with Retry-After in seconds. Each window resets independently. Each minute Jobs prunes up to 5,000 mail/address windows from earlier UTC days and separately up to 5,000 proof records past their signed expiry. Unverified registrations become eligible for pruning after seven days. Existing store owners, team members and historical users referenced by team invitations or application installations retain their accounts. Self-hosted setup uses its own configured mail and installation token.

## Admin implementation guide for hosted registration

When GET /api/v1/instance reports `registration: open`, use the shared signUp() flow for both the registration page and the team invitation page (ee/team/Join.tsx). Validate the form locally, then POST /api/v1/account/sign-up/challenge with no body. A 200 response contains `{"data":{"token":"…","bits":16,"expires_at":1796335320}}`. The expiry is an absolute Unix timestamp in **seconds**, 120 seconds from issue. Both requests use the Admin API origin. Setup-token registration skips this step.

Use the same solver as the storefront worker in `packages/web/storefront-challenge/src/worker.js`. In a Web Worker, try unsigned 32-bit decimal counters starting at zero. Hash the UTF-8 bytes of the opaque token, a literal colon, and the decimal counter with SHA-256. The first `bits` most significant digest bits must be zero. Reserve five seconds for submission. If solving runs into this margin, automatically request a fresh challenge and restart. Stop work on cancellation or navigation.

POST /api/v1/account/sign-up with the existing JSON form and header `X-Merqa-PoW-Proof: <token>:<decimal counter>`. Fetch a fresh challenge for every submission. A successful hosted signup returns 202 and the existing verification-required account response. Proof consumption precedes address limits, body validation, account creation and mail reservation. For 403 `signup_proof_invalid` (malformed, expired, wrong solution or already used), acquire a fresh challenge and retry once. For 403 `signup_proof_required`, show the server's refresh-page instruction. On challenge issuance 429, wait for Retry-After before requesting another challenge. Surface other errors, including 409 email_taken, 422 and 503, without automatically resubmitting. Responses use the usual error.code and error.message envelope.

Challenge issuance uses its own bounded per-process source window (20 requests per ten minutes, at most 4,096 source keys) and the existing trusted-proxy address resolver. After that window, each API process admits 40 challenges per second across all sources. Source and process limits return the same 429 code with Retry-After of 600 or 1 second respectively. It performs no database write. Set `SIGNUP_PROOF_BITS` consistently on API replicas (12–24, default 16). Every replica uses the same API sealing key and a signup-specific HMAC label. Proofs carry no email address. Software predating proof support may show the server's refresh instruction only under “Details for support”.
