# Running your Merqa store

Applies to: Both

This is the documentation for the person who runs one Merqa store: you, the owner, or a developer you hired. It covers installing and configuring your own server, keeping it backed up and up to date, moving your store, importing from Shopify or WooCommerce and connecting other software.

Every Merqa store is one `merqa-server` program and one PostgreSQL database that holds only that store. A self-hosted store and a store on Merqa Host run the same program with the same features: Markets, languages, multiple currencies, reviews, forms, discounts, migration and the built-in integrations work the same on both, and no plan or edition turns them on or off.

The difference is who looks after the server:

- **Self-hosted.** You run the server, the database, backups, upgrades, TLS certificates and email delivery yourself. You need to be comfortable with a terminal. A self-hosted store does not need a CDN, Merqa Host or any other Merqa online service: it serves shoppers directly.
- **Merqa Host.** Merqa runs the server for you. Merqa Host serves your store through Merqa CDN by default, takes care of backups, upgrades, domains and certificates, and offers hosted email sending. You skip the install, upgrade and backup pages below.

[Merqa Host and self-hosting](merqa-host-and-self-hosting.md) lists who does what in each case.

See [Build and replace the server](build-from-source.md) for native installations.

## What is in the package

Every official package (the native installer, the computer trial, the Docker image and the 1Panel app) contains the whole store, free of charge:

| Part | What it does | Source |
|---|---|---|
| `merqa-server` | Products, orders, checkout, payments, the storefront, the APIs, export and restore | Open source under the Apache License 2.0 |
| Admin | The pages you manage your store with, including the theme editor | Closed source, included compiled |
| `merqa-render` | Draws your theme's pages and checks theme files | Closed source, included compiled |

`merqa-server` and the native server operations program ([`packaging/native/merqa`](../../packaging/native/merqa), installed as `sudo merqa`) are open source under the [Apache License 2.0](../../LICENSE). Admin (including the theme editor), `merqa-render` and the separate `merqa` command line for theme developers are closed source. They are free compiled downloads under [LICENSE-BINARIES](../../LICENSE-BINARIES).

These closed parts are free to use for theme development and with the store you host yourself. They need no licence key or activation and do not contact Merqa, and a version you have keeps working. You may not reverse engineer them, rebrand them or offer them as a paid hosting service. Your data never depends on them: export and restore are part of `merqa-server`, and you may edit or replace every theme.

## Self-hosting

1. [Install](install.md): the first start of a store on your own server, natively, with Docker Compose or with 1Panel.
2. [Configuration](configuration.md): every setting of the store, in one place.
3. [Upgrade](upgrade.md): moving to a newer version.
4. [Backup and restore](backup-and-restore.md): what to back up and how to get it back.
5. [Troubleshooting](troubleshooting.md): when the store does not start or a page does not open.

## Both

- [Move your store](move-your-store.md): export the whole store and bring it up somewhere else.
- [CDN and caching](cdn-and-caching.md): Merqa CDN on Merqa Host, and what to do if you put your own CDN in front of a self-hosted store.
- [Merqa Host and self-hosting](merqa-host-and-self-hosting.md): who does what.
- [Options, specifications and filters](../guides/options-specifications-and-filters.md): what customers choose, what they read, and how they filter your products.
- [Import from Shopify](shopify.md) with a temporary read-only connection.
- [Import from WooCommerce](../guides/import-from-woocommerce.md): bring your products, customers and order history over.
- [Connect an ERP](../guides/connect-an-erp.md): let an ERP or warehouse system read orders and update stock through the WooCommerce-compatible API.
- [Connect a server integration](../api/integrations.md): API keys, scopes, key rotation and webhooks.
- [Connect Codex or a bot](admin-mcp.md) to search the catalog and prepare drafts with Admin MCP.
- [Build an external app](../api/external-apps.md): for developers of a service that store owners approve in their Admin.
- [Track visits and conversions](../guides/track-conversions.md): Google Tag Manager, Meta Conversions API, checkout and purchase events, visitor consent and verification tags.

## Conventions on these pages

- `shop.example.com` stands for your storefront's domain with Admin at `/admin`. Replace it with your own.
- On a native server, use `sudo merqa`. For the local trial, run `./merqa` from the trial directory. Run Docker Compose commands from the directory containing `compose.yaml` and `.env`.
- Each page starts with **Applies to**: `Self-hosted`, `Merqa Host` or `Both`.

See [Private support attachments](support-files.md) for local disk and object storage configuration.
[Connect a merchant Bot](support-agent.md) covers authorization, handoff and delivery.
