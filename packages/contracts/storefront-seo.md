# Storefront SEO files: robots.txt and sitemaps (v1)

> **Transitional contract.** The [standalone baseline](README.md#standalone-baseline) governs data ownership, deployment and dependencies.

The storefront generates crawler files from the same localized URLs used for canonical and hreflang links. Merchants submit [product feed links](product-feeds.md) to advertising platforms.

## Addresses

| Address | Content type | Content |
|---|---|---|
| `/robots.txt` | `text/plain` | See below. |
| `/sitemap.xml` | `application/xml` | Sitemap index: for every storefront market language prefix that lives on the requested host (shipping-only markets have none, `market-inheritance.md`; see Hosts) (`""` for a store without markets) and every non-empty kind, one entry per page: `<origin><prefix>/sitemap_<kind>_<n>.xml`. |
| `<prefix>/sitemap_<kind>_<n>.xml` | `application/xml` | One page (at most 500) of `<url><loc>…</loc><lastmod>…</lastmod></url>` for that market language. `lastmod` is UTC and is left out when the entry has no modification time. |

The native index lists `pages` (home and published pages), `products`, `collections` and `articles` (blogs and their published articles), in that order. The `objects` kind is reserved. Public data access alone cannot establish whether the active theme renders an object page.

Unknown kinds, page zero, pages past the end and pages belonging to a different host return 404.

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

On any password-protected storefront, redirecting host or preview host, robots.txt disallows crawling and omits the sitemap without reading the catalog. Admitting a visitor does not change this policy. On a protected SaaS platform subdomain, the sitemap index and sitemap pages are unavailable even after entering the password.

## What is listed

The native reader applies market catalog membership **before** counting and paging products. An active online-store product needs a slug and at least one listing in the market. A simple product needs a usable regular or sale price. A variable product needs a published variant admitted by at least one applicable catalog, or any published variant when unrestricted. A published unpriced variant can remain selectable. Sold-out products remain listed when their detail page remains public.

Collections must be storefront-visible. Published articles require a published parent blog. The pages sitemap starts with the market home page.

## Canonical and language links

The canonical URL retains a listing's page number above one and drops tracking, filter, sort and variant parameters. Each target market resolves the original resource slug independently, including both segments of an article. The language selector uses the same resource destinations as the head. Product targets must admit at least one published variant or the simple product. Descendant markets take precedence for duplicate language and country labels. The primary language supplies `x-default` when visible.

Base emits language links through `content_for_header` when there are at least two market languages. Pages after the first omit these links because the target market may have fewer pages. A missing page returns 404 with `X-Robots-Tag: noindex` and no canonical binding. Base also emits a robots meta directive. Theme previews omit the canonical and page image bindings and language links.

## Caching and failure

Responses are `Cache-Control: public, max-age=0, s-maxage=3600` with `Cache-Tag: store:<store id>`; behind the Edge the origin guard shortens this to 60 seconds, so catalog changes reach crawlers within a minute without per-product purges. The protected SaaS platform subdomain and a platform host that aliases a primary custom domain add `X-Robots-Tag: noindex`.

Each sitemap page reads at most 500 entries in a single database snapshot. An unavailable catalog returns a non-cacheable 503 with `Retry-After`.

Homepage title and description overrides follow the `storefront` group in [commerce-settings.md](commerce-settings.md). They affect only the index route; robots/sitemap and product/page SEO retain their current rules.

## Page titles and descriptions

Every page render sets two Liquid globals, `page_title` and `page_description` (plain text). The starter layout turns them into the head, escaped:

```liquid
<title>{% if page_title != blank %}{{ page_title | escape }} &ndash; {% endif %}{{ shop.name | escape }}</title>
<meta name="description" content="{{ page_description | escape }}">          {%- comment -%} only when not blank {%- endcomment -%}
<meta property="og:title" content="{{ page_title | default: shop.name | escape }}">
<meta property="og:description" content="{{ page_description | escape }}">   {%- comment -%} only when not blank {%- endcomment -%}
```

The native reader uses search overrides for the requested locale. Stored source overrides only apply in the primary language. Otherwise the title and summary come from the localized resource, using the ordinary content fallback chain.

| Route | `page_title` | `page_description` |
|---|---|---|
| product | override, else product name | override, else the description as plain text, first 160 characters |
| page | override, else page title | override, else the page content as plain text, first 160 characters |
| article (blog post) | override, else post title | override, else a plain-text excerpt or body summary (up to 160 characters) |
| blog | override, else blog title | override, else none |
| collection | override, else collection title | override, else the description as plain text, first 160 characters |
| metaobject | override, else display name | override, else none |
| index | homepage title override, else none (the layout shows the store name) | homepage description override, else the store tagline |
| search | `Search` | none |
| all products (`/collections/all`) | shop page title | none |

Generated summaries separate adjacent text nodes, decode entities once, collapse whitespace and stop at 160 Unicode characters. Script, style, template and noscript content is skipped.

## Base metadata (2.18.15)

Base renders canonical and Open Graph URLs from `canonical_url`. The `page_image` binding supplies the first product image, collection cover or article cover with an absolute URL. Base falls back to the configured sharing image. Open Graph and Twitter use the same image, title and description. With no image the card uses `summary`.

The home page emits WebSite and Organization, article pages emit BlogPosting, and the visible product and collection trails emit BreadcrumbList. Custom themes can adopt the corresponding snippets without adding a second Product node.

## Product structured data (2026-11-23)

`{{ product | structured_data }}` prints one `<script type="application/ld+json">` schema.org `Product` node (Shopify's behaviour); any other value keeps the plain JSON output. The Base starter theme (1.3.0) prints it once in `main-product`; a theme printing its own Product JSON-LD should not also use the filter.

- `@id` is the product's absolute URL + `#product` (so other nodes can refer to it), `url`, `name` (plain text), up to five absolute `image` URLs, `description` (plain text, ≤5,000 characters), `sku`, `brand` (vendor), and `offers`: an `Offer` (`price`, `priceCurrency` of the selected market, `availability`) or, when variant prices differ, an `AggregateOffer` (`lowPrice`, `highPrice`). Prices are the drop's minor units in the selected market's currency decimals.
- Ratings (Google review snippets): reviews are built into the store (product-reviews.md "Built-in reviews"), so no app or scope decides this; the rating is printed whenever the product has approved reviews: `aggregateRating` (`ratingValue` = Woo's approved average to one decimal, `reviewCount` = Woo's approved review count, the numbers the star rating shows, `bestRating` 5, `worstRating` 1) and at most five `review` items taken from the approved public reviews the page already carries (`product.reviews.items`: author, rating, text, title, date). Pending, spam or trashed reviews are never part of it. The app's blocks print no JSON-LD of their own, so a page never has a second Product node.
- Text is JSON-encoded with `<`, `>` and `&` escaped, so product or review text cannot end the script element.
