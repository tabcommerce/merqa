# Site performance report v1 (K2)

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

Plan: `docs/plan/2026-11-16-woo-performance.md`. Every storefront page and Admin screen reads the merchant's WooCommerce through the Bridge, and WordPress rebuilds its runtime on each of those requests. How the merchant's PHP is configured (OPcache above all) therefore decides how fast the platform can be. Merchants cannot see that from the platform today. This report shows it, says what to change and gives the exact `php.ini` lines.

The report is read-only. PHP settings such as OPcache memory are fixed when PHP starts (`PHP_INI_SYSTEM`); a plugin cannot change them, so the platform never tries. The merchant or their host applies the recommended lines and restarts PHP.

Three owners, one direction:

- **Bridge reports facts** about the PHP process that answered. No thresholds, no advice.
- **API decides**: checks, verdict and recommended settings are a pure function of the facts (`services/api/internal/modules/stores/performance.go`), so thresholds change with a platform release, not a plugin update on every merchant site.
- **Admin presents**: labels and explanations are keyed by check ID and status.

## Bridge: `POST /merqa/v1/admin/performance`

Admin signature, store binding and timestamp window as for every admin route. Empty JSON body. `Cache-Control: private, no-store`. Runs no Woo query, writes nothing, starts no session, and returns no path, hostname, plugin name, option name or option value.

```json
{
  "schema_version": 1,
  "store_id": "<store uuid>",
  "measured_at": "2026-11-16T12:00:00Z",
  "php": {"version": "8.3.35", "sapi": "apache2handler", "memory_limit_bytes": 134217728, "xdebug": false},
  "opcache": {
    "available": true, "enabled": true, "readable": true,
    "memory": {"used_bytes": 96468992, "free_bytes": 171966464, "wasted_bytes": 0},
    "strings": {"buffer_bytes": 33554432, "used_bytes": 12058624, "free_bytes": 21495808},
    "scripts": {"cached": 2741, "keys": 5176, "max_keys": 32531},
    "hits": 912345, "misses": 2760,
    "restarts": {"oom": 0, "hash": 0, "manual": 0},
    "full": false,
    "validate_timestamps": true, "revalidate_seconds": 2,
    "settings": {"memory_mb": 256, "strings_mb": 32, "max_files": 20000}
  },
  "object_cache": {"persistent": false},
  "database": {"autoload_bytes": 412345, "autoload_options": 812},
  "wordpress": {"version": "7.1.3", "woocommerce": "11.2.1", "bridge": "0.9.3", "debug": false, "save_queries": false, "active_plugins": 31},
  "request": {"boot_ms": 118, "queries": 37, "included_files": 1560, "peak_memory_bytes": 52428800}
}
```

- `php.memory_limit_bytes`: `-1` is unlimited.
- `opcache.available`: the extension is loaded. `enabled`: it caches for the SAPI that answered. `readable`: `opcache_get_status(false)` returned a status; hosts that set `opcache.restrict_api` hide it, and then `memory`, `strings`, `scripts`, `hits`, `misses`, `restarts` and `full` are zero/false and must not be judged. `settings` and the two validation fields come from `ini_get` and are present whenever the extension is loaded.
- `scripts.keys` / `max_keys` are OPcache's hash table (`num_cached_keys`, `max_cached_keys`); the table, not the script count, is what fills up.
- `object_cache.persistent`: `wp_using_ext_object_cache()`.
- `database.autoload_*`: total size and number of the options WordPress loads on every request (`wp_autoload_values_to_autoload()` when present, else `yes`), one aggregate query, never names or values.
- `request.*` describes this one answering request at the time the callback runs: milliseconds since PHP received it (`REQUEST_TIME_FLOAT`), database queries so far, PHP files included, peak memory. It is one sample of an admin route, not a benchmark of storefront reads (those use the lean boot, `apps/bridge/README.md`).

Errors: `401` bad scope/signature, `503` not connected. An older Bridge has no such route (`404 rest_no_route`).

## API: `GET /api/v1/store/performance`

Owner-only (`settings.manage`, operation `getStorePerformance`), verified store, `Cache-Control: private, no-store`, 20 second deadline, nothing stored. The API validates the Bridge report (schema version, store identity, `measured_at` within five minutes) and answers:

```json
{"data": {
  "measured_at": "2026-11-16T12:00:00Z",
  "round_trip_ms": 164,
  "verdict": "attention",
  "checks": [{"id": "opcache", "status": "pass"}, {"id": "object_cache", "status": "warning"}],
  "recommended": [{"directive": "opcache.memory_consumption", "current": "128", "recommended": "256"}],
  "php": {}, "opcache": {}, "object_cache": {}, "database": {}, "wordpress": {}, "request": {}
}}
```

`round_trip_ms` is the whole signed call as the platform experienced it (network, TLS, WordPress boot and the callback). The fact sections repeat the Bridge report.

Errors: missing route `503 bridge_endpoint_unavailable` ("update the Merqa plugin"); transport failure `504 woo_unreachable`; malformed or cross-store report `502 invalid_performance_report`; other Bridge errors as for the compatibility scan.

### Checks

Status is `pass`, `warning`, `critical` or `unknown`. Every check is always listed, in this order. `verdict` is `critical` if any check is critical, else `attention` if any is a warning, else `good`; `unknown` never changes the verdict.

| ID | Critical / warning when | Unknown when | Recommended `php.ini` |
|---|---|---|---|
| `opcache` | **Critical**: the extension is missing or not enabled. PHP then recompiles WordPress, WooCommerce and every plugin on each request. | | `opcache.enable=1` plus the baseline below |
| `opcache_memory` | Warning: the cache is full, has restarted for lack of memory (`restarts.oom > 0`), or less than 10% of it is free. | OPcache is off or its status is hidden | `opcache.memory_consumption` = the larger of 256 and twice the current value, at most 1024 |
| `opcache_strings` | Warning: less than 10% of the interned strings buffer is free. | as above | `opcache.interned_strings_buffer` = the larger of 32 and twice the current value, at most 128 |
| `opcache_files` | Warning: 90% or more of the key table is used. | as above | `opcache.max_accelerated_files` = the larger of 20000 and twice the current value, at most 100000 |
| `opcache_revalidation` | Warning: timestamps are validated on every request (`validate_timestamps` on with `revalidate_freq=0`). | OPcache is off | `opcache.revalidate_freq=2` |
| `object_cache` | Warning: no persistent object cache; WordPress re-reads options and Woo data from MySQL on every request. | | (Redis or Memcached with a drop-in; not a `php.ini` setting) |
| `autoload` | Warning: autoloaded options exceed 800,000 bytes (WordPress Site Health's threshold). | | |
| `php_version` | Warning: PHP older than 8.2. | version unreadable | |
| `xdebug` | **Critical**: Xdebug is loaded on the site that serves requests. | | |
| `debug_mode` | Warning: `WP_DEBUG` or `SAVEQUERIES` is on. | | |

Baseline when OPcache is off: `opcache.enable=1`, `opcache.memory_consumption=256`, `opcache.interned_strings_buffer=32`, `opcache.max_accelerated_files=20000`, `opcache.validate_timestamps=1`, `opcache.revalidate_freq=2`. Timestamp validation stays on in every recommendation: merchants update plugins from wp-admin and must not need a PHP restart for the new code to run.

`recommended[]` lists only directives whose value should change, each with the current value as PHP reports it (empty when unknown). The three size checks read the live cache, so they are judged only while OPcache is enabled and readable; the numbers come from the 2026-11-15 demo incident (128 MB with 5 MB free, a full strings buffer and one out-of-memory restart; `docs/ops/live-environment.md`).

## Admin

Settings › WooCommerce connection › Performance (`/settings/connection/performance`), beside the compatibility report. It measures on open and on "Check again", and shows the verdict, each check with its measured numbers, the recommended lines as one copyable block with where to put them, and the measurements of this check (round trip, WordPress start-up, queries, files, PHP and OPcache figures). With an older Bridge it says to update the plugin. No setting is changed from this page.

## Limits

- One request is one sample from one PHP worker pool; multi-server sites report whichever server answered.
- OPcache counters restart with PHP, so a check right after a restart shows a cold cache.
- The report does not measure MySQL, the network path, page-data callbacks or third-party plugin cost; `docs/plan/2026-11-15-woo-page-data-performance.md` covers how those were measured for the demo.
- Nothing is stored, so there is no history, alerting or Home to-do entry in this version.

## Compatibility scan

An authenticated compatibility scan also attempts the existing signed Woo performance check. Its optional `source_performance` field reports the signed call round trip, PHP boot time, OPcache availability and enablement, and persistent object cache availability. The source check has a maximum four-second deadline and runs alongside the compatibility check. A missing, stale, mismatched, or timed-out performance response leaves the compatibility verdict intact and omits the field. These are source measurements before Edge. They do not describe the response time of a public storefront page.

The optional `edge` report in the full performance response and the scan's `source_performance` reports `hostname`, `first_byte_ms` and `cache_status` for one HTTPS homepage request to the current store's primary storefront. The request uses the existing public-network guard, a separate four-second deadline, zero redirects and no credentials. A missing, redirected, unavailable or non-Cloudflare response leaves the Woo diagnostics intact. First-byte time includes network and any uncached origin work. The Woo round trip and its PHP boot time are measured independently.

The launch and billing views request an existing saved-theme preview from the current store, on demand. They link to the same performance report and keep the draft preview independent from the public homepage measurement.

## Storefront speed comparison (M3)

The comparison covers the connected WordPress home, Woo shop archive and a public product with the Merqa platform subdomain's home, all-products collection and same product. The platform address must still be the primary domain to start a comparison. A merchant can choose the product; without a choice Bridge selects a public product from a bounded catalog sample. The Woo shop archive and Merqa all-products collection represent the same shopping intent; theme, promotions and merchandising can differ.

The owner-facing `GET /api/v1/store/speed-comparison` reads the current comparison. `POST` with `{"product_id":123}` (or `{}` for an automatic selection) reserves a background run and returns its current state. Both operations require `settings.manage`. The response envelope contains `status` (`empty|queued|running|reported|expired`), `availability` (`available|connection_required|platform_primary_required|measuring|cooldown|store_limit|global_limit|disabled`), optional `retry_at`, `measured_at` and `attempted_at` (only for `expired`: when the run that did not finish was requested), and `pages`. Each page has a `kind` (`home|collection|product`), for the product page an optional `name` (the product's title, plain text, at most 120 characters), and a `wordpress` and `merqa` object with optional `url`, `cold` and `warm`. Every phase has either a typed `reason` or `metrics` with `first_byte_ms`, `html_time_ms`, `html_bytes`, `blocking_refs` and an observed `cache` category (on the phase). A missing or failed sample invalidates that phase's median. No hypothetical speedup is shown. Repeating replaces the previous report. Temporary data expires after 30 days.

The Jobs process samples both sides from one location, using three fresh connections per phase, each without cookies or consent except for the existing private admission cookie on a protected Merqa address. The first phase requests cache revalidation. The second allows normal cache use. Cache status comes from observed response headers. A protected preview uses private responses throughout. Measurements use a mobile user agent and the Jobs network, with no network throttling, rendering, resource requests or shopper analytics beacons. Time to first byte includes connection setup; total time ends after reading the HTML body. HTML size is decoded bytes. Blocking references are syntactic CSS and synchronous script references in the HTML head. The run neither knows their transfer sizes nor predicts paint or shopper experience. DNT and GPC are sent on both sides. Server-side traffic logs or third-party WordPress analytics may still observe the request.

Reasons are a closed set; no text, header value or markup from either site reaches the report:

| Reason | Side | When |
|---|---|---|
| `origin_on_merqa` | WordPress | The WordPress address is already served by Merqa (the platform's `X-Merqa-Origin` answer, an in-place connection, or the same host as the Merqa address). |
| `firewall` | WordPress | A refusal attributed to a firewall or security service. Optional `blocked_by`: `cloudflare`, `sucuri`, `aws_waf`, `wordfence`, `host_security`. |
| `maintenance` | WordPress | A maintenance or coming-soon answer (WordPress core's maintenance page, or a 503 with a plugin's maintenance or coming-soon marker). |
| `password` | WordPress | HTTP Basic Auth, or a page answered with WordPress's password form. |
| `origin_blocked` | WordPress | A 401, 403, 429 or 451 refusal the probe cannot attribute (also in reports stored before this list). |
| `preview_password` | Merqa | The protected preview did not admit the private access cookie. |
| `unavailable` | either | No usable public address for the page, a 404/410, or the store's facts could not be read. |
| `redirect` | either | A redirect (never followed). |
| `timeout` | either | No complete answer within 4 seconds. |
| `error` | either | Any other answer, including a plain 503 without a maintenance marker. |

Attribution uses `packages/go/domain/interception`: an embedded table of status, header-prefix and lower-cased body markers with the same shape and source names as the compatibility report's origin table (O4), so both can read one table. It reads at most the first 64 KiB of a refusal body, inside the same per-request deadline; the 2 MiB HTML cap, public-HTTPS dialing and the no-redirect rule are unchanged. A reason found on one sample (with its `blocked_by`) is reused for the remaining samples of that side instead of asking again.

Bridge `POST /merqa/v1/admin/speed-comparison-targets` uses the standard admin signature and accepts the same bounded product selector. Returns store identity, native home URL, native public shop archive URL and, if available, the native product URL with its Merqa handle and `product_name` (the post title with tags stripped and entities decoded, at most 120 characters; empty without a public product). Jobs removes control characters and bounds it to 120 characters again before storing it as the product page's `name`. No other content or private product URLs are returned. The worker uses only public HTTPS with public DNS validation at dial, an allowlist of expected hosts, clean query-free paths and no redirects. The request budget is capped globally and per store in PostgreSQL. A zero daily cap pauses new admissions.

Ops `GET /api/ops/v1/settings/speed-comparison` returns `{overrides,effective,defaults}`. The setting fields are `store_daily`, `global_daily`, and `cooldown_minutes`. `PATCH` accepts `{"set":{"global_daily":80},"reset":["cooldown_minutes"],"reason":"Adjust measurement capacity"}` and returns the updated view. Mutation uses the existing fresh operator authorization and audit trail. Daily budgets apply at reservation time and reset at midnight UTC.

The merchant interface belongs in Settings → Domains. The Ops interface belongs in Settings. This implementation provides both sets of APIs and their generated clients. The screen handoff is in the speed comparison plan.
