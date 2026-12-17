# Import from WooCommerce

Applies to: Both

Merqa imports your WooCommerce store in one direction: it reads your WordPress site and writes the data into your Merqa store. It never changes anything on the WordPress site, and when you finish, it keeps no connection to it. Your WooCommerce store keeps running untouched until you decide to switch your domain.

## What comes over

| From WooCommerce | In Merqa |
|---|---|
| Products, variations, categories, tags and brands | Products with their variants, and collections. Each category becomes a collection; a parent category's collection also contains the products of its subcategories |
| Product attributes | Options or specifications: see [Where your attributes go](#where-your-attributes-go) |
| Product images and files | Media in your store. Merqa copies the files; nothing links back to the WordPress site afterwards |
| Customers and their addresses | Customers. Passwords do not come over: customers sign in with a code sent by email |
| Order history | Orders with their original numbers, amounts, currency, taxes and statuses, exactly as recorded. They are not recalculated and do not change stock |
| Stock quantities | Opening stock |
| Product reviews | Reviews, with their approval state |
| Pages and posts | Pages |
| SEO titles and descriptions, translations, redirects | The same, from supported plugins |

Payment credentials, saved cards, plugin settings without an equivalent in Merqa, and WordPress users who are not customers do not come over.

Every old address that had a public page keeps working: Merqa answers it with a permanent redirect (301) to the new page.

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

## 1. Prepare the WordPress site

The site must be reachable over HTTPS at a public address.

1. Install and activate the **Merqa Migrator** plugin on the WooCommerce site. It only answers read requests from your Merqa store; it creates no tables, settings or scheduled tasks and sends nothing anywhere by itself.
2. In the Merqa Admin, open Settings › Migration and choose **Start migration**, then select **WooCommerce**. Merqa creates a key for this migration only and shows two lines for the site's `wp-config.php`:

   ```php
   define( 'MERQA_MIGRATOR_PUBLIC_KEY', '<the key shown in the Admin>' );
   define( 'MERQA_MIGRATOR_NONCE_DIR', '/path/to/private/merqa-migrator' );
   ```

3. Add both lines to `wp-config.php`. Replace the folder with a private folder **outside the web root** that the site can write to (for example `/var/lib/merqa-migrator`, created with mode `0700` and owned by the PHP user). Keep the folder for as long as the migration runs.

## 2. Connect and preview

1. Back in Settings › Migration, enter the site's address (the address it finally answers on, with `https://` and with or without `www` as the site uses it) and choose **Connect site**. Merqa reads one page to check the pairing.
2. Choose **Start preview** and keep the page open. The preview reads categories, products, customers, orders, reviews and pages and shows how many of each it found, a few examples, and anything to know before importing: nested categories, category names used twice, products that sit in several branches of the category tree, and products with more options or values than Merqa allows. A large store takes several minutes. Nothing is imported and nothing on the site changes; you can **Pause**, **Resume** and **Preview again** as often as you like.

If connecting fails, the Admin says why:

| Message | What to do |
|---|---|
| The address is not a public HTTPS site address | Enter the `https://` address of the site, without a path to a page. |
| The site redirects | Enter the address the site finally answers on (for example with `www`). |
| Merqa Migrator was not found | Install and activate the plugin, or update it; check the address. |
| The site refused the pairing | Copy the key from the Admin into `wp-config.php` again, and check that the site's clock is right (within five minutes). |
| The nonce folder is not configured | Set `MERQA_MIGRATOR_NONCE_DIR` to an existing private folder. |
| The site did not answer in time, or is unavailable | Try again; the site may be busy. |

## 3. Import

Choose **Import** and confirm. The import continues if you close the page. It copies what the preview found into your store. Records that are already there stay as they are, so you can choose **Import again** later to pick up what is new. When it finishes, it reports what came over: the number of each kind of record, the order totals per original currency, and how many of the site's public addresses are covered by a page or a redirect. Compare these with your WooCommerce reports before you switch your domain.

## 4. Finish

When you are done, choose **End migration** in Settings › Migration. Merqa deletes the migration's key, the site address and the preview; what was imported stays. Then, on the WordPress site:

1. Remove the two `MERQA_MIGRATOR_…` lines from `wp-config.php`.
2. Delete the nonce folder.
3. Deactivate and delete the Merqa Migrator plugin.

A migration that is left untouched for 30 days expires by itself: Merqa deletes its key, the site address and the preview. Start a new one if you need it.

When your Merqa store is ready, point your domain at it ([Install](../self-hosting/install.md#domains-and-https), or your domain settings on Merqa Host) and check a few old product and category addresses: each should open the new page.
