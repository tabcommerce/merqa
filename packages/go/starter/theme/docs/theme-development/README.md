# Theme development, contract v1

Merqa themes use Liquid, JSON templates and static assets. Use the CLI matching your platform's protocol, page schema, engine and trusted-runtime hashes. A Shopify theme is not automatically compatible: only this engine's capabilities apply. The generated [capability list](capabilities.md) comes from implementation registrations. The repository's authoritative specifications are `packages/contracts/theme-development.md`, `packages/contracts/openapi/storefront-api.openapi.yaml` and `packages/go/engine/README.md`.

## Files and objects

- `layout/*.liquid` wraps pages; preserve `content_for_header` and `content_for_layout`.
- `templates/*.json` selects sections with `sections` and `order`; `templates/customers/*` defines account screens. Liquid templates are also supported.
- Any page answers `?section_id=<id>` with just that section and `?sections=a,b` (at most 5) with JSON, as on Shopify; other query parameters such as `variant` still apply. Ids resolve to the template's sections, the layout's section groups, then section files by name (rendered with schema defaults, like `{% section 'name' %}`). Use `{{ section.id }}` to request the section a script sits in.
- `sections/*.liquid` defines markup and one JSON `{% schema %}` block; `sections/*.json` defines section groups. `blocks/*.liquid` and `snippets/*.liquid` are reusable fragments. Blocks may contain `blocks` and `block_order`: active dynamic children occur exactly once in the order; stored children omitted from it remain inactive, validated and counted; `static: true` children are rendered by `content_for 'block', type:, id:` and stay outside the order.
- Block trees allow 8 levels and 50 stored entries per section, including static entries. Dynamic ids are unique throughout the section. A static locator/translation key is its nearest dynamic ancestor id plus `/id` segments (section-level static keys start with `/`).
- Theme blocks get a schema `tag` wrapper (default `div`), `merqa-block` plus schema `class`, and `data-merqa-block-id/type/parent` locators. With `tag: null`, print `{{ block.editor_attributes }}` on your own element. `content_for 'blocks'` renders the current container’s enabled dynamic children.
- Literal static block reference cycles are rejected when saving; runtime recursion also has the depth guard. Orphan static settings are retained and count toward the section limit.
- `font_picker` settings save Shopify-shaped handles (`inter_n4`, `playfair_display_i7`; family, `n`/`i`, weight ÷ 100). Families come from the platform font library and the store's uploads (`custom_*`); `sans-serif_n4`, `serif_n4` and `monospace_n4` are system fonts (`system?` true, no file). A setting resolves to a font object with `family`, `fallback_families`, `style`, `weight`, `url` and `variants`; a missing weight renders the closest one of that style. `{{ font | font_face: font_display: 'swap' }}` declares one `@font-face` per character subset (with `unicode-range`); `font_modify: 'weight', 'bold'` (or `100`–`900`, `+100`, `bolder`, `lighter`) and `font_modify: 'style', 'italic'` return another variant of the family or nil. A handle the library does not know renders with its fallback stack and no file. Font files are served from the platform's asset domain with CORS; themes never link third-party font services.
- `liquid` settings (the **Custom Liquid** section and block) hold merchant HTML and Liquid, rendered where the theme outputs `{{ section.settings.x }}` / `{{ block.settings.x }}` with the page objects plus that `section` and `block`. Limits as on Shopify: at most 50 KB, no `layout`, `section`, `sections`, `content_for`, `javascript`, `stylesheet` or `schema` tags, no `settings` or `content_for_*` objects; a value that breaks them, or fails to render, outputs nothing. It runs with the same engine, budget and browser policy as theme files and adds no capability.
- Merchants add custom CSS in the editor, as on Shopify: `custom_css` (a list of strings) on a section in a template or section group, at most 500 characters, and at the top of `config/settings_data.json` (next to `current`) for the whole store, at most 1,500. Section CSS renders as the wrapper's first child, `<style data-merqa-custom-css>#merqa-section-<id>{…}</style>` (native CSS nesting scopes it to the section), so don't style a section wrapper's `:first-child`; theme-wide CSS goes right before `</head>`, after your styles. Validation rejects `</`, unbalanced brackets, `@import`/`@charset`/`@namespace`, any at-rule other than `@media`/`@container`/`@layer`/`@supports` in section CSS, and URLs other than `data:`.
- `config/settings_schema.json` declares theme info and settings; keep `theme_info.theme_contract_version: 1`. `config/settings_data.json` stores settings. `config/checkout.json` configures the trusted checkout's supported brand settings; checkout is not a theme template.
- `locales/*.json` supplies `t`. `t` HTML-escapes the values it interpolates and the translation text, except for keys ending in `_html`, whose markup is kept (values are still escaped); its output needs no further `escape`. `config/content.<locale>.json` supplies merchant text translations. Translation source digests are metadata, not text to display.
- `locales/*.schema.json` (and `locales/*.default.schema.json`) translates editor schema text when a schema string (`name`, `label`, `info`, `content`, `placeholder`, `unit`, option `label`, preset `name`/`category`) is written `"t:<key>"`. The theme editor and Admin Translations resolve keys for the merchant's interface language, falling back to `locales/*.default.schema.json` and then a readable last key segment; storefront rendering never reads schema translations.
- Portable file segments may begin with `_`; traversal and reserved paths remain rejected.
- Color settings are typed consistently at global, section and block scope after dynamic settings resolve. Components can read `.red`, `.green`, `.blue` and `.rgb`.
- Setting values must fit their schema to save: `url` is http(s), `mailto:`, `tel:`, `sms:` or a site path starting with one `/` (inline Liquid must resolve to one at render); `select` and `radio` are one of the options; `range` is a number within `min`–`max` on its `step`; `color` is `#rgb` or `#rrggbb`; `color_background` is a hex color or a gradient of CSS color and gradient functions (no `url()`, `var()`, quotes or `;{}<>`). A value stored before these checks renders as the setting's default (an unsafe `url` as empty). Still `escape` URLs and setting values printed into HTML attributes.
- `assets/*` is static. Use `asset_url`, `stylesheet_tag`, `script_tag`, `image_url` and `image_tag`; no `.liquid` assets or relative CSS asset references. Public product images use merchant media URLs. Assets are independently content-addressed: JavaScript modules must receive each dependency URL from `asset_url` (for example through JSON configuration); do not construct sibling paths from the current script URL.
- Liquid runs within resource limits: blocks nest at most 100 levels in one file; one filter builds at most a 1 MiB string or a 10,000-item array (larger store data still passes through filters that do not grow it); `date` formats are at most 1 KiB with field widths totalling at most 1,024; `render … for` iterations and sorts count toward the page's step budget.
- `AGENTS.md`, `DESIGN.md` and `docs/theme-development/*.md` are private development documentation, included in revision hashes but never served or exposed to Liquid. Tooling directories and credentials do not belong in the theme manifest.

Shared page data includes `shop`, `routes`, `request`, `localization`, `settings` and the appropriate page resource (`product`, `collection`, `page`, `blog`, `article`, search or customer objects). Fields depend on the route and fetched projection: consult the existing starter and `domain/storefront/viewmodel.go`; do not invent fields. Prices are integer minor units and use `shop.currency_decimals`. Product presentation exposes image `media`, `featured_media` and variant `featured_media` with the original merchant image URLs. Listing/resource projections can omit variants: resolve the native product page before enabling its purchase controls.

Resource settings store `{kind, id}` references, not URLs or handles. Unsupported dynamic global lookups such as `all_products[...]` are rejected; Custom Data must be statically bounded and requires a compatible live source.

## Development workflow

1. Create an empty directory. Run `merqa login --server https://YOUR-ADMIN-ORIGIN`, approve the device and selected store in Admin, then `merqa whoami`.
2. Run `merqa theme list --json` and `merqa theme pull --theme THEME-UUID --path ./theme`.
3. Run `merqa theme dev --path ./theme` for live public data, or `--data sample` for offline synthetic fixtures. It prints a loopback URL; no source scripts, package managers or AI tools are executed by the CLI. Its theme editor (`/__merqa/editor`) offers app blocks for sections that accept `{"type": "@app"}` and app embeds, and the preview renders them: the store's installed apps with live data, the Reviews app with sample data, plus any `--app-extension DIR` you are developing (watched like theme files).
4. Edit files. Run `merqa theme check --path ./theme --json`. Fix reported paths/pointers before transfer. Invalid edits keep the browser's last valid page; pause refresh when editing multiple related files.
5. Run `theme status`, `theme diff` and `theme push --dry-run`. A normal `theme push` first merges remote changes, then uploads the complete validated manifest. A main theme automatically becomes an unpublished copy; use the returned binding thereafter.
6. Run `theme preview --path ./theme` and review its pinned revision. Publishing requires separately granted `theme.publish`, `--revision REVISION-UUID --expected-main-version N --yes`. `N=0` means there was no main theme. Review source drift before adding `--ack-source-drift`. A stale candidate/main/source returns a conflict and never overwrites it.

Commands after the first binding reuse server/store/theme; every command above accepts `--path ./theme` and supported commands accept `--json`. Cloud writes require the platform's enabled development capability and Linux sandbox. See the CLI help for exact flags.

## Browser JavaScript and synthetic data

Use same-origin Storefront API routes from the contract; preserve the starter's cart, account and checkout flows. Fetch public products/reviews through the existing local routes. Do not embed Woo credentials, call Woo business APIs directly, introduce analytics in preview, or add a service worker. Theme scripts are normal browser scripts under the preview CSP.

With live data the cart is the store's real guest cart, as in `shopify theme dev`: add to cart, the drawer, quantities and coupons call the store, and Checkout opens the store's real checkout with the same lines. The preview bar's scenario selector supplies fixed cart, account, order and checkout states, including empty/error/success states; those are synthetic and never write. No customer identity, payment credentials or payment SDK is available in the local preview. The trusted checkout brand UI is shared with hosted rendering; testing its appearance is not payment acceptance. Use the existing `window.__MERQA_PREVIEW__` guard only to disable effects (analytics, popups), never to disable the cart and never as a source of authorization. There is no arbitrary theme plugin SDK or privileged bridge in the browser.

## Editor events and overlays

In the theme editor's preview (Admin and `merqa theme dev`), selecting a section or block dispatches a bubbling `CustomEvent` on its element, with `detail: { sectionId, blockId }`:

- `merqa:section:select`, `merqa:section:deselect` on the section's wrapper (`[data-merqa-section-id]`);
- `merqa:block:select`, `merqa:block:deselect` on the block's element (`[data-merqa-block-id]`);
- `merqa:section:load` after the editor re-renders a section in place; whatever was selected in it is then selected again (a re-render drops state such as an open dialog).

Deselect events come first (block, then section), then select events (section, then block). `window.__MERQA_PREVIEW__.selected` holds the current selection for scripts that start later. `window.__MERQA_PREVIEW__.data` is `"sample"` when the editor shows synthetic data (there is no cart to read; the starter shows its sample cart). Use the events to show what is selected: open a drawer or popup, go to a slide, expand an accordion item; close it again on deselect. Nothing is dispatched outside the editor preview, so storefront behaviour must not depend on them.

Put dialogs, drawers and banners in a section group of type `overlay` mounted after the footer (`{% sections 'overlay-group' %}`); the editor lists it as Overlays. The starter's cart drawer, newsletter popup and privacy banner live there and open only while selected in the editor.

## Errors and recovery

- Validation or unknown path: follow `check`'s file/pointer; documents are at most 1 MiB, each asset 10 MiB, development Markdown 64 KiB, and the complete theme 64 MiB/2,000 files. Symlinks, traversal and unsafe paths are refused.
- Runtime mismatch: install the matching CLI; do not disable the handshake.
- Source outage or 429: wait and retry; live mode never silently switches to samples.
- Merge conflict: keep local files, inspect the conflict report and reconcile against history. Do not delete `.merqa` to force an overwrite.
- Interrupted local transaction: `theme doctor --recover`; recovery refuses to overwrite newer external edits.
- Unknown upload/publication result: repeat the same operation or query `theme operation-status --operation UUID --kind upload|publish`. Preserve the journal; `theme push --abort` preserves local files and first checks for a committed receipt.
- History restore: `theme restore --revision UUID --name 'Recovered theme'` creates an unpublished copy. Preview and explicitly publish it; restore itself never changes main.

## Minimal editable section

Save as `sections/notice.liquid`, run check, then add its preset in the visual editor. Keep merchant-editable values in schema settings.

```liquid
<section class="page-width section-padding">
  <h2>{{ section.settings.heading | escape }}</h2>
  <p>{{ section.settings.text | escape }}</p>
</section>
{% schema %}
{
  "name": "Notice",
  "settings": [
    {"type":"text","id":"heading","label":"Heading","default":"A note from our store"},
    {"type":"textarea","id":"text","label":"Text","default":"Write a useful message here."}
  ],
  "presets": [{"name":"Notice"}]
}
{% endschema %}
```


## Product and variant custom fields

Fields the merchant defines under Custom data and opens to the online store are on every product and variant the page shows, product pages and listings alike, as `product.metafields.<namespace>.<key>` (and `variant.metafields…`) with `type`, `is_list` and `value`. A field the definition keeps private, or a product without a value, is absent. `value` is typed: text and dates are strings (dates `YYYY-MM-DD`), integers and decimals numbers, booleans `true`/`false`. A `product_reference`, `variant_reference`, `page_reference` or `article_reference` value is the target's card: a product has `id`, `handle`, `title`, `url`, `vendor`, `type`, `price`, `price_min`, `price_max`, `compare_at_price`, `available` and `featured_image`; a variant has `id`, `title`, `sku`, `price`, `compare_at_price`, `available`, `options`, `image`, `url` and `product` (that product's card); a page or article has `id`, `handle`, `title` and `url` (an article also `author`, `excerpt`, `published_at` and `image`). An unpublished or out-of-market target is `nil`, and a list keeps only the visible targets in stored order. A referenced product carries no custom fields of its own unless a setting connected to a dynamic source reads one through it. `metafield_text` prints a value (list entries joined, a reference by title) and `metafield_tag` escapes it, linking references. The starter's **Product field** block (`blocks/_product-metafield.liquid`) is a complete example:

```liquid
{%- assign material = product.metafields.custom.material -%}
{%- if material.value != blank -%}<p>Material: {{ material.value | escape }}</p>{%- endif -%}
{%- for item in product.metafields.custom.pairs_with.value -%}
  <a href="{{ item.url }}">{{ item.title | escape }}</a>
{%- endfor -%}
```

## Product specifications

`product.specifications` lists the fields the merchant placed in the specifications, in the merchant's order and the shopper's language. Each entry has `key`, `name`, `type`, `is_list` and `value`, and `value` is typed as in `product.metafields`. The starter's **Product specifications** block (`blocks/_product-specifications.liquid`) prints them all as a definition list:

```liquid
{%- if product.specifications.size > 0 -%}
  <dl>
    {%- for spec in product.specifications -%}
      <dt>{{ spec.name | escape }}</dt><dd>{{ spec | metafield_tag }}</dd>
    {%- endfor -%}
  </dl>
{%- endif -%}
```

## Collection and search filters

`collection.filters` and `search.filters` hold the store's filters. Submit the names the engine gives (`param_name`, `min_name`, `max_name`) and link to its `url_to_remove`; never build a parameter name. `type` is `list`, `price`, `number` or `boolean`. A `price` or `number` filter is a range between `min` and `max`, and only a price shows a currency. A `boolean` filter has the values `1` (yes) and `0` (no), which the theme words. Option names can be in any script and `handleize` keeps only Latin letters and digits, so number the controls' ids with `forloop.index`. `snippets/catalog-filters.liquid` is the complete form.

## Forms

Add the **Form** section in the theme editor and choose one of the store's forms. The shopper always gets the form as it is saved now.

Custom sections declare a `form` setting, which holds the form's number, and render `snippets/native-form.liquid` with it. The snippet is the complete example: the theme owns every wrapper, control and state, and `/__merqa/form.js` fills its templates with the form's questions, checks the answers and submits. Keep its `data-merqa-form-*` hooks and one `<template data-merqa-form-template="…">` per question type, leave the submit button disabled until the script enables it, and load `/__merqa/challenge/client.js` and `/__merqa/form.js` with `defer`, as the snippet does. A preview shows a form but never submits it.

`app_form` settings come from the removed app platform. A saved theme that still has one stays valid, but nothing renders it and its script is gone: use a `form` setting instead.

## Options in the shopper's language

`product.options_with_values[].name`, its `values` and `variant.options` are in the shopper's language. Print them, match a variant by them, and never compare them with a setting or a word list. `source_name`, on every option and on every value, is the merchant's own word and the same in every language: use it to tell which option is the color (`settings.swatch_options`) and which color a value names.

```liquid
{% for option in product.options_with_values %}
  {% assign key = option.source_name | downcase %}
  {% for value in option.values %}
    {% capture color %}{% render 'swatch-color', name: value.source_name %}{% endcapture %}
    <span title="{{ value | escape }}" style="--swatch-color: {{ color }}"></span>
  {% endfor %}
{% endfor %}
```

## Checkout layout

Base offers cards on checkout, order pay, the thank-you page and cart recovery. The standard checkout stays active until you enable the theme checkout in the editor. The choice applies across markets and presets. In `config/settings_data.json`, keep `"theme_layout": "cards"` and set `"use_theme_checkout": true` alongside `current` to enable it. Set that switch to `false` to return to standard checkout without clearing branding or content blocks.

Cards use the built-in checkout controls. If you add a checkout or thank-you template, it takes priority on its own page when the switch is on.
