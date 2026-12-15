# Admin content, catalog and collection rules

> **Status (2026-12-10): transitional.** Moved here unchanged from the old contracts README; not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it. Rewrite wave: README "Contract status".

## Admin API identity

后台 API 的身份：会话是 HttpOnly cookie，`APP_ENV=development` 时名为 `merqa_session`，其他环境为 `__Host-merqa_session`（`Secure`、`Path=/`、不带 `Domain`，中间件只读与环境对应的名字）（`/api/v1/account/sign-in`、`sign-up` 设置）；店铺级接口由实例身份确定店铺，用户不是该店成员时返回 403 `store_forbidden`。这是路由默认：核心 Huma 中间件在 handler 之前拒绝匿名请求（401 `unauthenticated`），只有 `services/api/internal/http/routes/access.go` 列出的操作只要会话或公开（设备令牌、提供方签名、OAuth 回跳等由 handler 自行认证），两个版本都由 `TestEveryAdminOperationRefusesAnonymousRequests` 枚举验证。跨站写请求（`Sec-Fetch-Site`/`Origin`）返回 403 `cross_origin_request`。会话 cookie 只在后台本源发出的请求和指向后台的顶层 GET 导航上生效：浏览器标明 `Sec-Fetch-Site` 为 `same-site` 或 `cross-site` 的其他请求（同站的店面脚本、被嵌入的页面）按匿名处理；不带 `Sec-Fetch-Site` 的客户端（CLI、服务端调用）不受影响。后台与后台 API 只在后台 Host 上提供，店面 Host 不挂载 `/api/v1`，也不对其他源开放 CORS（[admin-host.md](admin-host.md)）。

## Storefront native attribute query

Storefront 原生商品属性查询契约已落地（旧 field: 字段筛选已移除，新 Custom Data 索引待实现）：`openapi/storefront-api.openapi.yaml`。Bridge 对应签名请求复用同一 schema；目前 ProductFilter 仅接受原生属性条件。

## Content management

内容管理：Admin `/api/v1/content/{kind}`（articles/pages/brands）和 `/api/v1/blog`；对应签名 Bridge `/admin/content/{action}`。更新与删除必须带 `expected_version`；新建必须带 `idempotency_key`。列表不传完整文章正文，详情才返回原始可编辑内容。

内容 SEO 契约（2026-11-07）：pages、articles、blogs、collections 的 ContentInput 可传 seo_title（≤70 字符）与 seo_description（≤320 字符），单行、无控制字符；省略保留，空值清除。ContentEntry 返回已存值并计入 version。Bridge 用商品同名 meta `_merqa_seo_title` / `_merqa_seo_description`（页面、博客、文章为 post meta，集合为 `merqa_collection` term meta），brands/tags 拒绝这两个字段。店面 title、meta description 与 Open Graph 的来源和回退见 [storefront-seo.md](./storefront-seo.md)「Page titles and descriptions」。

内容模板契约：ContentInput 可传 template_suffix（省略保留、空值默认），ContentEntry 及 Bridge Page/Article/Blog 返回该字段；后缀限定小写字母、数字、下划线和连字符，最长 100 字符。

## Catalogs

Catalogs（FR-16）：`/api/v1/catalogs` 版本化目录定义与市场关联；`/api/v1/catalogs/{catalog_id}/prices` 每批最多 100 项，目录版本冲突拒绝写入，price/compare_at_price 两列独立，Admin 写完整金额对，null 清空、0 有效；Bridge 为旧市场接口允许省略 compare_at_price（保留）。include_compare_at_price 默认 true，控制自动划线价是否应用目录调价。Bridge 同名 `/admin/catalogs/*` 负责持久化、旧市场价格迁移与店面可售范围。市场价格旧接口保留兼容。

目录商品列表使用只读 `POST /api/v1/products/query`，将草稿的 include_ids/exclude_ids 放入请求体，由 Woo 先筛选再分页；空 include_ids 表示无商品，省略表示不限制。v1 不持久化商品副本，v2 镜像见 C1。排序与筛选参数由 Go 路由导出的 Admin 契约校验。

## Product tags

商品标签管理复用 `/api/v1/content/tags` 和签名 Bridge `/admin/content/*`，操作 Woo `product_tag`。支持搜索分页、名称、slug、描述、商品数与增删改；新建幂等，更新/删除携带 expected_version；商品计数变化不使版本过期。原 `/api/v1/product-tags` 保留为商品编辑建议接口。标签无父子、图片、发布状态或店面模板。

## Product editing completeness (FR-05)

Variation 增加 virtual、dimensions、backorders、stock_managed_by_parent；weight/dimensions 读取变体本身的覆盖值，空串继承父商品，零是显式值。manage_stock 仅表示变体自身跟踪；stock_managed_by_parent 为父商品统一库存提示，不能写入。VariationInput 支持 virtual、weight、dimensions、backorders，仍为带 expected_modified 的部分更新，省略保留、尺寸空串清除覆盖。签名 Bridge `/admin/wc` 在变体响应中返回原始库存/物流设置及 merqa_stock_managed_by_parent，不改变 Woo 对外 REST/Store API 的有效值语义。

Files：Admin `/api/v1/files` 与 `/api/v1/files/{file_id}`；签名 Bridge `/admin/files/{list,get,save,delete,upload,import}`。列表分页前按 q/type 过滤，按 date/name 排序；附件元数据包含 id/name/filename/mime_type/url/preview_url/alt_text/size/width/height/created_at/version。size 不可取得为 null。更新完整提交 name、alt_text 与 expected_version；删除同样检查版本并永久删除。上传以 Idempotency-Key 重放首次结果，20 MB 上限，支持 PNG/JPEG/WebP/GIF/MP4/WebM/PDF。旧 `/media` 图片选择器接口不变。

Files URL 导入：`POST /api/v1/files/import` 接受 HTTPS url 与 idempotency_key；Bridge 安全请求、20 MB 上限与真实 MIME 检测后写入原 WordPress 媒体库。FileEntry.references 仅返回原生封面及商品图库引用，不覆盖正文/主题/外部链接。

## Collections

`/api/v1/content/collections` 复用签名内容 CRUD、幂等新建与 expected_version 条件写入。ContentEntry/Input 的可选 collection 对象包含 mode(manual/automated)、storefront_visible、rules 和 product_ids（手动最多 5000 个）。模式切换到手动须提交选品，自动模式必须有合法规则且不能提交手动成员。版本覆盖配置与手动成员，自动重算不会制造编辑冲突。Category 不再接收 rules。Storefront route.kind 新增 category 兼容原分类路由，collection 专指独立集合；公开 ProductQuery 新增 collection ID，隐藏或不存在时拒绝查询，不退化为全店商品。

CollectionSettings.sort_order controls stored member display order (title_asc/title_desc/newest/oldest, default title_asc); both storefront query and referenced collection products use it. Collection ContentInput.template_suffix is stored in term meta and selects a collection template on the platform.

CollectionSettings.sources 是可选的组合选品配置（1–8 项）；每项 product_ids、excluded_product_ids（各 ≤5000）及可选 rules。来源内 `(rules matches UNION product_ids) MINUS excluded_product_ids`，来源间 UNION；无条件也无手动选品时为空。省略 sources 保留原先 manual/automated 输入语义；提供 sources 时 mode/product_ids/rules 是兼容字段，sources 为权威配置。

## Inventory update switch

库存更新开关（FR-05）：Settings → Inventory 由商家开启“禁止更新库存”，默认关闭，插件扫描不决定权限。`PUT /api/v1/store/inventory` 保存 Woo 中的设置，`/api/v1/store/shop.inventory` 回报当前状态；禁写返回 409 `inventory_locked`。详见已归档的 scanner 契约（manual-inventory-write-setting-fr-05）。
