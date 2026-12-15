# Storefront SEO files: robots.txt and sitemaps (v1)

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

The platform, not WordPress, publishes the files crawlers read (PRD FR-02, FR-16; architecture "SEO 与 feed"). Merchants can deactivate their WordPress sitemap plugins. Products reach ad platforms by product feed links the merchant pastes into each platform's back office (docs/plan/2026-11-30-product-feeds.md); the earlier Merchant API push is deleted. Every address in these files comes from the Bridge in the market language's context, the same way pages build their canonical and hreflang links, so the files and the pages never disagree.

## Addresses

| Address | Content type | Content |
|---|---|---|
| `/robots.txt` | `text/plain` | See below. |
| `/sitemap.xml` | `application/xml` | Sitemap index: for every storefront market language prefix that lives on the requested host (shipping-only markets have none, `market-inheritance.md`; see Hosts) (`""` for a store without markets) and every non-empty kind, one entry per page: `<origin><prefix>/sitemap_<kind>_<n>.xml`. |
| `<prefix>/sitemap_<kind>_<n>.xml` | `application/xml` | One page (at most 500) of `<url><loc>…</loc><lastmod>…</lastmod></url>` for that market language. `lastmod` is UTC and is left out when WordPress keeps no modification time. |

Kinds, in index order: `pages` (home, shop, blog pages and other public pages), `products`, `collections`, `articles`, `objects` (online-store metaobject entries with a public page, `custom-data.md`).

Unknown kinds, page `0`, pages past the end, a page of a market language that lives on another host, and a Bridge that predates these files answer `404`; other `.xml` names are ordinary storefront paths.

### Hosts (2026-11-29)

Each indexable host publishes only the market languages that live on it, so a crawler never finds another host's sitemaps or paths in a host's files and every host can be submitted on its own:

- a market with a verified domain (`markets-automation.md` "Market domains") lives on that domain;
- every other market lives with the primary market: on the primary market's domain when it has one, else on the store's primary domain (`custom-domains.md`; any host that is no market's domain, since other hosts redirect to the primary before reaching these files).

A store without market domains is unchanged: everything lives on the primary domain. A host on which no market lives lists an empty index.

### robots.txt

For each market language prefix on the current host, robots.txt excludes the cart, checkout, account and search paths. The internal asset prefix is excluded once per host. The sitemap uses the current store origin.

```
User-agent: *
Disallow: /cart
Disallow: /checkout
Disallow: /checkouts/
Disallow: /account
Disallow: /search
Disallow: /fr/cart
…
Disallow: /__merqa/

Sitemap: <origin>/sitemap.xml
```

On a protected SaaS platform subdomain, a platform subdomain that aliases a primary custom domain, or a preview host, robots.txt disallows crawling and omits the sitemap without calling Bridge. On a protected SaaS platform subdomain, the sitemap index and sitemap pages are unavailable even after entering the password.

## What is listed

The same rules as the public pages (architecture §5.1, collections boundary):

- products: published, no password, allowed by the market's catalog, visibility not "hidden" (search-only products open by address, so they are listed), and in stock while the store hides out-of-stock items;
- categories: retired; no category sitemap or archive links (legacy Bridge count is zero);
- collections: `merqa_collection` terms marked storefront-visible;
- published pages, blogs and articles with a published parent blog, each under its own URL prefix;
- `pages` always starts with the home page, then Woo's shop page and the posts page when they exist.

## Caching and failure

Responses are `Cache-Control: public, max-age=0, s-maxage=3600` with `Cache-Tag: store:<store id>`; behind the Edge the origin guard shortens this to 60 seconds, so changes in WordPress reach crawlers within a minute without per-product purges. The protected SaaS platform subdomain and a platform host that aliases a primary custom domain add `X-Robots-Tag: noindex`.

A sitemap page is one Bridge call of at most 500 entries, so large catalogs cost one bounded call per crawled page. When the Bridge fails the response is `503` with `Retry-After`, not cached.

Homepage title and description overrides follow the `storefront` group in [commerce-settings.md](commerce-settings.md). They affect only the index route; robots/sitemap and product/page SEO retain their current rules.

## Page titles and descriptions

Every page render sets two Liquid globals, `page_title` and `page_description` (plain text). The starter layout turns them into the head, escaped:

```liquid
<title>{% if page_title != blank %}{{ page_title | escape }} &ndash; {% endif %}{{ shop.name | escape }}</title>
<meta name="description" content="{{ page_description | escape }}">          {%- comment -%} only when not blank {%- endcomment -%}
<meta property="og:title" content="{{ page_title | default: shop.name | escape }}">
<meta property="og:description" content="{{ page_description | escape }}">   {%- comment -%} only when not blank {%- endcomment -%}
```

Products, pages, blog posts, blogs, collections and online-store metaobject entries have a merchant search title and meta description (Admin "Search engine listing"). The Bridge page data carries the *effective* value as `seo_title` / `seo_description`, and the storefront maps it unchanged. Fallbacks when the merchant leaves a field empty are below. The Admin preview applies the same rules to its own plain-text conversion, so it can differ from the storefront on markup the Bridge strips differently (shortcodes, embedded elements, adjacent inline tags) and, for blog posts without a manual excerpt, it cuts the body at 160 characters where the storefront uses the first 55 words:

| Route | `page_title` | `page_description` |
|---|---|---|
| product | override, else product name | override, else the description as plain text, first 160 characters |
| page | override, else page title | override, else the page content as plain text, first 160 characters |
| article (blog post) | override, else post title | override, else the excerpt (manual, else the first 55 words) |
| blog | override, else blog title | override, else none |
| collection | override, else collection title | override, else the description as plain text, first 160 characters |
| metaobject | override, else display name | override, else none |
| index | homepage title override, else none (the layout shows the store name) | homepage description override, else the store tagline |
| search | `Search` | none |
| all products (`/collections/all`) | shop page title | none |

Plain text: tags become spaces, entities are decoded, whitespace collapses to single spaces. Overrides are stored in Woo meta `_merqa_seo_title` / `_merqa_seo_description` (post meta for products, pages, blogs and posts; term meta for `merqa_collection`); content overrides are at most 70 and 320 characters on one line. Third-party plugin values are never read at render time. Merchants can copy supported values once through [SEO import](imports.md). In another market language the source-language override is not used: products use their translated SEO fields, other resources the fallback from their translated text. A Bridge that predates `seo_title` / `seo_description` on pages, posts, blogs and collections leaves the title (and the post excerpt) fallback.

## Product structured data (2026-11-23)

`{{ product | structured_data }}` prints one `<script type="application/ld+json">` schema.org `Product` node (Shopify's behaviour); any other value keeps the plain JSON output. The Base starter theme (1.3.0) prints it once in `main-product`; a theme printing its own Product JSON-LD should not also use the filter.

- `@id` is the product's absolute URL + `#product` (so other nodes can refer to it), `url`, `name` (plain text), up to five absolute `image` URLs, `description` (plain text, ≤5,000 characters), `sku`, `brand` (vendor), and `offers`: an `Offer` (`price`, `priceCurrency` of the shop, `availability`) or, when variant prices differ, an `AggregateOffer` (`lowPrice`, `highPrice`). Prices are the drop's minor units in the shop's currency decimals.
- Ratings (Google review snippets): reviews are built into the store (product-reviews.md "Built-in reviews"), so no app or scope decides this; the rating is printed whenever the product has approved reviews: `aggregateRating` (`ratingValue` = Woo's approved average to one decimal, `reviewCount` = Woo's approved review count, the numbers the star rating shows, `bestRating` 5, `worstRating` 1) and at most five `review` items taken from the approved public reviews the page already carries (`product.reviews.items`: author, rating, text, title, date). Pending, spam or trashed reviews are never part of it. The app's blocks print no JSON-LD of their own, so a page never has a second Product node.
- Text is JSON-encoded with `<`, `>` and `&` escaped, so product or review text cannot end the script element.
