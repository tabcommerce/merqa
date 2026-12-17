# Import a Shopify store

Applies to: Both

Use **Settings › Migration** to copy a Shopify store into Merqa while the
original shop continues selling. Use a private Merqa installation for the
first run. Products and pages that were public can become visible as soon as
their batch finishes. Back up the destination before importing.

## Prepare a read-only connection

1. Match the Merqa store currency to Shopify. Product prices are copied
   without conversion. Get the shop's original `https://your-shop.myshopify.com` address. Custom
   domains, ports, paths and redirects are refused.
2. In [Shopify Dev Dashboard](https://dev.shopify.com/), use the organization
   that owns the store. Create a dedicated app for this migration. Configure
   a version with these Admin API scopes and **no write scopes**.

   ```text
   read_products, read_inventory, read_customers, read_orders, read_content, read_online_store_navigation
   ```

   Shopify normally limits access to the last 60 days of orders. For older
   history, arrange access to `read_all_orders` as well. See
   [Shopify access scopes](https://shopify.dev/docs/api/usage/access-scopes).

   Check the app's access to protected customer data separately. For a dev
   store, open **Settings › Access requests › Protected customer data › Manage**.
   Select customer data and the fields used for customer and order records
   (name, email, phone number and address). Choose the reason for each and
   save. Development access applies only to dev stores. If the preview stops
   at customers after reading products, check these permissions even if
   `read_customers` and `read_orders` are already installed. Reconnect and
   run the preview again after correcting access.
3. Release the version and [install the app on the source store](https://help.shopify.com/en/manual/apps/install-setup-apps).
   Open the app's **Settings** in Dev Dashboard to find its **Client ID** and
   **Client secret**. Use a dedicated app installed only on this shop. Keep
   the secret out of URLs, shared notes and screenshots.
4. On your own trusted Merqa installation over HTTPS, select **Start migration**,
   choose **Shopify**, enter the shop address, Client ID and Client secret,
   then choose **Connect site**. Merqa verifies the shop, scopes and currency.
   It encrypts the credentials in the migration session and obtains a short-lived
   access token on the server. It renews access as needed during the migration.
   You don't need to find or paste an Admin API access token.

This flow uses Shopify's [client credentials grant](https://shopify.dev/docs/apps/build/authentication-authorization/access-tokens/client-credentials-grant).
The app and store must be in the same Shopify organization. A third-party
provider's app credentials cannot be used to connect unrelated merchants.

## Preview and import

Select **Start preview**. Keep the page open until it finishes. Preview
reads the source without creating products, customers, media or orders.
Review counts, sample records, product options and any customers without
email. Compare the order count with Shopify for the expected date range.
An incomplete preview cannot start a write.

| Source | What to check in Merqa |
| --- | --- |
| Products | Handles, descriptions, vendor, type, tags, SEO title and description, options, variants, SKU, price and higher compare-at price. Only active products with an online store URL are candidates for publication. |
| Media | Product gallery images are copied from the Shopify CDN during import. Check inline HTML links separately. Video, 3D models and variant image assignments are outside this import. |
| Inventory | Tracked quantities are combined across locations. Reconcile the opening balance and assign locations before accepting orders. |
| Collections | Membership is copied into manual collections. Recreate automated rules separately. Repeat imports add memberships and do not delete old ones. |
| Customers | Name, email, default address and email subscription for new customers. Customers without email are skipped. Existing accounts keep their consent. Passwords are excluded. |
| Order history | Order number, shop-currency totals, tax, discounts, shipping totals, line items and refunds. These records do not charge customers, refund payments or reserve stock. Compare totals by currency. |
| Content | Pages, blogs, articles, menus and URL redirects. Menus are copied as links, up to three levels and 200 entries. Check unsupported links and handle conflicts. Test important published URLs and campaign links, including links with variant IDs. |

Select **Import** and confirm. Merqa reads the shop again and writes in
batches. A stop leaves previously imported records in place. Run a fresh
preview before each repeat import. Source IDs identify existing records.
Changed records can overwrite edits and stock in Merqa. A repeat import does
not remove records deleted in Shopify.

The reader uses Admin GraphQL 2026-04. A product with more than 50 media
items or 100 collection memberships stops the scan to prevent a partial
copy. Long orders are read in pages of 50 lines, up to 51 pages and 8 MiB
per assembled order. If the app secret changes, choose **Change site**, reconnect
to the same address and preview again.

## Before switching the domain

Check navigation targets and assign menus in the theme. Rebuild discounts, translations, custom data, reviews and theme
settings separately. Configure shipping, taxes and payment accounts in Merqa.
Check gallery images, publication, addresses, URL coverage and a test checkout.
Pause changes and new orders in Shopify for the final pass, repeat the preview
and import, then reconcile orders, refunds and available quantities before
opening Merqa for sales. There is no ongoing synchronization.

Choose **End migration** to delete the stored credentials, token, address
and job data. Uninstall the temporary app in Shopify. Imported records
and their source identity receipts remain in Merqa.
