# Import from WooCommerce

Applies to: Both

Connect your store with read-only access, preview the records and import them into Merqa. You can keep selling during the preview. You do not need a WordPress plugin or access to your server files.

## What comes over

| From WooCommerce | In Merqa |
|---|---|
| Simple and variable products, variations, categories, tags and available brands | Products with their variants, and collections. Each category becomes a collection; a parent category's collection also contains the products of its subcategories |
| Product attributes | Options or specifications: see [Where your attributes go](#where-your-attributes-go) |
| Product gallery images | Copies in your media library. Check images and links embedded in descriptions and articles separately |
| Customers and their addresses | Customers. Passwords do not come over: customers sign in with a code sent by email |
| Order history | Orders with their original numbers, amounts, currency, taxes and statuses, exactly as recorded. They are not recalculated and do not change stock |
| Stock quantities | Opening stock |
| Product reviews | Reviews, with their approval state |
| Public pages and posts | Pages and blog articles |
| Page titles and descriptions | Read from public product pages, pages and articles where available |

Payment credentials, saved cards, plugin settings without an equivalent in Merqa, and WordPress users who are not customers do not come over.

Merqa uses source links to create permanent redirects for supported public records. Check uncovered addresses before switching domains. Existing redirect rules can be imported separately by CSV. Private plugin fields, WPML relationships and custom canonical rules need a separate review.

## Where your attributes go

WooCommerce keeps everything in one list of attributes. Merqa separates what customers choose from what they read:

| Attribute in WooCommerce | In Merqa |
|---|---|
| **Used for variations** is on | An [option](options-specifications-and-filters.md#options-and-variants) of the product, with its values |
| **Used for variations** is off | A [specification](options-specifications-and-filters.md#specifications). Attributes with the same name on different products become one specification |
| **Visible on the product page** is off | The same, but without access to the online store, so customers do not see it |

Options and values come over with the names your customers saw, such as `Size` and `Extra large`, not the internal ones.

A variation that stood for **any** value of an attribute becomes one variant for each value. Where variations overlap, the first one in WooCommerce's order keeps the combination, as it did in your shop. A variation with no combination left adds no variant: **Records to check** names it, and past orders for it link to the variant that covers it.

Merqa allows 3 options for a product, 100 values for an option and 2,048 variants for a product. A product over a limit comes over as a draft, so you can decide what to do with it. After the import, **Records to check** names each one and says why.

Filters are off after the import. Turn on the ones you want in [Search and discovery](options-specifications-and-filters.md#filters-on-collection-and-search-pages). WooCommerce's own pages for an attribute, such as `/color/blue/`, have no equivalent and are not redirected.

## 1. Authorize WooCommerce

Both your WordPress site and your Merqa Admin need publicly reachable HTTPS addresses. Enable pretty permalinks in WordPress and check that the WooCommerce and WordPress REST APIs are accessible. Set the same store currency in Merqa and WooCommerce before importing prices.

1. Open **Settings › Migration** in Merqa, start a migration and choose **WooCommerce**.
2. Enter the final site address, including any subdirectory, and connect.
3. Sign in on your own WooCommerce site as a store manager. Check that the request is for read access and approve it. WooCommerce sends the key directly to Merqa.

If you decline or the approval expires, start the connection again. The approval link lasts 15 minutes. If approval fails, check that WooCommerce can reach your Admin over HTTPS and that your host forwards the Authorization header to WordPress.

## 2. Preview the import

Choose **Start preview** and keep the page open. Review the sample records, skipped items and category and variant warnings. You can pause and resume the preview. It does not create products or orders.

Merqa checks a sample of up to 2,000 same-site sitemap URLs against source records. Unmatched paths can include archives and plugin pages. This sample does not establish that redirects work. Check your busiest URLs separately.

Password-protected records are skipped. Pages marked noindex and WooCommerce’s shop, cart, checkout and account pages are kept as drafts for review. Merqa uses its own checkout. Review products or pages where the old public address or page metadata was unavailable.

## 3. Import and check

Choose **Import** and confirm. You can close the page while the import runs. Compare counts, totals by currency and URL coverage with the source. Check stock, images and product options before going live.

Pause orders and catalog edits for the final pass. Run the import again to pick up new and changed source records. Merqa uses the original site address and record IDs to avoid duplicates. Check any edits made in both stores. Historical orders do not reduce stock.

## 4. Disconnect

Choose **End migration** to delete the saved connection and preview. Imported data stays in Merqa. An untouched session expires after 30 days.

In **WooCommerce › Settings › Advanced › REST API**, revoke the Merqa key. Revoke any keys from earlier connection attempts too.

After switching domains, test a selection of old product, category and article URLs. Each should open the corresponding page directly or through one permanent redirect.
