# Theme market overrides

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

Per-market theme customizations, as Shopify's
[Customizing online store for markets](https://help.shopify.com/en/manual/markets/customizations/online-store).
Plans: `docs/plan/2026-11-25-theme-market-overrides.md` (format, rendering, API) and
`docs/plan/2026-11-25-theme-editor-market-overrides.md` (editor). They replace the
retired Woo-side market theme settings (`commerce.theme`, `shop.theme_settings`).

## Files

A theme owns its market customizations; they travel with it (export, import, CLI
pull/push/check/package, revisions, restore, duplicate). The format is Shopify's:

- `config/markets.json` — the customized markets and their source of inheritance
  ([markets.json](https://shopify.dev/docs/storefronts/themes/architecture/config/markets-json)):

  ```json
  {"markets": {"north-america": {"parent": "@default"}, "canada": {"parent": "north-america"}}}
  ```

  `parent` is `@default` (Store default) or another market handle. The file exists
  only when the theme has market customizations.
- `templates/<template>.context.<handle>.json` and `sections/<group>.context.<handle>.json`
  — overrides of one JSON template (including alternates such as `product.wide`) or
  section group ([contextual templates](https://shopify.dev/docs/storefronts/themes/architecture/templates/alternate-templates),
  [contextual section groups](https://shopify.dev/docs/storefronts/themes/architecture/section-groups)):

  ```json
  {"context": {"market": "ca"}, "parent": "index.json",
   "sections": {"image_banner": {"settings": {"show_text_box": true},
                                 "blocks": {"heading": {"disabled": true, "settings": {"heading_size": "h2"}}}}},
   "order": ["image_banner", "featured"]}
  ```
- `config/settings_data.context.<handle>.json` — theme settings, app embeds and
  theme-wide custom CSS for the market:

  ```json
  {"context": {"market": "ca"}, "current": {"color_accent": "#d00", "blocks": {"<embed id>": {"disabled": true}}}, "custom_css": [".x{color:red}"]}
  ```

A handle is a market id (`^[a-z][a-z0-9-]{0,31}$`). Liquid templates, `checkout.json`,
`accounts.json`, locales and code cannot be customized per market. `"context": {"b2b": true}`
is not supported (no B2B). A name of the form `<stem>.context.<handle>.json` under
`templates/` or `sections/` is always a context file (a metaobject type named
`context` cannot have alternates).

## Merge

For a base template or section group and its context layers (farthest ancestor first):

- **Existing section** (`sections[id]` present in the result so far): each key of
  `settings` replaces; `disabled` and `custom_css` replace when present; `blocks`
  merge recursively by the same rule (including nested `blocks`); `block_order`
  replaces when present, filtered to existing blocks, and non-static blocks it does
  not list are dropped. `type` is never changed.
- **Added section/block**: an entry whose id does not exist and that has a `type`
  is added whole.
- **Orphan**: an entry whose id does not exist and has no `type` (its Store default
  was deleted) is ignored. Deleting a section or block in Store default therefore
  flows to every market.
- **`order`** replaces the section order, filtered to existing sections; sections it
  does not list are dropped, so sections added to Store default later do not appear
  in a market with a custom order. Without `order`, added sections are appended.
- **settings_data**: the base `current` (object, or the named preset) is the start.
  Each key of the layer's `current` replaces, except `blocks` (app embeds), which
  merge per id like blocks. Top-level `custom_css` replaces when present. Values are
  copied as raw JSON, so key order (color schemes) is preserved.

**Chain.** Rendering market `M` applies Store default, then the layers of `M`'s chain:
starting at `M`, a market listed in `markets.json` contributes its context files and
continues at its `parent`; an unlisted market contributes nothing and continues at its
storefront parent in the market directory (`parent_id`, the nearest non-primary
storefront ancestor). `@default`, the primary market, an unknown handle or a repeated
step ends the chain. Store default (the primary market) has no layers.

## Validation

Every write path validates the complete theme (`theme.Validate`):

- `config/markets.json`: only `markets`; each key a handle; each entry only `parent`,
  `@default` or a handle other than itself; no cycle among listed markets.
- Context file: only `context`, `parent`, `sections`, `order` (templates, groups) or
  `context`, `current`, `custom_css` (settings); `context` is exactly `{"market": <the
  handle in the name>}`; `parent` is exactly `<stem>.json` and that JSON file exists
  (a Liquid template cannot have one); the market is listed in `markets.json`.
- The merged document (Store default plus the listed chain up to and including the
  market) passes the normal template, section group or settings validation; issues
  are reported on the context file. Orphan entries and order entries naming missing
  sections are not issues.

## Rendering

`theme.MarketReader` wraps the theme reader for a market chain: `templates/*.json`,
`sections/*.json` and `config/settings_data.json` are served merged; context files and
`markets.json` are hidden from listings; `config/content.<locale>.json` loses the
translations of text settings the chain overrides (an override shows its own value in
every language). Consumers never see the layers: template selection, data plans,
fonts, Section Rendering, render workers, theme settings, app embeds, custom CSS,
checkout and account brand shells all read through it. Unwrapped readers (Store
default) skip context files wherever templates, section groups or translation items
are enumerated.

- **Storefront**: the market selected for the request (`locate`) chooses the chain.
  Live pages vary by market only through URLs/domains already in the cache key.
- **Preview**: the editor previews a market under its URL prefix on the preview origin
  (every non-primary market owns `/<handle>`, Bridge `Markets::own_prefix`; market domains
  are ignored there), so preview sessions need no market of their own. Unsaved market
  files in the session overlay apply like saved ones.
- **CLI** (`merqa theme dev`): the local preview renders the market of the URL prefix
  with its overrides (live data: the store's markets; sample data has only the primary
  market). Synthetic account and checkout pages read the same market view. The local
  editor edits Store default only.

## Editions

Market overrides are a paid-edition capability, like the market groups in
`market-inheritance.md` "Editions". The API's core build refuses market files
(`config/markets.json`, `*.context.*.json`) on every merchant write path — editor file
save, code save and CLI upload (refused at upload prepare), ZIP import — and in preview
overlays, with `403 theme_market_overrides_unavailable`; nothing is written. Deleting
one is allowed. The EE registration enables them. Official catalog installs and updates carry
whatever the release ships. The OSS storefront serves only the primary market, so
existing files are inert there.

## Editor

The theme editor (part 2 plan) shows a **Market** selector (Store default, then
storefront non-primary markets; a market whose languages lack the store's primary
language is read-only). In a market, edits are recorded as overrides of that market
only, the first one adding the market to `markets.json` with its storefront parent;
overrides show an icon and reset per setting/visibility, per section/block, or per
template/section group/theme settings (also clearing the order); creating a custom
section order (once per template) or block order (once per session) asks to confirm
**Overriding section order** / **Overriding block order**; Add section lists **From
store default** sections missing from a custom order. The Market page's **Online
store** row (**Add theme customization**) opens the live theme's editor with
`?market=<handle>`.

## Deviations from Shopify

1. Theme-wide custom CSS is the top-level `custom_css` of settings data (our base
   format), not `platform_customizations.custom_css`.
2. Context files use the base keys `order`/`block_order` for custom order (Shopify does
   not document its keys).
3. Market text overrides are not translated per language (Shopify: Translate & Adapt).
4. No B2B context.
5. Paid-edition gate instead of Shopify's plan tiers.
6. The CLI local editor edits Store default only.
