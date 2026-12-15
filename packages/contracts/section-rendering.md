# Section Rendering API

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

Any storefront page can be asked for some of its sections instead of the
whole page, as on Shopify (Ajax Section Rendering API). Themes use it to
refresh part of a page after a shopper action (a variant change) without
duplicating Liquid logic in JavaScript. The storefront
(`services/storefront`) requests sections through the protocol v5 client
(`packages/go/themeproto/client`). The separately distributed renderer and
the Theme CLI's local preview implement the same section contract.

## Requests

`GET <page URL>?section_id=<id>`

- 200 `text/html; charset=utf-8`: the section's markup with its standard
  wrapper (`<div id="merqa-section-<id>" class="merqa-section …" data-merqa-section-id …>`
  or the schema's `tag`/`class`), byte-identical to that section inside the
  full page for the same URL and query. When the section has custom CSS, the
  wrapper's first child is `<style data-merqa-custom-css>` (architecture §4.1).
- 404 when the id does not resolve (below) or the section is disabled.

`GET <page URL>?sections=<id>[,<id>…]`

- 200 `application/json`: an object keyed by every requested id; the value is
  the section's markup as above, or `null` when the id does not resolve.
- At most 5 distinct ids (duplicates count once).

Both forms:

- Every other query parameter works as on the page itself: `variant`,
  filters, `page`, `sort_by`, market prefixes and language. So
  `?variant=42&section_id=main` renders `main` for variant 42.
- Ids match `[A-Za-z0-9_-]{1,64}` (the save-time rule).
- 400 when both parameters are given, either is empty, an id is malformed,
  or `sections` names more than 5 ids.
- `GET` and `HEAD` only; other methods get what the page gets (405).

## Resolving an id

In order:

1. a section of the page's JSON template (`templates/<name>.json`);
2. a section of a section group the template's layout mounts with a literal
   `{% sections 'name' %}` (header, footer); a `.liquid` template uses the
   default `theme` layout for this lookup;
3. a section file `sections/<id>.liquid`, rendered with its schema defaults
   and the wrapper id `<id>` — the same markup `{% section '<id>' %}` places
   in a page. A section file need not appear on the page (as on Shopify).

A template id hides a group id of the same name.

## Pages that never answer with sections

Account pages, order received, order pay, checkout and cart answer a
section request with 404 (no fragment, nothing about the page), and so does
a page that does not exist. A page that redirects (market, renamed product,
`Route.Redirect`) redirects its section request to the same target with
`section_id`/`sections` kept.

## Caching

- Responses carry the page's cache rules: dynamic pages (collections with
  live filters, the cart) `no-store`; otherwise the page's `s-maxage` and its
  `Cache-Tag` set. Errors are not cached.
- Edge (`edge.md`): `section_id` and `sections` are whitelisted query
  parameters; valid values are part of the cache key, so a section never
  shares an entry with the full page or another section list. Values that
  break the rules above are dropped at the Edge (the request becomes the
  full page), like other unknown query values.
- Section requests share the page's read rate limit.

## Rendering cost

One request renders all its sections in one pass and, on hosted rendering,
one worker call with one theme snapshot (`MaxRenderSections` bounds the
engine at 16). Each request still makes the page's Bridge data call.

## Local preview

`merqa theme dev` answers the same requests from the workspace with the
same resolution, limits and errors. Editor preview hosts keep
`/__merqa/section` (overlay sequence aware, architecture §4.4).
