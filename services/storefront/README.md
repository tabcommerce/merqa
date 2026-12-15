# services/storefront

Go Storefront：SSR、section 渲染、购物车、结账页、订单完成页、账户中心和 Storefront API（架构 §5、§6、§7）。店铺的商品、内容、导航、市场、税率、运费、库存、客户和订单全部读写本店自己的 PostgreSQL `commerce.*` 主档；本服务不连接 WordPress/WooCommerce，不调用 Bridge，也不读任何镜像表。金额只在 Go 里计算（`packages/go/domain/commerce/{pricing,shipping}`），下单在一个数据库事务里写订单并扣库存。

单店完整版（2026-12）：只有一个构建，没有 `-tags oss`、EE 或 Cloud 划分；Markets、多语言、多币种和 App 平台路由无条件接线。Storefront 直接应答店铺 Host，没有 Cloudflare Edge Worker、回源密钥、Turnstile 或区域节点；账户与结账表单始终要求第一方工作量证明（PoW）。店面密码由店主自由开关，没有按套餐强制上锁。下文仍出现的 Edge 字样指缓存头与 `edge_cache_state` 代号，不是一个部署组件。

## 数据来源

| 模块 | 读写 |
|---|---|
| `modules/commerceread` | 只读：商品与变体（只认 `status='publish'` 的变体；只挂在私有变体上的选项值不显示）、集合、页面/博客/文章、菜单、媒体、站点地图、筛选与翻译；按市场 Catalog 与汇率给出价格 |
| `modules/markets`、`modules/sites` | 只读：`store_markets` 文档推导市场目录（主市场首个语言无前缀，其余 `/<语言>`；其它店面市场 `/<id>`、`/<id>/<语言>`），`domains` 解析 Host |
| `modules/cart` | 购物车存 `commerce.checkout_cart_commits`；报价（Catalog 价、促销规则与优惠码、税、运费）在 Go 里算；结账在一个事务里写 `orders`、`order_lines`、`order_shipping_lines`、`order_discounts`、`order_fulfillment_plans`、`order_notes`，条件扣减 `stock_balances` 并记 `stock_movements` |
| `modules/orders` | 订单读取、取消与库存释放（同一事务）、订单状态词汇 |
| `modules/account` | 客户登录码与会话、`commerce.customers` 与地址、订单历史与详情、心愿单、客户可见字段 |
| `modules/reviews` | 买家对已完成订单里商品的评价（写 `commerce.review_records`，待审核）与公开评价列表 |

实例只读写本店数据库。域名和预览会话从 `store_identity` 取得对外身份；本服务写入的带 `source_id` 的行用店铺自己的 id。数据库角色见 `db/roles/storefront.sql`，`internal/persistence/postgres/role_test.go` 用它跑每一条查询。

页面数据每次请求直接读 PostgreSQL，不设页数据、列表或渲染结果的进程缓存，响应按动态页面处理。

当前边界：支付方式只有线下方式（`cod`、`bacs`、`cheque` 与测试网关），在线支付、取货点、评论留言、Newsletter 订阅、撤回表单、购物车找回链接、商品定制、评价图片与评价邮件都如实回答不可用；退役的事件入口在后台和店面 Host 均返回 404。

## Custom Data 公开渲染 v1

`pages` 用 `theme.CollectDataPlan` 收集当前模板/布局/设置的有限依赖，随页面数据一起取得 `custom_data` 图；`ApplyDataGraph` 在渲染前建立选中字段的有限投影。页面与 section 预览共用该链路。

支持 contextual/static root、多层引用和显式列表分页；编辑器的标量控件不遍历列表。公开商品/变体字段筛选已接线；公开 Metaobject 查询由同域 `POST /api/storefront/v1/metaobjects/query` 提供，支持 public type、handle/name 前缀、id/handle/name 排序、游标分页、有限字段投影和可选计数；不支持任意字段扫描。翻译/市场上下文和对象页面见下文。实现边界见 [公开渲染 v1](../../packages/contracts/custom-data-storefront.md)。

## 现有实现与开发

主题清单与 blob、预览会话、域名从 PostgreSQL 读取（架构 §4.5）。线上主题由版本轮询更新；同一主题版本只加载一次，blob 按 sha256 在本店的主题版本间复用。

```bash
cp .env.example .env          # SEALING_KEY 来自 services/api: go run ./cmd/devstore keygen
go run ./cmd/server           # :8081
```

| 路由 | 说明 |
|---|---|
| `GET /*`（店铺 host） | 按 host 找店（`domains` 表）→ 线上主题 → 从本店主档读页面数据 → 渲染。返回 `Cache-Tag`（`store:<id>` 等）；平台子域名 `noindex` |
| `GET /*`（独立预览源） | 编辑器预览（`__merqa_seq` 未生效时 409）：会话绑定的主题 + 未保存文档 overlay；`no-store`、`noindex`、`Referrer-Policy: no-referrer`、`frame-ancestors ADMIN_ORIGIN` |
| `GET <页面>?section_id=` / `?sections=` | 公开的 Section Rendering API（`packages/contracts/section-rendering.md`）：与整页相同的路由守卫与缓存规则 |
| `GET /__merqa/section?section=&seq=&path=` | 预览 origin 上按 section id 重渲染；overlay 序号未到 `seq` 时 409 |
| `GET /__merqa/preview.js` | 预览 origin 上的编辑器消息桥（协议 v3，主题页与结账/账户中心外壳都加载，共享运行时 `packages/go/domain/storefront/runtime/editor-bridge.js`） |
| `GET /assets/<sha256>/<name>` | 仅开发：从本地 asset store 提供主题资源（生产走 R2） |
| `GET /healthz` | 存活 |
| `POST /__merqa/v`（店铺 host，直连或 Edge 前缀） | 第一方会话信标，永远 `204` + `Cache-Control: no-store`（见下文「第一方会话」） |

店面 URL 遵循 [店面路径契约](../../packages/contracts/storefront-urls.md)。页面用 `/pages/<handle>`，博客和文章用 `/blogs/<blog>` 与 `/blogs/<blog>/<article>`，列表分页用 `?page=N`。除首页外不带尾斜杠。未命中资源时才查店铺登记的跳转。

| 变量 | 说明 |
|---|---|
| `POSTGRES_DSN`、`SEALING_KEY` | 必填 |
| `ASSETS_BASE_URL` | 主题资源地址前缀；`ASSETS_DIR` 设置时本服务提供 `/assets`（仅开发） |
| `PREVIEW_DOMAIN`、`ADMIN_ORIGIN` | 预览 host 的父域名、唯一允许嵌入预览与收发消息的 Admin origin |
| `PUBLIC_SCHEME` | `https`（默认）或本地 `http` |
| `THEME_POLL_INTERVAL` | NOTIFY 丢失时的版本轮询间隔，默认 5s |

## 第一方会话

契约 `packages/contracts/analytics.md`「First-party sessions」，计划 `docs/plan/2026-10-25-first-party-sessions.md`。

- 运行时 `/__merqa/analytics.js` 注入每个非预览的主题页与平台结账页，没有页面配置和商家开关（`analytics.md`「Always on」）。`localStorage.merqa_visit` 存时间戳、标记和落地上下文，发 `s`/`c`/`k` 三种信标；来源上下文另存于有界的 `merqa_attribution`。`navigator.webdriver` 时不采集。
- `modules/sessions`：校验（同源 `Origin`、≤1024 字节、严格 JSON、机器人 UA）、每实例每（店铺, 客户端 IP）每分钟 60 个（IP 只在内存里；Edge 下是 guard 恢复的可信地址）、渠道/来源/设备/国家（`X-Merqa-Edge-Country` 只在启用 Edge 时采信）、15 分钟 UTC 桶、每店每桶 500 个维度组合后来源与落地页折叠为 `(other)`；每 30 秒和停机时一条多行加法 upsert 写入 `session_buffer` 的开放行，写失败时计数留在内存等下次。崩溃最多丢一个间隔（`ponytail:`）。
- 测试：`internal/modules/sessions/*_test.go`（含真实 Postgres 的多实例 flush）、`internal/bootstrap/sessions_*_test.go`（路由，直连与 Edge 前缀）、`analytics.test.mjs`（运行时）。

## 购物车与结账

同域 `/api/storefront/v1/cart`、`cart/items`、`cart/coupons`、`cart/note` 与 `checkout/form`、`checkout`（GET 读取、POST 提交）、`checkout/customer`、`checkout/shipping`、`orders/receipt` 经 Huma 注册，契约见 `packages/contracts/storefront-api.md`。

- 购物车令牌只在 HttpOnly cookie 与服务端之间流转，不进入页面或日志；写请求必须同源、JSON，响应 `no-store`。
- 加购、改量和下单只认已发布且可售的商品与变体；私有变体按不存在处理（`product_unavailable`），库存不足答 `out_of_stock`。
- 提交必须带页面显示的 `expected_total`；与当前报价不一致答 `total_changed`，不下单。
- 下单事务：锁购物车 → 重新报价 → 条件扣库存（并发下不会超卖）→ 写订单及明细 → 清空购物车。同一购物车重复提交只得到一笔订单。
- `/cart/<id>:<数量>,…` 购物车永久链接总是新建一辆车再进结账，不复用浏览器里的车。
- 订单完成页 `/checkouts/thank-you?key=`、补付款页 `/checkouts/pay?key=`：订单 key 是访客凭据；登录客户只能看自己的订单。
- 错误都是契约码（`{error:{code,message}}`），日志不记录请求体、令牌、订单 key 或客户信息。

现有已保存的主题不会被代码部署覆盖。启用店面购物车需发布包含 `templates/cart.json`、`sections/main-cart.liquid`、`assets/cart.js` 及已接线 layout/product 的新 starter 版本；编辑器预览禁止购物车写操作。首个切片仅开放游客购物车与原生结账，平台自建支付和消费者账户另行实现。

## 心愿单

`modules/account` 把登录客户的心愿单存在 `customer_account_bindings`，`http/routes/cart/wishlist.go`
提供同域 GET wishlist、POST wishlist/items、DELETE wishlist/items/{product_id}。
共享购物车 API 的同源、JSON 与 no-store 边界；游客的收藏只在浏览器里，写入需登录。
`modules/pages/wishlist.go` 为 `/account/wishlist` 批量取商品，游客读 `?products=`，
登录后只读账户列表。starter 的商品卡片、商品页、页头和账户导航都接入心愿单。
已有商家主题需发布对应 starter 文件更新；部署不会覆盖商家已保存的主题。

## SEO 文件

`/robots.txt`、`/sitemap.xml` 与 `<市场前缀>/sitemap_<类型>_<n>.xml` 由 `modules/seo` 生成（契约 `packages/contracts/storefront-seo.md`），地址来自本店主档和市场目录；受密码保护的店铺不输出站点地图。

## 入口

`APP_ENV` 必填（`development`、`test`、`production`）。Storefront 直接按 Host 解析店铺（`domains` 表）；账户的发码、登录与改邮箱 POST 先校验第一方 PoW。`CLIENT_IP_HEADER` 只在可信反向代理后使用，否则留空。`services/server` 通过 `serverruntime` 把本服务与其它服务组合进单店进程。

## Markets

Markets、多币种、多语言、Catalogs 和主题文字翻译无条件提供；店面按 `store_markets` 推导的市场目录提供副市场 URL、hreflang 与货币。

主题按 Market 覆盖（`packages/contracts/theme-market-overrides.md`）：`modules/pages` 在 `locate` 之后经 `located.marketTheme`（`domain/storefront.MarketTheme` → `theme.MarketReader`）读取主题，页面、Section Rendering、品牌外壳、结账与账户外壳都看到当前店面 Market 合并后的模板、区块组与 settings_data；主 Market 原样读取。编辑器预览在预览域名上按路径前缀 `/<market>/` 选择 Market，overlay 里未保存的 Market 文件同样生效。

Host lookup honours manual withdrawal: every live origin host is checked against PostgreSQL on each request, including aliases. A paused store's in-place host still reaches its WordPress: the Edge guard admits its source routes (every route while armed, in rollback or restored) by the in-place profile bound to the host, with a valid pin (edge.md "Cloud host KV").

### Starter 1.5.0 购物体验

侧边购物车与商品快速预览的契约见 `packages/contracts/storefront-shopping.md`。实现全部在 `packages/go/starter/theme`：`shopping-model.js` 负责购物车单请求及快速预览过期响应，`shopping.js` 负责原生 dialog，`cart.js` 同时服务完整购物车和侧栏。快速预览读取同源商品页的 JSON 展示数据并复用 `MerqaProduct` 变体控制器；不新增商品数据存储或 API。

主题设置 `cart_type=drawer|page`、`quick_view=true|false`。预览不读取或修改真实购物车；购物车失败写入后须重新读取再操作，不自动重放。既有保存主题须标准更新/预览/发布，代码部署不覆盖商家主题。聚焦测试：`node --test packages/go/starter/shopping.test.mjs packages/go/starter/product.test.mjs`（仓库根目录），`go test ./packages/go/starter/...`。

## Product reviews

`modules/reviews` owns purchase identity and submission eligibility: a signed-in customer (or the holder of a review link) may review a product of their own completed order, once per product and purchase; a rewrite returns the review to moderation. All review API operations use same-origin POST JSON and no-store. Review media and review mail are not served by the Storefront.

`/reviews/` is the shared composer for product links, `/account/orders/<number>` line-item links (`/reviews/?order=<number>&product=<id>`: the account center shows *Write a review* or *Edit review* where `GET account/orders/{id}` answers a line's `review` as `write` or `edit`, which needs an installed app holding `reviews.read`; customer-account-pages.md "Product review entry") and guest invitation links. Grants remain in URL fragments and page memory, never query strings or local storage. The composer supports bounded photo/video uploads, private previews, retries and version conflicts. `/__merqa/reviews.{js,css}` serves its assets. Starter 1.8.0 adds the product list and order-entry links; existing merchant themes require a normal theme update or equivalent integration.

Theme Liquid drops expose `product.reviews` (always present with normalized `"1"`–`"5"` `rating_counts`, `write_url` and safe defaults, plus first-page approved reviews on product pages) and `routes.reviews_url` without metafield mapping. On preview hosts (`<token>.<PreviewDomain>`), `POST /api/storefront/v1/reviews` and the `/reviews/` brand shell resolve the previewed store read-only, while `/context`, `/submit`, `/upload`, `/media` and `/request-link` refuse preview hosts with `403 preview_read_only`.

## Storefront URL modes and public queries

Storefront password (storefront-password.md): `PasswordGate` stands in front of every route; with the password on, visitors without a valid `__Host-merqa_storefront_access` cookie get the platform's password page (`modules/pages/password.go`, branded from Brand; themes do not render it), private and noindex, and `/api/*` answers `401 password_required`. A platform host is indexable while it is the primary domain.

`internal/modules/customdata` resolves the storefront host, market and locale and answers public metaobject queries from the store's own `commerce.public_metaobject*` projections.

## Built-in forms

`GET /api/storefront/v1/forms/{id}` answers a form's public definition (no-store) and `POST …/submissions` takes an answer (`packages/contracts/storefront-forms.md`). Reads also resolve preview hosts through `forms.Deps.ReadHost`; writes resolve live hosts only. `/__merqa/form.js` (`routes/forms/form.js`) fills the theme's own templates. Editor preview pages load it even when no form is on the page, because a section added in the editor is patched in and scripts in patched markup never run; other pages get it from the theme's form snippet.

## Same-origin storefront verification

The first-party challenge is always on: account forms carry a proof of work that Storefront verifies against the PostgreSQL replay ledger before it acts. There is no `STOREFRONT_POW` switch, Turnstile widget or regional delegation.

## Tests

所有数据库测试跑在真实 PostgreSQL 上（`go run -trimpath ./services/db-migrator/cmd/testdb up`，`packages/go/platform/pgtest`），不依赖 WordPress：`internal/modules/{commerceread,cart,account,pages,reviews}` 覆盖读取、算价与税、并发扣库存、事务下单、订单详情与历史、私有变体；`internal/http/routes/cart` 覆盖购物车与结账 API；`internal/bootstrap/native_http_test.go` 从组合好的路由走完浏览、登录、加购、下单、收据与订单历史。

## Profiling

`DEBUG_ADDR=127.0.0.1:6061` 打开 Go 自带的剖析端口（`/debug/pprof/`），默认关闭，只接受回环地址（剖析结果里有内存内容）。在主机上取 20 秒 CPU 剖析：`curl -s -o cpu.pprof 'http://127.0.0.1:6061/debug/pprof/profile?seconds=20'`，再用 `go tool pprof -top <storefront 二进制> cpu.pprof` 读。渲染子进程不在其中（它们是独立进程，耗时看 `workers` cgroup 的 `cpu.stat`）。整条未命中路径的压测脚本是 `scripts/perf/miss-path.py`。

主题预览遵循 [admin-host.md](../../packages/contracts/admin-host.md)。自托管默认 `PREVIEW_ORIGIN=https://shop.example:9443` 与 `MERQA_PREVIEW_LISTEN_ADDR=:9443`，或单独配置精确子域。仅通配模式同时设置 `PREVIEW_DOMAIN` 和带 `{token}` 的模板。
