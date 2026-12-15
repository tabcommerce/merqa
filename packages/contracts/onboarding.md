# Store onboarding

How a fresh instance becomes a working store: first-run setup, the getting-started checklist and going live. Onboarding is native. Nothing in it connects to, reads from or installs anything on WordPress, unless the merchant chooses to migrate in ([imports.md](imports.md)). Baseline rules: [README.md](README.md) "Standalone baseline".

## First-run setup

An instance holds exactly one store. A fresh instance has no owner and no store.

- The operator configures `ADMIN_SETUP_TOKEN` in the instance's environment. Without it no account can be created: sign-up answers `setup_token_unconfigured`.
- `GET /api/v1/instance` is public and reports the registration mode and that the instance is single-store. It carries no secret and no store data.
- The first `POST /api/v1/account/sign-up` must carry `setup_token`. A wrong token answers `setup_token_invalid` and creates nothing. Attempts are rate-limited per client.
- A successful first sign-up creates the owner account, and public registration closes in the same transaction. Every later sign-up answers `registration_closed`. Further people join only by a team invitation from the owner ([team.md](team.md)).
- The owner then creates the instance's store. The instance refuses a second store, whoever asks and by whatever route, including development tooling.
- The setup token grants nothing after the first owner exists. Rotating or removing it does not reopen registration.

The store-creation step asks only for what a store cannot run without: store name, default market (country, currency, language) and contact email. Everything else has a working default and is changed later in Settings.

## Setup wizard

The owner's first visit to the Admin opens the setup wizard at `/setup` (the Admin serves one store, so the old `/stores/new` address redirects there, and the console sends an owner whose store reports `setup_completed: false` back to it): after `merqa-server store init` on a hosted instance (where the merchant arrives signed in from Merqa Host as the account `--owner-email` created, [host-sso.md](host-sso.md)), after the first sign-up on a self-hosted one. It has three steps and then a hand-off:

1. **Store details:** store name and contact email.
2. **Market and languages:** the primary market's country, currency and storefront languages (the first is the default), and the store's time zone. Markets and translations keep their full feature set; the wizard writes the primary market and links to Markets for more.
3. **Theme:** the published theme (Starter unless the host installed another). It is changed later in Themes.
4. **Start selling** (after Finish): payments, shipping, and the first product, where **Add product** and **Migrate from another store** have equal weight. Each opens the page where it is done; none of them is required to finish.

No step connects to WooCommerce, installs an app or asks where media is stored: Merqa storage through Merqa CDN is the default, and a merchant's own bucket is a later choice in Settings › Media. Fields that `store init` already wrote are filled in; the owner can change any of them.

A store installed with the sample store ([sample-store.md](sample-store.md)) already has products, a theme, a market and shipping, so its owner is asked nothing. `/setup` claims the store, saves the browser's time zone while nobody has set one, sends `complete` and opens Home.

An account without the store first claims it with `POST /api/v1/stores` (the name from step 1); every step then saves through the setup write below, which is the same setup service `store init` uses, with the same validation.

### Setup read and write

`GET /api/v1/store/setup` answers `StoreSetup`:

| Field | Meaning |
|---|---|
| `name` | Store name |
| `contact_email` | Where customers and the platform reach the merchant |
| `country` | ISO 3166-1 alpha-2 country of the primary market |
| `currency` | ISO 4217 shop currency (the primary market's) |
| `locale` | Default storefront language, in the market form (`en_US`) |
| `languages` | The primary market's storefront languages, `locale` first |
| `timezone` | IANA time zone |
| `primary_domain` | Read only here: the store's primary domain. `store init --primary-domain` names the platform domain; Settings › Domains and `store domain set-primary` choose the primary ([custom-domains.md](custom-domains.md) "Domains of a store") |
| `theme_version` | Read only: the theme release `store init` installed, empty when none was given |
| `prefilled` | Fields `store init` wrote that nobody has changed since |
| `completed_at` | When the owner finished the wizard; null until then |
| `sample` | Read only: the store was installed with the sample store |
| `own_products` | Read only: a sample store has a product that did not come with it; false for any other store |

`PATCH /api/v1/store/setup` takes any subset of `name`, `contact_email`, `country`, `currency`, `locale`, `languages` and `timezone`, plus `complete: true` on Finish. A body that sends both `locale` and `languages` has `locale` equal to `languages[0]`; `locale` alone moves (or adds) that language to the front. It answers `{setup, changed, unchanged}` like the command's JSON line; an invalid field answers 422 with that field named in `details[].field`. `complete` sets `completed_at` once and is a no-op afterwards.

The read and write need the owner or `settings.manage`. While the instance has no owner, the read also answers the signed-in account: registration closes with the first sign-up, so that account is the one about to claim the store.

`GET /api/v1/stores` carries `setup_completed` on the store: false sends the owner (not other members) from any console page to the wizard until Finish.

## No admission, no publish step

A created store serves its storefront at once on the instance's hostname, behind its storefront password ([storefront-password.md](storefront-password.md)). There is no launch flow, no review and no publication gate. Going live is the merchant removing the storefront password.

Nothing pauses a store from outside: the engine has no plan, billing or suspension state. An operator who wants a store offline stops the instance or puts it behind the password.

## Getting-started checklist

`GET /api/v1/store` returns the setup read that Home renders as a checklist. Each item has a stable `code`, a `status` (`pass`, `warning` or `todo`), a display message and, on a warning, a stable reason.

| Code | Passes when |
|---|---|
| `products` | The store has at least one active product, created natively or migrated in |
| `theme` | A theme is published (the Starter theme is published by default) |
| `payments` | At least one payment method is connected with the merchant's own credentials and has passed its provider check |
| `shipping` | Every active market has at least one enabled shipping option, or sells only virtual products |
| `taxes` | Tax settings have been reviewed for the default market |
| `order_email` | A mail provider is configured and its sender is verified ([notifications.md](notifications.md)) |
| `domain` | The storefront answers on the merchant's own domain with a valid certificate |
| `password` | The storefront password is off |

`order_email` exists today with `pass` and `warning`. The other codes and the `todo` status are introduced by this contract; the Wave 3 Admin plan may refine their names and pass conditions before implementing them, by editing this table first.

Rules:

- The read is informational. No item blocks another, and none blocks selling except where the capability itself cannot work (no payment method means checkout offers none).
- Each item links to the page where it is completed, and every item can be completed inside the Admin without operator help.
- An item that is not applicable to the store is omitted, not shown as passed.
- The checklist is computed from the store's actual state on each read. It stores no progress of its own and cannot drift.
- A warning never hides an item's primary action.

A store with `sample: true` gets a different list on Home. It starts with `test-order` (place an order with the [test payment](test-gateway.md)), `name` (passes when the store is no longer called "Store") and `products` (passes when `own_products` is true). It has no shipping and theme items, because the sample store brings both. `test-order` passes when the store has an order, and it is omitted when a payment provider is connected before that. Its action opens the [Shop link](storefront-password.md), so the owner does not type the password.

## Migrating in from the checklist

The `products` item offers two actions of equal weight: **Add product** and **Migrate from another store**. The second opens the Migration capability ([imports.md](imports.md)). Migration is optional, can be started at any time, and its state never changes any other checklist item except through the data it brings in.

## Domains

The instance serves the hostnames its operator routes to it. Connecting the merchant's own domain is a DNS and certificate task of the hosting environment; in the engine it is recording the hostname as one of the store's domains (`merqa-server store domain add`), making it the primary domain (`store domain set-primary`, or Settings › Domains) and verifying that the storefront answers on it over HTTPS. The verification is a bounded, read-only probe from the instance: public HTTPS with certificate verification, bounded redirects, all DNS answers validated at dial time, and private or reserved addresses denied. Details: [custom-domains.md](custom-domains.md).

## Implementation status

Wave 1 code still onboards a store by connecting it to a WooCommerce site:

- The Admin has a "Connect WooCommerce" wizard that pairs with the Bridge plugin; `products`, `shipping` and `taxes` are read from Woo and the checklist has connection items instead.
- Custom-domain activation runs an external preflight against the connected WordPress (scanner freshness, native checkout reachability, sampled media) through a signed Bridge `/admin/launch-facts` call, and platform hosts depend on wildcard DNS, an Edge worker route and Jobs.
- Earlier text tied custom domains to a paid plan and described Edge pauses for exit, billing and suspension.

Wave 1 removes the plan and Edge conditions with the edition boundary. Wave 2 makes products, shipping and taxes native, so the checklist items above read the engine's own tables. Wave 3 replaces the connect wizard with native setup plus the one-click migration entry ("Setup wizard" above). `ADMIN_SETUP_TOKEN`, `GET /api/v1/instance`, the closing of registration and the one-store limit already behave as specified.

## Native setup command and wizard API

After provisioning the database identity, run `merqa-server store init` with
`POSTGRES_DSN`, the expected nonempty `MERQA_STORE_ID`, and one or more
of `--name`, `--primary-domain`, `--theme-version`, `--locale`,
`--currency`, `--country`, `--timezone`, and `--contact-email`, or of the
two Merqa Host flags `--owner-email` and `--host-sso-public-key`
([host-sso.md](host-sso.md) "Provisioning"; their field names are
`owner_email` and `host_sso_public_key`).
Only supplied fields change. Success writes one JSON line with the arrays
`changed` and `unchanged` of snake_case field names. Exit codes are 0 for
success, 1 for operational failure, 2 for invalid input, and 3 for missing
or mismatched persisted identity. The identity-provisioning invocation with
`--id` remains distinct. Host can rename a store by supplying only `--name`.

The optional theme pin must match the Starter version bundled with this
engine. It is checked again when the first merchant claims the store and
installs that theme. Other releases are installed through the theme library.
The setup command writes the primary market and its storefront directory
in the store database and preserves secondary markets. Supplying only
`--locale` promotes that language while retaining other storefront languages.

The wizard preloads the current state from `GET /api/v1/store/setup` and
writes merchant fields through `PATCH /api/v1/store/setup` after the owner
claims the store. A language list has one to ten unique Markets locales,
with the default first. Finish sends `{"complete":true}` and records its
timestamp once. The write returns `data.setup`, `data.changed` and
`data.unchanged`. The store list exposes the saved `setup_completed` flag.

## Self-hosted first visit

The installer prints `<ADMIN_ORIGIN>/sign-up#token=<url-encoded ADMIN_SETUP_TOKEN>`. Admin must extract the token with URLSearchParams before loading analytics or making requests, immediately remove the fragment with history.replaceState, keep it only in memory and supply it to the existing first-owner registration request. Ask only for name, email and password; do not show the token field. Preserve manual token entry when the link is missing or the server rejects its token. Once claimed, discard the token and route to sign-in. Never log the token, store it in browser storage or put it in a query. Store setup and sign-in must preserve preinstalled Base and [sample content](sample-store.md).
