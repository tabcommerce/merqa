# Verify storefront SEO in a custom theme

Use this checklist when adopting the metadata changes from Base 2.18.15. Updating the server makes localized page data available to themes. It does not update an installed theme's layout or snippets.

## Integrate the page metadata

1. Compare your layout with [Base's layout](../../packages/go/starter/theme/layout/theme.liquid). Keep one `content_for_header` in the head. It supplies language links for eligible pages.
2. Merge the [page metadata snippet](../../packages/go/starter/theme/snippets/page-metadata.liquid) with any custom social tags. Render it once when `canonical_url` is present. Use that same value for the canonical link and `og:url`.
3. Keep the 404 template's `noindex` directive. Avoid constructing a canonical URL from the request when the binding is empty. Previews also omit this binding.
4. Check existing structured data before adding scripts. Keep a single `Product` node and use the displayed market price and currency. Match breadcrumb links to the navigation customers see.

## Check the rendered HTML

Use a store with two languages and at least one product available in only one market. Inspect the HTML returned by the storefront for each case.

- **Translated URLs.** If an English product uses `/products/tee` and the French translation uses `/fr/products/maillot`, each page should declare its own canonical URL and link to both versions through `hreflang`. Follow the French page's English link back to `/products/tee`. Repeat with a collection, page, blog and article. For articles, translate both the blog and article slugs.
- **Restricted products.** Check that the language selector and head omit markets where the product is unavailable. Follow the product links in each host's sitemap and verify that each returns HTTP 200 with one matching canonical URL. See the [sitemap and market visibility rules](../../packages/contracts/storefront-seo.md#what-is-listed).
- **Pagination.** Open a collection with `?page=2&utm_source=test`. The canonical URL should end in `?page=2`. Check that the head omits language links because other markets may have fewer pages.
- **Localized text and images.** Check a translated title with and without a localized SEO override. Verify that the page image takes precedence over the theme's sharing image and that image URLs are absolute. With neither image, expect a Twitter summary card and no image tags.
- **Structured data.** Parse the JSON-LD for a home page, article and product. Check the store name in `Organization` and `WebSite`, the article's `BlogPosting` and the product offer. Include quotes and HTML in sample titles to test escaping.
- **Missing pages and previews.** Request an unknown path and verify HTTP 404, `X-Robots-Tag: noindex` and no canonical link. Check that theme previews omit canonical links, language links and sharing images.

## Release and rollback

Keep a copy of the installed theme before merging changes. Run `merqa theme check --path . --json` from the theme directory. After publishing, inspect a sample of URLs and sitemap reports for each market in Search Console. If you roll back, restore the previous theme and any server version deployed with it, then refresh the store's page and sitemap caches.
