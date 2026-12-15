# Shared business rules

Only first real cross-service reuse belongs here. `billing/` is SaaS-only, excluded from OSS. Core services must not import it. Policy and Stripe adapter are shared by API and Jobs; persistence and orchestration remain in their owning services.

### Cloud origin handoff
`origin` supplies a verified fixed-IP transport and exact WordPress uploads URL mapping. Cloud service bootstrap loads per-host metadata; core does not import edition code. Only public HTTPS origin IPs are allowed; original Host/SNI and certificate verification are preserved.

### Storefront
`storefront` shares public route/market selection, URL and Liquid view models between Storefront and CLI. `storefront/data` is the public preloaded data contract. Network adapters, sessions, cache and database access stay in services.

`storefront/checkout` owns the trusted checkout HTML, CSS, browser runtime and validated brand projection shared by Storefront and local CLI. It accepts serialized page configuration; it never loads theme scripts or owns sessions, credentials or payment calls in preview mode.

### Theme editor
`themeeditor` builds the editor context (templates, section groups, layout groups, documents with sha256, section/block/settings schemas) from theme files and validates overlays of unsaved documents; `Overlay` is the in-memory overlay with monotonic sequences. The Admin API (`services/api/internal/modules/editor`) and the local editor in `merqa theme dev` both use it. Storage, sessions and saves stay with the caller.

`storefront/runtime` also carries the editor preview bridge (`editor-bridge.js` + vendored morphdom, `EditorBridge`/`EditorBridgeHead`) served by Storefront previews and the CLI local editor; its `preview.js` is the CLI preview bar.

`themedev` shares the pure reviewed-publication identity guard between immediate API publication and scheduled Jobs execution. Transactions, SQLc and external capability checks remain service-owned.
### Fonts
`fonts` holds the font library's shared rules (architecture §4.4.1): font file checks (WOFF/WOFF2 header, size), family handles (platform vs `custom_` store fonts), the Fontsource importer and the first families (`seed.json`). The asset store and the `font_families` / `font_faces` tables stay with the API; rendering types (`theme.FontFamily`) live in the engine.

### Origin interception
`interception` attributes a refused origin request to whoever answered in WordPress's place (named firewalls, Basic Auth, maintenance pages, or unidentified) from one embedded table of status, header and body markers. The storefront speed comparison probe (Jobs) and the compatibility report's origin check (API, `services/api/internal/integrations/bridge/scan_origin.go`) both read it; there is no other copy. Callers map sources to their own closed reasons and never pass response text on.
