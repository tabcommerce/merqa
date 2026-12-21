# Install a self-hosted store

Applies to: Self-hosted

Every way to install below includes the complete store: `merqa-server`, the Admin, the theme renderer `merqa-render` and the Base theme. There is nothing to compile and no licence key to enter ([What is in the package](README.md#what-is-in-the-package)).

## Native install

Download the installer from the official release host and review it before running it.

```sh
curl --proto '=https' -fsS https://downloads.merqa.app/install.sh -o install.sh
less install.sh
```

The installer selects the [latest native release](https://downloads.merqa.app/latest) for your platform. Features on the main branch can appear before they reach this release. Use `MERQA_DOWNLOAD_BASE` to select a trusted mirror. The installer accepts HTTPS or a loopback test mirror and refuses HTTP redirects. The package checksum detects corruption but cannot authenticate a compromised mirror.

### Try it on your computer

On Linux (x86-64 or ARM64) or an Apple silicon Mac, use a terminal with curl and Python 3.10 or later. Run this from a writable directory without sudo.

```sh
sh install.sh
cd merqa
./merqa status
```

Open the two private links printed at the end. Shop uses localhost and Admin uses 127.0.0.1. The installer prefers port 8787 and picks a free port if necessary. Keep 8094 and 55439 available on loopback. The trial downloads a pinned, SHA-256 checked Zonky PostgreSQL 18.3.0 distribution from Maven Central. Everything lives under `merqa/`. Use `./merqa stop` and `./merqa start` to stop and start both programs. Stop first, then delete the folder to remove the trial. Use `./merqa` in place of `sudo merqa` in the guides below. Advanced media uploads can require ImageMagick, jpegtran or qpdf on your PATH.

A PHP-only web host cannot run Merqa. Choose Merqa Host or a Linux server. On Windows, use WSL with Linux tools or Docker Desktop.

### Guided setup on a new server

On a supported Linux server with a public address, allow inbound TCP 80 and 443 and leave both ports free. After checking the installer, run `sudo sh install.sh`. Keep the terminal open. Open the complete private HTTPS link it prints within 20 minutes, including the part after the #. No SSH tunnel is required. Treat the link like a password. Refreshing removes access, so reopen the original link if necessary.

Enter a domain you own. Merqa proposes a separate dashboard at `admin.` followed by that domain. Choose manual setup to copy both addresses into your DNS service. The optional Cloudflare connection is currently private and only works for approved accounts. It sends the two names and public server IP to setup.merqa.app. Check them before granting DNS edit access for the matching zone. The helper only adds missing records and requests revocation after use. If records conflict, check them manually. Use DNS-only records pointing just to this server. Wait for the checks to pass, choose whether to include samples, then install and create your owner account.

The setup link uses a temporary Let's Encrypt IP certificate. After installation Merqa obtains separate domain certificates on first use and renews them automatically while running. Keep public DNS and the HTTPS port reachable. When you supply your own proxy, it manages certificates. After installation, point an additional storefront name at this server and run `sudo merqa domain another.example.com`.

### Install with preconfigured DNS

Use Ubuntu 22.04, 24.04 or 26.04, or Debian 12 or 13 with systemd, curl, Python 3 and at least 512 MB RAM. Point the DNS records at addresses on the machine. Allow inbound TCP 80, 443 and, for one name, 8443. The installer leaves firewall rules alone.

```sh
sudo sh install.sh shop.example.com
```

- With one name, Admin uses `https://shop.example.com:8443`. Append `--admin admin.example.com` for two names on 443. Merqa serves HTTPS, accepts the Let's Encrypt subscriber agreement, obtains and renews certificates using TLS-ALPN-01, and redirects HTTP. Point additional storefront names here before adding them in Admin. Certificate requests start on the first connection.
- Append `--proxy` to keep your existing TLS proxy. The installer prints Caddy configuration. For nginx, use separate HTTPS virtual hosts, preserve Host, set X-Forwarded-Proto to https and proxy to the same loopback upstreams shown for Caddy. The main upstream is 127.0.0.1:8080. With one name the Admin upstream is 127.0.0.1:8443, so bind the proxy's 8443 listener to the public address only. Manage additional names and certificates at the proxy.
- Append `--empty` on first install for Base without sample products. Otherwise open the Shop link and try **Test payment — no charge** before connecting a provider or removing the shop password. Use the private Admin link to claim the owner account. Keep both links out of logs.
- PostgreSQL **18** is the minimum for the complete lifecycle. Version 17 starts but cannot export sequence state with `pg_catalog.pg_get_sequence_data`. Ubuntu 26.04 supplies 18. The other four releases use PostgreSQL's signed apt repository. The installer runs a dedicated cluster on 127.0.0.1:55439 and uses 127.0.0.1:8094 for payments.
- To use an existing PostgreSQL 18 cluster, pass `--database-url /root/merqa.url`. This argument is a **file path**. Put one URL with percent-encoded credentials in that mode-600 file using a secure editor. Use a dedicated empty database and a provisioning superuser with permission to create roles, extensions and databases. Remote URLs require `?sslmode=verify-full`. Reserve the cluster-wide names mq_api, mq_jobs, mq_storefront, mq_runtime, mq_payments and merqa_runtime_fencer. Existing names cause provisioning to fail. Check the cluster's default CONNECT privileges before sharing it with unrelated databases.
- Rerun the same command to continue after an interruption. Keep a private off-machine copy of `/opt/merqa/settings.json`. This root-only file holds the original keys and database access. The service runs as merqa, with assets under `/var/lib/merqa` and the managed cluster under `/var/lib/merqa-postgres`. Never regenerate keys for an existing store.

Use `sudo merqa status`, `sudo merqa logs`, `sudo merqa stop` and `sudo merqa start`. Both systemd services start on boot. After an abrupt shutdown it can take two minutes for the former runtime lease to expire. `sudo merqa uninstall` removes the services and releases, keeping keys and data for reinstall. `sudo merqa uninstall --purge` also deletes managed data and internal backups. External databases and system packages remain.

## Docker Compose

In an empty directory on a machine with Docker and Compose v2.24 or newer, run this in a POSIX shell. The default image and download URL are reserved for the upcoming release. Until publication set `MERQA_IMAGE` to the supplied local image tag.

```sh
docker run --rm --entrypoint cat "${MERQA_IMAGE:-ghcr.io/tabcommerce/merqa-app:latest}" compose/install.sh | sh
```

Open the printed Shop link. It carries the storefront password after the `#` and opens the shop directly; the plain address asks for the password. The trial binds only to this computer. The shop uses `http://localhost:8787` and Admin uses `http://127.0.0.1:8787`. Keep those host names distinct. Open the private Admin link to register the first owner with a name, email and password. If the form asks for a Setup token, the link was incomplete: paste the part after `#token=`.

- For an empty store, end the command with `| sh -s -- --empty`.
- For a server, end it with `| sh -s -- shop.example.com --admin admin.example.com` after pointing both DNS names to the server. Caddy obtains and renews certificates.
- Keep `.env`, including `SEALING_KEY` and `PAYMENTS_SEALING_KEY`, securely off the server. Keep this directory and the Docker volumes. Run `sh install.sh` here to retry.

## Domains and HTTPS

To move a trial to a domain on the same machine, run the following in its installation directory. The store identity, keys, database and media stay in place. To change computers, [move the store](move-your-store.md) first.

```sh
sh install.sh shop.example.com --admin admin.example.com
```

Allow inbound TCP 80 and 443 to Caddy. Wait for certificate issuance before opening the links. Keep the certificates volume across restarts. If a custom domain is already primary, choose the new primary in Admin.

### One domain only

Run `sh install.sh shop.example.com`. Allow TCP 8443 for Admin at `https://shop.example.com:8443`. Both surfaces use HTTPS with different origins.

### Existing reverse proxy

Add `--proxy` to either domain command to supply TLS yourself. Forward the original Host and set X-Forwarded-Proto to https. With two names, send both to `127.0.0.1:8080`. With one, send the store there and Admin to `127.0.0.1:8443`. Keep the upstreams private. If replacing Caddy, stop it before handing its ports to another proxy.

## First start and setup

Docker starts PostgreSQL 18 privately, migrates the database, sets up separate roles, installs Base and starts Merqa with production settings. The installer stores generated secrets in a mode-600 `.env`. Never regenerate those keys for an existing database. [Backup and restore](backup-and-restore.md) covers the database, credentials and media.

The default store includes editable [sample content](../../packages/contracts/sample-store.md). New samples default to US and USD, with free standard delivery for the primary market. Place a checkout order using **Test payment — no charge** and an address you control. The paid order affects stock and appears in Admin under Orders. Reports exclude it, and Home says so. Selecting a payment provider or removing the storefront password switches off the test method permanently.

Before opening, review all products, stock, menus, theme, shipping rates, markets, currency, taxes and contact settings. Connect a payment provider and configure email. Remove the password when ready. Rerunning the installer leaves deleted products deleted. Existing stores keep their catalog on [upgrade](upgrade.md).

### Health

Run `docker compose ps` or `docker compose exec merqa merqa-server healthcheck --ready`. Monitor `/readyz` (200 when serving, 503 while waiting for the database or a lease). The image's `/healthz` probe checks only that the process is alive. Docker restarts the services after a reboot unless manually stopped. An unclean shutdown can take up to two minutes to recover. See [Troubleshooting](troubleshooting.md).

## Installation sources

The image contains the matching Compose files, installer and sample store. Export `MERQA_IMAGE` to pin a tag or digest. If you have curl, you can get the same installer from a release mirror by setting `MERQA_DOWNLOAD_BASE` or using the default below.

```sh
curl --proto '=https' -fsS "${MERQA_DOWNLOAD_BASE:-https://downloads.merqa.app/compose}/install.sh" -o compose-install.sh
# Verify the release digest and inspect compose-install.sh before running it.
sh compose-install.sh
```

## 1Panel

The same Compose files are available as a 1Panel local app. In the source checkout, build the app directory:

```sh
node packaging/1panel/build.mjs /path/to/output subdomains
```

Use `port` instead of `subdomains` for [One domain only](#one-domain-only). Copy the generated `merqa` directory into 1Panel's `resource/apps/local/` and refresh the local app list. Load the image into the panel host's Docker with the tag `merqa:local`. The install form asks for the host names and free loopback ports; connect your proxy by the rules in [existing reverse proxy](#existing-reverse-proxy). The panel host needs Node.js and Docker Compose for the install hook.

## Enable the theme editor

Allow inbound TCP 9443 for the shop hostname in addition to the ports above. Native HTTPS and bundled Caddy share the shop certificate. With your own proxy or 1Panel add an HTTPS site on the shop name at port 9443 and forward to the loopback preview port (default 9080), preserving the full Host including port. Keep the upstream private. On upgrade rerun the installer and update the proxy before opening the editor. Local trials use another loopback port and need no public ports or DNS. See [configuration](configuration.md) for a separate preview name on port 443.
