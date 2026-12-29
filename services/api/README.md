# Admin and integration API

The Go service uses Chi, Huma and the store's PostgreSQL database. Startup checks
configuration, storage and keys and runs an external app expiry pass. Health probes
are independent. The first business request initializes shared modules once.
Production loads Admin route groups on demand with the same session and team
middleware. Development and OpenAPI export register the full route set.

Run `pnpm dev` at the repository root for the [combined server](../server/README.md).
Use `pnpm openapi:export` to regenerate route contracts and `pnpm openapi:check`
to check drift. Development API documentation is available at `/api/docs`.

## Access and data

- [Company management](../../packages/contracts/customer-workspace.md#company-directory) uses customer read and write permissions. Company and first location creation share one transaction.

- Admin requests use the [Admin origin and session](../../packages/contracts/admin-host.md).
  [Team permissions](../../packages/contracts/team.md) cover staff roles, refunds
  and product deletion. Invitations and role changes are audited transactionally.
- Owners manage bearer credentials under Settings → Integrations. See the
  [integration API](../../packages/contracts/public-admin-api.md) and
  [external app authorization](../../packages/contracts/external-apps.md).
  [Admin MCP](../../docs/self-hosting/admin-mcp.md) at `/mcp` shares the owner
  credentials and business handlers.
- [Catalog edits](../../packages/contracts/product-editing.md), [collections](../../packages/contracts/catalog-collections.md)
  and [custom data](../../packages/contracts/custom-data-admin.md) use native records.
  [Digital delivery](../../packages/contracts/digital-products.md) resolves each
  variant against the product before storing its sale item and ordered files.
  Custom data audit entries contain identity, version and outcome only.
- [Order operations](../../packages/contracts/order-operations.md) require durable
  intents. Recheck unknown outcomes before retrying. Order permissions govern
  checkout recovery. [Inventory operations](../../packages/contracts/inventory-operations.md)
  manage locations, stock movements, purchases and transfers.
- [Shipping](../../packages/contracts/shipping.md), [reviews](../../packages/contracts/product-reviews.md)
  and [storefront redirects](../../packages/contracts/storefront-urls.md) are built in.
  [Merchant operations](../../packages/contracts/merchant-admin.md) cover batch edits,
  CSV validation, manual drafts and store portability.

## Uploads

Media configuration requires `settings.manage`. Full upload tests need jpegtran,
ImageMagick 6 Q16 `convert`, qpdf 10.6 or newer and Linux `prlimit`.
Provide private local scratch space for multipart bodies and pixel caches.
Uploads are limited to 20 MiB and 24 million pixels. PDF validation runs with a
clean environment, five seconds and 176 MiB of address space. qpdf 12.3 and
newer also receive global parsing limits. Reject files exceeding the parser budget.

## Themes and translations

[Device authorization](../../packages/contracts/theme-development.md) uses
short-lived attempts, explicit browser approval, one-time exchange and refresh
rotation. Store only token hashes. Recheck membership and scope on every request.
At most 5,000 attempts can be active. Poll intervals range from 5 to 60 seconds.

Theme writes persist complete immutable manifests in the same transaction.
No-op saves keep their version. Restoring a revision verifies content and creates
an unpublished copy. See the [theme catalog](../../packages/contracts/theme-catalog.md)
for object storage, previews and updates.

Translation reads return `source_digest` with `missing`, `unverified`, `current` or
`outdated` status. Include the digest on manual writes and clears. Saves check
source and translation file versions together. Unsubmitted fields keep their
baseline. See [CSV transfer](../../packages/contracts/markets-automation.md).

## Optional capabilities

The optional capabilities read their environment with the rest of the configuration at start-up (`internal/svc/config.go`, `config_media.go`); bootstrap does not read these variables itself. Each group is optional and all-or-nothing: without any of its variables the capability is off, with only part of a group (or a value of the wrong shape) the API refuses to start and names the variables. Start-up logs `cloud capabilities` with the groups that are on and off.

| Capability | Variables |
|---|---|
| `merchant_media` | `MEDIA_API_ORIGIN`, `MEDIA_PUBLIC_BASE`, `MEDIA_R2_STAGING_ENDPOINT`, `MEDIA_R2_STAGING_BUCKET`, `MEDIA_R2_STAGING_ACCESS_KEY_ID`, `MEDIA_R2_STAGING_SECRET_ACCESS_KEY` (HTTPS origins) |

Theme covers use a [local Chromium browser](../server/README.md) with a valid
`PREVIEW_ORIGIN`. The API reports an unavailable preview when the executable
cannot be found and no previously captured image is ready.
