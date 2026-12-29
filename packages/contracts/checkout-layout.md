# CheckoutLayout (`config/checkout.json`)

> **Transitional contract.** The [standalone baseline](README.md#standalone-baseline) governs data ownership, deployment and dependencies.

The theme's Checkout and accounts branding (shared by the platform checkout family and the account center) and the checkout page's content blocks. A
theme can also opt into the card layout on the trusted shell via the [checkout switch](checkout-takeover.md#which-page-checkout-serves). A theme may instead ship its own checkout page (`templates/checkout`,
`checkout-takeover.md`); then only `external_origins` below applies. The
platform page itself is Storefront's trusted shell: payment, required fields, totals
and the submit button belong to the platform and cannot be replaced, and no
theme script, layout or `content_for_header` runs there. The theme only
contributes this file and its global brand settings (`config/settings_schema.json`:
`color_schemes`, the primary button colours, the heading and body fonts and the
inputs corner radius, below). The page is drawn in the
store's brand: the form on the theme's background with plain section headings
in its heading font and the pay button at the end of the form; the order on
the theme's surface colour in a column running the full height beside it, led
by the total in the heading font. Brand colors are read from the first scheme
of a `color_schemes` setting (`background`, `text`, `surface`) when the theme
has one, otherwise from `color_background`, `color_text` and `color_surface`;
muted text, hairlines and fills are mixed from them. The accent
(Buttons › Primary button: `palette_primary_button_background`,
`palette_primary_button_text`) marks the pay button, focus rings and
the chosen shipping or payment option; the radius is `inputs_border_radius`,
clamped to 4–10 px. The theme's fonts are its
`type_heading_font` and `type_body_font` handles; a family the theme bundles
(the starter's `barlow`, `geist`, `inter`, `instrument_sans`, `fraunces`,
`newsreader`) becomes a stack led by that family with its faces from the
theme's assets, a library family its name before its fallbacks (its files
load only when Branding names it), and the theme's `logo` setting (Logo and
favicon) is the page logo at about `logo_height` × 10/3 px wide (the
header section's `logo_height` when its schema declares one, as Base does,
else the theme setting). Payment methods: one method with fields shows just its fields;
one without shows its name and the store's description; with several, the
chosen row opens its fields, the PayPal note (the button then reads Continue
to PayPal) or the store's description. Without brand settings the
accent is ink (`#1a1a1a`) on the system font. The primary button takes the
accent unless the theme sets a separate button colour: Shopify themes'
`checkout_accent_color` and `checkout_button_color` set the accent and the button
separately (button text is chosen for contrast). Branding's Typography
names font library fonts ("Typography" below).

Saved with the theme and published with it. The theme editor edits it on
its platform pages ("Editor" below): branding in the Settings
sidebar (Checkout and accounts settings), blocks in the pages' regions.

**Branding** applies when any key is set: it replaces what the theme's
settings give, key by key, and an empty or missing key keeps the theme's (as
Shopify's checkout settings, there is no override switch). It applies to the checkout, order pay,
thank-you and cart recovery pages and to the platform account center
(customer-account-pages.md), which takes all of it (as Shopify's customer
accounts take the checkout's branding): logo and its alignment, colours,
field style, fonts and radius. Colours are per surface ("Branding colours"
below); a Branding accent with no Branding button colours the button too
unless the theme's button differs from its accent.

### Theme cards

With the [theme checkout switch](checkout-takeover.md#which-page-checkout-serves) on and `theme_layout` set to `cards`, Storefront adds `merqa-co-body--cards` to the trusted shell. The checkout, order payment, thank-you and recovery pages use the same brand palette. Checkout groups the form into numbered sections and gives the summary its own card. On narrow screens the summary folds above the form and keeps the item count and amount visible. The editor refreshes the layout along with the brand. Turning the switch off restores the standard layout with the same saved content.

### Branding colours

Colours follow Shopify's checkout and accounts configuration (shopify.dev
"Checkout and Accounts Configuration API", update color settings): shared
colours, and each surface its own background and text.

| Key | Surface | Empty means |
|---|---|---|
| `colors.accent` | links, checkboxes, chosen options, focus (every surface) | the theme's accent (or the store Brand's) |
| `colors.button`, `colors.button_text` | the primary button | the accent; text derived from the button |
| `colors.control` | form fields' background | the surface's background (`field_style: filled`: a light fill of its text) |
| `colors.critical` | errors and invalid fields | `#c62828` |
| `checkout.header.background`, `.text` | checkout family header | checkout main's |
| `checkout.main.background`, `.text` | checkout family main column (form, thank-you status) | the theme's lighter tone (`color_background`/`color_surface` or the first colour scheme); the theme's text where it reads |
| `checkout.order_summary.background`, `.text` | order summary | the theme's other tone softened 48% toward main; beside an explicit main, one step off it (`shade`, below) |
| `checkout.footer.background`, `.text` | policies and privacy notice closing the main column (room around its text when its background is its own) | checkout main's |
| `customer_accounts.header.background`, `.text` | account pages' header | the cards' colour |
| `customer_accounts.main.background`, `.text` | account pages' page; its cards, sections, dialogs and menus are derived from it (Shopify's section styling: `shade`) | `#fafafa` (theme page colours do not reach the account pages) |
| `sign_in.background`, `.text`, `.accent`, `.button`, `.button_text` | sign-in page and its primary button | the account page's background when set, else the cards' colour; the shared accent and button |

Every colour is `#rrggbb` or empty. **An explicit text is honoured** as
given. **An empty text** is the colour the surface follows (main's for the
header, footer and order summary; the theme's text) when that
reads at 4.6:1 on the background, else derived from the background: white
or black, whichever contrasts more, tinted toward the background as far as
it keeps 7:1 (at most 12%). **Everything else on a surface is derived from
its background and text** (packages/go/domain/storefront/checkout/palette.go;
the shells hold no fixed neutral that should follow branding):

- secondary and subdued text: the text moved toward the background by up to
  20% and 45% while it keeps 4.6:1 on the background and on every fill and
  tint the surface draws;
- borders and dividers: 12% and 24% of the text over the background;
- fills (subdued boxes, placeholder panels, hovered rows, skeletons): 4.5%
  and 8% of the text over the background, or of the opposite extreme where
  that would leave the text under 4.6:1;
- cards and sections (`shade`): white on a light background (luminance ≥
  0.5), else the background with 25% white (middle tones) or 7% white (dark);
- fields: `colors.control` or the background (filled: 5% of the text); field
  text the surface's text where it reads on the field, else derived;
  placeholder and floating labels the field text softened as subdued text
  (at least 4.6:1); field border 28% of the field text;
- links: the accent moved toward white or black until it reads at 4.6:1;
  marks (checkboxes, chosen options, focus): the accent moved until 3:1,
  with derived text on it;
- critical, success, info and warning: the colour (critical) or the
  default hue (`#15803d`, `#1d4ed8`, `#b45309`) moved until it reads at 5:1
  on the background and on its own 12% tint;
- button text: `colors.button_text`, else derived from the button.

The brand style writes them as custom properties
`--merqa-<surface>-<role>` for the surfaces `main`, `header`, `summary`,
`footer`, `ac-header`, `ac-main`, `ac-section` (account cards and sections)
and `signin`, roles `bg`, `text`, `text-2`, `subdued`, `border`,
`border-strong`, `fill`, `fill-2`, `field`, `field-text`, `field-border`,
`placeholder`, `link`, `accent`, `accent-text`, `critical`, `success`,
`info`, `warning`, `button`, `button-text`, `blend`; the general
`--merqa-bg`, `--merqa-text`, `--merqa-accent` … stay for other platform pages. All of
it is in the page's one brand `<style>`, so the editor's in-place refresh
(swapping that style's text) recolours every surface.

The page header shows the Branding logo at its `logo_width` (default 120),
aligned by `logo_position` (left; center; right, with the cart link or the
account navigation at the start), when set; otherwise the theme's logo: its `logo` theme setting (Logo and
favicon) at `logo_height` × 10/3 (default 120), the height being the header
section's (its saved value or its default) when its schema declares
`logo_height`, else the theme setting's; otherwise the store's Brand logo
at 120, otherwise the shop name. The checkout-family pages (checkout, order
pay, thank-you, cart recovery) and the account shell fit that width into a
240×44 box with the image's aspect kept, so a wide logo is at most 240 wide
and a tall or square one at most 44 high.

**Blocks.** Seven places take up to three blocks each (Shopify's limit of
app blocks per area), shown in order. They are every place Shopify's
checkout and accounts editor takes blocks (shopify.dev UI extension targets
`purchase.checkout.block.render`, placements `INFORMATION`, `DELIVERY`,
`PAYMENT` and `ORDER_SUMMARY`; `purchase.thank-you.block.render`,
`ORDER_STATUS` and `ORDER_SUMMARY`; `customer-account.order-status.block.render`);
ours are native content blocks, not app blocks:

| Key | Page, section | Shown | Preview ids |
|---|---|---|---|
| `checkout_information` | Checkout, Information | above the form (before the contact details) | `checkout_information` |
| `checkout_shipping` | Checkout, Shipping | under the shipping methods (when the order needs shipping) | `shipping` |
| `checkout_payment` | Checkout, Payment | under the pay button | `checkout_payment` |
| `checkout_order_summary` | Checkout, Order summary | under the totals | `summary` |
| `thank_you_order_status` | Thank you, Order status | above the status | `thank_you_order_status` |
| `thank_you_order_summary` | Thank you, Order summary | under the totals | `summary` |
| `order_status` | Customer accounts Order status page, Order status | above the status (customer-account-pages.md) | `order_status` |

Every block is **static content**, Shopify's Checkout Blocks "Static
content" block (help.shopify.com, Checkout Blocks › Static content: a Title,
a Description with basic formatting, a Content type such as plain text,
warning banner, border box or subdued box, and Show collapsible): `heading`
(the title), `content` (the description: rich text whose links pick a page,
product or collection of the store or take an https address, as the theme's
`richtext` setting), `style` (`plain_text`, the default; `warning_banner`;
`border_box`; `subdued_box`) and `collapsible` (the description folds under
the title; a block without a title shows open). `disabled` hides a block and
keeps it (the editor's eye). There is no separate link block: links are
inline in the description.

**Description HTML.** The server sanitizes `content` before any page sees
it (engine `theme.SanitizeCheckoutHTML`): only `p`, `br`, `strong`, `b`,
`em`, `i`, `u`, `ul`, `ol`, `li` and `a` stay, with no attributes except a
link's `href`, which must be a store path (not `//`) or an `https://`
address (else the link is unwrapped to its text); other elements are dropped
with their text kept, the content of `script`, `style`, `iframe` and similar
elements and comments are dropped, text is escaped, nesting is capped and
every element is closed in order. The pages receive every place's blocks
already converted and sanitized (`blocks` in the checkout and thank-you
page data, `order_status_blocks` in the account center's), and the shells
draw `content` as HTML trusting only that page data, never the file; links
open in a new tab so the checkout stays open. There is no badges block:
Shopify's checkout has none (trust content comes from apps). The Payment section's title is followed
by fixed page text, "Payments are encrypted and processed securely." (as
Shopify's "All transactions are secure and encrypted."), not a block. The
editor saves a block while it is being filled in; the pages show only
complete ones (a title, or description text) that are not hidden. The checkout
footer lists the store's policy pages (WooCommerce's refund, privacy, terms
and shipping pages), which have no setting here.

## Format

```json
{
  "branding": {
    "logo": {"kind": "image", "id": "12"}, "logo_width": 140, "logo_position": "center",
    "colors": {"accent": "#0b5cff", "button": "#111111", "critical": "#b00020"},
    "checkout": {"main": {"background": "#fafaf7"}, "order_summary": {"background": "#f0efe9"}},
    "customer_accounts": {"header": {"background": "#1c312b"}},
    "sign_in": {"background": "#fafaf7"},
    "heading_font": "playfair_display_n7", "body_font": "inter_n4", "field_style": "filled", "corner_radius": 7
  },
  "blocks": {
    "checkout_information": [{"type": "static_content", "heading": "Holiday shipping", "content": "<p>Order by <strong>Dec 18</strong> for delivery before the 24th.</p>", "style": "warning_banner"}],
    "checkout_payment": [{"type": "static_content", "heading": "Questions?", "content": "<p><a href=\"/pages/contact\">Contact us</a></p>", "style": "subdued_box", "collapsible": true}],
    "order_status": [{"type": "static_content", "content": "<p>Returns are free for 30 days.</p>"}]
  },
  "external_origins": ["https://widget.example.com"]
}
```

| Key | Type | Default | Meaning |
|---|---|---|---|
| `branding.logo` | image reference | none | Header logo instead of the theme header's |
| `branding.logo_width` | integer 40–240 | 120 | Width of the Branding logo (with a logo only) |
| `branding.logo_position` | `left` \| `center` \| `right` | `left` | Logo alignment in the checkout-family and account headers |
| `branding.colors.{accent,button,button_text,control,critical}` | `#rrggbb` | followed or derived | Shared colours ("Branding colours") |
| `branding.checkout.{header,main,order_summary,footer}.{background,text}` | `#rrggbb` | followed or derived | Checkout family surfaces |
| `branding.customer_accounts.{header,main}.{background,text}` | `#rrggbb` | followed or derived | Account pages' surfaces; cards and sections derive from main |
| `branding.sign_in.{background,text,accent,button,button_text}` | `#rrggbb` | followed or derived | Sign-in page |
| `branding.field_style` | `outlined` \| `filled` | `outlined` | Fields on the surface colour, or with a light fill (when `colors.control` is empty) |
| `branding.heading_font`, `body_font` | a font library handle as `font_picker` saves it (`<family>_<n\|i><weight/100>`, e.g. `inter_n4`, `custom_brand_sans_i4`, `sans-serif_n4`) | theme's | Headings (page titles, section headings, the total) and body text in that family ("Typography" below) |
| `branding.corner_radius` | integer 4–10 | theme's `inputs_border_radius` | Corner radius in px (not offered by the editor; kept when it writes the file) |
| `blocks` | object: `checkout_information`, `checkout_shipping`, `checkout_payment`, `checkout_order_summary`, `thank_you_order_status`, `thank_you_order_summary`, `order_status` → at most 3 blocks each | `{}` | `static_content`: `heading` ≤80 characters, `content` ≤2000 characters of HTML (sanitized when shown, above), `style` `plain_text` \| `warning_banner` \| `border_box` \| `subdued_box`, `collapsible` boolean; any block may set `disabled` (hidden) |
| `external_origins` | array of at most 10 distinct strings | `[]` | Only for a theme's own checkout page (`checkout-takeover.md`): the third-party origins its scripts, requests and frames may load from — exact `https://host[:port]`, lower case, no path or wildcard. The platform page ignores it. The theme editor keeps it when it writes the file. |

The editor writes every block place's key. An edit that
changes nothing the file means (a field reporting the value it already
shows) leaves the file as saved, so opening or clicking through the pages
never leaves unsaved changes.

Every key is optional. Unknown keys, unknown block targets, types or
content types, fields of another block type, wrong
types, non-hex colours, an unknown font, logo references that are
not images, unsafe link urls and values over the limits are refused when the
theme is saved (engine theme
validation), so a published theme always holds a valid file. Storefront
reads the file with the same rules and uses the defaults when it is missing
or unreadable; the page never fails because of it.

### Typography

As Shopify's checkout typography (Headings and Body pick from the Shopify
font library, saved as font handles such as `assistant_n4`), Branding's
fonts are font library handles: platform families,
the store's uploaded fonts (`custom_…`) and the system families
(`sans-serif`, `serif`, `monospace`). Storefront loads the families the
two keys name from the store's font library, with the theme pages' font
loading, for the checkout family and the account center; the family's name
leads the stack, followed by its fallback. The nonce'd brand style declares
`@font-face` rules for the chosen style at the weights the pages draw
(400–700) and the handle's own weight, every subset, so browsers fetch only
the files a page uses. Only files at an `https://` address on a plain host
or a same-origin path, in WOFF2 or WOFF, with a plain `unicode-range`, are
declared; a family name that is not plain words is declared under a name
made from its handle. The checkout and account pages' CSP has `font-src
'self' https: data:`; `merqa theme dev` previews on live data allow
`https:` font files too (the editor refreshes these pages in place, under
the first load's policy, so a font picked later must already be allowed),
and `'self'` only on sample data. A family the library cannot give keeps the theme's font, except a
family the theme bundles (the starter's, as handles: `inter_n4`,
`fraunces_n7` …), which uses the theme's files; that is also what sample
data previews show. A system family is its stack, with no file. Weights in
the pages stay their own (regular text, semibold headings), as Shopify's
font groups carry base and bold weights apart from the family.

## Field editor and visibility

The order and visibility of WooCommerce's additional checkout fields (the
Additional Checkout Fields API) are **store settings**, not theme settings,
as Shopify keeps customer information fields under Settings › Checkout:
switching themes does not change the checkout's fields. Admin edits them in
Settings › Checkout › Checkout fields; they are stored in the Woo option
`merqa_checkout_field_layout` = `{order, hidden}`, each at most 40 distinct ids
of 1–200 bytes (ids Woo does not register now are kept).

- Admin API: `GET /api/v1/checkout-fields` answers `fields` (key, label,
  type, location, required, hidden, conditional; no customer values or
  payment credentials), `order` and `hidden`; `PUT /api/v1/checkout-fields`
  with `{order, hidden}` saves them (422 for anything outside the limits,
  nothing saved). Both under the current store, `settings.manage`, private
  and no-store. The save is audited with the counts only.
- Bridge: `POST /admin/checkout/fields` and `/admin/checkout/fields/save`
  (bridge-api); `/storefront/checkout/form` applies the arrangement: within
  each location (contact, address, order) listed fields come first in that
  order and the rest keep Woo's order; listed fields that are optional and
  not conditional come back `hidden: true`. Core fields cannot be reordered
  or hidden. Required or conditional definitions always override hiding;
  Woo's own hidden definitions remain authoritative. Woo validates
  submission.

The Admin dialog orders fields within their section with up and down
buttons and shows a switch for each eligible field; required, conditional
and Woo-hidden fields say why their visibility is locked. A catalog that
fails to load leaves the saved settings intact. (The theme-scoped
`GET /api/v1/themes/{theme_id}/checkout-fields` and the CLI's developer
`/checkout-fields`, which served the old editor panel, are removed.)

## Editor

The theme editor's page picker has a group, **Checkout and accounts**, with
the pages of Shopify's page selector in its order (help.shopify.com
"Checkout editor"): Checkout and Thank you, then the customer accounts pages
Order status, Orders, Profile and Sign-in (customer-account-pages.md). Admin
links name a page with `?page=<id>`: `checkout`, `thank_you`, `order` (Order
status), `orders`, `profile`, `sign_in`; the older `?panel=checkout` and
`?panel=accounts` open Checkout and Orders. A page whose theme template takes
it over (`templates/checkout`, `templates/thank-you`, `customers/app` as
JSON) is edited as that template instead. A platform page previews its
sample (`/checkout`, `/checkouts/thank-you?key=merqa_preview`,
`/account/orders/10002`, `/account/orders`, `/account/profile`,
`/account/login?__merqa_scenario=signed-out`), loading the address into the
preview frame (a page that failed to load has no bridge to navigate it).

As in Shopify's editor, the left rail's two tools are the Sections and
Settings sidebars. Hosted checkout also exposes optional [plain-text app
notices](app-placements.md), independent of saved static content. Render them
as text. The API exposes no payment credentials or form controls.
**Sections** lists the page's sections in page order with the theme
outline's rows, named after the parts Shopify's extension targets and
branding name (shopify.dev checkout and customer account UI extension
targets; Branding API `header`, `main`, `orderSummary`, `footer`):

| Page | Sections (⊕ = takes blocks) |
|---|---|
| Checkout | Header, Information ⊕, Shipping ⊕, Payment ⊕, Order summary ⊕, Footer |
| Thank you | Header, Order status ⊕, Customer information, Order summary ⊕, Footer |
| Order status | Header, Order status ⊕, Order details, Order summary |
| Orders | Header, Orders |
| Profile | Header, Customer information, Addresses |
| Sign-in | Main |

A section that takes blocks has a chevron and lists its blocks one level in,
each named as a theme block is (its title or description text, else **Static
content**): **⊕ Add block** (Static content, as Shopify's Add block menu
names it), drag and drop within the section, and on each row the theme
outline's actions: the eye (hide or show), remove, and the … menu
(Duplicate while the place has room, Hide, Move up, Move down, Remove
block), with the theme's shortcuts (⌘D, ⌘⇧H, Alt+↑/↓, ⌫). **Settings** (the paintbrush) opens **Checkout
and accounts** settings in the left panel: one scrolling list, as Shopify's
checkout Settings sidebar, of groups under foldable headings in Shopify's
order, mirroring the surfaces: Logo (Image, Width, Alignment
left/center/right), Header, Main, Order summary and Footer (each Background
and Text: `checkout.<surface>`), Accent and buttons (Accent, Button, Button
text: `colors`), Input fields (Transparent: on is `field_style` outlined,
off is filled; Background: `colors.control`; Error: `colors.critical`),
Typography (Headings, Body: the font picker theme typography uses, Clear for
the theme's font), Customer accounts (Header background, Header text,
Background, Text: `customer_accounts`) and Sign-in (Background, Text,
Accent, Button, Button text: `sign_in`); one level, the theme's setting
fields. A colour field may be empty (it follows or is derived); its
placeholder shows the value it takes ("Auto · #e7e3e3", with that swatch)
where the branding decides it, else "Theme" or "Auto". Shopify's Color palette, Checkout layout, Address
autocompletion and Order actions groups have no keys here (one checkout
layout; no address autocompletion; the account center always offers Buy
again); the corner radius a file holds is kept but not offered (Shopify's
editor has none). The sections' notes point at the
groups that style them: the checkout Header at Logo and Header, its
Information, Shipping and Payment at Main, Accent and buttons, Input fields
and Typography, Order summary at Order summary (and Input fields on the
checkout), Footer at Footer; the account pages at Customer accounts, Accent
and buttons and Typography (Profile also Input fields), their Header at Logo
and Customer accounts; Sign-in at Logo, Sign-in and Input fields. The right panel works as on theme pages and uses
the theme inspector's own header (inspector/InspectorHead.tsx): with
nothing selected it says to select a section; a selected section shows its
name and says what it shows (no count and no Add block: as on a theme
section's panel, blocks are added in the Sections list); the account pages'
Header also sets the navigation menu; a block shows Back, the section's
name as the breadcrumb, **Static content** as the title, the eye and the …
menu (Duplicate, Move up, Move down, Remove block, with their shortcuts),
the theme's Hidden notice when hidden, and its settings through the theme's
settings form in the order of Shopify's Block settings: Content type, Show
collapsible, Title, Description (the theme's `richtext` field: bold,
italic, underline, lists, and links through the theme's link picker). There
is no button at the bottom of the panel.

In an editor preview the trusted shells mark sections `data-merqa-section="<id>"`
(checkout: `header`, `checkout_information` on the contact details,
`shipping` on the delivery and shipping method, `checkout_payment` on the
payment, `summary`, `footer`; thank you: `header`, `thank_you_order_status`
on the status, `customer_information` on the order's details, `summary`,
`footer`; account pages: `header`, and on the order page `order_status`) and blocks
`data-merqa-block="<section>:<index>"` (the section's preview id from the
Blocks table, so `shipping:0` and `summary:0`). In Admin previews and under
`merqa theme dev` alike the shells load the shared editor bridge, which talks
to the editor for them over its port (protocol 3): it
answers `select`, `hover` and `viewport`, reports hovers and, in edit mode,
clicks on marked elements as `selected` instead of acting, says `ready` again
when a shell routes inside itself (the account center's pages), and follows
`navigate`. The shells hold no editor messaging of their own. A page refresh
never reloads a shell or merges fresh HTML into it (either would put its
loading skeleton back on screen): the bridge calls the shell's
`window.__merqaShellRefresh(url)` with the overlay sequence in url (`__merqa_seq` in
Admin previews, the bridge's sequence parameter under `merqa theme dev`); the
shell fetches that page (retried while the preview answers 409), takes the
nonce'd brand style's rules, the header's class and shop link, and the page
config from the answer and re-renders in place (form values, selection and
scroll stay), and the bridge answers `page-refreshed` with the sequence. Only
when that fails is the page reloaded. A section without blocks draws nothing for them; it is selected
through its own mark.

The order summary reads the per-unit historical price from the cart item when supplied. Its localized label describes the prior selling price of one unit. The charged line total and the amount submitted with the order continue to come from Woo.

Unit prices use the shopper-visible offer, in market minor units. Optional `unit_price` has `amount`, `reference` (a measurement label such as “kg” or “100 g”) and `varies` for a variable summary. Selectable variants carry their own amount. Compare offers sharing a reference and show “from” for different amounts. For incompatible references use the unit price associated with the minimum selling offer. A missing measurement or disabled market setting omits the disclosure. Cart lines use the selected item before separately allocated coupon discounts.

Optional `tax_shipping_notice` exposes the displayed amount’s tax basis (`included`, `excluded` or `final` when Woo does not charge tax on the offer) and shipping (`calculated` for shippable goods, `none` otherwise). The translated shipping charge notice links to `shipping_url` when the merchant’s selected shipping information page is public. Otherwise show the notice as text. For a basket line the amount shown before the separate tax line is tax-exclusive. Rates, thresholds and available methods come from checkout.

Optional `delivery_time` is a plain-text merchant promise, e.g. `{"text":"2–4 Werktage","varies":false}`. A variable summary returns `{"varies":true}` when its offers differ. Themes translate the label and variant-selection prompt. A public page uses the sole country served by its storefront or the destination-independent promise. A cart reads the customer’s shipping country. At a multi-country storefront, country-only promises may be listed with their country codes until the address is known. Missing merchant data yields no invented period.

## Paid order button

Admin GET /api/v1/markets returns the optional explicit market settings `checkout_button: {enabled?, labels?}` and a separate derived `effective_checkout_button: {enabled, labels}` for the resolved market languages. PUT uses the existing versioned market list. Omitting checkout_button preserves it, supplying it replaces the whole button setting, and {} resets it. An echoed effective_checkout_button is ignored. All editions support the setting. The platform stores the override in store_markets.markets and delivers it in the existing per-store runtime copy. An eligible storefront defaults on when it serves an EU/EEA or Swiss destination, including through an active shipping-only child. The storefront that owns the checkout URL controls its button. The explicit label for an exact WordPress locale wins over the merchant's base-language label, then the official base-language default, then the English fallback. Only the merchant's legal-button editor may supply alternative wording. The merchant is responsible for its meaning.

GET checkout and all checkout refreshes return the optional `data.order_button_label` as the sole text on a paid placement control, including offline payments, provider redirects and the theme payment element. Example: `{"data":{"order_button_label":"zahlungspflichtig bestellen", ...}}`. Free orders keep the normal free-order label. A settings or amount change seen during the final refresh requires another press: the platform page and the payment element stop before collecting payment and say beside the button what changed (`checkout.total_changed`, `checkout.button_changed`), with focus on the button. The mobile shortcut is hidden when the resolved button is present. Existing-order payment and recovery do not place an order.

## Merchant acknowledgements

A versioned market save can replace `checkout_acknowledgements` with an ordered list (maximum 10). Omit it to preserve, send [] to clear. Each definition has a unique stable id, required flag, digital_only flag, merchant source text, optional locale translations and an ordered list of zero to four policy types (terms, privacy, returns, shipping). Neutral initial state is no boxes. The source text is the final fallback after exact and base-language merchant translations. A digital-only box is applicable when any Woo cart product or selected variation is downloadable, including mixed carts. Virtual-only services do not imply digital content. The checkout belongs to the storefront market and locale in the verified context. An active shipping-only region shares its storefront and cannot save separate checkout settings. Admin links that region to its owning storefront editor.

Example market field: `"checkout_acknowledgements":[{"id":"terms","required":true,"digital_only":false,"text":"I have read the terms.","translations":{"de":"Ich habe die Bedingungen gelesen."},"policies":["terms"]}]`.

GET checkout and address/shipping refreshes expose applicable `acknowledgements: [{id, required, text, links:[{type,title,url}], proof}]`. Render text and the accompanying links in supplied order as one accessible label. Start unchecked. POST checkout takes `accepted_acknowledgements: ["<proof>", ...]` for checked boxes only. Woo computes the current display from its applied market settings, public policy pages and actual cart. The proof binds the store, market, locale, id, scope, text, resolved links and the stored localized page content of each linked policy. Each required checkbox must have its current proof. A fresh submit missing one returns 422 acknowledgement_required before payment. Refresh checkout, clear changed selections and allow another press. Obsolete optional selections are ignored. Express methods must use the same submit and admission. Already-placed order settlement/status, order-pay and staff order creation do not solicit a new acknowledgement.

Woo records an immutable entry per accepted proof on the order, with the market's id and its name at placement (`market_name`), so the order page names a market renamed or deleted since; entries recorded before the name was kept have only the id. Replaying a successful checkout leaves it alone. If Woo reuses an order after a declined payment, a genuinely new acceptance may add its own entry and keeps the earlier timestamp and text. Existing orders expose no invented history.

## Policy links beside placement

All editions accept the optional market object `checkout_policies`. For example, `{"links":["terms","returns"],"introductions":{"de":"Dokumente zur Bestellung"}}`. Its ordered links select existing Settings › Policies pages (terms, returns, privacy or shipping). An omitted links field resolves to terms, returns and privacy for EU/EEA/Swiss destinations and an empty list elsewhere. An explicit empty list hides all links. Locale introductions use exact then base language, defaulting to an empty string. Omit the object on PUT to preserve, send {} to reset. The separately returned `effective_checkout_policies` has the resolved ordered types and introductions by market language. Echoing it never stores a choice.

Checkout and its refreshes expose optional `policy_introduction` and `policy_links: [{type,title,url}]`. Display them as plain text and storefront-relative links near the final summary. The assigned, published, password-free pages supply their titles and URLs in the checkout context. An absent or unavailable policy contributes no link and never prevents checkout. Merchants author the withdrawal instructions on their selected returns page.

## Final review immediately before placement

The current hosted checkout shows item names, quantities, variation options, discounts, shipping, tax and total in a separate summary. It can collapse on mobile. The theme payment element shows the amount on or beside the control. Neither position supplies a guaranteed adjacent, expanded final review.

An optional boolean `checkout_policies.show_summary` explicitly changes the geographic default (on for EU/EEA/Swiss storefronts). GET markets returns the resolved `effective_checkout_policies.show_summary`. GET checkout and refreshes return `show_final_summary: true` when the client must place an expanded summary immediately before the placing control. Show links, acknowledgement controls and other checkout content before this final review. Keep promotions, additional blocks, express shortcuts and unrelated navigation out of the space between it and the placing control. This applies on desktop, mobile and theme takeover. On a phone the platform page and the element draw the review compact directly above the button: item names, quantities, prices and every total stay visible, characteristics, delivery time and subscription term open in place (`checkout.show_details`). A change of market or shipping destination refreshes the complete projection.

Use checkout.cart.items with their existing names, variants, customizations and quantities. Optional `characteristics` is Woo's localized merchant short description, as plain text. Merchants use the short description for product-specific characteristics, commitments and cancellation conditions where applicable. `delivery_time: {text?, varies}` takes the pricing milestone's resolved cart-line delivery promise; absence means the store supplied none. Shipping rate delivery/transit time is separate. When Woo Subscriptions supplies a complete schedule, `subscription: {billing_period,billing_interval,subscription_length,trial_period?,trial_length?}` carries its own units and length, with zero length for an ongoing subscription. A billing interval is not evidence of a minimum commitment. Shopper confirmation of a positive recurring price still uses the protected button when nothing is due today. Staff orders and automatic renewals are outside interactive placement.

Display the authoritative shipping_total, tax_total, total and currency. Checkout additionally exposes `fees: [{name,total,tax}]` in signed minor units, with each fee total excluding its tax. All charges are already reflected in the final total. These fields never change pricing or recalculate a payment.
