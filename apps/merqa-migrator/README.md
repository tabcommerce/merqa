# Merqa Migrator source pages

Install the GPL plugin directory on the merchant’s WooCommerce site for the duration of a migration. The engine requests source pages over HTTPS. The reader performs no outbound migration requests and creates no database tables, options, cron tasks or credentials.

## Temporary pairing

Generate a fresh Ed25519 keypair for this site and migration. Keep the private key in the engine. Supply the standard Base64 encoding of the raw 32-byte public key as `MERQA_MIGRATOR_PUBLIC_KEY` through wp-config.php or the PHP worker environment. Set `MERQA_MIGRATOR_NONCE_DIR` to an existing private directory, mode 0700, owned by PHP and outside the web root. Use a migration-specific temporary directory shared by all workers serving this site, with atomic exclusive file creation. A tmpfs is suitable. Keep it intact for the life of the key. After completion or abandonment, revoke the key, remove the directory, and deactivate and delete the plugin.

Each request is a JSON POST. Send headers `X-Merqa-Timestamp` (Unix seconds), `X-Merqa-Nonce` (16 random bytes encoded as lowercase hex), and `X-Merqa-Signature` (standard Base64 detached Ed25519 signature). Sign these lines joined by LF without a trailing newline:

```text
merqa-migrator-v1
POST
<REST route, starting /merqa-migrator/v1/>
<timestamp>
<nonce>
<lowercase hex SHA-256 of exact HTTP body>
```

The five-minute clock window and an exclusive nonce claim protect the read across concurrent requests. Retry with a fresh timestamp, nonce and signature. Query parameters other than WordPress’s routing parameter are rejected. The existing `/page` endpoint also accepts the Commerce Bridge v2 verifier when no standalone key is configured. Legacy requests can omit the nonce directory on a single PHP host with a configured WordPress AUTH_KEY. The reader then creates a private directory under the host temporary directory and removes its claims on plugin uninstall. Sites with multiple PHP hosts must configure a shared nonce directory.

## Native source pages

POST to `/wp-json/merqa-migrator/v1/export/<resource>` with `{"cursor":0,"page_size":50}`. Use page sizes 1–50. Each response contains `items`, the last source `cursor`, and `done`. Echo the cursor until done. Each resource has its own numeric cursor. Variations advance by (menu_order, ID), keeping the last ID as the cursor even when the next ID is lower. Other resources advance by ID. An exact multiple of the page size can end with an empty final page. Reads observe current source values.

| Resource | Data |
|---|---|
| products, variations | Catalog records, prices, dimensions, stock, tax settings, images, options, visibility terms and SEO. Variations carry their parent ID. |
| terms | Categories, tags, brands and global attribute terms with taxonomy_label, taxonomy_orderby, term_order and uniquely matched WCML taxonomy_labels. The cursor and catalog references use term taxonomy IDs. Category parents use WordPress term IDs. |
| media | Original attachment URLs and metadata for featured, gallery, category and content media referenced by public content. Private and password-protected parents are excluded. |
| customers | Site customers, their contact and address fields, and explicit marketing consent when present. |
| orders | Recorded amounts, original numbers, addresses, dated status, refund amounts and typed line items. The Woo HPOS authority option takes precedence over backup tables. |
| reviews | Top-level native product reviews, text, approval state, rating and verified flag. |
| content | Published, unprotected posts and pages with content, excerpt, template, SEO and permalink. |

Product, term and content paths come from the source permalink resolver and preserve query strings for plain permalinks. A missing path is null. The engine owns the destination mapping and 301 redirects.

## Preview source pages

The reader supports Redirection and Rank Math redirects, Yoast and Rank Math search listings, and WPML translation groups, string registrations and WCML currency inventory. WPML preview does not resolve Markets, collection mappings or storefront URLs and has no apply operation. It does not change the source, install a destination, follow URLs or use Bridge v1. The platform dry run stores only field identities, versions, reasons and progress. See the [signed page contract](../../packages/contracts/imports.md#commerce-v2-source-pages).

For CusRev, Photo Reviews and YITH Advanced Reviews, preview lists fields and limits without sending titles, bodies, authors or files. Its change-detection versions use the site's WordPress secret keys, which stay on the site. A separately signed apply read can open only public CusRev titles from the preview; the platform fills empty titles on matching, already imported native reviews. The plugin itself stays read-only. Tracking IDs and feed product ID rules are small whole inventories read from exact plugin option keys; only public GTM, Meta Pixel and site verification IDs and the configured ID rule leave the site. The platform can apply those two to its own channel settings without overwriting them.

For Site Reviews, preview identifies product-assigned standalone records that need a file import. For Product Reviews Pro it detects installation only. Neither source is a native Woo review or proof of purchase.

## Checks without a Woo site

Run from the repository root with PHP 8.1+ (ctype and sodium), Python 3 (sqlite3), and the repository Go toolchain.

```sh
find apps/merqa-migrator -name '*.php' -exec php -l {} \;
for test in apps/merqa-migrator/tests/*.php; do
    case "$test" in */SourceFixture.php) continue ;; esac
    php "$test" || exit 1
done
pnpm test:db
go test -trimpath ./services/api/internal/modules/imports/...
```

The Go imports module validates signed native export pages. The PHP fixtures exercise source preview and native export separately. The SQLite fixtures exercise CPT and HPOS independently, including sources with backup tables, cursor boundaries, public media references and sensitive metadata.
