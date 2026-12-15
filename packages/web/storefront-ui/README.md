# @project-w/storefront-ui

The component kit of the customer account pages (`packages/web/customer-account`), and nothing more.

- **Self-contained.** Its source, styles and design tokens are all in this folder; React, Radix and lucide come from
  npm. The account pages build and test from a clone of this repository alone.
- **Only what the pages draw.** Every part has only the props an account page passes. Add a part or a prop when a page
  needs it; `src/styles.test.ts` fails on a class no component draws and on a token nothing sets.
- **Words.** `setKitWords` gives the parts the page's language (the theme's `customer.kit.*` strings). Anything missing
  stays English.
- **Themes.** The `loom-*` class names and the `--p-*` / `--tabui-*` tokens are what the account styles and the theme
  settings hook into, so they are part of the interface: rename them only together with
  `packages/web/customer-account/src/styles.css`.

```sh
pnpm --filter @project-w/storefront-ui test
pnpm --filter @project-w/customer-account build   # then commit the rebuilt bundle
```
