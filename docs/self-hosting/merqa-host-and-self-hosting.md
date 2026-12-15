# Merqa Host and self-hosting

Applies to: Both

Merqa Host and a self-hosted store run the same program, with the same features. What differs is who looks after the server and which extra services come with it.

## Who does what

| | Merqa Host | Self-hosted |
|---|---|---|
| Server, database and their security updates | Merqa | You |
| Upgrades to new versions | Merqa | You ([Upgrade](upgrade.md)) |
| Backups | Merqa: continuous, with point-in-time recovery | You ([Backup and restore](backup-and-restore.md)) |
| Domain and HTTPS certificate | Merqa, after you point your DNS | You (your reverse proxy) |
| CDN | Merqa CDN, on by default | Not needed; your own if you want one ([CDN and caching](cdn-and-caching.md)) |
| Sending email | Hosted email sending, from your own verified domain; or your own provider | Your own provider (Settings › Notifications) |
| Monitoring and alerts about the server | Merqa | You |
| Signing in to the Admin | From your Merqa Host account with **Open Admin**, or with your email and a password you set | Your email and password. Sign-in from Merqa Host is off ([Configuration](configuration.md#sign-in-from-merqa-host)) |
| Exporting the whole store | From your account; available for 30 days after you cancel | `store export` on your server ([Move your store](move-your-store.md#1-export)) |
| Fixing server problems | Merqa | You. There is no server support for self-hosted stores; [Troubleshooting](troubleshooting.md) lists what you can check yourself |

## What you do in both cases

- **Payments.** Connect your own Stripe or PayPal account in Settings › Payments. Money goes from your customers to your account; Merqa never holds it and cannot stop your payouts.
- **Your sealing keys.** On Merqa Host, keep the copy of your store's sealing keys from your Merqa Host account in your password manager, together with your exports: you need them to restore an export anywhere else. Self-hosted, you created them yourself ([Install](install.md#first-start-and-setup)).
- **Your team and their access.** Invite staff and choose their permissions (Settings › Team & permissions), and review API keys and webhooks now and then (Settings › Integrations).
- **Your exports.** Export your store from time to time and keep the file somewhere you control.
- **Your content, prices, taxes and legal pages.** They are yours to keep right in both cases.

## Features are the same

Markets, languages, multiple currencies, discounts, reviews, forms, migration from WooCommerce, the WooCommerce-compatible API for ERPs, API keys and webhooks, [external apps](../api/external-apps.md), Klaviyo and the shipping label integrations work the same on Merqa Host and self-hosted. No plan, edition or licence key turns any of them on or off. Both run the same `merqa-server`, Admin and theme renderer; [What is in the package](README.md#what-is-in-the-package) explains which parts have published source.
