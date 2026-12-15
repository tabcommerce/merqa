# services/api

Go API：商家后台与编辑器后端（架构 §2、§8）。Chi + Huma，PostgreSQL。

启动时检查配置、存储阶段和密钥，推进一次外部应用到期清理。健康探针独立响应。首次业务请求才装配本进程共用的 API 模块与路由，并发调用等待同一次装配。注册函数只接线，不启动监听或调度。生产环境按路径分组注册后台 Huma 路由，每组都安装相同的身份与团队权限中间件。开发环境和离线导出保留完整注册。公共 API 独立注册，仍提供完整文档。Starter 版本比较读取发布清单中的摘要，安装与升级按需读取文件。

单店完整版（2026-12）：只有一个构建，没有 `-tags oss`、EE 或 Cloud 划分。Markets、翻译工作台、团队权限与托管媒体都在 `internal/modules`、`internal/http/routes`、`internal/bootstrap` 无条件接线。SaaS 订阅计费、订单配额、自定义域名、区域节点、运营后台和 Stripe Connect / Mollie OAuth 中继已删除；支付只有商家直连密钥。实例运维接口是 `/api/ops/v1`（`Authorization: Bearer $OPERATOR_TOKEN`）：App、Function、主题与字体目录及部署设备授权。

## Admin MCP

后台 `/mcp` 在公共 API 首次装配时注册，使用同一套店主凭据和业务处理函数。见[协议](../../packages/contracts/admin-mcp.md)和[连接指南](../../docs/self-hosting/admin-mcp.md)。

## 媒体处理依赖

完整上传测试需要发布镜像中的 jpegtran（libjpeg-turbo-progs）、ImageMagick 6 Q16 的 convert 与 qpdf。Linux 还需要 util-linux 的 prlimit。多段表单与大图像素缓存使用私有临时文件，部署时应给临时目录配置本地磁盘空间。把临时目录挂在内存文件系统上会使缓存与主进程竞争容器内存。上传大小上限仍为 20 MiB，位图画布上限为 2400 万像素。

PDF 校验支持 qpdf 10.6 起的发行版软件包。qpdf 在 5 秒、176 MiB 地址空间内运行，不继承进程环境。12.3 起另加 `--global` 解析限制，更早的版本没有这些选项，使用内置的 500 层嵌套上限。解析所需内存超出上限的 PDF（例如数万个以上的未压缩对象）按无效文件拒绝。

## Custom Data 管理与主题发布

后台在本店 PostgreSQL 中读写 Custom Data 定义、条目及资源文档，审计只记录身份、版本与结果。

持久化与主题引用的约定见 [Custom Data 契约](../../packages/contracts/custom-data.md)。

## 现有实现与开发

```bash
cp .env.example .env
go run ./cmd/server           # :8080；开发环境文档在 /api/docs
go run ./cmd/openapi          # 输出 OpenAPI YAML（用 pnpm openapi:export 写入契约）
```

| 变量 | 说明 |
|---|---|
| `POSTGRES_DSN` | 必填 |
| `ASSETS_DIR` | 本地 asset store（与 Storefront 共用）；ponytail：生产写 R2 |
| `ASSETS_BASE_URL` | 资源域名（`<base>/<sha256>/<文件名>`），字体预览用；开发环境默认 `http://localhost:8081/assets`，其他环境必填 |
| `OPERATOR_TOKEN` | 实例运维接口 `/api/ops/v1` 的 Bearer 令牌，至少 32 字符（如 `openssl rand -hex 32`）；留空则该接口关闭 |
| `SEALING_KEY` | 封存和解封 API 管理的集成凭据 |
| `STOREFRONT_SEALING_PUBLIC_KEY` | Storefront 公钥，封存店面密钥 |
| `PREVIEW_ORIGIN` | 固定预览源或带 `{token}` 的域名模板 |
| `STOREFRONT_ORIGIN` | 店面 origin 模板，含 `{handle}`（如 `http://{handle}.localhost:8081`）；新店铺的平台域名是 `<handle>.<域名>` |
| `PORT` | 默认 8080 |
| `APP_ENV` | 必填，只接受 `development`、`test`、`production`。放宽只在 `development`：其他环境关闭 `/api/docs` 与 `/api/openapi`，会话 cookie 为 `__Host-merqa_session`（`Secure`），商家站点只许公网地址 |
| `LOG_LEVEL` | debug / info / warn / error |
| `TRUSTED_PROXIES` | 可选。逗号分隔的受信反代 CIDR 或 IP，替换默认的回环（`127.0.0.0/8`、`::1`）；只有 TCP 对端在其中时才读转发头。账户邮件、设备授权起始与滥用举报的限流按解析出的客户端地址计（IPv6 按 /64） |
| `CLIENT_IP_HEADER` | 可选。客户端地址的转发头，默认 `X-Forwarded-For`（从右向左跳过受信跳）；Cloudflare 前置时可设 `CF-Connecting-IP` |

新增路由族：`internal/http/routes/<family>/handler.go` 实现 `Register(huma.API)`，在 `routes/registry.go` 的 `NewRegistry` 和 `NewDocumentationRegistry` 两处登记，然后 `pnpm openapi:export`。

## 商品写入

商品、变体和库存由本店的原生模块写入 PostgreSQL；版本冲突由 HTTP 层映射为 409。

后台新建带选项的商品时，和父商品一起提交 `variations` 与 `idempotency_key`。每个组合一行，最多 100 行。在 本店数据库的同一个事务里保存所有行和请求凭证；重试沿用原键。字段拒绝使用 `body.variations[行号].字段`，行号从零开始。

## 身份

`internal/http/identity` 的中间件读会话 cookie（development 为 `merqa_session`，其他环境只读 `__Host-merqa_session`，`Path=/`；30 天，库里只存哈希），检查当前数据库中的成员资格，并从单行身份表读取店铺身份。handler 用 `identity.User(ctx)`（账户级）或 `identity.Store(ctx)`（店铺级）；`routes/access.go` 的默认中间件在 handler 之前就要求会话和店铺，只有其中列出的操作只要会话或公开。所有路由前有 Go 的 `http.CrossOriginProtection`，拒绝跨站写请求。登录按客户端地址和邮箱限流；连续 5 次密码错误后每次再错都让账户等待更久（30 秒起翻倍，最多 15 分钟），等待期间与未知邮箱同样回答 401（`packages/contracts/account-recovery.md`）。

ponytail：角色只有 `owner`，没有邀请成员、找回密码、邮箱验证、"登出所有设备"；按 PRD FR-10 补。

## 本地店铺

开发环境与初始化步骤见[根 README](../../README.md)。
## 模块

| 模块 | 职责 |
|---|---|
| `modules/accounts` | 注册、登录（argon2id、失败锁定）、会话、按 membership 解析请求可用的店铺 |
| `modules/stores` | 店铺身份、名称与设置 |
| `modules/themes` | 主题库：安装 starter、复制、改名、删除、发布（预期线上主题 CAS）、保存（逐文件 `expected_sha256`，全主题校验，`main` 保存后 `NOTIFY theme_changed`） |
| `modules/editor` | 预览会话（token 只存哈希）、overlay 持久化（序号单调）；编辑上下文构建与 overlay 校验在共享包 `packages/go/domain/themeeditor` |
| `modules/products` | 本店商品、变体和库存，归类使用原生合集 |
| `modules/orders` | 本店订单、备注、履约、退款及幂等记录 |
| `modules/customers` | 客户资料、地址、备注和标签 |
| `modules/discounts` | 本店原生折扣读取；折扣写入暂时返回 503 |
| `modules/audit` | `audit_events`：每次经 Admin 写入 的操作人、字段、前后值与结果；`GET /api/v1/activity` |
| `modules/resources` | 后台资源选择与引用 |

Custom Data 后台接口见[契约](../../packages/contracts/custom-data-admin.md)。

市场与翻译（架构 §5.6）：核心 `modules/markets`、`http/routes/markets` 提供 `GET/PUT /api/v1/markets`（整体替换、版本比对，附国家/币种/语言选项与冲突插件；版本边界见下文）；`modules/marketpricing`、`http/routes/marketpricing` 提供 `GET/PUT /api/v1/markets/{market_id}/prices`（固定价，`null` 清除）；`modules/translations`、`http/routes/translations` 提供 `GET /api/v1/translations`（按类型和语言列出对象及翻译状态）与 `GET/PUT /api/v1/translations/{object_type}/{object_id}`（`?locale=`，只发改动字段，`null` 清除）。主题文字翻译 `GET/PUT /api/v1/themes/{theme_id}/content`（`modules/themes/content.go`）读写主题文件 `config/content.<locale>.json`，走主题保存的版本比对与校验，只接受主题里真实存在的文字设置。数据只在商家 WordPress，审计只记录市场设置与改了哪些翻译字段，不记录译文正文。

主题按 Market 覆盖（`packages/contracts/theme-market-overrides.md`）：`config/markets.json` 与 `*.context.<market>.json` 是主题文件，编辑器上下文把它们列为 documents 但不列为模板或区块组（`packages/go/domain/themeeditor`）。核心构建在编辑器保存、代码保存、CLI 上传（prepare）、ZIP 导入与预览 overlay 上一律拒绝写入它们（`403 theme_market_overrides_unavailable`，`modules/themes/market_overrides.go`、`modules/editor`）；EE 的 `bootstrap/themes_ee.go` 经 `modules.Options.ThemeMarketOverrides` 打开。

内容与菜单路由经 `modules/content` 读写本店数据库。

商品标签管理复用 `modules/content`、`http/routes/content` 的 kind=tags：搜索分页、幂等新建、版本化更新与删除，记录 tags.create/update/delete 审计。原商品标签建议接口继续保留。分类列表逐页读取 Woo 全部分类，后续页失败时拒绝返回残缺树。

变体管理 DTO 包含 virtual、dimensions、backorders、stock_managed_by_parent；manage_stock 表示自有库存，weight/dimensions 为空表示继承。VariationInput 增量映射到签名 Woo batch，不带版本与库存数量；不把继承值写回变体覆盖。

商品媒体与文件的元数据归本店持有，文件由已配置的存储后端保存。

Collection 沿用 content 模块 version/idempotency 语义，kind=collections，输入 collection 配置。商品 query 的 collection 范围经签名 WooRest 传递，只读并在分页前过滤。Category API 仅保留层级分类字段。

## Storefront password

`stores` owns `GET/PUT /api/v1/store/password` (storefront-password.md): the switch, the shared password and the visitor message on the store row, saved against a version (a digest of the access token); every change to the switch or the password replaces the token, ending admissions, and turning it on bumps the store's cache generation. New stores serve with a generated password.

## 自有统计设置

会话统计与订单来源始终采集，没有商家开关，也不属于任何付费功能（2026-11-25）。报表需要 `analytics.read`。契约 `packages/contracts/analytics.md`。

## 客户事件

`internal/modules/customerevents` 与 `/api/v1/customer-events/*` 保存商家自己的 Google 跟踪代码管理器容器（`google-tag-manager`）和 Meta Conversions API 设置（`meta`），后台位置是 Settings › Customer events（契约 `packages/contracts/customer-events.md`）。Conversions API 令牌用 `SEALING_KEY` 封存，保存前用商家令牌检查数据集，可选 `META_GRAPH_VERSION`。

Google 与 Meta 推送渠道（Merchant API 同步、Meta 目录推送及其 OAuth）已删除（`docs/plan/2026-11-30-product-feeds-1-push-removal.md`）；部署里遗留的 `GOOGLE_OAUTH_*`、`META_APP_ID`、`META_APP_SECRET`、`META_LOGIN_CONFIG_ID`、`META_REDIRECT_URI` 被忽略，可以删除。商品通过商品 feed 链接到达广告平台。

## GA4 退役

内置 GA4 配置、OAuth、报告及 traffic 路由已移除，migration 24 删除旧凭据、配额、缓存与调度记录。发布时先停旧进程；删除凭据不等于撤销 Google 账户授权。

Local visual fixture (synthetic reports; does not prove Woo/PG semantics): `PW_COMMERCE_BROWSER_TEST=1 go test ./internal/bootstrap -run TestCommerceAnalyticsBrowserFixture -v -timeout=55m`, API `127.0.0.1:8087`; run Admin with `API_ORIGIN=http://127.0.0.1:8087` and visit `/store/42eb8a2b-223c-4afd-811b-bec72dbb667a/analytics`. `POST /api/v1/demo/state?value=empty|error|connected|populated` selects fixture state; `POST /api/v1/demo/stop` closes it. Account/membership are synthetic and listener is loopback only.

所有路由都由 `internal/http/routes` 与 bootstrap 无条件注册，运行服务与 OpenAPI 生成使用同一列表。

## 团队（FR-10）

`internal/modules/team` 管理四种员工角色和独立退款/商品删除授权；Owner 仍在核心 `memberships`。成员解析、店铺列表扩展与全路由鉴权由 `bootstrap/team.go` 注册。邀请和角色变更在 PG 事务内审计，不保存 Woo 数据。见 [团队契约](../../packages/contracts/team.md)。

本地 UI 验收：`PW_TEAM_BROWSER_TEST=1 go test ./internal/bootstrap -run '^TestTeamBrowserFixture$' -v -timeout=50m`，监听 `127.0.0.1:8090`，使用全新 PG schema、真实认证和团队 API，Woo 为无外部网络的合成响应。Admin `API_ORIGIN=http://127.0.0.1:8090`、端口 `5184`，访问 `/api/v1/team-fixture/login?role=owner`。`POST /api/v1/team-fixture/stop` 清理 schema。此夹具只证明 UI/权限流程，Woo 行为仍由真实 Woo 套件证明。

### 翻译 CSV 传输

翻译 CSV 的选择、预览与版本约定见 [Markets Automation](../../packages/contracts/markets-automation.md)。

## Merchant operations and exit

Core products owns bounded batch edits and CSV validation; core orders owns unpaid manual drafts and reviewed shipments. All commerce remains in Woo. Owner configuration export composes a tenant-scoped theme archive and explicit public store fields. Core store exit persists withdrawal and its audit in one transaction; cloud injects a Stripe subscription/Checkout guard using that same transaction. Rotation/publication reject pending exits. Deletion requires a confirmed disconnect and removes private unreferenced theme bodies under a lock shared by theme writers. See `packages/contracts/merchant-admin.md`; migration 000018 is required. Stripe sandbox is explicitly deferred.

主题翻译读取返回 `source_digest` 和 `missing/unverified/current/outdated` 状态；每个手动写入/清空字段必须携带读到的摘要。保存事务同时校验原文与译文文件版本，确认同值可更新基线，未提交字段保留原基线。CSV overwrite 同值可确认待核对/过期译文，fill_missing 不确认已有译文。详见 `packages/contracts/theme-translation-status.md`。

## Product review administration

Review moderation, private media preview, invitation policy (`merqa_review_invitation_settings`), and uncertain delivery acknowledgement are exposed to the first-party Reviews App via restricted Public API scopes (`reviews.read`, `reviews.write`, `reviews.settings`) under `/api/public/v1/reviews/*` (migration 000092). The legacy core Admin `/api/v1/reviews/*` routes have been removed. `modules/reviews` continues to initialize per-store sealed capability keys for API/Jobs and Storefront; no reviews, email addresses, customers, orders or media are copied to platform storage.

## Optional capabilities

The optional capabilities read their environment with the rest of the configuration at start-up (`internal/svc/config.go`, `config_media.go`); bootstrap does not read these variables itself. Each group is optional and all-or-nothing: without any of its variables the capability is off, with only part of a group (or a value of the wrong shape) the API refuses to start and names the variables. Start-up logs `cloud capabilities` with the groups that are on and off.

| Capability | Variables |
|---|---|
| `merchant_media` | `MEDIA_API_ORIGIN`, `MEDIA_PUBLIC_BASE`, `MEDIA_R2_STAGING_ENDPOINT`, `MEDIA_R2_STAGING_BUCKET`, `MEDIA_R2_STAGING_ACCESS_KEY_ID`, `MEDIA_R2_STAGING_SECRET_ACCESS_KEY` (HTTPS origins) |
| `theme_cover_capture` | `CLOUDFLARE_BROWSER_API_TOKEN` with `CLOUDFLARE_BROWSER_ACCOUNT_ID` (or `CLOUDFLARE_ACCOUNT_ID`); optional `CLOUDFLARE_API_URL` |

## Theme CLI device authorization (development)

`modules/developer` and `/api/v1/developer/*` implement short-lived device attempts,
browser approval, one-time token exchange, refresh rotation, listing and revocation.
Migration 26 is required. Only hashes are stored. Dedicated bearer endpoints do
not create an Admin session; membership, scope and store-exit state are checked
on each request. Team membership resolution reuses the caller's transaction.
Pending attempts are the documented account-level exception before store selection.
At most 5,000 unexpired attempts exist per instance; polling is serialized and
limited to 5–60 second intervals. Expired attempts are pruned in bounded batches.
Cloud code upload and revision publication are still unavailable.

Manual local fixture: `PW_DEVELOPER_BROWSER_TEST=1 go test ./services/api/internal/bootstrap -run '^TestDeveloperBrowserFixture$' -v -timeout=50m`.
It listens on 127.0.0.1:8097 with a disposable PG schema, synthetic account/store and
no Woo connection. Set Admin `API_ORIGIN=http://127.0.0.1:8097`, then visit
`/api/v1/developer-fixture/login`. Stop with POST `/api/v1/developer-fixture/stop`.

Theme revision foundation (migration 27): all install/save/copy/translation/
update writers record immutable complete manifests in the same transaction. No-op
saves retain their version. The migration creates one baseline for each old theme.
Starter updates reject conflicting/incompatible custom code. Dedicated developer
read/history/file/restore endpoints recheck bearer grants and tenant ownership;
restore verifies content and creates an unpublished copy. Store exit and deletion
serialize with writers; historical references protect other stores' blobs.
Publication pins, upload sessions and retention GC are still pending plan work.

公开商品/变体字段可保存显式 `filterable`；`POST /api/v1/metafield-definitions/{id}/reindex` 使用 definitions.write、预期字段/schema版本及幂等键。能力目录仅开放已支持的筛选类型，不开放排序/全文搜索配置。构建状态由 Woo 返回，平台不保存索引。

Product completion adds scoped object previews and Resend recovery/email verification. Apply migrations 33–35 (46 replaces account links with emailed codes); account email requires `RESEND_API_KEY` and `RESEND_FROM` together. See [operation and acceptance guide](../../docs/ops/product-completion.md) for setup, security boundaries and deferred acceptance.

配送设置使用本店 PostgreSQL，金额由 Go 算价。接口约定见 [shipping.md](../../packages/contracts/shipping.md)。

## Storefront URLs

后台跳转规则由 `modules/storefronturls` 管理，见 [storefront-urls.md](../../packages/contracts/storefront-urls.md)。

## Unified product editing (2026-11-06)

Product organization, lifecycle/publication and product-page collection membership follow `packages/contracts/product-editing.md` (repository-relative). This supersedes older standalone Brands/category/tag workspace and product publishing descriptions. Woo remains the sole merchant-data owner; native legacy classifications are preserved without automatic mapping.

后台订单工作区读写本店订单、视图及备注。

### Customer workspace

`modules/customers/workspace.go` orchestrates `/customers/workspace`, `/customers/segments`, `/customers/{customer_id}/profile`, `/customers/bulk-tags` and `/customers/export`. Woo owns current profiles, consent, annotations and segment predicates. Selected export is bounded to 100 identities and neutralizes spreadsheet formulas. Notes/tags require expected_version; audit writes store counts, never profile contents or customer notes.

Order operations use the native Woo snapshot/version at `GET /orders/{id}/operations`.
Line edits, return authorization/receipts, closing and linked unpaid replacement orders
require durable UUID intents. Unknown outcomes are rechecked or explicitly reviewed
under a current version; the platform audit retains IDs/counts, never commerce replicas.
See `packages/contracts/order-operations.md` for eligibility and stock/financial boundaries.

Authenticated theme code routes call the themes module for immutable revision reads and gated draft-only saves. Existing upload receipts, expiry, CAS and tenant locks remain authoritative; browser sessions never become developer bearer credentials.

The storefront commerce group carries Woo-owned homepage SEO preferences through the existing versioned settings protocol. Public rendering consumes its optional Shop fields only on the index route.

Theme scheduling uses the reviewed publication request and a UTC run_at. Current-store themes.read/write permissions protect list/recheck/create/cancel; one pending intent per store, same-operation replay, pending deletion pin, and store-exit cancellation. Jobs owns execution; see theme-development.md.

## Independent integration API

> **Direction (2026-12-10).** Owner-created API credentials, custom webhooks and this public API are the third-party surface now that the app platform is decided for removal ([decision record](../../docs/product/2026-12-10-ghost-form-architecture-decision.md)). Credentials and custom applications merge into one integration object and every scope and topic opens to the owner (roadmap §7A, G1). The API is to be answered on the Admin host only, never on the storefront host.

店主在「设置 → 集成」管理 API 凭据。公共 REST 使用 Bearer 身份，路由及响应结构见 [Public Admin API](../../packages/contracts/openapi/public-admin-api.openapi.yaml)。

## Checkout recovery

`internal/modules/recovery` 读取本店结账与恢复记录，订单权限适用于后台找回操作。

`internal/modules/inventoryops` 管理本店库存地点、库存移动和购买 / 调拨单据。

The built-in shipping module uses Shippo for new address-delivery labels. Sendcloud is retained for existing label documents, cancellations and reconciliation. External fulfillment systems can use the restricted public `shipments.write` scope (`POST`/`DELETE /api/public/v1/orders/{order_id}/shipments`, see `packages/contracts/public-admin-api.md` "Order shipments") and the order shipping facts on `GET /api/public/v1/orders/{order_id}`, including `fulfillment_locations` and each shipment's `location_id`; `POST` shipments accepts an optional `location_id`.

App platform (`packages/contracts/apps.md`): `modules/apps` owns the catalog (publishers, apps, immutable manifest releases checked against the capability catalog in `capabilities.go`), store installations, the one-time authorization code with PKCE, the token endpoint with refresh rotation, uninstall, and the ops operations; `cloud/http/routes/apps` registers the owner's Admin routes (`/api/v1/apps…`) and the token endpoint (`/api/apps/v1/oauth/token`, mounted outside the session and bearer middlewares); `cloud/http/routes/ops/apps.go` is the ops console's side. An installation's access token is a row of `integration_tokens` with `installation_id`, issued and revoked through `modules/integrations` (`IssueForInstallation`, `RevokeForInstallation`): admission, quotas, receipts and audit are the public API's own, and owner management never sees those rows. The restricted `GET /api/public/v1/markets` is registered in core and reads through a reader the EE edition wires. What needs the store's Woo or the app's endpoint afterwards is finished by `services/jobs` (`app_reconcile`, `app_events`). No commerce data is stored for apps.

App shell (`packages/contracts/app-shell.md`): `modules/apps/shell.go` answers which installed apps a store member may open (`GET /api/v1/apps/installed`: the member's share of each app's scopes by `ScopePermission`; an empty share hides the app unless the grant itself has no scopes and the member is the owner), keeps each member's pinned order (`PUT /api/v1/apps/pins`, table `app_pins`, migration `000066`) and issues the session token of an open app (`POST /api/v1/apps/installations/{id}/session`: five minutes, EdDSA, audience = the app, a per-app pseudonym instead of the user ID). These three operations are open to every member (`team.access` in the team policy); installing, authorizing and uninstalling stay owner-only. The signing key is derived from `SEALING_KEY` (`packages/go/platform/appsession`), never stored; its public half is served without authentication at `GET /api/apps/v1/session/keys`. A session token is not a credential for any platform route (`TestSessionTokenOpensNoPlatformAPI`).

App data rows (`packages/contracts/app-data.md` "Rows"): the public API's six `app-data` operations are registered in core (`http/routes/publicapi/appdata.go`, no scope, refused unless the credential is an app installation's) and implemented by the edition through `edition.PublicAppData`; without it they answer 404 `app_data_unavailable`. The cloud implementation is `modules/apps/rows.go` `AppData`: the installation is the credential's and must be `installed`, the command goes to the store's row engine (`woo.Client.AppDataRows` → `/admin/app-data-rows/{action}`) with values as the JSON they were, and the engine's refusal (`woo.AppDataRefusal`: reason, field, numbers) becomes a `RowsError` with the platform's own words. The platform stores no row and audits none.

Apps and the store's discounts: an automatic discount created through the public API with an installation's token gets the internal code `merqa-auto-app-{app handle}-{32 hex}` (`modules/discounts.AppCodePrefix`, decided in `http/routes/publicapi/discounts.go` from the admission; other callers keep `merqa-auto-{32 hex}` and the Admin's own `merqa-auto-{uuid}`). No caller chooses it. A manifest's optional `links.discount.path` and the app's handle reach the Admin with `GET /api/v1/apps/installed`. `internal/bootstrap/discount_app_cloud_test.go` is the conformance test of the first app (`services/discount-app`): the platform and the app as two HTTP servers; the test-only `tabcommerce.io/discount-app` requirement in `go.mod` exists for it.

Custom applications extend `modules/integrations` and `http/routes/integrations`. Only owners manage `/api/v1/applications`; platform SQL stores installation metadata and linked-token lifecycle, while `/admin/applications/*` keeps callbacks, signing secrets and notification receipts in Woo. Pending/paused grants block linked API admission, removal revokes the token, and stale acknowledgements cannot override newer commands. Source-site replacement requires confirmed native removal; same-source connection repair remains available. See `packages/contracts/application-events.md`.

## Merchant media

媒体设置由 `modules/content` 提供，后台操作受 `settings.manage` 保护。

Forms is the second public-protocol conformance client (`apps/forms`, test-only Go requirement and `internal/bootstrap/form_app_test.go`). A manifest may explicitly declare `scopes: []` only with data collections; migration `000070_app_scopeless_grants` allows empty scopes on app installations and their tokens while ordinary merchant credentials remain nonempty. Owner-only shell admission applies to the original zero-scope grant, never an employee’s empty share of a scoped grant. Public app-data admission still binds each operation to its installation, and business operations still require their own scopes.

### Product feeds

API and Jobs must use the same private THEME_OBJECT_R2_* bucket, or mount the same private THEME_OBJECT_DIR on both processes in directory deployments. Grant access to feeds/. Set FEEDS_PUBLIC_ORIGIN on API to the HTTPS origin of the dedicated feeds host. Its vhost forwards only /f/ to API and redacts path and query from access and error logs. See [the feed contract](../../packages/contracts/product-feeds.md).

主题预览遵循 [admin-host.md](../../packages/contracts/admin-host.md)。自托管默认 `PREVIEW_ORIGIN=https://shop.example:9443` 与 `MERQA_PREVIEW_LISTEN_ADDR=:9443`，或单独配置精确子域。仅通配模式同时设置 `PREVIEW_DOMAIN` 和带 `{token}` 的模板。
