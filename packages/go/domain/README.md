# Shared business rules

Each store owns its PostgreSQL database. Shared Go rules live here once
multiple services use them. The services own transactions, credentials and
network calls. Commerce computes prices, discounts and stock changes in Go.
Payments use the merchant’s own accounts. See the [engine contracts](../../contracts/README.md).

### Storefront
`storefront` shares public route/market selection, URL and Liquid view models between Storefront and CLI. `storefront/data` is the public preloaded data contract. Network adapters, sessions, cache and database access stay in services.

`storefront/checkout` owns the trusted checkout HTML, CSS, browser runtime and validated brand projection shared by Storefront and local CLI. It accepts serialized page configuration; it never loads theme scripts or owns sessions, credentials or payment calls in preview mode.

### Theme editor
`themeeditor` builds the editor context (templates, section groups, layout groups, documents with sha256, section/block/settings schemas) from theme files and validates overlays of unsaved documents; `Overlay` is the in-memory overlay with monotonic sequences. The Admin API (`services/api/internal/modules/editor`) and the local editor in `merqa theme dev` both use it. Storage, sessions and saves stay with the caller.

`storefront/runtime` also carries the editor preview bridge (`editor-bridge.js` + vendored morphdom, `EditorBridge`/`EditorBridgeHead`) served by Storefront previews and the CLI local editor; its `preview.js` is the CLI preview bar.

`themedev` shares the pure reviewed-publication identity guard between immediate API publication and scheduled Jobs execution. Transactions, SQLc and external capability checks remain service-owned.
### Fonts
`fonts` holds the font library's shared rules: font file checks (WOFF/WOFF2 header, size), family handles (platform vs `custom_` store fonts), the Fontsource importer and the first families (`seed.json`). The asset store and the `font_families` / `font_faces` tables stay with the API; rendering types (`theme.FontFamily`) live in the engine.

### Imports and compatibility

WooCommerce and Shopify imports read the source store for migration.
Imported records belong to the local store. The WooCommerce-compatible
API serves those native records. Neither feature requires a live upstream
store after migration.
