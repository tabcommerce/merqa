# Configuration

Applies to: Self-hosted

## Native server

The [installer](install.md) keeps the store identity, keys and database access in `/opt/merqa/settings.json`. Keep this file readable only by root. Back it up securely off the server together with the matching database and assets. Never paste it into a bug report or regenerate it for an existing database.

The service runs as `merqa`. Assets live in `/var/lib/merqa`. The managed PostgreSQL cluster lives in `/var/lib/merqa-postgres`. If you supplied an external database, back it up separately. Use `sudo merqa status` to check readiness and `sudo merqa logs` to diagnose startup errors. See [Troubleshooting](troubleshooting.md) before changing any settings.

For the local trial, use `./merqa` in the trial directory. The trial leaves the directory off.

## App and theme directory

The official URL is `https://host.merqa.app/directory/v1/catalog.json`. When enabled, the server contacts it on demand for app browsing, consent, installed app pages and theme discovery. A successful result lasts up to one hour. A failed request is cached for five minutes. A valid list can contain zero apps. An unavailable list cannot establish a verification badge. Neither case prevents installation by address in **Settings > Apps**. Review the exact publisher address, requested access and extension source before consenting.

On a native server with the directory command, choose one of the following, then run `sudo systemctl restart merqa` and check `sudo merqa status`. The command saves settings without restarting a stopped store. Do not edit the generated `runtime.env`.

- `sudo merqa directory official` selects the official source.
- `sudo merqa directory https://catalog.example.org/catalog.json` selects another signed source.
- `sudo merqa directory official --themes off` keeps app discovery only. Use `--themes on` to enable themes again. Omitting the flag preserves your theme preference.
- `sudo merqa directory off` disables both catalogs.

In Compose, set `MERQA_APP_DIRECTORY_URL` in `.env` and recreate the service as described below. Leave it empty to disable both catalogs. Use `THEME_CATALOG_ENABLED=false` to disable only themes. Changing the URL never replaces the [built-in verification keys](build-from-source.md) or clears the highest accepted sequence. A different source with an older sequence will be rejected. Switching off discovery leaves installed apps and local themes in place.

If discovery fails, check public DNS, outbound HTTPS on port 443, the URL, signing keys, server clock, expiry and publication sequence. For direct installation, the shop and app must each reach the other over public HTTPS. Check the shop's canonical origin and `/.well-known/oauth-authorization-server` from the app network. Fix private or reserved DNS answers before retrying. For example, to install Merqa Support, paste `https://inbox.merqa.app/client.json`. After restoring or moving a store, verify authorization, staff login, the customer access setting and the embed on the published theme separately. Reconnecting an app does not reopen a revoked visitor link.

## Docker Compose

Your store's settings live in `.env` in the installation directory ([Install](install.md#first-start-and-setup)). Docker Compose reads it, and `compose.yaml` passes the settings to the store and to PostgreSQL. Lines are `NAME=value`; `#` starts a comment.

After changing `.env`, apply it with `docker compose up -d --wait merqa`. The store refuses to start when a setting is missing or malformed, and its log (`docker compose logs merqa`) names the setting.

## Generated for you

The installer writes these once. Keep them unchanged for the life of the store: they belong together with its database and its backups. Keep a copy of `.env` off the server ([Backup and restore](backup-and-restore.md#what-to-back-up)).

| Variable | What it is |
|---|---|
| `MERQA_STORE_ID` | Your store's permanent ID. The store refuses to start on a database that holds another store. |
| `DB_OWNER_PASSWORD` | Password of PostgreSQL's `postgres` login. Migrations and store commands use it. |
| `RUNTIME_PASSWORD` | Password of `mq_runtime`, the restricted login the running store uses. |
| `PAYMENT_PASSWORD` | Password of `mq_payments`, the restricted login only the payment process uses. |
| `ADMIN_SETUP_TOKEN` | Presented by the first account, your owner account. After that, sign-up is closed whatever the value. |
| `SEALING_KEY` | Encrypts the secrets kept in the database (email provider keys, webhook secrets, your own media bucket's keys) and signs store exports. |
| `STOREFRONT_SEALING_PUBLIC_KEY` | The public half of `SEALING_KEY`. |
| `PAYMENTS_SEALING_KEY` | Encrypts payment provider credentials. Only the payment process receives it. |
| `KEY_DERIVATION_ROOT` | The root the store derives its other internal keys from. |
| `ADMIN_PAYMENTS_SIGNING_SEED`, `PAYMENTS_ADMIN_VERIFY_KEY` | Sign and verify the Admin's requests to the payment process, such as refunds. |
| `JOBS_PAYMENTS_SIGNING_SEED`, `PAYMENTS_JOBS_VERIFY_KEY` | Sign renewal requests in Jobs and verify them in Payments. Use a separate key pair for the [replenishment sandbox](../../packages/contracts/replenishment.md). |
| `STOREFRONT_PAYMENTS_SIGNING_SEED`, `PAYMENTS_STOREFRONT_VERIFY_KEY` | Sign and verify checkout's requests to the payment process. |
| `CUSTOMER_CODE_MAIL_KEY` | Signs the customer sign-in codes the storefront hands to the Admin for delivery. |

The database passwords are set in PostgreSQL when its container starts for the first time. Changing them in `.env` later does not change them in the database, and the store can then no longer log in.

## Network settings

| Variable | What it is |
|---|---|
| `SHOP_HOST` | Your storefront's domain: `shop.example.com`. It becomes the store's primary domain on install. |
| `ADMIN_ORIGIN` | Canonical shop origin, for example `https://shop.example.com`. Open the console at `/admin`. |
| `COMPOSE_FILE` | The installer picks the overlays for Caddy or your proxy. Add your own file here ([Extra settings](#extra-settings)). |
| `SHOP_PORT` | Optional, default `8080`: the loopback port your proxy forwards the storefront and Admin to. |
| `MERQA_IMAGE` | Optional, default `merqa:local`: the image the store runs. Set it to an exact tag or digest when you [upgrade](upgrade.md). |
| `COMPOSE_PROJECT_NAME` | Optional: Docker Compose's name for this installation. Set it if you run more than one installation on the same server. |

Compose sets `MERQA_STOREFRONT_HOSTS`, `STOREFRONT_ORIGIN` and `ASSETS_BASE_URL` from the shop configuration.

## Extra settings

`compose.yaml` passes only the settings above to the store. To set anything else, put it in a Compose file of your own next to it, for example `local.yaml`:

```yaml
services:
  merqa:
    environment:
      RESEND_API_KEY: ${RESEND_API_KEY:?}
      RESEND_FROM: ${RESEND_FROM:?}
      LOG_LEVEL: debug
```

Add the values to `.env` and the file to `COMPOSE_FILE` in `.env`:

```ini
COMPOSE_FILE=compose.yaml:local.yaml
```

With one domain only, keep `port.yaml` in the list: `COMPOSE_FILE=compose.yaml:port.yaml:local.yaml`. Then run `docker compose up -d --wait merqa`. Keep `local.yaml` with your backups of `.env`.

The settings you can add this way:

| Variable | Default | What it is |
|---|---|---|
| `RESEND_API_KEY`, `RESEND_FROM` | empty | Account emails of the Admin ([Email](#email)). |
| `MERQA_APP_DIRECTORY_URL` | empty | Public HTTPS location of the signed app and theme directory. Leave empty to disable both catalogs. Browsing requires signing public keys built into the store. Installing apps by address works independently. |
| `THEME_CATALOG_ENABLED` | `true` | With a directory URL, stores can add Maison and other official themes using the default PostgreSQL storage. No private bucket or storage migration is needed. Set to `false` to disable the theme directory and official updates. Base is built in. |
| `THEME_DEVELOPMENT_ENABLED` | `true` | Import themes as ZIP, edit theme code and use the theme CLI. Set to `false` to switch these off. |
| `MERQA_UGC_HOST`, `REVIEW_R2_*` | empty | Review photos and videos ([Review photos and videos](#review-photos-and-videos)). |
| `MERQA_ADMIN_TLS_CERT_FILE`, `MERQA_ADMIN_TLS_KEY_FILE` | empty | A certificate and key: the listener that serves the Admin then speaks HTTPS itself. Needed for the WooCommerce-compatible API ([Connect an ERP](../guides/connect-an-erp.md#before-you-start)). Set both or neither. Mount both read-only in `local.yaml`. The process runs as UID/GID 10001. Give the private key owner 10001 and mode 0400 (or group 10001 and mode 0440). The certificate must be readable and its parent directories traversable by this user. |
| `MERQA_LEASE_DIR` | `/var/lib/merqa/run` in the image | A directory on a local disk of the server, kept across container restarts, where the running store holds a lock file. A store restarted after being killed uses it to confirm that the old process has exited, and then starts serving at once instead of waiting up to two minutes ([First start](install.md#first-start-and-setup)). Leave it on the `assets` volume. On a network file system the store ignores it and waits. |
| `TRUSTED_PROXIES` | loopback | Addresses or CIDRs of your reverse proxies, as the store sees them. Rate limits read the visitor's address from their forwarded header. |
| `CLIENT_IP_HEADER` | `X-Forwarded-For` for the Admin; empty for the storefront | The header carrying the visitor's address. Set it only if nothing but your proxy can reach the store's port: otherwise visitors could claim any address. |
| `SSL_CERT_FILE`, `SSL_CERT_DIR` | empty | Root certificates for the store's outgoing HTTPS calls, the payment process included. For a private CA, mount its PEM file read-only in `local.yaml`, readable by UID 10001, and set `SSL_CERT_FILE` to that path inside the container. The image's public roots in `/etc/ssl/certs` stay trusted. `SSL_CERT_DIR` replaces that directory (several separated by `:`), so set it only to a complete set of roots. |
| `DRAIN_WAIT` | `2s` | How long the store keeps answering after it is asked to stop before it stops accepting requests. |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `METRICS_ADDR` | disabled | Optional [runtime metrics](../../packages/contracts/engine-metrics.md). Use `127.0.0.1:9091` locally, a private IP and port, the Docker container's own hostname and port, or `fly-local-6pn:9091` on Fly. The engine resolves a name once at startup and binds the first IP only if every result is loopback, RFC 1918 or IPv6 ULA. Failed or empty lookups and wildcard addresses prevent startup. Set `MERQA_HOST_EDGE_TOKEN` to a strong per-store secret and send it as a Bearer token. Never publish this port. |
| `AUTO_MIGRATE` | `false` | `true` reapplies the payment login's grants every time the store starts. It never runs `migrate up`: you migrate during an [upgrade](upgrade.md), after your backup. |

The proxy must pass the `Host` header through unchanged. `X-Forwarded-Host` is ignored.

## More than one domain

The storefront can answer on more host names than `SHOP_HOST`, for example `www.example.com` beside `shop.example.com`. One of them is the primary domain: shoppers who open any other one are redirected to it, and the links in your emails, product feeds and sitemap use it. `SHOP_HOST` is the primary domain until you choose another.

1. Point the new name at the server and let your reverse proxy terminate HTTPS for it and forward it like `SHOP_HOST`.
2. Allow the name. In `local.yaml` (above), list every storefront name, `SHOP_HOST` first:

   ```yaml
   services:
     merqa:
       environment:
         MERQA_STOREFRONT_HOSTS: shop.example.com,www.example.com
   ```

   Then run `docker compose up -d --wait merqa`.
3. Tell the store about it:

   ```sh
   docker compose run --rm --entrypoint sh maintenance -ec 'exec merqa-server store domain add www.example.com'
   ```

To make it the primary domain, open **Settings › Domains** in the Admin and choose **Set as primary** on its row, or run `merqa-server store domain set-primary www.example.com` the same way. `store domain reset-primary` goes back to `SHOP_HOST`, `store domain list` shows what the store has, and `store domain remove <name>` forgets a name. The primary domain cannot be removed: make another one primary first. These commands work while the store is running and need no restart.

## Email

Order and customer emails use the provider you set in the Admin: Settings › Notifications › Email provider. Nothing here is needed for them.

Account emails of the Admin itself (password reset, sign-in codes) need a [Resend](https://resend.com) key, added as an [extra setting](#extra-settings):

| Variable | What it is |
|---|---|
| `RESEND_API_KEY` | A Resend API key (`re_…`). |
| `RESEND_FROM` | The sender address, on a domain verified at Resend: `Shop <no-reply@shop.example.com>`. |

Set both or neither: with only one, the store does not start. Without them the Admin sends no account emails, and new accounts sign in with their password alone.

## Media

By default, uploaded images and files are kept in the `assets` volume and served by the store itself.

To keep them in your own S3-compatible bucket (Amazon S3, Cloudflare R2, Backblaze B2, MinIO and others), open Settings › Media › Use own bucket in the Admin. Merqa tests the bucket before saving: a private test file must not be readable anonymously and a public one must load from the public URL you give. It then copies existing media to the bucket and switches over only when every file is copied and checked. The bucket's keys are encrypted with `SEALING_KEY`.

### Review photos and videos

Shoppers' review attachments are private until approved and are served from a host of their own, outside your storefront and Admin domains. Without these settings, reviews show their text and rating and no attachments.

| Variable | What it is |
|---|---|
| `MERQA_UGC_HOST` | A dedicated host name for review media, for example `ugc.shop.example.com`, forwarded to the store like the others. |
| `REVIEW_R2_ENDPOINT`, `REVIEW_R2_BUCKET`, `REVIEW_R2_ACCESS_KEY_ID`, `REVIEW_R2_SECRET_ACCESS_KEY` | A private S3-compatible bucket for review uploads. |

### Product feeds

Product feed links use your storefront HTTPS origin (`SHOP_HOST` in Compose). To use a dedicated HTTPS host, set `FEEDS_PUBLIC_ORIGIN` to its origin and forward its `/f/` requests to Merqa. With local storage, feed files live in a private directory beside `ASSETS_DIR` on the same volume.

## PostgreSQL

`compose.yaml` starts PostgreSQL with `jit=off`. A store's queries each run for a few milliseconds; with PostgreSQL's JIT compiler on, a query whose estimated cost is high is compiled first, which took most of a second on every product save. The store also turns JIT off for its own database sessions, so an installation that still runs an older `compose.yaml` is covered once the engine is upgraded.

If the store uses a PostgreSQL you run yourself or a managed one (the store's `POSTGRES_DSN` then points at it), set the same default there. Either line works, run as the database owner:

```sql
ALTER DATABASE merqa SET jit = off;      -- this database only
ALTER SYSTEM SET jit = off;              -- the whole server; then SELECT pg_reload_conf();
```

On a managed service, set `jit` to `off` in the instance's parameter group or configuration page. To leave JIT on for the store's sessions anyway, add `jit=on` to the query string of `POSTGRES_DSN`. The store needs session-mode connections: a transaction-mode pooler in front of PostgreSQL does not work.

## Merqa Host only

`MERQA_HOST_PURGE_URL` and `MERQA_HOST_EDGE_TOKEN` connect a store to Merqa CDN on Merqa Host. Leave them out when self-hosting: the store works without them ([CDN and caching](cdn-and-caching.md)).

### Sign-in from Merqa Host

On Merqa Host, **Open Admin** in your Merqa Host account takes you into your store's Admin without a second sign-in. Merqa Host turns this on for the stores it runs by giving each one a public key (`store init --host-sso-public-key`) and creating your owner account (`store init --owner-email`).

A self-hosted store has this turned off, and nothing you install turns it on: there is no setting for it in `.env`, the store holds no such key, and the address Merqa Host would use (`/auth/host` on the Admin's domain) answers "not found". You sign in with your email and password. A store you export from Merqa Host and restore on your own server does not carry the key either, so it stops accepting sign-ins from Merqa Host. If you ever need to remove the key from a running store yourself, run `store init --host-sso-public-key ""`.

## Theme previews

Theme previews use the shop origin. Forward all paths to the same upstream. Disable caching for preview requests and keep query strings and editor session paths out of proxy logs.
