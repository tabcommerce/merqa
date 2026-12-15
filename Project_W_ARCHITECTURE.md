# Merqa 系统架构

**版本：** 2026-12-10 独立单店引擎基线（架构 B），2026-12-13 修订。系统边界以本文为准；产品范围见 PRD；分波顺序见 总路线图。

**2026-12-10 修订（已落地）：**所有者拍板「电商版 Ghost」形态（决策记录）：删除 `store_id`、删除 App 平台与 Functions、后台与店面分源、官方托管起步每店一台 Fly Machine。前四项的引擎侧改动都已合入。

**2026-12-13 修订（实施中）：**开闭源边界定为 Plan A：交易内核开放并可独立编译，后台前端、`merqa-render` 与主题开发 CLI 移入私库永久闭源，免费提供编译产物（§1.5、§13）。实施步骤见拆分计划。

**读法：**「目标」是终局约束，代码必须向它收敛；「现状」是代码事实；没有区分的段落两者一致。旧的「挂载 WooCommerce 的多租户 SaaS」架构封存在远端分支 `archive/woo-saas-v2`（Tag `archive-woo-saas-2026-12-10`），本文完全取代它。

## 0 结论

1. **PostgreSQL 是唯一权威主档。**商品、变体、选项、集合、metafield、客户、地址、库存、订单、退款、支付账本、税区 / 税率、Markets、翻译、主题、表单与评价都以 PostgreSQL 为唯一事务权威。没有商品分类：分组用集合，规格与筛选用 metafield。没有实时的 WordPress / WooCommerce PHP Bridge。
2. **一店一进程一库，没有 `store_id`。**每家店是一个独立的 `merqa-server` 进程加一个独立的数据库；自托管与官方托管是同一个二进制。永不做多租户：不按 `store_id` 共享进程或库。业务表没有 `store_id` 列，店铺身份存单行身份表（§2.2）。
3. **单一 `merqa-server` 进程入口。**API、店面、后台任务、内置功能与内置集成合流为一个二进制；支付是它自启动的子进程，用最小权限数据库角色。主题渲染由按需启动的 `merqa-render` 子进程执行。除此之外没有常驻进程。
4. **高密度资源纪律。**单店连接池总上限 ≤ 16，没有常驻钉死会话的 `LISTEN`，没有跨店或空转的周期任务，空闲可休眠。
5. **迁入单向只读。**原 Bridge 收缩为单向、只读、迁完即删的迁入工具。
6. **资金直连。**Stripe 与 PayPal 使用商家自有密钥直连。
7. **整店可带走。**迁移包 = 逻辑数据库导出 + 媒体包 + 含 `SEALING_KEY` 凭据重封存信息的清单。
8. **托管在仓库之外。**Merqa Host 的控制面、CDN 与托管发信是外部闭源系统；引擎不依赖它们。
9. **扩展性是 Ghost 形态。**没有 App 平台，没有 Functions。Reviews、Forms、Migration 是核心内置功能；Klaviyo、Shippo 是设置里的内置集成。第三方只经五项扩展面接入（§10）。
10. **后台与店面分源。**后台在独立子域（或单域后备端口）；店面一侧不挂载后台路由与 Cookie（§1.4）。
11. **内核开放，边界在进程与文件上。**`merqa-server` 公开源码、可独立编译；店铺运行时使用的闭源组件是 `merqa-render` 程序（经进程间协议调用）与后台静态文件 `admin/dist`（经 HTTP 提供）。开发者另用闭源主题 CLI。内核不 import、不链接、不内嵌任何闭源源码（§1.5）。

## 1 进程与部署

### 1.1 运行形态

```text
店面 Host ──▶ ┌──────────────────── merqa-server（单二进制）────────────────────┐
              │ 店面 SSR / Storefront API                                        │
后台 Host ──▶ │ 后台与公共 API │ 后台任务 │ 内置功能（评价、表单、迁入）│ 内置集成 │
              │                 支付边界（独立最小权限 DB 角色）                  │
              └──────┬────────────────────────┬──────────────────────┬──────────┘
                     ▼                        ▼                      ▼
        merqa-render（按需子进程）   PostgreSQL（一店一库）   对象存储（本地卷 / S3 兼容）
        只收到本次请求的主题与数据
```

- 首选部署是原生安装：`merqa-server` 由 systemd 托管，自己终结 HTTPS（Let's Encrypt，TLS-ALPN-01），用一个专属的 PostgreSQL 18 集群。Docker Compose 是备选：一个 `merqa` 容器加一个 PostgreSQL。两者用同一版程序。不需要 Redis、消息队列、WordPress 或 PHP。
- 自托管与官方托管运行同一个二进制、同一种形态：一店一进程一库。没有多店共享进程或共享库的部署方式。
- 常驻进程只有主进程与支付边界。`merqa-render` 由有界的进程池按需启动，空闲到期即退出。不存在按能力拆出的 App 进程、Functions 执行器或它们的私有库。
- 自托管实例直接对外服务即可用。CDN、WAF 与防刷是可选的前置层；Merqa Host 默认提供（§12）。
- 单二进制内部仍按职责分模块，模块之间通过 Go 接口与 PostgreSQL 协作，不通过进程间 HTTP。
- 升级路径是整体替换官方包或镜像，由内置迁移器把库迁到当前版本。原生安装先备份并在数据库副本上试跑迁移，失败退回原版本。

### 1.2 进程与命令

| 程序 | 入口 | 说明 |
|---|---|---|
| `merqa-server` | `services/server/cmd/merqa-server` | 唯一的正式运行时。组装 API、Storefront、Jobs，自启动支付子进程；同一程序提供 `migrate`、`store init / export / restore / rekey` 与健康检查 |
| `merqa-render` | `services/server/cmd/merqa-render` | 主题渲染与校验的子进程，也供 `merqa` 命令行使用。目标是移入私库（§1.5） |
| `merqa` | `services/cli/cmd/merqa` | 闭源 Go 主题开发 CLI，负责主题开发、检查与推送 |
| `merqa` 运维脚本 | `packaging/native/merqa` | 公开的 POSIX shell 脚本，用于管理原生安装的服务 |

`services/{api,storefront,jobs}` 各自的 `cmd` 只用于分进程开发与运维命令，不是部署形态。App 进程、Functions 执行器、版本边界（`internal/cloud`、`internal/ee`）与 `apps/edge` 都已删除；没有按版本排除的构建。

### 1.3 支付隔离边界

合流不取消支付的最小权限边界：

- 支付模块用独立的数据库角色连接（`db/roles/payments.sql`），只能读写账本与支付凭据相关的表。
- 支付凭据用专属密钥封存，只有支付边界能解封；其他模块拿不到明文密钥，也没有读取密文列的权限。
- 其他模块通过窄接口请求「为这个尝试扣款 / 退款」，不能直接构造提供方请求。
- 具体形态是主程序自启动的支付子进程，有自己的数据库连接与只绑回环的监听。独立角色与凭据隔离不可放弃。

### 1.4 后台与店面分源

**目标：**

| 部署 | 店面 | 后台 |
|---|---|---|
| 自托管（标准） | `<店铺域>` | `admin.<店铺域>` |
| 自托管（只有一个域名可用） | `<店铺域>` | 同一域名的后备端口 |
| 官方托管 | 店铺域 | 每店一个独立的后台域 |

- 请求按 Host（或监听端口）分发，不按路径。后台 SPA、后台 API（`/api/v1`）与公共 API（`/api/public`）只在后台 Host 应答；店面 Host 只应答店面页面与 Storefront API（`/api/storefront`），对后台路径一律 404。
- 后台 Cookie 是 host-only，店面 Host 不设置也不接受它。
- 店主自建的 API 凭据只做服务器到服务器调用：不开 CORS，不接受 Cookie，不应出现在店面脚本里。
- **主题脚本在店面源上运行。**商家自己改的主题可以带任意脚本；后台若与店面同源，这段脚本就能以店主的会话调用后台接口。
- 编辑器预览由店面渲染并只允许后台源嵌入（`frame-ancestors`），这条不变。

**现状（G10 的 Host 分离已落地，契约 [admin-host.md](packages/contracts/admin-host.md)）：**

- `services/server/internal/bootstrap/hosts.go` 按 `Host` 把请求分到互不挂载的面：`MERQA_STOREFRONT_HOSTS`（及独立预览源，默认单独监听 9443，也可用精确域名或托管的 `<token>.<PREVIEW_DOMAIN>`）到店面面，`MERQA_ADMIN_HOSTS` 到后台面，其余 Host 返回 421；`/healthz`、`/readyz` 不看 Host。只有 `APP_ENV=development` 有默认值（店面 `localhost` 与 `<店铺>.localhost`，后台 `admin.localhost`），其他环境缺任一项即拒绝启动。
- 后台面是后台 SPA（在后台 Host 的根路径，不再有 `/admin/` 前缀）与 `services/api` 的全部 `/api/*`。店面面对 `/admin` 与店面以外的 `/api/*` 一律 404，并在请求进入店面前剥掉后台 Cookie。
- 单域后备是 `MERQA_ADMIN_LISTEN_ADDR`（例如 `:8443`）：主监听只服务店面面，该监听只服务后台面。浏览器按主机名而不是端口隔离 Cookie，所以它是后备而不是标配。
- 后台会话只在后台本源的请求与顶层导航上生效（`Sec-Fetch-Site`），跨源写入返回 403，后台与公共 API 不发 CORS 头，后台页面只允许被后台自己嵌入。
- 分进程开发（API、Storefront、Admin 各自监听）不经过这层分发，三者本来就是不同的源。

### 1.5 开放内核与闭源组件的边界（实施中）

内核可在没有以下三个闭源组件的环境中独立编译。

| 闭源组件 | 内核怎样用它 | 内核里留下什么 |
|---|---|---|
| `merqa-render`（私库，原 `packages/go/engine`） | 启动同目录的子进程，经标准输入输出交换带版本号的消息 | 开放的协议与数据类型 `packages/go/themeproto`；进程池与资源限制 `packages/go/platform/renderworker` |
| `merqa` 主题开发 CLI（`services/cli`，与渲染器同属 `merqa-render` 私库） | 开发者在本机运行，通过开发者 API 访问店铺 | 开发者 API 与主题开发契约 |
| `admin/dist`（私库 `merqa-admin`，含 `loom-ui` 与主题编辑器） | 从 `ADMIN_DIST_DIR` 读静态文件，在后台 Host 提供 | 后台 API 及其 OpenAPI 契约 `packages/contracts/openapi` |

规则：

- **依赖单向。**私库可以依赖公开仓库（协议、契约、错误码、翻译工具）；公开仓库的 Go 模块、`go.work` 与前端工作区不得引用私库。
- **不内嵌闭源内容。**`merqa-server` 里不得内嵌闭源源码或闭源前端产物。
- **兼容看协议，不看构建标识。**`merqa-server` 用协议版本判断 `merqa-render` 是否可用，这样商家自行编译的 `merqa-server` 能与官方 `merqa-render` 配合。官方包的完整性由发布清单里的 SHA-256 保证。
- **边界不能变成门禁。**协议里没有授权码、店铺标识上报或用量字段；后台与渲染器都不向任何官方服务发请求，由打包验收用系统调用跟踪与浏览器网络记录证明。
- **数据出口不经过闭源组件。**`migrate`、`store export`、`store restore` 在所有闭源组件都缺失时也必须能跑。
- **结账不新增对渲染进程的依赖。**结账页、账户页读取品牌设置与版式所需的 JSON 解码留在内核。

**现状：**`merqa-server` 从目录读取后台产物。渲染、校验、引用收集、主题文字提取、编辑器 schema 解析与邮件模板经协议 v5 调用同目录的 `merqa-render`。

## 2 数据权威

### 2.1 主档

| 主档 | 权威 |
|---|---|
| 商品、变体、选项与选项值、集合、metafield 与 metaobject | PostgreSQL 原生表 |
| 客户、地址 | PostgreSQL 原生表 |
| 订单、履约、退款 | PostgreSQL 原生表 |
| 税区、税率 | PostgreSQL 原生表 |
| 库存（按地点） | PostgreSQL 原生表，预占与扣减同事务 |
| 支付账本 | PostgreSQL |
| Markets、翻译、主题、评价 | PostgreSQL |
| 表单定义与提交、运单回执 | PostgreSQL 普通表 |
| 媒体原件 | 引擎对象存储（本地目录或 S3 兼容） |

没有任何业务主档在引擎之外，也没有「镜像」这一类数据。商品分类与全局属性已删除；迁入时分类转为集合，属性转为选项与 metafield。凡是能从主档重建的读侧（搜索索引、引用边、公开投影）都由引擎从自己的主档重建。

### 2.2 单店运行时与店铺身份

**一库一店，没有 `store_id`。**

- 一个数据库只属于一家店，隔离边界是数据库本身。表上没有 `store_id` 列，查询不带店铺键，主键、唯一键、外键与索引都不含它。
- 店铺身份是一个值（UUID），存在一张**单行身份表**里；进程启动时读一次并缓存。只有这些地方需要它，且都取自身份表：

  | 用途 | 说明 |
  |---|---|
  | 对外契约里的店铺标识 | 公共 API、Webhook 事件体与后台会话响应里出现的店铺标识 |
  | 对象存储前缀 | `stores/<身份>/…`。官方托管多店共桶（R2）时这是隔离边界，已发布的媒体 URL 里也带着它 |
  | 支付幂等与绑定 | 身份参与发给 Stripe / PayPal 的幂等键摘要；摘要输入不得因删列而改变 |
  | 迁移包清单 | 清单带身份，行内不带；恢复只接受空库并采纳清单身份 |
  | 日志 | 进程级属性，启动时设一次 |

- **启动身份校验。**实例可配置期望身份，启动时与库内身份不一致就拒绝启动。删列之后，连错库不再表现为「查不到数据」，而是直接服务别家的数据；这是共用集群时剩下的唯一隔离失效方式，必须有验收用例。
- 原先以 `(store_id)` 为主键的单例表改用恒真的单例主键；「每店至多一行」的部分唯一索引改为常量表达式上的部分唯一索引。
- 首次启动没有店主；配置了 `ADMIN_SETUP_TOKEN` 后凭它创建第一个店主，创建成功即关闭公开注册。首次初始化在一个事务内完成；删店等于删库。
- Store 由实例自身确定，不由请求里的头、Host 或请求体选择。店面 Host 的校验只回答「这个 Host 是不是本店的」。

此前保留 `store_id` 的三条理由按代码核对不成立：迁移包的可移植性靠清单里的身份值；托管模板库在没有它时更容易做（模板可以预置种子行，克隆后只写一行身份）；静态门禁防的那类漏洞在一库一店下不存在。

**现状：**已落地。业务表没有店铺键，实例 UUID 在 `public.store_identity`；反向门禁检查业务列，整店导出门禁覆盖所有表和视图。

### 2.3 事务与外部调用纪律

- 金额只由 Go 算：价格、折扣、税、运费在引擎内一处计算；报价冻结后与订单绑定。
- 下单、库存预占与账本入账在 PostgreSQL 事务内完成。
- 持有 PG 事务、行锁或 advisory lock 时，不调用支付提供方、对象存储或任何外部 HTTP。做法是：短事务认领意图 → 事务外做 I/O → 另一个短事务比对版本并提交结果；中断的意图由对账恢复。
- 每个写命令带幂等键与期望版本；同键同意图重放返回原结果，同键不同意图冲突。
- 不引入 Redis、消息队列或外部协调服务。需要跨请求精确的计数与互斥落在 PostgreSQL。

## 3 PostgreSQL

### 3.1 Schema 与连接分工

**Schema。**`db/migrations/000001_initial_standalone.up.sql` 从空的 PostgreSQL 18 库建出整个店铺库，是首个发布基线，已冻结（`db/migrations.frozen.json`）。之后的变化只以追加迁移进入，`db/migrations.sum` 锁定每一个已合入的迁移，`db/schema.sql` 是全部迁移的结果。原生主档在 `commerce` schema；店铺身份在单行表 `public.store_identity`，业务表没有店铺键（§2.2）。引擎启动时核对版本，与程序不符就拒绝启动；迁移始终由 `migrate up` 显式执行。规则见 [db/README.md](db/README.md)。

**连接。**同一个库由三个互相独立的连接池访问，长任务占不掉页面请求的连接：

| 池 | 使用者 | `--role all` 默认上限 | 语句超时 |
|---|---|---|---|
| Web | API 与 Storefront 共用 | 8 | 60 秒；Storefront 请求另限 15 秒 |
| Jobs | 后台任务，含 Woo 迁入的写入 | 4 | 12 分钟 |
| 支付 | 支付子进程，独立数据库角色 | 2 | — |

Web 与 Jobs 分用一份核心总额，默认值、可调范围与分配规则见 §3.3。

### 3.2 平台表清单（现状）

下面三张表列出 `db/schema.sql` 的**全部现存表**，按 Wave 2 的候选去向分组。`pnpm verify` 的 `scripts/ci/check-doc-tables.mjs` 逐个核对它与 `db/schema.sql`：新增、删除或改名一张表时，在同一次改动里更新这里。各表的字段与迁移说明见 `db/README.md`。

去向是**候选**：终稿以 Wave 2 初始 Schema 可执行计划为准。「改造」指表保留但去掉 Woo 来源键、已验证源站绑定或镜像世代等旧形态字段，改为引用原生主档。Wave 2 规划新增的原生主档表不属于现状，不写进标记之间；通配写法（如 `commerce.app_data_*`）只用在标记之外的说明文字里。

<!-- platform-tables:start -->
**A. 保留**

| 表族 | 表 | 内容 |
|---|---|---|
| 折扣 | `commerce.discounts`、`commerce.discount_codes`、`commerce.discount_code_batches`、`commerce.discount_usage`、`commerce.discount_redemptions`、`commerce.order_discount_allocations` | 带版本的折扣定义、组合策略与折扣码。规则由 Go 算价执行。 |
| 店铺设置与税率 | `commerce.store_settings`、`commerce.tax_rates` | 单店 PostgreSQL 主档。 |
| 商品目录 | `commerce.products`、`commerce.product_options`、`commerce.product_option_values`、`commerce.variant_option_values`、`commerce.product_variants`、`commerce.product_brands`、`commerce.product_brand_links`、`commerce.product_tags`、`commerce.product_tag_links`、`commerce.collections`、`commerce.collection_products` | 单店 PostgreSQL 主档。 |
| 内容、媒体与客户 | `commerce.content_entries`、`commerce.menus`、`commerce.media_files`、`media_storage_settings`、`commerce.customers`、`commerce.customer_addresses` | 单店 PostgreSQL 主档。 |
| 库存 | `commerce.stock_holds`、`commerce.stock_movements`、`commerce.stock_documents`、`commerce.stock_document_lines`、`commerce.inventory_operation_receipts` | 单店 PostgreSQL 主档。 |
| 订单 | `commerce.orders`、`commerce.order_lines`、`commerce.order_shipping_lines`、`commerce.order_discounts`、`commerce.order_fulfillment_plans`、`commerce.order_fulfillments`、`commerce.order_returns`、`commerce.order_refunds`、`commerce.order_notes`、`commerce.order_operation_receipts`、`commerce.order_return_lines`、`commerce.withdrawal_receipts` | 单店 PostgreSQL 主档。 |
| 实收与退款 | `commerce.payment_captures`、`commerce.payment_refunds` | 账本权威：每次尝试的实收、原行与逐率税、争议决议、退款额度与回执。 |
| 店面缓存失效 | `commerce.cdn_purge_outbox` | 同事务写入整店失效；Jobs 按到期时间在事务外投递。 |
| 支付对账 | `commerce.payment_reconciliation_runs`、`commerce.payment_reconciliation_findings` | 按商户账户记录对账时间窗、差异与确认状态。 |
| 账本事件 | `commerce.payment_outbox`、`commerce.payment_outbox_receipts` | 财务变更与事件事实同事务入账；后台任务只派发与确认已有事实。 |
| 商品搜索文本 | `commerce.translation_search_texts` | 商品搜索用的派生投影，每个商品每种语言一行：小写标题与摘要；`('', '')` 行是店铺主语言原文，并带商品与已发布变体的 SKU。由 commerce.products、commerce.product_variants、commerce.translation_fields 上的语句级触发器维护，服务角色只读。店面搜索在访客语言回退链与主语言行上做子串匹配。 |
| 表单 | `commerce.forms`、`commerce.form_submissions` | 表单定义与私有提交 |
| 评价 | `commerce.review_records`、`commerce.review_moderation_receipts`、`commerce.review_media_uploads`、`review_settings`、`review_deliveries`、`oneclick_unsubscribes` | 评价主档、审核回执、媒体绑定、评价设置、邀评投递与一键退订请求。 |
| Custom Data | `commerce.metaobject_definitions`、`commerce.custom_field_definitions`、`commerce.metaobject_entries`、`commerce.custom_data_commands`、`commerce.custom_reference_targets`、`commerce.custom_reference_edges`、`commerce.custom_text_index`、`commerce.native_field_definitions`、`commerce.native_metafield_documents`、`commerce.metafield_filter_values` | 类型、字段、条目、原生对象字段文档与幂等写回执是权威；引用边与文本索引可重建。商品、变体、页面、文章、客户被删除时，其字段文档由行触发器在同一事务内删除并归还配额。 |
| 店面内容 | `commerce.conversion_receipts`、`commerce.storefront_redirect_versions`、`commerce.storefront_redirects`、`commerce.storefront_redirect_receipts`、`commerce.translation_fields` | 分类转换事实、重定向版本与行（承载迁入后的 URL 301 连续性）、按字段的翻译。 |
| 分析 | `commerce.analytics_session_buckets`、`consent_daily`、`consent_minute_budget`、`session_buffer`、`session_drops` | 第一方会话聚合、同意交互计数与丢弃披露。 |
| 身份与团队 | `users`、`sessions`、`account_codes`、`account_mail_limits`、`memberships`、`team_members`、`team_invitations`、`team_roles`、`developer_attempts`、`developer_grants`、`developer_refresh_history`、`host_sso_keys`、`host_sso_tickets` | 账户与会话（只存令牌哈希）、验证码与限流、店主关系、员工与自建角色、CLI 设备授权；Merqa Host 一键进入后台所信任的控制面公钥（没有这一行即关闭，自托管默认如此）与已用过的票据编号（过期后由数据保留任务删除）。 |
| 店铺 | `store_identity`、`store_restore_state`、`runtime_lease`、`stores`、`store_job_status`、`audit_events`、`sealing_key_directory` | 唯一的店铺行、web 与 worker 租约及围栏号、任务状态、操作审计（只存字段名与摘要）、公布的封存公钥。 |
| 运费与市场 | `shipping_options`、`commerce.shipping_labels`、`shipping_provider_connections`、`store_markets` | 送货上门运费选项、Markets 文档、面单及已封存的承运商凭据。 |
| 主题与字体 | `themes`、`theme_files`、`theme_blobs`、`theme_revisions`、`theme_revision_files`、`theme_uploads`、`theme_upload_files`、`theme_origins`、`theme_exit_provenance`、`theme_publications`、`theme_publication_pins`、`theme_schedules`、`theme_creation_receipts`、`theme_snapshots`、`theme_content_objects`、`theme_write_limits`、`theme_gc_candidates`、`theme_storage_control`、`theme_catalog_entries`、`theme_catalog_releases`、`theme_catalog_release_files`、`starter_releases`、`starter_release_files`、`preview_sessions`、`font_families`、`font_faces` | 主题库、文件清单与按内容寻址的正文、修订与发布、定时发布、上传暂存、对象存储回收、官方主题目录与内置 Base 版本、编辑器预览会话、字体库。结账页布局是主题文件。 |
| 域名 | `domains`、`custom_domains`、`site_verification_tags`、`storefront_challenge_nonces` | 店面主机名、自定义域名接入、站点验证标签、店面工作量证明的一次性随机数。 |
| 营销订阅与 Klaviyo | `marketing_subscriptions`、`klaviyo_settings`、`klaviyo_deliveries` | 邮箱确认、客户关联、连接设置与投递记录。 |
| 自定义 Webhook | `application_installations`、`app_event_deliveries` | 店主配置与投递记录。 |
| 公共 API | `integration_tokens`、`integration_limits`、`integration_requests` | 哈希保存的店主自建 API 凭据与外部应用访问令牌、配额计数、有界的请求回执。第三方扩展面的凭据底座，保留。 |
| 外部应用 | `external_apps`、`external_app_codes`、`external_app_directory` | 安装、说明文件快照、刷新令牌哈希、短期授权码哈希和本店已接受的签名目录最高序号。 |
| 通知 | `notification_settings`、`notification_templates`、`notification_template_texts`、`notification_deliveries`、`email_feedback_settings`、`email_suppressions` | 通知开关、模板与投递状态；Resend 退信与投诉的 Webhook 密钥和抑制名单。 |
| Feed 与追踪 | `commerce.product_feed_id_claims`、`product_feed_reclaims`、`google_tag_containers`、`feed_id_rules`、`feed_id_reports`、`tracking_import_reports` | 外部商品 ID、Feed 对象回收凭据、代码管理器容器、商品 ID 规则与检查计数、追踪标识迁入结果。 |
| Meta Conversions API | `meta_conversion_settings`、`meta_conversion_deliveries`、`meta_funnel_events`、`meta_funnel_receipts`、`meta_funnel_daily` | 转化数据集封存令牌与投递状态、限量暂存的漏斗事件与按日计数。 |
| 迁入 | `migrator_runs`、`commerce.migrator_receipts` | 临时配对密钥（封存）、源地址、批次检查点与持久源对象回执。 |

**B. 改造**

| 表族 | 表 | 内容与改造方向 |
|---|---|---|
| 库存 | `commerce.stock_locations`、`commerce.stock_owners`、`commerce.stock_balances`、`commerce.stock_commands` | 地点、盘点版本、具名余额与可恢复命令。去掉 Woo 来源隔离，成为库存的唯一闸门。 |
| 目录定价 | `commerce.catalog_settings`、`commerce.catalog_prices`、`commerce.price_intervals` | Catalogs 文档、固定价与数量档、已证实的公开单件价区间。改为引用原生商品与变体。 |
| 集合发布 | `commerce.collection_publications` | 集合的发布政策。并入原生集合主档。 |
| 结账 | `commerce.checkout_attempts`、`commerce.checkout_commands`、`commerce.checkout_cart_commits`、`commerce.recovery_sessions`、`commerce.recovery_generations` | 结账尝试与命令、购物车提交快照、弃购找回。去掉 Woo 会话与原生订单投影，订单直接落原生表。 |
| 支付授权 | `commerce.payment_grants`、`store_payment_connections`、`exit_payment_facts` | 支付连接与授权、还原后的只读财务历史。改为商家自有密钥的直连连接。 |
| 消费者账户 | `customer_account_bindings`、`customer_account_sessions`、`customer_signin_codes`、`customer_signin_events` | 账户绑定、会话、登录验证码与事件。绑定对象改为原生客户。 |
| 迁移包与擦除 | `commerce.exit_archives`、`commerce.exit_archive_objects`、`commerce.privacy_erasures`、`store_exit` | 归档请求与对象清理回执、个人数据擦除进度、退出流程。并入整店迁移包与备份恢复命令。 |
| 事件 | `event_receipts`、`event_consumptions`、`event_quarantine` | 事件去重回执、消费记录与隔离。来源由 Bridge 事件改为引擎内的领域事件。 |
| 结账监控 | `checkout_health_counts` | 每分钟的服务结果计数与告警状态。告警对象由平台运营改为店主。 |
| 商品 Feed | `product_feed_links` | 每渠道、市场与语言一条链接及生成状态。改为由原生目录生成。 |
| 媒体 | `merchant_media_uploads`、`merchant_media_usage`、`merchant_media_retention` | 上传预留、用量与回收状态。由付费镜像改为原生媒体库。 |
| 自定义数据用量 | `commerce.extension_usage` | 自定义数据的行与字节用量。 |

**C. 删除**

| 表族 | 表 | 为什么不再需要 |
|---|---|---|
| 店铺运行配置 | `store_gateways`、`store_runtime`、`store_scan_findings`、`store_blocked_product_counts` | 网关、扫描结果与运行配置。 |
| Edge 与区域 | `inplace_origins`、`edge_cache_state`、`regional_nodes`、`regional_assignments`、`runtime_manifests`、`runtime_manifest_files` | 多租户 Edge 路由、区域节点与发布清单。引擎直接对外服务，CDN 属于托管的外部前置层。 |
| 订阅账单 | `billing_entitlement_observations`、`billing_lifecycle` | 套餐、权益与用量。引擎不做功能裁剪，也不做订阅账单。 |
| 平台运营 | `ops_staff`、`ops_settings`、`ops_audit_events` | 运营后台、滥用举报与值班告警。托管控制面不在本仓库。 |
<!-- platform-tables:end -->

业务表不带 `store_id`（§2.2），所以本清单与导出清单都按「schema 里的每张表」登记。审计中涉及客户的值脱敏保存。每张表同时登记在整店迁移包的导出清单里（[merchant-admin.md](packages/contracts/merchant-admin.md) 的 `store-export` 区块，由 `scripts/ci/check-store-export.mjs` 核对）。

### 3.3 连接与资源纪律

本地终轮在 50 / 300 店的 30 分钟空闲窗口中，单店 SQL 中位数均为 153。预热后 30 秒起每店最多两条连接；300 店集群预热峰值为 260。密度测量与容量预算

**纪律：**

- 单店实例的连接池**总上限 ≤ 16**，由合流后的 `merqa` 进程内各职责共享或分配（支付边界的独立角色占其中一份）。
- **没有常驻钉死会话的 `LISTEN`。**主题变化等进程内通知在单二进制里用进程内信号；不再为通知长期持有一条数据库会话。
- **砍掉跨店 / Bridge 空转的周期任务。**River 周期任务只保留对这一家店有事可做的；没有待办时不唤醒数据库。
- **空闲可休眠。**一家没有流量的店不应持有数据库连接或产生 WAL。
- 只能用会话模式连接：引擎依赖会话级 advisory lock、连接启动参数与 pgx 的预备语句缓存，事务模式的连接池代理不可用。
- **会话不开 JIT。**核心池与支付池的连接启动参数带 `jit=off`（`platformdb`，DSN 里显式写 `jit=on` 可覆盖）；`commerce.recompute_collection_members` 自带 `SET jit TO off`（迁移 000021），其他客户端调用它也不编译。Compose 自带的 PostgreSQL 以 `-c jit=off` 启动。托管或自备的 PostgreSQL 在库级设同样的默认值（`ALTER DATABASE … SET jit = off` 或实例参数组），写法见 [configuration.md](docs/self-hosting/configuration.md#postgresql)。原因：单店语句是毫秒级，估算成本超过 `jit_above_cost` 的计划会先编译几十到几百毫秒（合集重算曾让每次保存商品多 0.9 秒）。

**现状（与代码默认值绑定）：**本段的池大小由 `scripts/ci/check-doc-pools.test.mjs` 与代码默认值核对，改默认值时同时改这里。默认值（`platformdb.PoolConfigFromEnv`，环境变量可改）：`POSTGRES_MAX_CONNS` (API 5, Storefront 5, Jobs 4)，`POSTGRES_STATEMENT_TIMEOUT` (API `60s`, Storefront `15s`, Jobs `12m`)，`POSTGRES_LOCK_TIMEOUT` (`10s`)，`POSTGRES_IDLE_IN_TRANSACTION_TIMEOUT` (`60s`)。`merqa-server serve --role all` 的核心连接总额为 4–12（默认 12），Jobs 独占总额的三分之一（向下取整，最少 2、最多 4），其余由 API 与 Storefront 共享（默认 8，语句超时 60s，Storefront 请求另限 15s），另留支付和启动清理各 2 条。API 与 Storefront 的默认值在各自 `internal/svc/service_context.go`，Jobs 在 `internal/svc/config.go`。web 与 worker 拆成两个进程运行时，核心上限分别是 5 与 7。没有自定池大小的只剩迁移器，取 pgx 默认 `max(4, CPU 数)`，跑完即退出。

| 项 | 现状 |
|---|---|
| 单店连接上限 | `--role all`：Web 8 + Jobs 4 + 支付 2 + 启动与清理 2 = 16。拆分运行：web 5 + worker 7 + 支付 2 + 启动与清理 2 = 16 |
| 常驻会话 | `--role all` 用进程内信号唤醒任务与刷新缓存，空闲时不占会话；River 按需启动，运行期间从 Jobs 池占一条监听连接，停下即归还。拆分运行的 worker 另 为 `LISTEN` 占用自己池里的一条；等待租约的备用实例占用一条 |
| 周期任务 | 按库里记录的到期时间唤醒，只处理本店数据，没有跨店扫描、Bridge 或 Edge 任务。空闲店的 SQL、WAL 与内存见上面的密度测量 |

改池大小或分配规则时，同一次改动更新 §3.1、本节与 `docs/ops/theme-development.md` 的池说明。

## 4 主题与编辑器

- 主题是 Liquid 文件集合，Horizon 风格的块架构。Base（`packages/go/starter`）是唯一的内置主题；Maison 等官方精品主题经[主题市场的签名目录](packages/contracts/theme-catalog.md)分发，由商家主动安装。
- 渲染与校验引擎在私库，店面渲染、后台保存校验与 `merqa theme check` 共用同一份实现。公开侧保留协议、客户端与进程池（§1.5）。
- 店面与后台共用单店渲染池。Liquid 在 `merqa-render` 子进程中执行，环境仅含 Go 运行时资源设置，拿不到数据库连接与密钥。Linux 进程资源上限、单店并发队列与内存预算、引擎内循环与输出预算共同约束每次渲染。
- 主题库：每店唯一的线上主题，其余为草稿；文件按内容寻址保存，修订与发布有历史，可定时发布与回滚。
- 可视化编辑器的前端属于闭源的后台（§1.5）；它依赖的会话、保存与预览接口在内核里。编辑器在后台内运行，预览由店面渲染同一份主题与页面数据；按市场覆盖是保存在主题里的文件。
- `merqa` CLI 提供本地主题开发：本地预览、检查与推送。契约见 [theme-development.md](packages/contracts/theme-development.md)。
- 结账页布局是主题文件，随主题发布。
- Base 采用宽松许可，源码在公开仓库。

## 5 店面渲染与数据

- 店面是 SSR：页面数据由引擎从原生主档读取并交给 Liquid 渲染，没有任何页面数据来自外部 HTTP。
- 缓存分两层：进程内的有界缓存（主题、页面片段）与可选的前置 CDN。失效由写入方在提交后直接通知进程内缓存；不依赖数据库通知会话。
- 价格与库存按市场、币种与 Catalogs 实时计算；公开价、划线价与最低价公示来自同一处算价。
- 搜索与筛选由引擎从主档维护的索引提供。
- 市场、多语言与多币种：市场决定语言、币种、目录、运费与税；翻译按字段保存；URL 结构与 hreflang 由市场配置生成。
- 自托管实例不需要 CDN 即可正确服务；缓存头的设计使前置 CDN 可以安全缓存匿名页面。

## 6 购物车、结账与账本

- Storefront API 是主题的公开接口（`packages/contracts/openapi/storefront-api.openapi.yaml`，手写，先于实现）。
- 购物车、报价、下单与订单确认全部在引擎内完成。报价冻结后与结账绑定；下单时在一个事务里创建订单、预占库存并写入账本。
- 账本契约见 [commerce-v2-ledger.md](packages/contracts/commerce-v2-ledger.md)：资金、库存、订单与履约资格是独立的状态轴，显示状态是它们的投影而不是写入输入。
- 消费者账户（登录、订单历史、地址簿、心愿单）绑定原生客户。

## 7 支付

- **直连。**Stripe 与 PayPal 都使用商家自有密钥。引擎不代收、不做平台分账，没有平台级的支付账户或中继。
- 凭据在后台录入，用支付专属密钥封存，只有支付边界能解封（§1.3）。
- Webhook 由引擎直接接收并验签；结果先回查提供方再入账，不从通知内容直接推断资金状态。
- 在线退款只从后台发起，经账本记录后调用提供方。
- 只要求沙箱验收。

**现状：**Stripe 受限密钥直连与 PayPal 直连两个适配器都已落地；Stripe Connect、PayPal 平台授权、平台中继与 Mollie 的适配器已移除。真实沙箱验收属于阶段 6。

## 8 迁入

- 原 Bridge 收缩为**单向、只读、迁完即删**的迁入工具：一个 GPL 的 WordPress 插件在源站只读导出，引擎侧的 Migration 能力拉取并写入原生主档。
- 迁入器不写回源站、不保持连接、不是同步通道。迁完并核对后，店主删除源站插件；之后引擎与源站没有任何运行时关系。
- 首期打透 Woo：商品 / 变体（全局属性转为选项与 metafield）、分类（转为集合）、客户、订单历史、评价、SEO 元数据、翻译、重定向，并保证 **URL 301 连续性**（旧 URL 全部 301 到新地址）。后续补 Shopify。
- 迁入可重入、可续跑，先给干跑报告。契约见 [imports.md](packages/contracts/imports.md)。

源站只读插件位于 `apps/merqa-migrator`，引擎由 `services/api/internal/modules/imports` 接收签名源页。

## 9 ERP 兼容接口

内核提供兼容 **WooCommerce REST API v3** 的订单 / 商品接口（契约 [woo-v3-compat.md](packages/contracts/woo-v3-compat.md)），目标是让店小秘、马帮等现有跨境 ERP 用现成的 Woo 连接器零改造接入。

- 它是引擎原生主档之上的一层**协议适配**，不是数据源：读写都落在原生表，遵守与后台相同的权限、幂等与审计。
- 兼容面以目标 ERP 的实际调用为准（拉单、更新订单状态、回传运单、读写商品与库存的常用子集），不追求完整复刻 Woo。
- 凭据在后台签发、可撤销，按最小权限授权。
- 接口已落地，经后台一侧的 TLS 监听提供，店面 Host 不应答。真实 ERP 的逐个验收属于阶段 6。

## 10 内置功能、内置集成与第三方扩展面

扩展性是 Ghost 形态：核心内置功能 + 少量内置集成 + 一组面向店主与第三方的开放接口。没有引擎内的应用商店、嵌入式 iframe 或在引擎内执行的第三方代码；外部应用跑在店外（§10.3 第 5 项）。

### 10.1 内置功能（核心模块）

| 能力 | 形态 |
|---|---|
| Reviews | 核心模块与普通后台页面；评价块是 Base 主题的原生块 |
| Forms | 核心模块与普通后台页面；表单定义与提交是店铺库里的普通表 |
| Migration | 后台的迁入页面，后端是核心 `imports`（§8） |
| 折扣 | 核心算价的一部分（一直如此）；没有独立的折扣 App |

内置功能默认可用，没有安装步骤，用后台会话接口，与其他核心模块共享店铺库、迁移器与 `SEALING_KEY`。

### 10.2 内置集成（设置里的开关）

| 集成 | 形态 |
|---|---|
| Klaviyo | 设置 › 集成里填商家自己的私钥；后台任务直接消费进程内事件并发往 Klaviyo |
| Shippo | 配送设置里填商家自己的账户密钥；首版只为送货上门订单新建面单。保留 Sendcloud 适配器处理历史面单，店面不接入快递自提点查询 |

集成对接的是外部 SaaS：密钥用 `SEALING_KEY` 封存进店铺库并随迁移包重封存；没有事件时不唤醒数据库（§3.3）。

### 10.3 第三方扩展面

只有这五项：

1. **每店 API 钥匙**（店主自建的 `mq_api_` 凭据）与它调用的**公共 REST API**：凭据只存哈希、明文只显示一次、显式选择权限、可撤销。没有第三方市场，店主就是信任根，不存在「受限、只能经 App 清单获得」的权限。后台 `/mcp` 为该凭据提供[无状态 MCP 传输](packages/contracts/admin-mcp.md)，复用公共 API 准入、权限和业务模块。REST 入口是 `/api/public/v1`，契约见 [public-admin-api.md](packages/contracts/public-admin-api.md) 与 [application-events.md](packages/contracts/application-events.md)；只做服务器到服务器调用，不开 CORS、不接受 Cookie。
2. **自定义 Webhook**：店主配置回调地址与订阅主题，引擎签名投递并可重试、可诊断。
3. **兼容 WooCommerce REST API v3 的接口**（§9）：key / secret 映射到第 1 项的同一张凭据表与同一套权限。
4. **主题**：商家自己改的主题，含主题区块与 Custom Liquid。主题脚本在店面源上运行，所以后台与店面分源（§1.4）。
5. **外部应用。**应用跑在店外。店铺自己是 OAuth 授权服务器，授权码 + PKCE，`client_id` 是应用说明文件的 HTTPS 地址，没有中央注册和 client secret；授权端点只在后台 Host 应答。一次安装是第 1 项那张凭据表里的一行（应用类）加一行安装记录：访问令牌 `mq_at_` 一小时，刷新令牌 `mq_rt_` 每次使用都轮换。应用以授予的权限调用第 1 项的公共 REST API，用自己的令牌管理第 2 项里属于自己的订阅，读写自己的 `app_` metafield 命名空间。引擎不执行应用代码、不嵌入应用页面、不为应用新增进程、连接池或周期任务，也不校验应用的订阅或许可证；应用目录是仓库外的 ed25519 签名清单，按需读取。契约 [external-apps.md](packages/contracts/external-apps.md)，计划见外部应用车道索引。

店面代码注入（站点级头 / 尾片段）已于 2026-12-11 删除：它与主题编辑重复。追踪脚本以后按客户事件 / 自定义像素的方式另做，另有计划（记录）。

### 10.4 已删除的扩展机制

G2 删除了 Functions 的执行器、运行时、ABI 与发布流程。G8 与 G9 同批删除 App 目录、发布方、OAuth 安装、令牌、App Data、主题 App 扩展、CLI 的 App 命令和 Admin 的 iframe 外壳。已保存的主题仍可加载，渲染时跳过旧的 `app://` 块。自建凭据和自定义 Webhook 由 §10.3 的接口继续提供。

## 11 整店迁移包、备份与恢复

**格式（三部分）：**

1. **逻辑数据库导出：**单店 Database 的逻辑导出，不是物理备份，因此可以跨 PostgreSQL 小版本与部署环境恢复。
2. **媒体包：**商品图、主题资源、评价媒体等对象。
3. **清单：**版本、成员摘要与完整性校验、店铺身份，以及用目标实例 `SEALING_KEY` **重新封存**凭据所需的信息。

**规则：**

- 凭据不以明文进包。恢复时必须用目标实例的 `SEALING_KEY` 完成重封存，否则支付与发信凭据不可用。
- 恢复出的实例在干净环境独立运行，不依赖源实例、控制面或任何官方在线服务。
- 方向是双向的：自托管 ⇄ Merqa Host，以及任意 VPS 之间。
- 店铺库里的每张表都必须登记进包或给出排除理由；`scripts/ci/check-store-export.mjs` 把关，新表不默认排除。
- 店铺身份随清单原样带走，行内不带店铺键。恢复只接受空库并采纳清单身份；从同一个包恢复出第二份（例如预发布环境）时用「换新身份」选项，换了之后对象前缀与支付授权要重做。
- 内置功能与内置集成的数据和密钥都在店铺库里、用 `SEALING_KEY` 封存，所以随包带走；不存在迁移包够不着的 App 私有库或 App 私有密钥。
- 恢复不重放副作用：不重发邮件、不重投 Webhook、不恢复预览会话、上传暂存或临时签名地址。

**现状：**整店导出、恢复与换钥命令已落地，成员覆盖全部原生主档（契约 [store-export.md](packages/contracts/store-export.md)，成员清单见 [merchant-admin.md](packages/contracts/merchant-admin.md)）；原生安装的 `merqa backup` / `merqa restore` 在其上打包密钥与媒体。

## 12 Merqa Host 边界

Merqa Host 是 Ghost(Pro) 式的单实例隔离托管，运行与自托管相同的二进制。它的差异化增值能力暂缓实施，先完成自托管版（阶段与卖点）。它的控制面（Host Control Plane）是外部独立建设、100% 闭源的薄控制面，**不在本仓库内**。本节只记录引擎必须满足的、控制面依赖的性质。

| 托管侧的做法 | 引擎必须满足 |
|---|---|
| 每个付费客户一个隔离的 `merqa` 实例 + 一个独立的逻辑 PostgreSQL Database，用 `CREATE DATABASE ... TEMPLATE` 秒级开店 | 引擎的全部状态在一个 Database 内；初始 schema 可作为模板库（可预置种子行，克隆后只写一行身份）；实例无共享的跨店状态 |
| 起步：每店一台 Fly Machine（512 MB）；多店共用一个托管的高可用 PostgreSQL 集群，一店一库 | 一家店的全部进程在 512 MB 内运行（主进程 + 支付边界，没有 App 进程与 Functions 执行器）；DSN 由控制面注入，启动身份校验防止连错库（§2.2） |
| 几百店后迁到 Ghost 式的云主机池（本地空闲内存支持每部署单元 150–300 店，目标负载须另验） | §3.3 的资源纪律：连接池 ≤ 16、无常驻会话、空闲休眠 |
| 每店一个独立的后台域 | §1.4：按 Host 分发，店面 Host 不挂载后台路由与 Cookie |
| 多店共用对象存储桶 | 对象键以店铺身份为前缀（§2.2） |
| 默认走全球 Merqa CDN 与防刷保护 | 匿名页面可被安全缓存；引擎在没有前置层时仍正确、仍有自己的限流 |
| 注入托管高送达交易发信通道，商家自有域名 DKIM 验证后才外发 | 发信通道是可配置的出站适配器；引擎不内置官方中继 |
| 集群连续 WAL 归档，RPO ≤ 5 分钟；旁路实例对账恢复 | 账本与订单可与支付提供方对账；恢复不重放副作用 |
| 30 天内随时导出整店迁移包 | §11 的迁移包可由店主自助导出 |

硬性禁止：

- 不用每日 `pg_dump` 直接回滚线上库。那会抹掉回滚点之后已扣款的订单；只允许 WAL 时间点恢复到旁路实例并对账。
- 不向外部不受控的自托管服务器出售或提供官方邮件中继。
- 引擎内不出现控制面代码、订阅账单、套餐权益或运营后台。
- 托管不得引入多店共享进程或共享库的形态；密度靠单店资源纪律与主机池，不靠多租户。

## 13 打包与分发

### 13.1 官方安装形态

| 形态 | 落点 | 内容 |
|---|---|---|
| 原生安装（首选） | `packaging/native` | Ubuntu 22.04 / 24.04 / 26.04、Debian 12 / 13：systemd 单元、专属 PostgreSQL 18、自动 HTTPS；备份、恢复、升级、回滚、卸载命令 |
| 本机试用 | `packaging/native` | Linux（x86-64、ARM64）与 Apple 芯片 Mac：不需要管理员权限，随带固定版本的 PostgreSQL 与 16 款商品的示例店 |
| Docker（备选） | `packaging/docker`、`packaging/compose`、`packaging/1panel` | 官方镜像、Compose（Caddy 或自备代理）与 1Panel 本地应用包 |

三种形态预置同一版 `merqa-server`、`merqa-render`、`admin/dist`、迁移、Base 主题与 `sample-store/`。只支持这些形态，并提供独立子域与后备端口两种后台接法。

### 13.2 仓库与许可（实施中）

| 仓库 | 可见性 | 内容 | 许可 |
|---|---|---|---|
| 公开仓库（Open Core） | 公开、只读，不接受外部功能 PR | `merqa-server` 全部源码、POSIX 运维脚本 `packaging/native/merqa`、迁移、契约、Base、`sample-store/`、打包脚本 | `Apache-2.0`；Base 主题 MIT；WordPress 迁入插件 GPL |
| `merqa-render` | 私有 | Liquid 渲染、主题校验、块级 schema、Go 主题开发 CLI `merqa`（`services/cli`） | 源码永久闭源；产物按 `LICENSE-BINARIES` 免费用于主题开发和单店自托管 |
| `merqa-admin` | 私有 | 后台与主题编辑器前端、`loom-ui` 的构建 | 同上 |
| 主题仓库 | 私有 | Maison 等官方精品主题 | 商业许可，经签名目录分发 |

- 三个闭源组件适用 `LICENSE-BINARIES`，均不在内核的 Apache-2.0 授权范围内。
- 打包脚本按公开仓库里锁定的 SHA-256 取闭源产物，摘要不符即失败；包内同时带 `LICENSE`、`LICENSE-BINARIES` 与第三方声明。渲染器的依赖和授权原文随其二进制一起分发，原生安装包将其保存在 `notices/merqa-render-<目标平台>.txt`。
- 独立编译由 CI 证明：在没有任何私库的干净环境里执行 `go build -trimpath ./services/server/cmd/merqa-server` 必须成功。

**统一切仓：**发布前的工作全部完成后，仓库只切换一次。历史开发仓库保持私有，转为只读归档，不直接公开。公开的内核仓库从 `scripts/release/export-public.mjs` 导出的单个初始提交开始。`merqa-render`（含主题开发 CLI）与 `merqa-admin` 在私库维护，单向依赖公开仓库的固定提交。

**现状：**原生包和镜像按 `packaging/artifacts.lock.json` 取用已校验的后台与渲染器。

## 14 安全边界

- **凭据封存：**支付密钥、发信凭据与集成令牌用实例密钥封存；支付凭据用独立密钥，只有支付边界能解封。数据库里不存明文凭据。
- **身份：**后台会话只存令牌哈希；店主与员工按角色权限授权；首次初始化由 `ADMIN_SETUP_TOKEN` 保护，之后公开注册关闭。
- **后台与店面分源：**后台在独立子域或后备端口，店面 Host 不应答后台路由、不设置也不接受后台 Cookie（§1.4）。主题脚本在店面源上运行，所以这条分离是前提。
- **第三方接入：**店主自建的 API 凭据、自定义 Webhook，以及经店主同意的外部应用（授权码 + PKCE，授权端点只在后台 Host）；凭据与令牌只存哈希、不开 CORS、不接受 Cookie。引擎内不执行第三方代码，后台不嵌入第三方页面。
- **公开面：**店面与 Storefront API 的限流、人机挑战与下单防刷在引擎内独立工作。
- **上传与对象存储：**上传先预留再校验内容与摘要；私有对象不签发长期公开地址。
- **渲染进程：**主题与商家可编辑的 Liquid 都是不可信输入，只在 `merqa-render` 子进程里执行：它拿不到数据库连接、密钥与服务配置，受 CPU、内存、打开文件数、步数与输出上限约束。目标态下邮件模板也移进去（§1.5）。
- **闭源产物的供应链：**按锁定的 SHA-256 取用，先校验再解包；产物不含源码、source map 与密钥（§13.2）。
- **迁移包：**导出只对店主开放；包内不含明文凭据、会话或登录恢复材料。
- 涉及上述边界的计划按 `skills/process/security-boundary-review/SKILL.md` 评审。

## 15 已退役的结构

下列结构属于归档形态，不得在引擎内重新出现：

| 结构 | 取代它的是 |
|---|---|
| 实时 Bridge（商家 WordPress 上的插件、签名协议、执行副本、兼容性扫描、Bridge 升级通道） | 原生主档；单向只读迁入器（§8） |
| Woo 只读镜像与世代切换 | 没有镜像；读侧从原生主档重建 |
| 多租户、Host 解析选店、跨店任务、多店共享进程或共享库 | 一店一进程一库（§2.2） |
| `store_id` 列与店铺键查询（已删除） | 单行身份表（§2.2） |
| App 平台、iframe App Shell、Theme App Extensions、App Data、独立的第一方 App 进程（已删除，G8 + G9） | 内置功能、内置集成与五项扩展面（§10） |
| Functions：执行器子进程、运行时、ABI（已删除，G2） | 核心折扣规则与 Webhook |
| 商品分类与全局属性（已删除） | 集合；选项与 metafield |
| 店面代码注入（已删除，2026-12-11） | 主题编辑；追踪脚本另有计划 |
| 后台与店面同源、按路径分发 | 后台独立子域或后备端口（§1.4） |
| Edge Worker、Host KV、区域 Storefront 与区域代理 | 引擎直接对外服务；CDN 是托管的外部前置层 |
| 版本边界（`internal/cloud`、`internal/ee`、`editions.json`、版本构建标签、实例限制） | 全量内置开放 |
| 平台订阅账单、套餐权益、订单额度 | 无；商业化在托管侧 |
| 平台运营后台、滥用举报处理 | 托管控制面（仓库外） |
| 平台支付 Connect / 中继 | 商家自有密钥直连（§7） |
| 付费版媒体镜像 | 原生媒体库，随迁移包带走 |
