# Markets automatic FX and external translation transfer

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

Implementation plan: `docs/plan/2026-10-23-markets-fx-translations.md`. No machine translation or MCP.

## FX

Market `rate_mode` is optional on legacy writes (defaults manual); values manual|automatic. Primary markets are manual with rate 1. Existing automatic markets with unchanged currency cannot edit the effective rate through market settings. Enabling automatic mode keeps the explicitly supplied current rate until the first valid observation. A currency change resets automatic provenance. Catalog fixed prices and recorded order rates are unchanged.

Platform Jobs fetches Frankfurter v2 USD observations once per sweep, reuses a successful fetch within the same UTC day in that process, and retries hourly using the existing PG scheduler. No per-merchant provider calls. A restart can fetch again. Decimal rational cross-rate is quote/shop; quote date is the older observation date. Each side must be no older than seven calendar days and no later than today. USD is exact 1. Output is a positive decimal with at most 9 integer and 10 fractional digits. Source failures, missing quotes and stale data retain the effective rate. UI must show provenance/date and failed or pending status; successful fetching is not evidence of a successful store update.

**On the platform (2026-11-26, plan `docs/plan/2026-11-26-platform-markets.md`).** Jobs reads the automatic non-primary markets from the store's markets document in Postgres (`market-inheritance.md` "Storage and delivery") and writes the result to it: no Bridge FX route exists. For each such market whose currency matches the observation, in one transaction under the document's version:
- a rate is applied only from a quote whose date is within seven days and not later than today (`stale_quote` otherwise), not older than the date already applied (`older_quote`), and not more than 20% away from the effective rate (`rate_jump`); a refused quote, or a source error (`provider_unavailable`, `unsupported_currency`, `invalid_rate`), records its stable code and keeps the effective rate;
- an applied rate becomes the market's `rate`; provenance `{base, currency, checked_at, status: current|failed, error, provider, date, updated_at}` is stored per market in the document's `fx` map; markets that inherit their currency are skipped (they read their source's rate);
- a changed document advances its version and the runtime revision, and the runtime sweep delivers it. A concurrent market save wins: the sync retries on its next sweep.

`MarketSettings.fx` is a map keyed by market ID containing status (pending|current|failed|stale), provider, date, checked_at, updated_at, error; `pending` (never observed) and `stale` (older than seven days) are derived on read. Saving markets clears provenance on currency or mode changes and removes deleted markets' entries (Bridge's check returns the adjusted map), and refuses an edit of the rate of a market that stays automatic in the same currency.

## Translation transfer

CSV v1 is a bounded UTF-8 round trip for existing native fields and theme text. Source identity, source digest and translation revision are server-checked. Exported raw content is data, not instructions. Preview performs validation only; apply repeats validation. Each resource is atomic; results can be partial across resources. Default fill-missing, explicit overwrite/clear, blank cells skip. No Woo content is persisted in the platform database. Native and theme entries keep their existing storage authority. CSV and batch shapes are defined below.


## Translation CSV transfer v1

EE Admin exports the selected filtered page (up to 50 Woo resources); theme export is one theme. UTF-8 CSV (optional BOM accepted), exact columns: `object_type,object_id,locale,field,source,source_digest,translation,version,action`. Woo field identity is its field name; theme field identity is a JSON array `[file,section,block,setting]`, object ID is the theme UUID. Source digest hashes the exported editable source text with CRLF normalized to LF (CSV readers normalize these line endings). Version includes source and translation conditions for Woo; theme retains its file version and checks each source digest inside the theme transaction.

Export source/translation cells beginning with `= + - @ TAB CR LF` or apostrophe are prefixed with apostrophe (reversible; an existing apostrophe doubles). Import removes one such guard. Fields/IDs/version are not editable. Preserve source, digest and version. Set `action=set` with a nonblank translation; blank translation skips. `action=clear` with empty translation explicitly removes a translation. Maximum 2 MiB decoded CSV, 1000 rows, 50 resources; the REST JSON envelope allows up to 6 times the CSV limit plus 1024 bytes for escaping and metadata; duplicates or malformed rows reject the file before any writes. No upload persistence. Import only into the selected target language and type/theme.

POST `/admin/translations/export` accepts list pagination/filter arguments and returns `{items: Translation[],has_more}`. POST `/admin/translations/transfer` accepts `{apply:boolean,mode:fill_missing|overwrite,items:[{object_type,object_id,locale,expected_version,fields:[{field,source_digest,value:null|string}]}]}` (1–50 resources, at most 1000 fields total). It returns a result for each resource with status `ready|applied|skipped|conflict|error`, stable resource identity, message and sanitized changes. Preview performs no writes. Apply repeats validation under the same named lock as manual saves, writes each resource atomically and leaves unrelated resource successes intact. Source changes always conflict. Existing matching values are skipped on retries; fill-missing skips existing values, overwrite requires matching translation version except an already-current retry. No automatic overwrite on conflict. Null is explicit clear and only allowed in overwrite mode. Non-null text that becomes empty after sanitization is rejected, never treated as an implicit clear. Read and write errors remain visible per resource.

Manual Woo saves also bind versions to source and reread under the lock. Import writes use the same sanitizer, slug validation and cache invalidation. Theme import uses the theme write permission and existing transactional save path. User-generated content is never logged or persisted to platform storage; audit only records resource IDs, field names and status.

Theme review refinement: overwrite of an unchanged translation reviews unverified/outdated fields against the exported current source; fill_missing preserves existing review state, and a retry of a current identical value is skipped. Blank set rows remain no-ops. See [theme-translation-status.md](theme-translation-status.md).

## Current delivery scope (2026-10-24)

Migration imports WPML into the same native field table using fill-only writes, source digests, slug checks and translation change events. See [WPML translations](imports.md#wpml-translations). Polylang and other plugin-content migrations are deferred. Native manual translation and the platform CSV template remain supported; CSV is not a plugin migration adapter. Machine translation and MCP remain outside this slice.

Storefront product search evaluates the effective title, description and short description in the signed request locale, falling back to the source independently for absent/empty fields. Predictive search uses only the effective title and SKU prefixes. Source-language requests never match translations, and other locales cannot influence results. Existing outdated translations remain rendered and searchable until updated or cleared. Product and public priced-variation SKUs remain language-independent. Publication, search visibility, stock settings, market catalog restrictions, category/collection filters, facet counts, pagination and literal wildcard escaping apply before counts and pagination. Translation edits/clears are reflected by the normal cache revision path. No search index or product/translation copy is stored in the platform; the Bridge's own description index in Woo (search-discovery.md) holds each language's effective description and short description.

On the native catalog (schema 12 onwards) Storefront product search reads `commerce.translation_search_texts`, a derived projection the database maintains. A query is one literal, case-insensitive substring after whitespace is collapsed. It matches a product's title or short description in any language of the visitor's market fallback chain, the same two fields in the store's own language, and the product's or a published variant's SKU. A shopper browsing a translated market therefore still finds a product by its untranslated name; a request in the store's own language never matches translations. Substring matching finds two-character Chinese words and the parts of German compounds without per-language configuration. Typo tolerance and predictive search are not part of this.

This slice does not certify independent market domains, IP-based market recommendation, gateway-specific currency readiness, Custom Data translations or the remaining external payment-provider matrix. Track these broader obligations separately instead of treating them as delivered by native translation search.

## Market domains, country recommendations and currency capabilities

A market may specify `domain` (lowercase hostname, empty by default). It must
be an active custom domain already verified and routed to this store, and may
belong to only one market. The platform validates ownership before forwarding
market writes. Woo stores the preference with the market; Storefront filters
it against current authoritative domain ownership before producing links.
Removing a domain therefore removes its market authority without a Woo write.

Market and language paths remain stable across domains (`/eu/`, `/eu/de/`).
The dedicated hostname's root redirects to that market's default path; explicit
market paths select their named context and redirect to its configured domain.
Preview hosts remain private and never redirect to public market domains.
Market selectors, hreflang and sitemap URLs use verified canonical domains.
This preserves shared URL parsing, same-origin APIs and host-only shopper cookies;
no cart/customer token is transferred between hosts.

`POST /api/storefront/v1/markets/recommendation` takes `{path}` and returns an
optional market id, label, currency and URL. Country comes only from verified
Edge `X-Merqa-Edge-Country`; unknown or absent country returns no recommendation.
The response is private/no-store and never alters market, price or cookies.
A dismissible storefront prompt requests this after load; explicit prefixed
URLs and remembered dismissals suppress it. Acceptance is a normal navigation,
never an automatic country redirect. Preview and private commerce/account
pages do not request a recommendation.

Market settings expose gateway currency capabilities separately from payment
readiness: gateway id/title, supported currency codes or `unknown`, and any
conditional account requirements. Native offline Woo gateways are currency
agnostic. PayPal's documented API currency list is known but account-country
restrictions remain conditional. Stripe's connected account country-spec list
is obtained with a bounded read, cached briefly in Woo; failed lookup is unknown,
never unsupported or supported. Third-party gateways without a declared list
remain unknown. The editor shows each gateway's result for the chosen currency;
known incompatibilities and unknown status must be visible before saving.
