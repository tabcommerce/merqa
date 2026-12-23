# Troubleshooting

Applies to: Self-hosted

Free self-hosting comes without support for your server: Merqa does not answer questions about your machine, Docker, PostgreSQL, DNS or proxy. This page lists what you can check yourself. Problems in Merqa itself (a wrong total, a page that errors for every shopper) are bugs; report them with the store's log lines and the steps to reproduce, never with keys, passwords or customer data.

## Where to look

### Native server

Run `sudo merqa status`. A healthy store reports `ready` and its version. If it reports `stopped or unavailable`, run `sudo merqa logs` for the most recent 100 log entries. On the local trial, use `./merqa status` and `./merqa logs` in the trial directory.

- If you stopped the service, run `sudo merqa start` and check status again. After an abrupt shutdown the previous runtime lease can take up to two minutes to expire.
- For identity or key errors, check that the original root-only `/opt/merqa/settings.json` belongs to the database you restored. Keep the file private. Never generate new keys to resolve a mismatch.
- If the store is ready but unreachable, check DNS and inbound HTTPS. If you use a reverse proxy, preserve the Host header and forward every path, including `/admin`, to the loopback address printed by the installer.

### Docker Compose

Run the Compose commands below from the installation directory.

- **The log.** `docker compose logs merqa` shows one JSON line per event. When the store stops, its last line is `"msg":"runtime stopped"` with the reason in `"error"`.
- **Readiness.** Run `./smoke.sh` to check all configured listeners, including HTTPS. An active store answers `/healthz` with 204 and `/readyz` with 200 when its dependencies are ready. Both return 503 in lease standby.
- **The exit code** of a store command (`docker compose run --rm maintenance …`): `2` a wrong argument or setting, `3` the store's identity does not match, `4` a restore target that is not empty, `5` a damaged export or the wrong `SEALING_KEY`, `6` the running store lost its lease to another copy, `1` anything else. `0` means success or a clean shutdown.

## The store does not start

| The message says | Cause | What to do |
|---|---|---|
| `required variable X is missing a value` (from `docker compose`, with the variable's name) | `.env` lacks a setting that `compose.yaml` needs. | Add it as in [Configuration](configuration.md). The installer writes all generated ones; the host names are yours to set. |
| `X is required` or `invalid X` | A setting is missing or malformed. | Set it as in [Configuration](configuration.md). |
| Invalid shop origin | The configured origin differs from the public shop. | Check `ADMIN_ORIGIN` and `SHOP_HOST`. |
| `store identity unavailable or mismatched: expected …, database contains …` (exit code `3`) | `MERQA_STORE_ID` in `.env` names another store than the database holds, or the database has no store yet. | Use the `.env` that belongs to this database. A new database needs `./install.sh`, or `store restore` for a move. Never point a store at another store's database. |
| `cannot connect with PAYMENTS_POSTGRES_DSN` or `PAYMENTS_POSTGRES_DSN login does not match PAYMENTS_DB_ROLE` | The payments login is missing or its password differs from `PAYMENT_PASSWORD`. | Keep the `.env` the database was created with; run `docker compose run --rm maintenance migrate roles` to reapply the grants. |
| `invalid PAYMENTS_SEALING_KEY` or `sealedbox: private key …` | A sealing key in `.env` was changed or cut off. | Put back the `.env` from your password manager ([Install](install.md#first-start-and-setup)). |
| `read schema version (initialize the database with migrate up)` | The database has no tables yet. | For a new store, run `./install.sh`. |
| `database schema 1, server expects 2: run migrate up before starting the server` (your numbers) | The image is newer than the database. | Back up, then run `docker compose run --rm maintenance migrate up` ([Upgrade](upgrade.md)). |
| `database schema 2 (dirty=false), server expects 1: restore the pre-upgrade backup …` (your numbers) | The image is older than the database, or (`dirty=true`) a migration stopped halfway. | Start the image that migrated the database. To go back to the old image, restore the backup made before the upgrade. |
| `waiting for runtime lease` | Another copy holds the database lease, or an unexpired lease survived a host reboot or hot restore. | Stop any unwanted copy. The waiting process retries automatically, after two minutes at most. A store restarted on the same server after being killed does not wait this long: it logs `runtime lease holder exited, taking over`. |
| `runtime lease lost, exiting` (exit code `6`) | Another copy took over the database while this one ran. | Find and stop the copy you did not mean to run; keep one. |
| `runtime fencing unavailable: …` | The database was restored with `--no-owner`, or as another login than `postgres`. | Restore again as in [Restore](backup-and-restore.md#restore). |
| `admin TLS key pair: open …: permission denied` | The store's user (`10001`) cannot read the Admin's TLS key. | Give the key file to that user ([Connect an ERP](../guides/connect-an-erp.md#before-you-start)). |
| The container is `unhealthy` but the store answers over HTTPS | Admin TLS is on the main listener, and the health check uses plain HTTP. | Give the Admin a listener of its own ([Connect an ERP](../guides/connect-an-erp.md#before-you-start)). |

## Migrations

`docker compose run --rm maintenance migrate version` prints the database's schema version and whether a migration stopped halfway (`dirty=true`).

- `dirty=true`: a migration failed in the middle. Do not start the store and do not try to fix the version by hand. Restore the backup you made before the upgrade ([Upgrade](upgrade.md#if-something-goes-wrong)).
- `no migrations applied`: the database is empty. Run `./install.sh` for a new store, or follow [Move your store](move-your-store.md) to restore one.

## A page does not open

| What you see | Cause | What to do |
|---|---|---|
| 404 for `/admin` | Only the canonical shop serves the console. | Open the primary installation address and preserve Host at the proxy. |
| `421 Misdirected Request` | The request's host name is in the allowed host list, or the proxy rewrote `Host`. | Add the name to `MERQA_STOREFRONT_HOSTS`, and make the proxy pass `Host` through unchanged. |
| `401` on every storefront page | The store is still behind its password. | Online store › Preferences › Store access › Remove password, when you are ready to open. Until then, use the Shop link that the installer printed. |
| The storefront answers `404` on your domain after a move | The primary domain was not set on the new server. | Check the destination domain in the store settings and the public host in the proxy configuration before switching traffic. See [Move your store](move-your-store.md#3-restore-and-open). |
| The Admin shows its sign-in page again after signing in | The Admin is reached over plain HTTP, or through a different host than `ADMIN_ORIGIN`. Its session cookie needs HTTPS. | Open the Admin at exactly `ADMIN_ORIGIN`, over HTTPS. |
| Sign-up says `setup_token_invalid` | The token does not match `ADMIN_SETUP_TOKEN`. | Copy it from `.env` into the **Setup token** field; restart the store after changing it. |
| Sign-up says `registration_closed` | The owner account exists; sign-up is closed for good. | Sign in, or ask the owner for an invitation. |

## Admin sessions

Sign in at `/admin` on the shop domain over HTTPS. Check that the proxy preserves Host and allows cookies.

## Email

- **No order emails:** Settings › Notifications › Email provider must be configured and tested. The store's home page in the Admin shows a warning until it is.
- **No account emails** (password reset, sign-in codes): add `RESEND_API_KEY` and `RESEND_FROM` as extra settings, and verify the sender's domain at Resend ([Configuration](configuration.md#email)).

## Secrets that no longer open

If the store starts but a payment provider, the email provider or a webhook stops working right after a restore or a move, `SEALING_KEY` or `PAYMENTS_SEALING_KEY` is not the key those secrets were saved with. Put back the original keys from your password manager. If they are lost, reconnect each provider and enter each key again: the old encrypted values cannot be recovered.

## Why is there a gap in my order numbers?

Creating an order reserves its number, so a failed or rolled-back checkout can leave a gap in the sequence.

## Blank editor preview

Theme previews use the shop origin. Forward all paths to the same upstream. Disable caching for preview requests and keep query strings and editor session paths out of proxy logs.
