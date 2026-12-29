# Base design system

Base is built with composable Theme Blocks and Static Blocks (Horizon architecture). Its defaults have a point of view: they are drawn first for homeware, objects and lifestyle stores. Warm white canvas, dark olive ink, a serif for names and headings against a plain sans for everything you read or press, square pictures, 1px hairlines and generous space. The photographs carry the page; nothing floats on them. Any store can still use it: every color, font, radius and ratio is a setting, an explicit setting always wins, and no section depends on a particular brand, product or picture. Other looks belong in presets (`config/settings_data.json`). This file is the authority for styling the theme, for people and for AI or CLI editors.

## Block architecture

- **Sections own layout and container settings**: color scheme, width, columns, media placement, aspect ratio, height, and spacing.
- **Section settings follow Horizon's structure**: content-source settings first (collection, blog, product, image), then the section's own content and layout settings, then a **Section layout** group (`section_width` Page/Full, plus Narrow where a reading width suits; `horizontal_alignment` flex-start/center/flex-end where relevant; `gap` in px between the header and the content; `color_scheme`), then a **Padding** group (`padding-block-start`, `padding-block-end`, 0–100 px). Conditional settings use `visible_if`. One name per idea, Horizon's where it has one: `layout_type` (how items are arranged: grid, carousel, editorial…), `content_direction` (row/column), `media_position` (left/right), `media_width`, `vertical_alignment`, `max_products`, `columns`, `columns_gap`, `rows_gap`; `boxed` only ever means "show on a card". Header, footer and overlay sections follow Horizon's own header and footer schemas.
- **Section headers are blocks**: `_section-header` is a static container (Horizon's `_product-list-content`) of ordinary `heading`, `text` and `button` blocks (and any theme or app block) that merchants edit, reorder, hide and remove. Horizontal direction keeps text at the start and buttons at the end; a button without a link opens the section's collection or blog (`closest.collection`, `closest.blog`).
- **App blocks**: every section and container block that takes `@theme` also takes `@app`; `sections/apps.liquid` (Dawn's Apps section) takes app blocks only, for the editor's Add section › Apps.
- **Blocks own content**: headings, eyebrows, rich text, buttons, images, forms, menus, cards, and product details live in `blocks/*.liquid` and render through `{% content_for 'blocks' %}` or `{% content_for 'block', type: '...', id: '...' %}`.
- **Compose, don't add look-alike blocks** (Horizon): an eyebrow is the `heading` block at size "Eyebrow" (its Eyebrow preset); "icon with text" is a `group` of `icon` + `heading` + `text` (the group's Icon with text preset, and the Icons with text section). Every block that offers an icon repeats the one shared icon list from `blocks/icon.liquid` plus an `image_upload` picker; icons are drawn by `snippets/icon.liquid`, never loaded from another origin.
- **No arbitrary block caps**: sections leave `max_blocks` unset (Shopify's limit of 50 applies) unless the layout cannot hold more, and then say why next to it.
- **Private blocks (`blocks/_*.liquid`)**: excluded from `@theme` wildcards so internal or context-bound blocks (such as `_product-card`, `_product-details`, `_slide`, `_announcement`) only appear where explicitly permitted by a parent section or block.
- **Scoped context (`closest.*`)**: `{% content_for 'block', type: '_product-card', id: 'product-card', closest.product: product %}` passes `closest.product` (or `closest.collection` / `closest.article`) to child blocks so cards and product details stay composable across pages.
- **Shopify's standard blocks** are here under Horizon's names: `custom-liquid` (block and section, a `liquid` setting with theme-file limits), `popup-link` (a link opening a dialog or drawer with a page's content and child blocks, e.g. a size chart), `payment-icons`, `footer-copyright` and `footer-policy-list` (the footer group's **Policies and links** section, `footer-utilities`, like Horizon's), and on the product page `_product-sku`, `_product-custom-property` (a line item property field, read from `[data-line-property]`) and `_product-quantity`, the static quantity block of Buy buttons.

## How styling works

- `assets/theme.css` is the only stylesheet. It is compiled from `packages/web/starter-styles` with Tailwind CSS. **The theme CLI does not run Tailwind**, so outside that repository use only the utilities listed below and the component classes in "Components".
- Never build a class name from a variable (`grid-cols-{{ n }}`, `p-{{ size }}`, `` `gap-${n}` ``). Pass variable values as CSS custom properties instead (`style="--cols: {{ section.settings.columns }}"`).
- Settings become `--merqa-*` custom properties in `layout/theme.liquid`; components read those properties so the editor preview updates immediately.
- Use logical properties (`margin-inline`, `padding-block`, `inset-inline-start`, `text-align: start`) so RTL languages work. Icons with a direction get `.icon-flip`.

## Tokens

### Colors (per color scheme)

Every section has a `color_scheme` setting and prints `data-scheme="{{ section.settings.color_scheme }}"` on its root. Default schemes: **Light** (`#fdfcf9`), **Subtle** (`#f4f2ec`, also the footer), **Dark** (`#24251f`), and **Brand** (`#4a4d3d`). Every default scheme meets ≥ 4.5:1 text contrast.

| Role | Variable | Utility | Use |
|---|---|---|---|
| Background | `--merqa-canvas` | `bg-canvas` | Section and page background |
| Text | `--merqa-ink` | `text-ink` | Body text, headings, outline buttons |
| Surface | `--merqa-surface` | `bg-surface` | Cards, inputs on tinted backgrounds, placeholders |
| Border | `--merqa-line` | `border-line` | 1px hairlines and input borders |
| Muted | `--merqa-muted` | `text-muted` | Secondary text; mixed from text and background, ≥ 4.5:1 |
| Button | `--merqa-btn`, `--merqa-btn-fg`, `--merqa-btn-border` | – | Primary button (Buttons › Primary button, else the store's Brand color); scheme text when it lacks contrast |
| Secondary button | `--merqa-btn2`, `--merqa-btn2-fg`, `--merqa-btn2-border` | – | Buttons › Secondary button; empty colors: no fill, scheme text, text at 22% |

### Type

Fonts and sizes follow Horizon's Typography settings: four font_picker fonts (body, subheading, heading, accent → `--merqa-font-<role>`, `-weight`, `-style`) and text presets. Each heading class follows one preset's font, weight, case, letter spacing, size and line height (`--merqa-h<n>-font|weight|style|size|lh|ls|case`):

| Token | Preset (default size) | Utility / class |
|---|---|---|
| Display | Heading 1 (72px) | `text-display`, `.t-display` |
| H1 | Heading 2 (40px) | `text-h1`, `.t-h1` |
| H2 | Heading 3 (32px; also unclassed `h1`–`h6` case and tracking) | `text-h2`, `.t-h2` |
| H3 | Heading 4 (24px; rich-text `h2`) | `text-h3`, `.t-h3` |
| H4 | Heading 5 (18px, subheading font; rich-text `h3`) | `.t-h4` |
| H6 | Heading 6 (16px, subheading font; rich-text `h4`–`h6`) | – |
| Large | `1.125rem` (`.t-lead` `1.0625rem`, muted) | `text-lg`, `.t-lead` |
| Body | Paragraph (16px; size and line height) | `text-base` |
| Small | `0.875rem` | `text-sm`, `.t-small` |
| Extra small | `0.75rem` | `text-xs` |
| Eyebrow | `0.875rem`, muted, sentence case, no tracking | `.t-eyebrow` |

Every fluid value uses `clamp(<rem>, <rem> + <vw>, <rem>)` so browser zoom scales text (WCAG 1.4.4): preset sizes of 20px and up scale down linearly from a 1440px to a 390px viewport (`layout/theme.liquid`), smaller ones are fixed. Headings use Newsreader at its regular weight (heading and accent font), text and controls use Inter.

The scale is deliberately one step below a typical storefront: refinement comes from restraint (smaller headings at their natural letter spacing, quiet 14px card text, generous whitespace), not from size. Letter spacing "Tight" is `-0.03em`, "Normal" `0`, "Loose" `0.03em`; line heights are 1, 1.1 and 1.2 for headings and 1.2, 1.4 and 1.6 for paragraphs.

### Spacing, radius and elevation

- Containers: `.shell` (Page › Page width: narrow 1200px, normal 1380px, wide 1600px), `.shell-narrow` (48rem), `.shell-prose` (42rem), `.shell-full`.
- Section rhythm: a section's Padding settings print `--section-padding-start/-end` (and `gap` prints `--section-gap`) through `{% render 'section-spacing', values: section.settings %}` on its root; values above 20px shrink to 85% on tablets and 70% on phones (`--merqa-pad-scale`, also scaled by `section_spacing`). `.section` and `.section-tight` read them (the fluid `py-section` rhythm is only the fallback); `.section-padding` reads them with no fallback (banners, slideshows, bars). `section_width` prints `data-width` on `.shell` (`full-width` drops the max width, `narrow` is 48rem). Each section's padding is exactly what its settings say: there is no automatic collapse between adjacent sections (as in Horizon).
- Pictures, cards and panels are square; controls and dialogs carry a 2px corner, enough to soften the line. Cards, panels and boxed media use `card_radius` directly. Other settings include `inputs_border_radius` (`--merqa-radius`) for inputs and small controls, `button_border_radius_primary` / `_secondary` for buttons, `pills_border_radius` (filter chips, search suggestions), `badge_corner_radius`, `popover_border_radius` (dropdowns, drawers and modals), `variant_button_radius`, and `cart_thumbnail_border_radius`. Color swatches (`variant_swatch_radius`) and standard carousel dots stay round by default.
- Buttons: weight 450, 14px text, 42px (`.btn`) / 48px (`.btn-lg`, 15px text) tall. One filled button per view (Add to cart, Checkout); the next action is an outline (Buy it now, Write a review), the one after that a text link with a hairline under it (`.link-arrow`, the default on slides and in section headers; with an arrow where it stands alone). Secondary buttons are a hairline ring (ink at 22%) that darkens to ink on hover; they never flood solid. Pressing scales slightly; nothing jumps.
- Weight: restraint over bulk. Headings take the heading font's weight (Regular by default); buttons, badges and card titles stay at 400–450; labels, line titles and totals are 500; nothing in the theme hard-codes 700 (display type follows the heading font's weight). Line icons use a 24-unit grid. The default stroke is 1.35, or 1.5 for small icons. Thin and heavy use 1 and 2 respectively.
- Dialogs, drawers and sheets are white (`--merqa-canvas`) with a compact 64px head, a title in the heading font and an 18px close glyph in a round icon button; only their footers use `--merqa-surface`, except the menu drawer's `.drawer-utility` foot, which stays white: account, wishlist and the market and language menus as aligned rows (`.drawer-utility__row`, and `localization` with `labelled: true`). The cart drawer has one action, Checkout: its foot holds only the totals and that button and never scrolls; the discount code and order note rows (`snippets/cart-extras.liquid`) scroll with the lines.
- Focus rings follow the control's own shape (no forced radius).
- The tools (search, account, wishlist, cart) group at the end wherever the logo sits, with one search control at every width. The default logo is centered: the menu stands at the start from the desktop width, and a two-line menu button below it. On phones the bar keeps to menu, logo, search and cart; account and wishlist (with its count) are in the menu. A store name of more than 16 characters is set smaller and may take two lines.
- Header bar 72px on desktop, 60px below; announcement bar 36px at 13px. Text fields, option pills and steppers follow the button heights (42px fields, 38px pills, 48px stepper beside a large button).
- Text fields are 42px with a `--merqa-line-strong` hairline; focus turns that hairline ink, with no second ring. The footer newsletter uses a transparent input with an underline.
- Footer: on the Subtle scheme, set off by a hairline. Column titles are sentence case, 14px, medium (no uppercase tracked labels); column text and links are 14px on a 1.5 line height; the bottom bar is one 13px size. Copyright, policy links, payment icons and social links are blocks of the Policies and links section under the footer (`.footer-bottom` row; the footer's own bottom bar remains for themes that keep its checkboxes on). Payment icons are 38×24 card-shaped marks in their brand colors, the methods the merchant ticks.
- Section headers: on phones carousels swipe (no arrows); the product gallery runs to the screen edges right under the header and uses centered 2px marks in the gap below the photo. Each has a 26 × 28px target at the default font size.
- Lines are 1px hairlines (`--merqa-line`; `--merqa-line-strong` for inputs). Never stack a border and a shadow line, never mark a selected state with a 2px box: selected pills get an ink hairline on a faint tint, selected swatches a 1px offset ring.
- Rows of mixed items (heading + link + arrows, icon + label) share one centre line; a header link gets the 40px box of the arrow buttons beside it.
- Quick add never floats on a photo: a full-width bar along its lower edge on hover, and on touch screens a 40px square cut out of its lower end corner.
- Icon-only controls (carousel, gallery and lightbox arrows, `.circle-btn`) are always circles with a hairline ring and a small 1.75-stroke chevron; only a primary button corner radius of 0 makes them square, unless a section's Carousel navigation settings (`icons_style`, `icons_shape` through `snippets/carousel-nav`) choose arrows, a larger icon, a square or no background. Carousel arrows hide when nothing scrolls, and on phones, where carousels swipe.
- Product photos keep their original colors by default. With `card_image_blend` enabled, white studio backgrounds take the surface color so cut-outs and white-background shots sit evenly in a grid. Each scheme prints `--merqa-media-blend` (`multiply` when its surface is light, `normal` when dark); only product imagery (cards, gallery, quick view, cart lines, upsells, sticky bar) blends, never editorial images.
- Swatches: options named in `swatch_options` show a round swatch of the color the value names, else the value's variant image (with Swatches › Variant images on, the image first) (`snippets/swatch-color`: common color words in the theme's languages and Chinese, whole value first, then its last word). Product pages and quick view show swatches without text (the legend and tooltip carry the name); a card row shows dots only when every value resolves, otherwise names, never a mixed row. A card's own color in a combined listing is ringed inside the dot so scrolling rows never clip it.
- Collection cards in the "Card" style put the label on its own row under the image, with an arrow that leans forward on hover; nothing is laid over the photo.
- Breadcrumbs stay on one line. On phones a product's trail follows the product, since the photo opens the page (`.breadcrumb-end`). Under 48rem the menu levels above the collection fold into `…`; links give way before the current page (down to `…`), which ends in an ellipsis only when nothing else can shrink, never at zero width. Breadcrumbs follow the main menu (`snippets/breadcrumb.liquid`): the menu links above the collection, to three levels, with a menu item that only groups others as text. A product uses the first of its collections the menu links to, else its first collection, else Shop all; a collection the menu does not link to follows Home directly.
- Product cards default to a soft portrait, 7:8 (`card_image_ratio`): taller than a square photo, and it trims little from one. Square, 4:5, landscape and the original shape are settings; the Editorial preset keeps 4:5. The product page gallery defaults to the image's own shape (`media_ratio: natural`).
- Drawers: standard edge-aligned slide-over panels on desktop (`inset-block: 0`), bottom sheets on phones, using native `<dialog>` + `showModal()`.

- Quick view (`assets/quick-view.js`, loaded on demand) is compact on phones: a 5.5rem thumbnail beside the price, the options, then the quantity and Add to cart in one row (`.quick-buy`) that stays at the sheet's end. The picture follows the chosen variant; without one there is no empty frame. Titles stop at two lines, cart line titles at three on phones.
- The cart says how many items it holds beside its title (`.dialog-count`), in the drawer and on the page. After an add the drawer says so beside the title (`.cart-drawer__added`) and marks the line. A line without a picture shows the title's first letter. On phones line controls are 44px and the page's bar (`.sticky-buy[data-cart-bar]`) carries the total and Checkout until the summary's own button is in view.
- **Buying for a company** (`snippets/cart-company`, `assets/cart-company.js`, loaded only for such a buyer): a select above the lines in the drawer and first in the summary on the cart page, and above Continue shopping in an empty cart, chooses a personal order or a company location, with its payment terms, deposit and approval on one muted line. The store lists the locations and prices the cart; a refused choice goes back with the reason under the select, and Checkout and the cart's links wait for the answer. Everyone else sees nothing.
- With the on-screen keyboard open, sheets sit above it (`--merqa-keyboard`, shopping.js).
- The wishlist heart ends the row of the product's name (`.title-row`), on the product page, the featured product and cards; never on the photo and never in the purchase controls, whose quantity and buttons share one edge. Saving a product shows a notice with a link to the list and its count, for guests too. The title block's `show_wishlist` and a card's photo block (`show_wishlist`, where merchants have it) turn it off.
- The cart button names what one press adds, after its label (`data-btn-price`, Buy buttons › Show price on the button). It stays blank with volume prices and customizations, which change the amount. A long label and price stack.
- Product details fold: an `accordion` row holds text, a page and other blocks (description, specifications, metafields, app blocks). A row whose blocks have nothing to show for a product is left out.
- Every page opens with `.page-head` (one H1) and every empty page uses `.empty-state`: a sentence and one way on. Collections show two by two on phones; an odd last one takes the whole row.
- The slideshow dock is always a capsule because it holds round arrows; it does not follow `pills_border_radius` or the button radius.
- Product card swatches link to a sibling product or the first available variant in that color. When all sizes are sold out, keep the color and show its availability on the product page. If the card has no target for a value, leave it as a label.

## Plain by default

- No tracked uppercase labels and no decorative italics. An eyebrow is for a fact the heading does not say (a brand, a date); no default page, preset or sample uses one to announce the heading under it.
- Headings name what is there ("New arrivals", "About our store"). No slogans, no poetic fragments with a period, no claims on the merchant's behalf: quotes, reviews and figures in presets are prompts to fill in, never invented praise.
- A text link in a section header is underlined and has no arrow. The arrow stays where the link stands alone (slides, image with text).
- Columns of icon and text stand on the page without boxes or a heading.

## Fonts

Bundled OFL WOFF2 fonts (`latin` + `latin-ext`, no external requests): `inter` (default), `geist`, `instrument-sans`, `barlow`, `fraunces`, `newsreader`. Japanese and Arabic use system fonts.

## Utilities

```utilities
{,md:,lg:}{block,inline-block,flex,inline-flex,grid,hidden,contents}
{,md:,lg:}{flex-row,flex-col,flex-wrap,flex-1,shrink-0,grow}
{,md:,lg:}{items-start,items-center,items-end,items-stretch,justify-start,justify-center,justify-end,justify-between,self-start,self-center,self-end}
{,md:,lg:}{text-start,text-center,text-end}
{,md:,lg:}grid-cols-{1,2,3,4,5,6}
{,md:,lg:}col-span-{1,2,3,4,full}
{,md:,lg:}{p,px,py,pt,pb,ps,pe,m,mx,my,mt,mb,gap,gap-x,gap-y}-{0,1,2,3,4,5,6,8,10,12,16}
{,md:,lg:}{order-first,order-last}
{w-full,h-full,max-w-page,max-w-narrow,max-w-prose,mx-auto,min-w-0}
{bg,text,border}-{canvas,ink,surface,line,muted,accent,on-accent}
text-{success,warning,error,sale}
{,md:}text-{xs,sm,base,lg,xl,h3,h2,h1,display}
font-{heading,body,normal,medium,semibold,bold}
{uppercase,normal-case,italic,underline,no-underline,truncate,tabular-nums,text-balance,text-pretty}
rounded-{none,control,card,full}
{border,border-t,border-b,border-0}
{relative,absolute,sticky,inset-0,top-0,z-10,overflow-hidden,isolate}
{aspect-square,aspect-video,object-cover,object-contain}
{sr-only,not-sr-only}
{py,pt,pb}-section
shadow-overlay
```

## Components

- **Layout**: `.shell` (`data-width`), `.shell-narrow`, `.shell-prose`, `.section`, `.section-tight`, `.section-padding`, `.section-head` (`data-direction`, `data-align`, `--head-gap`), `.stack`, `.cluster`, `.grid-auto`, `.split`, `.bento`, `.group`, `.page-head`, `.empty-state`, `.editorial-grid` (`--col`, `--row` from `snippets/editorial-position`, `--editorial-gap`), `[data-mobile-carousel]` (a grid or editorial list that swipes on phones, `--mobile-card-size`).
- **Buttons**: `.btn`, `.btn-secondary`, `.btn-soft`, `.btn-ghost`, `.btn-sm`, `.btn-lg`, `.btn-block`, `.btn-icon`, `.icon-btn`.
- **Forms**: `.field`, `.label`, `.input`, `.select`, `.textarea`, `.hint`, `.check`, `.input-group`, `.qty`, `.pills`, `.pill`, `.form-status`.
- **Surfaces**: `.card`, `.card-outline`, `.panel`, `.divider` (reads `--divider-thickness`, `--divider-color`, `--divider-width`), `.icon-block` (reads `--icon-size`, `--icon-color`), `.notice`, `.badge`, `.badge-sale`, `.badge-solid`, `.badge-muted`, `.badge-tag`.
- **Commerce**: `.price`, `.rating`, `.stars`, `.pcard` (`.pcard-stack`, `.pcard-media`, `.pcard-alt`, `.pcard-badges`, `.pcard-actions`, `.pcard-quick`, `.pcard-body`, `.pcard-vendor`, `.pcard-title`), `.title-row`, `.wishlist-button`, `.tile`, `.line`, `.totals`.
- **Navigation & Overlays**: `.site-header`, `.nav`, `.nav-link`, `.megamenu`, `.dropdown`, `.menu-levels`, `.drawer-utility`, `.drawer-utility__row`, `.locale-menu__label`, `.locale-menu__value`, `.locale-menu__spacer`, `.breadcrumbs`, `.pagination`, `.footer-grid`, `.footer-links`, `.footer-bottom`, `<dialog class="drawer">`, `<dialog class="modal">`.

## Budget & Accessibility

- Gzip budgets: `theme.css` ≤ 35 KB; eager layout scripts ≤ 30 KB.
- WCAG 2.2 AA: visible focus rings, keyboard-operable dialogs/disclosures, 24×24px+ touch targets, 4.5:1 text contrast, RTL logical properties, reduced motion respected.

## Purchase options

`.purchase-options` groups the one-time and recurring `.purchase-choice` controls: a drawn radio, the title (with the `.purchase-saving` tag and the `.purchase-choice__meta` frequency) and the `.purchase-choice__price`. Only the selected `.purchase-repeat` opens `.purchase-details`: the `.purchase-frequency` pills (only with two or more frequencies), the `.purchase-facts` rows and one note. The `.purchase-saving` tag and a pill's `small` are the real difference from the one-time price at the chosen quantity (the plan's `one_time_unit`), in whole percent rounded down; the plan's own rate is never shown, and with nothing saved they stay hidden. Hide the signed percentage from screen readers and put the localized savings sentence beside it in a `.visually-hidden` span. Clear the sentence whenever its tag disappears. State that the first payment is due at checkout and label the later date as the estimated first renewal. Keep the quantity field visible in either mode. Subscription review uses the trusted checkout URL.
