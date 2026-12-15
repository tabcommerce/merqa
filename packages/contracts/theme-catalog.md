# 官方主题目录与正文存储

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

## 签名目录

Base 是唯一内置主题。Maison 和其他目录主题只在商家主动安装时下载。店铺没有发布目录的接口。目录来自 [应用目录 §10](external-apps.md)，Host 配置 `MERQA_APP_DIRECTORY_URL=<HOST_DIRECTORY_URL>/directory/v1/catalog.json`。签名 payload v1 可含以下成员。

```json
"themes":[{"id":"uuid","handle":"maison","name":"Maison","description":{"en":"…","zh-CN":"…"},
 "demo_url":"https://…","cover":{"url":"https://…/directory/v1/files/<sha256>","sha256":"…","media_type":"image/jpeg","size":81234},
 "release":{"id":"uuid","sequence":3,"version":"1.2.0","notes":{"en":"…"},"min_schema":45,
 "package":{"url":"https://…/directory/v1/files/<sha256>","sha256":"…","size":1234567}}}]
```

- 条目 UUID、handle 和版本 UUID 各自唯一。封面可省略，PNG、JPEG 或 WebP 至多 4 MiB。文件使用 HTTPS 和小写十六进制 SHA-256。描述和版本说明分别按后台成员的界面语言选择，未设置时按 Accept-Language 匹配后台支持的语言。按完整语言标签、基础语言、英文、语言键排序首项的顺序回退。更新副本的名称也使用该界面语言。
- `GET /api/v1/theme-catalog` 和 `GET /api/v1/theme-catalog/{id}` 保持列表和详情外形，`generation` 为签名目录 sequence。新增 `requires_upgrade` 为真时提示先升级 Merqa 并禁用安装和更新。引擎 schema 低于 min_schema 的写请求返回 409 `theme_engine_upgrade_required`。
- 目录不可用（503 `theme_catalog_unavailable`）提示暂时无法连接官方主题并提供重试，保留本店主题库。下载、长度或摘要失败（503 `theme_download_failed`）显示「下载失败，请重试」。选定版本或代次已变化返回 409 `theme_catalog_changed`，重新加载目录。
- 目录列表和详情的 `image_url` 及已安装主题的 `catalog_source.image_url` 使用后台同源地址 `GET /api/v1/theme-catalog/{id}/cover/{sha256}`，不向浏览器返回目录封面源地址。封面需店铺会话及 `themes.read`。只从当前签名目录按条目和摘要取文件，条目、封面或版本不存在返回 404。服务器按主题包相同的出站限制下载，校验长度、SHA-256 和图片类型后返回原字节，带签名指定的 Content-Type、`X-Content-Type-Options: nosniff`、摘要 ETag 和 `Cache-Control: private, max-age=31536000, immutable`。失败时后台沿用占位图。
- 浏览时只读取签名元数据和按需请求的封面。仅主动安装或更新时，服务器从签名的 package.url 下载，不跟随跳转，严格核对大小及 SHA-256，走已有 ZIP 校验后，以签名中的 UUID 和发布序号写入本店。网络和对象存储操作均在事务外。绝不自动安装或更新。

## 身份和来源

- 目录条目有稳定 UUID、目录代次和当前 release。条目可下架再上架。已下架条目从商家目录和更新资格中移除，其既有副本继续使用。
- 官方 release 有独立 UUID，在条目内按发布序号排序，版本标签唯一且不可覆盖。原 ZIP 的字节数和 SHA-256 与规范文件清单的摘要分开记录。条目的当前指针只引用本条目已验证的版本。
- 每次安装产生独立店铺 theme ID、首份不可变修订和官方 release 引用。店铺实例及每份修订分别保存当时的可空来源。复制与恢复继承其取样时的来源。独立 ZIP 导入和 CLI 新建的来源为空。主题之间的来源审计由现有 origin 记录承担。
- 主题名字、作者、版本字段及当前文件摘要均不能授予官方来源。
- 每店最多 20 份，安装和导入均创建 unpublished 实例。建店初始化时，内置 Base 主题成为 main。确认变更前锁店铺，再锁主题或排期。已有实例依然按实例 ID 处理。

## 写入和读取

- 商家目录安装、独立导入均有操作键及请求摘要。相同请求的成功重试返回既有回执。重用键改变参数返回 409。安装检查选中的版本、条目代次和上下架状态。主题文件写入仍遵循目标修订或文件级 CAS。
- 浏览主题库和官方目录需要已验证的店铺会话及 `themes.read`。安装、导入、编辑、发布和删除需要 `themes.write`。开发设备只能操作自己店铺的授权目标。
- `GET /api/v1/themes/capabilities` 返回当前店铺的 `development_enabled` 与 `catalog_enabled`。商家 ZIP 导入与开发上传共用开发开关；配置 MERQA_APP_DIRECTORY_URL 后所有存储模式默认启用目录，可用 `THEME_CATALOG_ENABLED=false` 关闭。目录列表、详情、安装和官方更新均按认证上下文中的店铺判断。
- 主题库没有任何内置主题来源的副本时，能力响应另含 `starter`（`name`、`version`）。按 starter_release 判断，改名、复制或使用旧版本仍算已有。此项与签名目录开关及可用性无关。通过 `POST /api/v1/themes` 提交 `{"source":"starter"}` 新建未发布的 Base，不切换在线主题。
- 商家店铺主题（Live Theme 与未发布草稿）不再使用店面 `iframe` 预览，改由 `services/jobs` 在发布、保存、安装、导入、复制或更新后防抖入队 `theme_snapshots`，在事务外通过短期 `preview_sessions` 调用 Cloudflare Browser Rendering `/screenshot` 截取 1280×800 桌面静态图，重编码为 JPEG 存入私有主题对象桶（`snapshots/<sha256>/<generation>`），提交后立即删除临时预览会话并由 `theme_gc` 保护活跃引用。
- Admin `GET /api/v1/themes` 与 `GET /api/v1/themes/{theme_id}` 返回 `catalog_source.image_url` / `demo_url` 以及 `snapshot_url` / `snapshot_state` / `snapshot_version`。私有快照经 `GET /api/v1/themes/{theme_id}/snapshot`（需店铺会话、`X-Merqa-Store` 与 `themes.read`）返回，响应带 `Cache-Control: private, max-age=300`、`X-Content-Type-Options: nosniff` 与 `ETag`，跨店返回 404。Admin 按 `snapshot_url → 主题自带图片 → 带主题名的小占位` 降级展示。主题自带图片是目录封面（`catalog_source.image_url`），或随后台构建发布的 Base 图片（有 `starter_version` 且没有 `catalog_source`）；它配有说明，注明是主题搭配示例内容的效果、不是商家店铺。部署没有截图能力（Cloudflare 凭据，或开发环境的本机 Chrome，加上带 `{token}` 的 `PREVIEW_ORIGIN`）时，未就绪的主题返回 `snapshot_state: unavailable`，Admin 不轮询、不转圈，没有任何图片的主题显示「没有预览图」。
- ZIP 上限 64 MiB，解压后的文件合计上限同为 64 MiB。路径、分类、单文件限制与开发清单相同。拒绝链接、特殊文件、重复路径、大小写碰撞、归档越界以及总量超限。目录包须通过同一套完整主题校验。
- 目录包可另带一张封面 `listing/cover.png`（或 `.jpg`、`.jpeg`），至多一张、不超过 4 MiB；`listing/` 下的其他条目、多张封面或无法解码的图片使整个发布失败。目录读包（`themedev.ReadCatalogZIP`）把封面与主题文件分开：封面不是主题文件，不进清单摘要、文件记录、安装、复制或更新。展示封面来自签名目录。商家 ZIP 导入与开发上传仍按开发清单拒绝 `listing/`。
- 主题删除预检提供版本和当前排期 ID。确认删除带预期版本和确切排期 ID。线上主题拒绝删除。删除草稿同时释放可解除的 previous pin、取消确认的排期，历史发布回执保留其原始 ID。并发提交以同一店铺锁串行化。
- 升级限于同一目录条目，三方对比源官方、商家当前、目标官方，产出未发布副本。保留现有冲突路径和重置项协议。

## 对象边界

默认模式下，官方版本与商家主题共用 PostgreSQL 的文件清单和 theme_blobs 正文，公开静态资源按内容哈希写入 ASSETS_DIR。版本记录保留签名目录中的 ZIP 摘要及文件清单摘要，无需保留 ZIP，package_object_id 可为空。Base 随引擎内置，Maison 等其他官方主题由商家从目录添加。

以下私有对象规则适用于启用对象存储的部署。文件键为 `objects/<sha256>/<generation>`，原 ZIP 键为 `packages/<sha256>/<generation>`。相同内容在活跃代次内共享。私有 R2 按大小及 SHA-256 回读验证。后台读取授权来自既有店铺、修订、路径权限。Merqa 复用 `merqa-storefront-runtime`，同桶时区域发布清单引用中心已验证的同一对象代次。Worker 只通过已授权的发布清单提供文件，草稿、开发文档、预览和 ZIP 没有直接区域读取入口。公开资源继续使用既有内容哈希 URL 和 MIME 契约。OSS、本地目录及不同桶的旧部署保留兼容读取。

提交需要有效意图和已核验对象。回收与附加引用按代次互斥，读租约覆盖导出和区域清单发布，未确定的删除状态须核对后重试。区域清单保留期内持有实际对象代次的引用。预览 overlay 存在私有对象中，PG 记录引用、序号和到期时间。当前、历史、官方、上传、预览、字体及区域交付依赖均参与回收保护。

迁移先兼容既有正文，回填并全量对账，再通过旧写栅栏切换。切换后对象存取故障明确失败。回退旧程序前须冻结写入、反向补齐并验证切换后新增的正文。生产收缩需要匹配的 PG 与对象备份、观察期及恢复证据。

### Store theme object writes

Editor saves validate the store, file hashes, proposed content and required capabilities before staging. ZIP imports check library capacity before staging and again at commit. Whole-package imports and CLI commits share two FIFO processing slots, at most one waiting or active request per store. A ZIP waits before its body is read.

Each store may reserve 20,000 new private theme objects and 1 GiB of new content per UTC day across saves, imports, CLI transfers, preview overlays and other store-scoped staging. Existing generations are free. A batch exceeding either limit fails atomically with HTTP 429 `theme_object_write_limit`. `Retry-After` and `error.details[].details.retry_after` contain the seconds until the next UTC day according to PostgreSQL. An admitted new generation consumes budget even if storage subsequently fails.

ZIP imports and CLI commits wait up to 3 seconds for the two shared FIFO slots. On admission timeout ZIP returns HTTP 429 `theme_import_busy`, and CLI commit returns HTTP 429 `theme_upload_busy`. ZIP processing after admission has a 100-second deadline. CLI commit has a 13-second total service deadline within the CLI client’s 15-second HTTP timeout. A processing deadline returns HTTP 503 `theme_storage_unavailable`; retry using the same operation ID.

截图与编辑器使用同一预览地址规则（admin-host.md）。固定源使用会话路径，通配域使用会话子域。截图仍使用短期会话。
