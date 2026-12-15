# Theme development protocol v1

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

The market and visitor purpose gates in [Storefront tracking consent](./storefront-consent.md) govern visitor collection on Merqa surfaces. Both market modes are defined in its "Two kinds of market" section.

Status: implementation in progress. This contract fixes the intended protocol;
Device authorization is implemented; cloud theme upload/preview/publish remain
unavailable until implemented and verified. The executable plan is `docs/plan/2026-10-28-theme-cli-local-preview.md`.

## CLI

`merqa login [--server URL]`, `logout`, `whoami`; `theme list`,
`pull --theme ID --path DIR`, `dev [--port 9292] [--data live|sample] [--app-extension [HANDLE=]DIR]...`,
`check`, `package [--output FILE] [--cover FILE]`, `status`, `diff`, `push [--dry-run]`, `preview`,
`publish --revision ID`, `history`, `restore --revision ID`, `doctor`.
`--path` selects a workspace for local theme commands. Help is offline.
An unavailable command fails explicitly; it must never report fake success.
Default dev mode is live; sample requires explicit selection. Noninteractive
publish requires revision, expected main version and `--yes`.

`merqa theme package [--path DIR] [--output FILE] [--cover FILE]` builds the ZIP a catalog
release is uploaded from (Ops › Themes › Publish release), as
`shopify theme package` does for the Theme Store; it is offline and never
uploads. A store's own themes go through `push`; catalog releases stay an Ops
action with review, MFA and a reason (`theme-catalog.md`). The command runs the
full `check`, takes `theme_info`'s `theme_name` and `theme_version` (both
required; the version is at most 64 characters of letters, digits and `.+-`,
and is the release version to enter in Ops), and writes
`<handle>-<version>.zip` in the working directory unless `--output` names the
file. The archive holds exactly the snapshot's theme files at its root (no
directories, dotfiles, journals or other ignored entries), in path order with a
fixed timestamp, so the same files always give the same bytes and SHA-256. It
is read back with the platform's own archive reader (`themedev.ReadZIP`) and
checked again before it replaces the output atomically. The archive also
carries the release's catalog cover at `listing/cover.png` (`theme-catalog.md`),
taken from the first of: the workspace's own `listing/cover.png`, `.jpg` or
`.jpeg` (outside the theme snapshot), a `--cover FILE` (PNG or JPEG, at most
4 MiB), or a 2400×1500 screenshot (a 1280×800 desktop viewport at 1.875× pixel
density; a JPEG when the PNG would exceed 4 MiB) of the home page that the CLI renders on a
private loopback server with the built-in sample data (never a store's data)
and the preview runtime left out, captured headless by a local Chrome or Edge
(`MERQA_BROWSER` names the executable, else the platform's usual install
paths). Without a browser, or when the capture fails, the package is still
written, without a cover, and says why on stderr. A captured cover can differ
slightly between runs, so such archives are not byte-identical; their theme
files and manifest digest are. JSON details:
`{file, bytes, sha256, files, name, version, snapshot, cover}` with `cover`
one of `theme`, `file`, `captured` or `none`.

Exit codes: 0 success, 2 argument/validation, 3 authorization, 4 conflict,
5 retryable upstream/network, 6 incompatible protocol, 7 unknown operation result.
JSON is one object `{code, details, operation_id}` (operation_id optional);
long-running dev emits one JSON object per event. Progress goes to stderr.
No tokens, passwords, Woo keys, theme body or live page data in diagnostics.

## Files and manifests

Theme contract version 1 retains engine ValidatePath semantics for
layout/templates/sections/snippets/blocks/assets/config/locales. Development
files are exactly AGENTS.md, DESIGN.md, and Markdown under docs/theme-development/.
They are revision files, never public assets or renderer-readable includes.
Unknown root files and tooling directories are reported but excluded. Invalid
files inside theme roots fail. Symlinks and special files in included paths fail;
root itself cannot be a symlink. Reject traversal, encoded path bypasses,
case collisions, noncanonical Unicode, Windows reserved names and trailing dots.
A local scan is bounded to 8,000 directory entries and 16 levels, including empty
directories. Descendant reads use verified directory handles to resist rename races.
`.env*`, credentials, `.git/`, node_modules, `.merqa/` and editor temporary
files are never theme inputs. The CLI never executes theme-provided programs.

The complete set has at most 2,000 files and 64 MiB; text at most 1 MiB;
development Markdown at most 64 KiB. Asset limit is 10 MiB, matching the existing
engine (the plan's initial 16 MiB proposal is not a second limit). Assets use
existing engine validation; new uploads must additionally verify MIME against
an explicit allowlist. No archive expansion. Older revisions remain readable.
A manifest contains sorted `{path, kind, sha256, size}` entries. Digest hashes
path + NUL + raw SHA-256 bytes in sorted path order, matching starter manifests.
File bodies, not metadata, determine hashes. Snapshot readers are immutable.

## Runtime and local boundary

Development protocol, page schema, theme contract and runtime build are separate
compatibility dimensions. Unsupported versions fail with exit 6 before mutation.
Both adapters consume shared route, market selection and ViewModel rules;
transport and transaction state stay with their service. Engine renders only
preloaded data. Custom Data uses the existing finite data plan/projection.

Only exact bound loopback Host is allowed, including port. Origin, when supplied,
must match; cross-site fetch metadata is rejected. No CORS wildcard, LAN or tunnel.
Decode paths once and reject noncanonical, dot/backslash/encoded traversal.
Responses are no-store/noindex/no-referrer/nosniff. CSP restricts script/connect
sources and forbids frames/objects/base overrides. Only assets are public files.
No general file server, Admin proxy, credentials or analytics.
Live cart (as `shopify theme dev`): with `--data live` the server forwards only
`GET /api/storefront/v1/cart`, `POST cart/items`, `PUT|DELETE cart/items/{key}`,
`POST cart/coupons` and `DELETE cart/coupons/{code}` (same-origin, JSON, at most
140 KiB) to the store's live storefront origin, which `GET /api/v1/developer/whoami`
returns as `storefront_origin` (HTTPS, or HTTP on loopback/.localhost). The call is
server to server with the store's own Origin and only the cart token: the browser
keeps it in a local HttpOnly SameSite=Lax `merqa_cart` cookie; no customer session
is sent or kept. GET checkout (without a sample scenario) redirects to the store's
cart permalink `/cart/{id}:{quantity},…[?discount=]`, which starts the same lines in
a new cart there and opens its checkout; the cart token never leaves the CLI.
Sample cart: with `--data sample` the same cart calls are answered from the run's
own in-memory cart (same-origin JSON only) over the sample products, starting with
one sample shirt; discount codes are refused (422). Sample pages carry
`<meta name="merqa-cart" content="sample">`, and the starter's cart (2.0.0) then
uses that cart like a store's instead of a fixed sample cart; a sample scenario
still shows its fixed state. Nothing is stored past the run or sent anywhere.
Sample data also has a media library (`/__merqa/sample/*.svg`, served as images that
cannot run script on the preview's and the editor's origin), a main menu and policy pages, so the editor's image, menu and
customer field pickers and the platform pages' logo, navigation and footer work
offline; their sample references resolve to nothing on a store.
Every other write stays 405, except the local editor's below. Customer/order
reads, payment SDKs and checkout tickets are unavailable. Live read errors stay errors.

### Local editor

`merqa theme dev` serves the Admin theme editor (the same package,
`packages/web/theme-editor`, with a local adapter) at `GET /__merqa/editor` on its own
loopback origin: the preview's port plus one when free, any free port otherwise (printed at
start, `details.editor` in `--json`). The preview stays on `--port`; theme scripts running
there are another origin to the editor. It edits
the workspace's JSON documents only: `templates/*.json`, section groups,
`config/settings_data.json`, `config/checkout.json` and `config/accounts.json`; never Liquid, CSS, JS or
locales, and it never syncs or publishes (`push`, `publish` do that). Section and
theme-wide custom CSS (`custom_css`, architecture §4.1) live in those documents;
`theme check`, the editor's save and `push` validate them with the same engine rule as Admin.

- Each run makes a random token. Each load of the editor page starts a preview
  session: a new random preview id with an empty overlay whose sequences start over
  (the latest page owns the preview; an older page's overlay updates get 409
  `editor_replaced`). The page carries token, preview id and the preview's origin
  (`origin`) in `<script type="application/json" id="merqa-editor-config">` and sets the
  preview id as an HttpOnly SameSite=Strict `merqa_editor` cookie (cookies are per host,
  so the preview's port receives it). The editor page's CSP allows `frame-src` of the
  preview's origin only and https images (resource thumbnails).
- The editor's origin serves only the editor (page, app, endpoints) and the change
  stream `/__merqa/events`; the preview's origin answers 404 for `/__merqa/editor…`.
  The editor's origin refuses (403) any request whose `Sec-Fetch-Site` is `same-site` or
  `cross-site`, or whose `Origin` is another origin: a preview page is same-site to it.
- Every read of the workspace or the store (`context`, `resources`, `custom-data`,
  `fonts`) and every write needs `X-Merqa-Session: <token>` and, when sent,
  `Sec-Fetch-Site: same-origin`; writes also the exact editor Origin (overlay updates
  also `X-Merqa-Preview: <id>`). Errors are JSON `{code, message, details}`.
- The editor and its preview talk through a `MessageChannel` port the page's bridge
  hands over once per page (protocol v3, architecture §4.4): messages posted on the
  window, which any script in the preview could send, are not read. The bridge acts
  only on real user input (`event.isTrusted`), and the editor acts only on sections
  and blocks that exist. The preview frame is sandboxed without top navigation.
- `GET /__merqa/editor/context`: the editor context (same shape as the Admin API's,
  built by `tabcommerce.io/domain/themeeditor`) with `X-Merqa-Snapshot`. 422 while the
  workspace does not validate.
- `PUT /__merqa/editor/overlay {sequence, files}`: unsaved documents, kept in memory,
  validated like Admin overlays; sequences increase (409 `preview_sequence_stale`).
- `POST /__merqa/editor/session {}`: starts a new preview session without a page
  load, as the page load does, and answers `{preview}` with the moved cookie. An editor
  that reloads its documents in place (Load the version on disk) remounts with
  sequences starting over, so it opens one; the page load's own session serves the
  first mount.
- `POST /__merqa/editor/save {files: [{path, content, expected_sha256}]}`: under the
  pull/push workspace lock (423 `workspace_locked` while one runs), every hash must match
  the file on disk (`""` = must not exist; 409 `theme_file_conflict`, details name the
  paths), the theme must gain no validation issues (422), then each file is replaced
  atomically. The watcher reports the resulting version with `saved: true`, so the
  editor's own save neither reloads its preview nor counts as an outside change.
  `{path, expected_sha256, delete: true}` removes a file instead, like Admin's save-files:
  only alternate templates the editor creates (`templates/{product|collection|page|article|blog|metaobject.<type>}.<name>.json`,
  422 `document_invalid` otherwise), with the hash it read; the editor creates, duplicates
  and deletes templates this way, written at once.
- `GET /__merqa/editor/resources?kind=&q=&page=` and `POST /__merqa/editor/resources/lookup
  {refs}` (token): with live data every picker kind (product, collection, page, menu, image,
  category, article, blog) through the platform's `GET /api/v1/developer/resources` and
  `POST /api/v1/developer/resources/lookup` (the Admin editor's search and lookup,
  `theme.read`, the grant's store only, no-store). Image settings use the same media picker
  as Admin; `POST /__merqa/editor/media` (token, multipart) uploads through
  `POST /api/v1/developer/media`, which needs a `theme.write` grant (the one `push` uses).
- With live data settings connect to Custom Data like in Admin: `GET /__merqa/editor/custom-data/{definitions,
  definitions/{id}, fields, entries, entries/{id}}` pass through to the read-only
  `GET /api/v1/developer/custom-data/…` (theme.read, the grant's store; the CLI forwards
  only these five). The editor page's config lists what the data source supports.
- With live data `font_picker` settings use the store's font library like in Admin:
  `GET /__merqa/editor/fonts?q&category&cursor` and `POST /__merqa/editor/fonts/lookup`
  (token) pass through to `GET /api/v1/developer/fonts` and `POST …/fonts/lookup`
  (theme.read). Fonts are uploaded in Admin. Preview pages load the families they use from
  `POST /api/v1/developer/fonts/faces` (at most 20 per request) and render their
  `@font-face` rules; the page's `font-src` allows those files' origin, and the editor page
  allows `https:` fonts for the picker's previews. A family the library cannot describe
  renders with its fallback stack.
- With sample data: the sample product, collection, page, blog and article, no lookup, no
  media library or upload; Custom Data sources, checkout fields and library fonts show the
  saved value read-only, clearable, and point to Admin (library fonts render with their
  fallback stacks).
- Theme App Extensions (`theme-app-extensions.md` "Local development"): the context's
  `app_block_schemas` and `app_embed_schemas` list the run's apps, and every preview page
  renders their `@app` blocks and app embeds inside the render worker. Live data: the store's
  actively installed apps from `GET /api/v1/developer/app-extensions` (theme.read), loaded at
  the first render and again whenever the editor starts a session (page load or
  `POST /__merqa/editor/session`); a failed reload keeps the last apps. Sample data: the bundled
  first-party Reviews app, rendered against the sample products' reviews. `--app-extension`
  directories replace an app with the same handle. The change stream's `apps` digest changes
  with them, and open previews re-render.
- Editor preview requests are those with the run's `merqa_editor` cookie that are not a
  top-level document (`Sec-Fetch-Dest` other than `document`; all requests when the
  browser sends none). They render the workspace with the overlay, carry the shared
  editor bridge instead of the preview bar, may be framed by the editor's origin
  (`frame-ancestors http://<editor>`), and wait for the overlay sequence they ask for (409 until
  it is applied), as Admin previews do. Every other page stays `frame-ancestors 'none'`
  and shows the files on disk.
- The editor follows the change stream: a version it did not save refreshes its preview
  in place; documents it has no unsaved edits in follow the disk, and for documents it
  has, it asks to load the disk version or keep its own (the next save then expects the
  disk hash).
- Editor events (shared with Admin previews): selecting in the editor dispatches
  `merqa:section:select|deselect` and `merqa:block:select|deselect` (bubbling, `detail:
  {sectionId, blockId}`) on the selected element, deselects first; `merqa:section:load`
  follows an in-place re-render, then the selection is dispatched again.
  `window.__MERQA_PREVIEW__.selected` is the current selection. Only framed editor
  previews dispatch them. Section groups of type `overlay` are listed as Overlays.

The watcher follows filesystem events on the workspace directories and never polls
an idle workspace. Events coalesce (100 ms quiet, at most 1 s); then rescan a whole bounded
snapshot, validate, then swap atomically. Event overflow rescans; a watcher that cannot
start or fails stops the preview with an error instead of falling back to polling. Keep the last valid snapshot on error
but show an explicit unapplied-changes error. SSE contains version/errors only;
reconnection reports current state; a version written by the local editor's save also
carries `saved: true`; `apps` is the digest of the app extensions pages render (omitted
without apps), and a change reloads open previews like a new version. Pause/manual refresh permits multi-file edits.
Every response is pinned to one snapshot. Process shutdown closes watcher,
streams and HTTP listener. Port conflict is a visible error.

## Device identity and authorization

Authorization attempts last 10 minutes, access 15 minutes, refresh at most 30 days.
Device secret is high entropy; user code is single-use. Attempts not yet approved
are the explicit account-level store_id exception. Issued grants always bind
user/device/store, token hashes and current membership. Scope intersection:
theme.read/write/preview, publish separately. Bearer is accepted only on dedicated
developer routes, never generic Admin. Check revocation, membership and exit
state on every request. Rotate refresh; replay or unknown refresh outcome requires
new login. OS keyring preferred; explicit 0600 user config fallback only, never
workspace credentials. Admin approval/denial/revocation requires browser session.

## Data gateway

`/api/v1/developer/data/page-data` and `/api/v1/developer/data/products` accept only finite
public read plans, normalized relative paths, known query/market/locale fields (including the Section Rendering parameters, `section-rendering.md`).
Reject unknown fields, arbitrary URLs/headers, private fields and over-budget
requests. Store comes from verified device identity, never payload. Server
constructs signed Bridge requests. Responses live only in request memory; images
retain original WP/CDN URLs. Huma routes are the source of Admin OpenAPI.

## Sync, history, publish and cleanup

B/L/R compare per path including absence: unchanged, local-only, remote-only,
converged or conflict. Never silently overwrite a double edit/delete conflict.
Pull fixes one revision, verifies all bytes, journals backups, CASes local paths
again before replace and advances baseline only after full success. CLI lock
cannot exclude edits by other programs. Recovery must retain both versions.

Prepare/upload/commit/status/abort bind operation ID + digest + tenant + theme +
base revision. Same ID/digest replays; mismatched payload conflicts. At most two
active uploads/store, 24 hour TTL. Staged bytes are not visible theme files.
Complete validation and CAS replace manifest in one PG transaction; external
network I/O happens before locks. Missing/invalid blobs cannot commit. Tenant
ownership is required even when the global hash exists. Main sources create
idempotent unpublished copies; main cannot be committed directly. No force flag.

`merqa theme push --unpublished --name NAME` creates an independent draft.
Prepare carries `unpublished_name` with the complete manifest and operation
UUID. The server assigns the proposed theme ID before transfer and inserts the
theme and its first revision in the commit transaction. The operation occupies
a library slot at commit. Use the same push mode and name to resolve an
interrupted transfer. After the client verifies the committed receipt and
manifest, it advances the workspace binding to the new draft.


Every Save/translation/import/copy/update/restore records complete
immutable revisions; per-file Admin CAS stays compatible and main Save still
publishes immediately. No-op does not create content history. Rename is metadata.
Do not silently discard customized code in starter update. Preview fixes revision
and has separate mode from editor overlay. Publish binds candidate revision,
theme version/digest, main identity/version/digest, source drift acknowledgement
and operation ID under store lock. Unknown outcome queries status, never repeats
blindly. Propagation observation is distinct from committed mutation.

Keep last 50 revisions plus all current/live/preview/upload/current-and-previous
publication pins. Restore creates an unpublished copy. GC's PG lease/retry and
reference locking protocol covers all holders; grace >= maximum page cache life.
Exit revokes devices/uploads/previews before erasure; shared blobs held by another
tenant or starter survive. Linux worker isolation evidence and GC/exit closure
are prerequisites to enabling cloud custom-code mutation. Failure is closed.

### Device endpoint wire contract

All responses are private/no-store. `POST /api/v1/developer/authorization` accepts
`{device_name, scopes}` and returns device_code (256 bits), user_code (64 bits),
expires_in=600 and interval=5. The browser route `/developer/authorize` accepts the
user code; it never receives the private device code. `POST /developer/decision`
requires the existing browser session and store header, with `{user_code, approve}`.
`POST /developer/token` accepts `{device_code}`; `POST /developer/refresh` accepts
`{refresh_token}`. Successful exchange returns access_token, refresh_token,
expires_in=900, device_id, store_id and granted scopes. Pending/slow_down are 409,
denied/expired/consumed are 410; invalid tokens and revoked grants are 401.
`GET /developer/devices` and `DELETE /developer/devices/{device_id}` require the
browser session and act only on the current user's grants. `GET /developer/whoami`
and `POST /developer/logout` require the dedicated bearer. This does not install
bearer handling on any generic Admin route. Current role permissions are checked
again for each bearer request and refresh; theme.publish must be explicitly
requested and approved even when the current role permits themes.write.

Device attempts are the explicit short-lived account-level persistence exception.
Only approved attempts acquire user/store bindings. A refresh family's used token
hashes remain until that family expires, so any replay (including concurrent
refresh or a lost result) revokes the entire family. Grants and tokens expire
absolutely after 30 days; refresh cannot extend this deadline. Start and poll
have bounded request sizes and server-side polling limits. Device names are
plain display text, at most 80 characters; no host/user discovery is performed.

Attempt capacity is 5,000 unexpired rows per instance, serialized by a PG advisory
transaction lock. A bounded expiry prune runs when starting an attempt; reaching
capacity returns slow_down without creating a new attempt. Browser-only POST
`/developer/inspect` returns device name, requested scopes and expiry for a user
code, never its private device code or any issued token.

### Starter upgrade compatibility

`POST /api/v1/themes/{id}/update` rejects any merge that would discard merchant code with HTTP 409 `theme_upgrade_conflict`, listing affected file paths in error details. Validation failure with retained merchant code also rejects atomically. The source, its configuration, history and library size remain unchanged. Successful legacy response `dropped_code_edits` remains present and empty.

### Revision storage and writer transaction

`theme_revisions` owns an immutable complete manifest at one theme content version: tenant, theme, predecessor ID, actor (nullable for system/legacy baseline), source, protocol version, digest, starter lineage and creation time. `theme_revision_files` stores paths, hashes and sizes; document bodies remain deduplicated in `theme_blobs`, assets remain content addressed. Both tables carry `store_id` and composite tenant foreign keys. A migration records exactly one baseline at each existing theme's current version. Its digest uses the same sorted UTF-8 path + NUL + raw SHA-256 stream as the CLI.

All content writers hold the shared blob/erase advisory lock and the theme row lock; library creation additionally locks the store row, including empty libraries. A single snapshot recorder runs after validation/writes and before commit. A no-op save retains its version and snapshot. Actor comes from verified request context; system operations explicitly have no actor. Snapshot file inserts are allowed only in the transaction creating that revision; later updates and partial deletes are rejected. GC deletes whole revisions only. Store erasure serializes against all writers and retains blobs referenced by any other store's revision.

Retention pins, cloud transfer and conditional publication are implemented by the later sections below; final deployment/manual acceptance remains governed by the executable plan.

### Dedicated revision reads

Device grants access only `/api/v1/developer/themes`, `/themes/{theme_id}/history`, `/revisions/{revision_id}` and `/revisions/{revision_id}/file?path=…` with `theme.read`. Each request derives its store from the grant and rechecks current membership, expiry and revocation. The file response is JSON `{data:{content:<base64 bytes>}}`, bounded to the file type's limit; manifests contain the immutable revision and complete sorted `{path,kind,sha256,size}` list. No arbitrary source URL or asset-store path is exposed. The client validates the protocol, manifest digest, each file size and SHA-256; redirects and auth forwarding to asset origins are prohibited.

History returns the latest 50 retained records. `POST /api/v1/developer/revisions/{revision_id}/restore` requires `theme.write`, accepts only an optional name, validates all referenced bytes and creates an unpublished copy without modifying the live theme. Missing, deleted, foreign or expired revisions return 404; incomplete retained content returns 409 `theme_revision_incomplete`. All responses are private/no-store. Upload, arbitrary code execution and publish capabilities remain separately gated.

### Local pull transaction

A workspace binding records server/store/theme and the last remote revision manifest, never credentials or product data. The CLI acquires an exclusive workspace lock, compares base/local/remote per file, downloads a fixed revision and validates every byte and the complete resulting theme before replacing files. A durable journal is written before replacement. Each replaced file is first moved to a unique adjacent recovery name, checked again against the expected hash, then installed without replacing an unexpectedly created file. Directory handles reject symlink substitutions. Startup recovery rolls unfinished operations back only where current bytes still match that operation; conflicting user edits remain untouched and the journal/recovery files are retained for manual resolution. Baselines advance only after the complete final file set is rechecked. A completed operation retains its original files as recovery material; explicit pruning is a later maintenance concern, not part of successful pull.


### Live public data gateway

The API owns the admin Bridge secret but only the public key used to seal the
Storefront secret. It therefore uses new, fixed admin-signed Bridge endpoints
`/admin/theme/development/{markets,page-data,products,reviews}`. They call the same
public projection implementations as Storefront and never accept a route/method
for general Admin forwarding. Optional market context is signed using the admin
secret for exactly these endpoints. Unsupported Bridge versions fail explicitly.

Developer HTTP mirrors the four operations below `/api/v1/developer/data/`, under
`theme.read`, current device/store/role authorization and no-store responses.
Page requests accept only the six public route kinds, at most 200 public resource
references, bounded product filters/pagination, and version-1 Custom Data plans
with at most 200 finite validated public selections. No customer/order/cart IDs,
shopper headers, credentials, arbitrary URL, private object kind or mutation is
accepted. Bodies are at most 256 KiB; responses at most 16 MiB; each process permits
at most 32 concurrent origin requests and at most two per store, with a 20-second
deadline. Permit maps are released after requests, with no business-data cache.

The developer data body has `protocol_version:1`, `schema_version:1`, `context`
(for page-data/products), and `request` (except markets). Successful `data` is
`{schema_version:1,value:<public projection>}`. The CLI rejects an unknown schema
version. This describes the data wire independently of engine/runtime build
compatibility, which has its own pending handshake gate.

The local preview uses this gateway for page projection, market discovery, product
queries and public reviews. Grants stay in the OS credential store (or explicitly
selected Unix private file); request-local public DTOs are never saved. A bound
workspace must match the current server and store. Public Custom Data bindings
use the same graph projection as hosted Storefront. Only normalized public image
sources extend the local image CSP; script and connection policy stay same-origin.

### Synthetic scenario selection

`__merqa_scenario` selects fixed per-document fixtures: cart `empty`/`filled`/`error`, account `signed-out`/`signed-in` (the platform account center on sample data with the theme's `config/accounts.json`; a theme with `customers/app` renders that template as on the store, customer-account-pages.md), order confirmation `verify-email`/`login-required`/`error`, trusted checkout `filled`/`empty`/`error`/`success`. Unknown values use the default; private IDs, keys and emails are ignored. Checkout uses the shared trusted shell and validated brand/layout data, never a theme layout or payment SDK; a theme's own `templates/checkout` (checkout-takeover.md) is not served by `dev` yet. Scenario pages never write; outside a scenario, live preview uses the store's real cart as described above.

### Runtime handshake and worker deployment

`GET /api/v1/developer/runtime` requires the dedicated device grant and returns
`protocol_min`, `protocol_max`, `page_schema`, `theme_contract`, `engine_build`,
`runtime_build`, and `custom_code`. The engine build is the renderer's reported build ID.
The trusted runtime build identifies preview and checkout assets. Connected
pull/dev/sync check the development protocol, page schema, theme contract and
trusted runtime. `custom_code` remains false until the isolation gates pass.

Before admitting traffic the host runs the sibling `merqa-render --describe`
under the worker environment (5 seconds, 4096 bytes). Its single JSON object
contains `release` (string), `protocol` (integer), `theme_contract` (integer)
and `build_id` (string). Missing or malformed descriptions and protocol
mismatches fail startup. Only protocol equality determines worker compatibility.
Build IDs are logged for diagnostics. A missing executor fails closed.

| Protocol v5 operation | Request | Result and limits |
| --- | --- | --- |
| validate | snapshot and paths | validation issues |
| prepare | snapshot, template, up to 32 markets in order | references, data plan, font handles (4096 entries total, 2 MiB) |
| translatable | snapshot | content items (20000 items, 6 MiB) |
| schemas | snapshot of section, block and layout files | schema JSON, static blocks, layout groups by path (2000 files, 6 MiB) |
| email | up to 32 subject/body pairs, variables and check flag | per-item result or error, 6 MiB total |
| page, section, sections | v4 render fields and typed bindings | HTML or up to 16 section results |

Email subjects are single-line (4096 bytes source, 998 bytes rendered).
Bodies allow 256 KiB source. Each pair gets one second, 20000 steps and a
1 MiB output budget. Check mode parses only. Includes are forbidden.
Hosts merge unsaved overlays before freezing. Only immutable readers memoize
prepare by snapshot, template and ordered market chain, and schemas by snapshot.
Unknown operations and fields and oversized frames are rejected. The envelope
has no store identity, licensing or telemetry fields.

Every production API/Storefront render and save validation runs in a bounded
subprocess. A worker serves one request and terminates, with one exception
described under "Kept workers" below. Linux workers lower their address-space,
data, CPU-time, descriptor, process-count and file-size limits before reading
input. Workers receive only runtime memory and CPU settings in their environment.
The default worker deadline is three seconds (ten for CLI whole-theme validation).
The Liquid engine also budgets wall time, loop steps, filter results, recursion
and output. Wire input/output are bounded to 128/8 MiB. The single-store pool
queues before snapshot construction and monitors aggregate worker memory on Linux.
See `docs/ops/theme-development.md` for capacity settings. The host supplies only the authorized page's serialized
view model, evaluator form state, theme documents and asset URLs. Account pages carry
no customer data (the account API serves it to the browser); order pages may
contain the page-visible private fields already authorized by that route;
service/database/Bridge credentials are never input. CLI private
scenarios continue to contain only fixed synthetic fields.

#### Kept workers

The Storefront may keep the worker of a public page render and give it later
renders of the same store and the same theme snapshot, so the theme is sent and
parsed once (`WorkerProtocol` 5). The rules:

- **Which renders.** Only a live theme's public pages and their Section
  Rendering API requests: what they are rendered from is the same for every
  shopper. Previews, the editor's section renders, the cart, account, checkout,
  order and recovery pages, every save validation, and
  everything the API and the CLI render, get a worker of their own as before.
- **Never across stores or themes.** A kept worker belongs to one store and one
  snapshot. The snapshot is named by a SHA-256 over its content (file list,
  file bodies, asset and file addresses), so any change to the theme, a market
  override or an asset address is another snapshot and another process. Two
  stores with byte-identical themes still never share one.
- **What it keeps.** The snapshot, the templates parsed from it and what is
  decoded from its files alone (the settings schema); a new snapshot starts
  with none of it. Bindings, form state, header content, fonts and App
  extensions arrive with every request and are not kept. A worker serves one
  request at a time.
- **Resource limits.** Each request keeps its wall deadline. The session worker
  has the same file and memory limits as a one-request worker and a lifetime
  limit of 90 CPU seconds.
- **When it ends.** When its request exceeds the deadline or the output budget
  (that request fails and is not tried again) or the worker itself fails; after
  20 seconds of work in total; when it holds more than 64 MiB after a request
  (so waiting workers hold at most `RENDER_WORKER_IDLE` × 64 MiB); after
  waiting `RENDER_WORKER_IDLE_TIME` (default one minute); when more than `RENDER_WORKER_IDLE` workers wait (the least recently used goes first);
  and when the service stops. A request whose kept worker failed or was found
  dead is given a new worker once, within the same deadline.
- **Off switch.** `RENDER_WORKER_IDLE=0` gives every render its own process.

### Upload wire and storage (implementation slice)

Dedicated endpoints are `POST /developer/uploads` (prepare),
`PUT /developer/uploads/{operation_id}/blobs/{sha256}` (bounded base64 content),
`POST /developer/uploads/{operation_id}/commit`,
`GET /developer/uploads/{operation_id}` and
`POST /developer/uploads/{operation_id}/abort`, under `/api/v1`.
Prepare binds the caller's operation UUID, source theme, immutable base revision,
complete manifest/digest and matching runtime. It creates an unpublished copy
idempotently when the source is main. No endpoint writes main. The response
names the source, target, target base version, digest, state, expiry, missing
files and (after commit) immutable revision/version receipt.

`theme_uploads` and `theme_upload_files` are store-scoped platform metadata.
Store/theme locks serialize prepare/commit/abort with editor and exit writers.
Legacy staging uses a private directory at
`<ASSETS_DIR>.staging/<store UUID>/<operation UUID>/<sha256>`. Primary storage
stages the digest in the private theme object backend. Only verified bytes
mark a file ready. Global content hashes are reusable only after an existing
same-store current/history reference or public starter reference proves access;
an arbitrary manifest itself never proves ownership. Commit reads and validates
all bytes outside the transaction, then checks the target version/role again
and atomically replaces the whole manifest and records a revision/receipt.
Active upload rows pin their base/target revisions and ready content for GC.

### Fixed revision previews

`link` sessions pin the current immutable revision at creation; the new
`revision` kind pins the explicitly requested revision. `editor` keeps its
existing current-theme-plus-overlay semantics. Existing live link tokens are
bound to the current revision during migration, rather than silently following
later saves. A preview pin expires with its session (link: existing 7 days; revision: 24 hours),
rejects overlays, and never grants access across stores. At most 100 unexpired
preview sessions may exist per store. Exiting stores cannot create sessions.
Storefront resolves every token and expiry on each request and loads the pinned
version's immutable manifest; a newer save cannot be cached under an older key.

### Publication review and receipt

Publication uses a server review containing the candidate immutable revision,
current main revision (or null), and the development copy's source revision and
current source state. Copy/upload/restore/update record source lineage as audit
metadata. A changed or deleted source requires an explicit acknowledgement; the
acknowledgement is bound to the source revision actually reviewed.

The publication request carries a new operation UUID, candidate revision ID,
expected main theme/revision IDs, reviewed source revision ID (null if deleted or
absent), and the source-drift acknowledgement. Under the store/theme locks the
server rechecks all of them, performs the role swap, pins current and previous
published revisions, and stores a durable receipt in the same transaction.
Repeating the identical operation returns that receipt; reusing it with different
content fails. Status reads the receipt and separately reports whether the
current main still equals it. This is origin-state observation, not proof of
instant global edge propagation. Admin uses the same review/CAS as CLI.
Main-file saves continue to publish immediately and advance the same two pins.
A theme containing either publication pin cannot be deleted until superseded;
store erasure explicitly releases its own pins. Receipts are retained 30 days.

## Retention and exit

The existing PostgreSQL scheduler runs bounded `theme_gc` batches. Retain the newest 50 revisions per theme plus the current version, unexpired revision previews, active upload bases, committed upload receipts retained for 30 days, and current/previous publication pins. Audit predecessor/origin IDs are not retention pins. Expired device attempts and grants are removed in bounded batches. Upload and publication receipts remain for 30 days; clients never recreate a missing operation after 24 hours.

All reference writes share advisory lock 1464819720; GC takes its exclusive form. A new reference resets the global hash's unreferenced timestamp. Bytes are collected only after 48 continuous hours without any theme, retained revision, starter release or active ready-upload reference. This exceeds the current 25-hour response cache/stale window. GC rechecks references while holding the lock, and failed object deletion leaves its candidate for retry. Assets are verified under the shared commit lock before attaching a manifest, including starter installs that staged bytes earlier. Jobs and API must use the same ASSETS_DIR and PostgreSQL database. Staging is private and never served as assets; bounded directory scans remove terminal/expired operations and deleted-store orphans. Store exit atomically revokes developer grants, denies attempts, aborts active uploads and deletes previews before returning pending.

Public-data concurrency is bounded at 32 globally, two per store and one per verified device; 429 is a retryable capacity error.

Nested/static block documents, stable keys, wrappers and limits follow [the theme authoring rules](../../docs/theme-development/README.md).


### Native theme adaptation

Theme path segments may start with an underscore; traversal, hidden dot paths and
nonportable names remain rejected. `block_order` is the ordered active subset of
dynamic children. Stored dynamic children omitted from that list are retained,
fully validated and counted toward tree limits, but are not rendered or prefetched.
Duplicate/unknown ids and static ids in the order remain invalid. Editors must
preserve inactive entries and reserve their dynamic ids when adding or copying.
Native theme adaptation uses platform `{kind,id}` references; no Shopify handle
or AJAX compatibility is implied. Theme-supplied assets are platform assets;
merchant product images retain the existing public WP/CDN delivery contract.

Native image media contains `id`, `media_type: image`, one-based `position`,
`preview_image`, `src`, `alt`, `width` and `height`; variant featured media points
to the matching product image. This is a presentation mapping, not a copied
commerce record or a media proxy. Summary resource projections do not promise
variant data. Global, section and block color settings resolve to the same typed
color object after dynamic settings resolution. Independently hashed module
assets must resolve dependencies through their own `asset_url` values.

### Browser source editor

The authenticated Admin code editor reads the current immutable revision manifest
and individual text files (Liquid, JSON, CSS, JS, SVG, TXT and development Markdown).
Binary assets remain listed but not editable. Text is UTF-8 without NUL, at most
1 MiB (development Markdown retains its 64 KiB limit). New/delete file operations
use the same canonical path, whole-theme validation and manifest limits as CLI.

`GET /api/v1/themes/{theme_id}/code` returns theme metadata, fixed revision manifest
and deployment write capability. `GET /api/v1/themes/code/revisions/{revision_id}/file?path=`
returns text from that immutable store-owned revision, private/no-store.
`POST /api/v1/themes/{theme_id}/code` accepts operation_id, base_revision_id, path,
content or delete=true. The server derives the full manifest from that revision;
existing gated prepare/blob/commit handles atomic save, CAS and durable receipts.
Main edits create an unpublished copy. No browser code save publishes directly.
`GET /api/v1/themes/code/operations/{operation_id}` queries the receipt; POST to
its `/cancel` aborts an open upload. Reads need themes.read; mutations/status need
themes.write. Identity is the current browser store, never a body store or CLI grant.

Unknown responses retain the same immutable intent and UUID until status, retry
or cancellation resolves them. Prepared/transferring uploads resolve by exact
retry, cancel or existing 24-hour expiry; committed/aborted/expired are terminal.
The editor preserves unsaved text on errors, exposes conflict reload explicitly,
and warns before navigation with unsaved text. Saving a draft makes a revision
available to the existing preview/publication review workflow.

## Scheduled publication

A store may have one pending publication schedule. Creating it requires themes.write and the same reviewed immutable candidate/main/source identities and drift acknowledgement as immediate publication, plus a new operation UUID and RFC3339 run_at between one minute and 90 days ahead. The requested instant is stored in UTC; Admin displays the browser time zone explicitly. The same operation and identical payload replay the original outcome, including after cancellation. Changing a schedule means cancelling and reviewing a new intent.

The API owns create/read/cancel; Jobs owns due execution. Every 15 seconds it considers a bounded batch under the existing PostgreSQL scheduler. Execution checks the current candidate/main/source and dynamic-source capability again. No newer edit is overwritten. Publication role swap, current/previous pins, receipt, change notification and schedule committed state form one transaction under the store lock. Cancellation shares that lock: a committed schedule cannot be cancelled retroactively. Committed describes the authoritative theme selection, not global cache propagation.

Pending schedules pin the candidate revision and prevent candidate deletion. Changes to the candidate are permitted but cause terminal review_changed at execution. Manual publication may proceed and invalidates stale scheduled expectations. Disconnection cancels pending work. In the SaaS edition, a due schedule whose store's latest entitlement observation lacks `theme_scheduling` ends cancelled with `feature_required` without publishing (`billing.md` "Plan features"). Temporary capability errors retain pending with an actionable status and retry; after 24 hours past run_at they terminate failed. Worker/database outages retain pending and recover on restart; an execution more than 24 hours late fails instead of unexpectedly publishing stale work. Completed/cancelled/failed identities remain as small replay receipts; the Admin history lists the latest 20 with pending first. No product/order/customer data enters the schedule table.

Admin endpoints: `POST /api/v1/themes/{theme_id}/schedule` accepts the flat publication request plus `run_at`; `GET /api/v1/themes/schedules` returns at most 20 outcomes; `GET /api/v1/themes/schedules/{operation_id}` rechecks an exact intent; `POST /api/v1/themes/schedules/{operation_id}/cancel` cancels pending work. All use current-store identity and private/no-store responses. Schedule DTO includes operation/theme/revision/version/run_at/state/last_error/created_at. Invalid time returns 422; changed intent/review, occupied pending slot and cancellation after commit return 409. New routes use the existing themes read/write permission boundary.

## Theme checkout page

A theme may ship `templates/checkout.json|liquid` to own the checkout page,
with the platform payment element `<merqa-payment>` for payment. The page data,
the element's API and events, the script-inventory CSP (`external_origins`
in `config/checkout.json`) and the preview rules are in
`checkout-takeover.md`.


### Liquid setting

`{"type":"liquid","id":"custom_liquid","label":"Custom Liquid"}` holds merchant-entered HTML and Liquid, as on Shopify (the starter's **Custom Liquid** section and block). Where a section or block outputs the setting, the value renders as Liquid with the page's objects (`shop`, `request`, `routes`, `localization`, the route's `product`/`collection`/…, `closest`), its own `section` (and `block` for a block setting) and the normal tags and filters, so `{% render %}` reads the theme's snippets. It gains nothing theme files lack: the same engine, isolated worker, step/output/time budget, reader and Custom Data rules apply, there is no network or file access, and browser policy (CSP, same-origin Storefront API) is the theme's. As on Shopify, a value holds at most 50 KB and cannot use `{% layout %}`, `{% section %}`, `{% javascript %}`, `{% stylesheet %}` or `{% schema %}`, nor read `settings`, `content_for_header`, `content_for_layout` or `content_for_index`; `{% sections %}` and `{% content_for %}` are also refused because they would render other sections or blocks from inside a setting. Saves reject a value that is not a string, exceeds the size, fails to parse, uses a refused tag or an unbounded global lookup (`all_products[...]`), with the setting's pointer. At render time such a value, a render error, or a liquid setting reached again while one is rendering (a snippet re-rendering the same blocks) outputs nothing rather than its source. Liquid settings are not translatable and accept no dynamic source. Text settings keep their existing dynamic-source behavior.

### Form setting

`{"type":"form","id":"form","label":"Form"}` selects one of the store's built-in forms (`storefront-forms.md`). A saved value is `null` or the form's positive safe integer ID; it has no schema default, because a form belongs to one store. The Starter's **Form** section renders `snippets/native-form.liquid`: markup the theme owns, filled and submitted by `/__merqa/form.js`. Editor preview pages load that script themselves, so a form section added in the editor works without a page reload; previews never submit.

`app_form` is the setting of the removed app platform. The engine still accepts its saved `{app,collection,id}` so an older saved theme stays valid, and the editor says it has nothing to offer. No section, script or route serves it any more.

### Product options

`product.options_with_values[]` lists `{name, source_name, position, selected_value, values[]}`, and each value has `{id, name, source_name, selected, available, swatch, product_url}` and prints as its name. `name`, `selected_value` and `variant.options` are in the shopper's language (`translations.md` names the fallbacks). `source_name` is the name the merchant gave the option or value, resolved by its identity before any translation is applied, and equals `name` where nothing is translated. It never changes with the language. Themes print `name` and compare `source_name`: which options are swatches (`settings.swatch_options`) and which color a value names are decided on the source name. `data-quick-product-json` carries both.

### Collection and search filters

`collection.filters[]` and `search.filters[]` list the filters the merchant enabled, in the merchant's order. Every entry has `key`, `label`, `type`, `param_name`, `min_name`, `max_name`, `min`, `max`, `selected_min`, `selected_max`, `active`, `is_price`, `truncated`, `url_to_remove` and `values[]` of `{value, label, count, active, url_to_remove}`. A theme prints the engine's names and links as given and never builds a parameter name.

| `key` | `type` | Parameter |
|---|---|---|
| `availability` | `list`: `1` in stock, `0` out of stock | `filter.v.availability` |
| `price` | `price` or `number` with `is_price: true` | `filter.v.price.gte`, `filter.v.price.lte` |
| `tag`, `brand` | `list` | `filter.p.tag`, `filter.p.brand` |
| `option:<name in lower case>` | `list` | `filter.v.option.<name in lower case>` |
| `metafield:product:<ns>.<key>` | by its definition | `filter.p.m.<ns>.<key>`, with `.gte` and `.lte` for a number |
| `metafield:variant:<ns>.<key>` | by its definition | `filter.v.m.<ns>.<key>`, with `.gte` and `.lte` for a number |

- `list`: the shopper may choose several values. They arrive as repeated parameters; a value may itself hold a comma. `label` is in the shopper's language and `value` in the store's source language.
- `price` and `number`: `min` and `max` are the plain decimal bounds of the results, in major currency units for a price. `min_name` and `max_name` take the chosen ends. An empty parameter means no limit, so a plain GET form may submit its empty fields. Only a price shows a currency.
- `boolean`: `values[]` holds at most `1` (yes) and `0` (no). Themes word them; the labels are not for display. The Starter offers one switch for yes, and shows a no that arrived by link so that the shopper can take it back.

A configured filter can reach the theme with nothing to choose: no `values`, or neither `min` nor `max`, because no product in the results has that field. The Starter leaves it out unless it is active.

An option's name can be in any script. `handleize` keeps only Latin letters and digits, so build control ids from loop counters, not from `param_name`.

### Product specifications

`product.specifications` lists the product's fields the merchant placed in the specifications: definitions with a position that are open to the online store, ordered by position, each with a value on this product. An entry is `{key, name, type, is_list, value}`. `key` is `<namespace>.<key>`, `name` is the definition's own name, which has no translation yet, text values are in the shopper's language, and `value` has the same shape as `product.metafields.<namespace>.<key>.value`. The list is empty for a product without specifications. `product.metafields` does not change. The Starter's **Product specifications** block (`blocks/_product-specifications.liquid`) renders the list and prints nothing, not even its heading, while there is nothing to show.

### Prior selling price

Product summaries and individual variants can expose `lowest_prior_price` in the displayed currency's minor units. The summary reference belongs to the offer responsible for its displayed minimum. With the market switch enabled, the comparison and sale flag describe savings against the known reference. A missing reference suppresses the sale announcement. Themes format the amount with the normal money filter and a translated label. The label follows variant selection. Themes must not derive an advertised saving from raw regular price.

Unit prices use the shopper-visible offer, in market minor units. Optional `unit_price` has `amount`, `reference` (a measurement label such as “kg” or “100 g”) and `varies` for a variable summary. Selectable variants carry their own amount. Compare offers sharing a reference and show “from” for different amounts. For incompatible references use the unit price associated with the minimum selling offer. A missing measurement or disabled market setting omits the disclosure. Cart lines use the selected item before separately allocated coupon discounts.

Optional `tax_shipping_notice` exposes the displayed amount’s tax basis (`included`, `excluded` or `final` when Woo does not charge tax on the offer) and shipping (`calculated` for shippable goods, `none` otherwise). The translated shipping charge notice links to `shipping_url` when the merchant’s selected shipping information page is public. Otherwise show the notice as text. For a basket line the amount shown before the separate tax line is tax-exclusive. Rates, thresholds and available methods come from checkout.

Optional `delivery_time` is a plain-text merchant promise, e.g. `{"text":"2–4 Werktage","varies":false}`. A variable summary returns `{"varies":true}` when its offers differ. Themes translate the label and variant-selection prompt. A public page uses the sole country served by its storefront or the destination-independent promise. A cart reads the customer’s shipping country. At a multi-country storefront, country-only promises may be listed with their country codes until the address is known. Missing merchant data yields no invented period.

For shippable offers, `tax_shipping_notice.shipping_text` replaces the translated generic shipping label when the merchant has supplied terms for this market and language. Its link, when present, still points to the published shipping information. A virtual product uses the no-shipping wording.
