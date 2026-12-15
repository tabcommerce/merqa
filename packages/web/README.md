# Web packages

Keep application-specific code with its consumer.

- `starter-styles` supplies the Base theme styles.
- `customer-account` builds the account center into `packages/go/domain/storefront/account/dist/`.
- `storefront-ui` contains shopper components, styles and design tokens.
- `checkout` and `storefront-challenge` support checkout and visitor verification.
- `i18n` uses English source strings as keys in flat locale catalogs. See the [interface glossary](i18n/GLOSSARY.md).

Use `form` for built-in forms. Editors preserve existing `app_form` references
(`{app, collection, id}`) and mark them unavailable.
