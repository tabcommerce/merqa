# Running merqa-server

[cmd/merqa-server](cmd/merqa-server/) starts the store. [Bootstrap](internal/bootstrap/)
combines the API, storefront and workers and launches a payment subprocess with
a dedicated database role. See [installation](../../docs/self-hosting/install.md)
and [configuration](../../docs/self-hosting/configuration.md) for deployment.

## Commands

| Command | Purpose |
|---|---|
| `serve --role all` | Serve requests and run jobs. Use `web` or `worker` to split them. `MERQA_ROLE` also selects the role. |
| `healthcheck` | Check liveness. Add `--ready` to require HTTP 200 from `/readyz` or `--smoke` to check storefront isolation as well. |
| `migrate up` | Apply database migrations. |
| `store keys` | Generate secrets once for a new store. Save them privately. |
| `store init` | Initialize identity and settings after migration. Use a `POSTGRES_DSN` allowed to write the identity. Options include `--id`, `--name` and `--country`. |
| `store init --sample` | Seed a new store once. Use `--base` for the theme alone. |
| `store rekey --new-id UUID` | Change identity offline. |
| `store export --out archive.zip` | Write a [store migration bundle](../../docs/self-hosting/move-your-store.md). |
| `store restore --in archive.zip` | Restore into an empty target. |

Exit codes are 0 for success or orderly shutdown, 1 for runtime or configuration
errors, 2 for invalid arguments, 3 for missing or mismatched identity, 4 for a
nonempty restore target, 5 for invalid bundle data and 6 for a lost runtime lease.
Bundle validation identifies the member, row and violated rule without printing
the record. Exports validate the same rules before the archive leaves the store.

## Identity and failover

Set `MERQA_STORE_ID` to check the expected UUID on startup. A competing server
waits for the [runtime lease](../../packages/contracts/runtime-quiescence.md)
and returns 503 while waiting. With `MERQA_LEASE_DIR` set, the holder locks a
witness file inherited by the payment child. A successor on the same kernel can
take over early if the lock proves the previous processes have exited. Otherwise
it waits for expiry. Logs identify the slot and epoch.

Before rekeying, stop the server and choose an unused storage prefix. Keep the
original storage configuration. The command copies and verifies object sizes and
SHA-256 digests, or checks inode identity for local hard links. A transaction
switches identity, revokes payment bindings and external credentials, and disables
webhooks. Delivery history remains. Cleanup follows commit. Retry interrupted
work with the same arguments and storage. Without configured storage only the
database changes. Update `MERQA_STORE_ID` before restarting.

## Connection pools

Individual service defaults are `POSTGRES_MAX_CONNS` (API 5, Storefront 5, Jobs 4),
`POSTGRES_STATEMENT_TIMEOUT` (API `60s`, Storefront `15s`, Jobs `12m`),
`POSTGRES_LOCK_TIMEOUT` (`10s`) and `POSTGRES_IDLE_IN_TRANSACTION_TIMEOUT` (`60s`).
See the [combined budget](../../ARCHITECTURE.md#connection-budget) for role `all`.
A split worker with only Jobs grants needs `WOO_IMPORT_POSTGRES_DSN` for the
same database with API privileges. It releases the connection after each import page.

## Renewal signatures

New installations generate an independent Ed25519 pair for Stripe test
renewals. In split deployments, give only the worker
`JOBS_PAYMENTS_SIGNING_SEED` and only the web host that launches Payments
`PAYMENTS_JOBS_VERIFY_KEY`. Each value is the standard Base64 encoding of 32
bytes. Use separate environment files. Keep the payment DSN, payment sealing
key and Admin and Storefront signing seeds out of the worker environment.

In role `all`, Admin, Storefront and Jobs share a host process. The payment
child inherits the verification keys and its own database and provider
configuration. It rejects any signing seed. Upgrading an existing store can
leave the renewal pair unset until the sandbox is configured. Ordinary
checkout remains available.

## Origins

Preserve the original `Host` through the reverse proxy. The server ignores
`X-Forwarded-Host`. An unmatched host receives 421. Health endpoints ignore Host.
Outside development, supply both hostname lists without schemes, ports or paths.

```dotenv
MERQA_STOREFRONT_HOSTS=shop.example.com
MERQA_ADMIN_HOSTS=admin.example.com
ADMIN_ORIGIN=https://admin.example.com
```

The storefront list accepts one-level wildcards. The Admin list requires exact
names. For a single hostname set both lists to that name, set
`MERQA_ADMIN_LISTEN_ADDR=:8443` and include the port in `ADMIN_ORIGIN`. Cookies
cross ports. The server strips Admin cookies before dispatch to storefront and
checks the request origin for Admin sessions. Prefer separate subdomains.

Use a separate preview listener (`MERQA_PREVIEW_LISTEN_ADDR=:9443` with
`PREVIEW_ORIGIN=https://shop.example.com:9443`) or a dedicated preview host.
Only wildcard previews use both `PREVIEW_DOMAIN` and a `{token}` template.

For desktop theme previews, install Chromium or Chrome on the server. Jobs
looks for `chromium-headless-shell`, `chromium`, `chromium-browser` or
`google-chrome` on PATH. Set `THEME_SNAPSHOT_CHROME_PATH` to choose another
executable. Restart the server after installing or changing the browser.
The service user must be able to run the browser with its sandbox enabled
and reach the configured preview and theme asset origins. Without a private object backend,
API and Jobs must share the writable directory `<ASSETS_DIR>.private` beside
the public asset tree. Keep it out of web server mappings. Each capture uses a temporary
profile and only allows direct requests to the preview origin and the origin
of an absolute `ASSETS_BASE_URL`. Without a browser the
Admin can still show saved snapshots and sample covers.

For review attachments route a distinct HTTPS `MERQA_UGC_HOST` to the main listener.
Use the same private `REVIEW_R2_ENDPOINT`, `REVIEW_R2_BUCKET`,
`REVIEW_R2_ACCESS_KEY_ID` and `REVIEW_R2_SECRET_ACCESS_KEY` as the API and Jobs.
Without a media host the storefront shows text and ratings only.

The Woo v3 connector uses an HTTPS Admin origin. Configure `MERQA_ADMIN_TLS_CERT_FILE`
and `MERQA_ADMIN_TLS_KEY_FILE` together on the Admin listener. Preserve Host over
TLS and redact query credentials from access logs.

[Host SSO](../../packages/contracts/host-sso.md) uses `store init --host-sso-public-key`
and `--owner-email`. Only the database owner provisions the Ed25519 public key.
Without that key or `ADMIN_ORIGIN`, `POST /auth/host` returns 404.

## Development

Run `pnpm dev` from the repository root with `services/server/.env` configured.
`LISTEN_ADDR` defaults to the configured port or `:8080`. Development hosts include
`http://shop.localhost:8080` and `http://admin.localhost:8080`.
Point `MERQA_ARTIFACTS_DIR` at the pinned archives for offline use. Local builds
can supply `ADMIN_DIST_DIR` and `MERQA_RENDER_BIN`. The API and storefront share
a renderer pool sized by CPU and memory. Replace the complete distribution if
the renderer is missing or fails the protocol check.

### Sample storefront theme

For a new sample store, set `SAMPLE_THEME_ZIP` to a trusted local theme
archive matching the content in `SAMPLE_STORE_DIR`. Initialization validates
the archive before applying the sample content. An existing theme library
is preserved. Leave the variable unset to use Base.
