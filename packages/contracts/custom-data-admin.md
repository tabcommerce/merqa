# Custom Data Admin v1

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

Admin 在已验证会话和本实例成员权限 下转发到商家 Bridge；不保存自定义内容。Bridge v1 是唯一类型、权限、引用和事务校验器。

| Admin REST | Bridge operation |
|---|---|
| GET /api/v1/custom-data/types | types |
| GET/POST /api/v1/metaobject-definitions | definitions/list, create |
| GET/PATCH/DELETE /api/v1/metaobject-definitions/{id} | definitions/get, update, delete |
| GET/POST /api/v1/metafield-definitions | fields/list, create |
| GET/PATCH/DELETE /api/v1/metafield-definitions/{id} | fields/get, update, delete |
| GET/POST /api/v1/metaobjects | entries/list, create |
| GET/PATCH/DELETE /api/v1/metaobjects/{id} | entries/get, update, delete |
| GET/PATCH /api/v1/metafields/{owner_type}/{owner_id} | metafields/get, patch |
| GET /api/v1/custom-data/references | references |

统一字段定义接口包含 owner_type=metaobject + owner_definition_id 的对象字段；原生字段使用其资源类型与 namespace。列表使用 first/after，不做偏移分页或客户端假搜索。条目 query 是 handle/display_name 前缀。

DTO 由 Go/Huma 导出 Admin OpenAPI；响应沿用 Bridge data（ID、revision 字符串，values 保留 JSON 类型）。每次写入保留客户端 idempotency_key 和 expected_schema_revision，更新/删除还需要 expected_revision。资源身份来自路径，不能在 body 覆盖。原始 JSON 内容传到 Bridge，避免重复 key、null、省略、空对象、精确数字在中间层转换时丢失语义。只向 Bridge 发送一次；未知结果由客户端用完全相同命令重试。

错误遵循平台 error envelope，保留 merqa_custom_data_* code、HTTP 403/404/409/422/503 与字段 path；连接错误为 woo_not_connected/woo_unreachable；Bridge 缺少接口返回 503 bridge_endpoint_unavailable，不应显示为店铺未连接。响应 no-store。审计仅记录操作、资源身份、修改字段标识、版本和结果码，不记录字段值、名称、描述或错误中可能包含的内容。

后台入口：Settings → Custom data（对象/字段定义、原生资源字段）；Content → Metaobjects（条目）。商品、变体、集合、页面、文章详情直接展示紧凑字段行，点击值展开类型编辑器；值变化进入原有 Save/Discard。订单和客户详情提供同样的行编辑，使用字段区自己的 Save/Discard。所有编辑共享类型目录驱动的编辑器；列表、度量、引用使用结构化值，JSON null 与删除分开。引用不递归展开，支持目标类型限制与循环。Storefront、索引、翻译、网页发布不在本切片。

旧 product-field-definitions 和 products/{id}/fields 接口及旧编辑器直接删除，无兼容路由、双写或回读。

## 后台工作流

- Content → Metaobjects 首页列出全部定义，搜索针对已完整分页获取的定义；点击定义进入条目列表，再进入条目详情。条目列表按服务端 handle/display_name 前缀搜索、状态过滤和游标分页。定义管理仍在 Settings → Custom data，并从 Content 提供链接。未实现统计接口前不显示伪造的条目数量或全店统计。
- Content 列表的定义切换放在顶部操作栏；切换定义清空搜索、状态和游标。条目更新时间按浏览器时区显示。定义编辑使用 760px 单列：名称、字段、Metaobject options、Field options；字段原位展开，编辑全部进入整页草稿并统一保存。条目和定义的删除放在 More actions，返回/查看条目走路由离开保护。新定义可在第一次保存前添加全部字段。
- 条目详情使用正文标题、字段名—值行布局和独立信息栏，按可用内容宽度折叠为单列；Handle 默认从文本字段生成，也可编辑；状态与定义链接在信息栏；引用来源提供跳转。定义字段和条目值是两个独立管理层。
- 原生资源详情就地新增字段定义；定义立即生效，资源已有值草稿不丢失。定义创建后显式刷新 schema，只有资源 revision 未变化时才接受新 schema；资源发生并发修改时保留原版本并要求解决冲突。
- 单个引用用名称搜索选择，不要求商家输入 ID。Metaobject 选择器仅列出允许的定义，可在弹层中新建 draft 条目，保存后回填引用，原资源仍需 Save。新条目可在 Content 集中管理。变体先搜索商品再选择其变体。循环引用只按身份保存，不在表单递归展开。
- 列表值支持添加、删除和排序。JSON 编辑保留任意精度数字；null、空数组、空对象、false 与删除分别处理。未解析的 JSON 阻止保存。
- 原生字段草稿以 owner type + ID 隔离；切换变体保留草稿。多步保存保留已确认的资源/文档版本；超时重试使用同一幂等命令，成功文档不重写，失败草稿不丢失。新原生资源先创建，再在详情编辑 metafields。
- Shopify 测试店的集合和 Content 页面仅作为交互参照；本切片不声称支持 Shopify 全店统计、网页发布、翻译或 Storefront 渲染。

验证：Go 路由/服务/签名集成测试；Admin→Go→真实 Woo Bridge HTTP 检查脚本 `services/api/scripts/test-custom-data-admin.py`（要求独立测试店）；UI 操作差异、精确 JSON、部分保存及重试测试。富文本通过 loom-ui 的 JSON 模式直接读写结构，不经 HTML 往返转换。

### 定义与字段统一保存

`definitions/create` 和 `definitions/update` 接受可选 `fields` 完整快照（0–100 项）；省略则保留字段。每项带 key/name/value_type 和可编辑字段选项，已有字段另带 id/expected_revision；新字段不带身份。owner/namespace 由父定义确定，顺序由数组位置确定；同一已有字段的 key/type/is_list 不可变。未包含的已有字段视为待删除，仍有任何存储值（包括 null）则整笔拒绝；不能跨定义/跨店操作字段。

`display_name_field_key` 仅配合 fields 使用，空串表示使用 handle，与 display_name_field_id 互斥；可直接选择本次新建的单行文本/id 字段。服务端先验证最终字段集合，再批量持久化字段/引用目标，更新显示名称并保存定义；同一 Session 事务只递增一次 schema_revision、记录一次定义 changes，失败全部回滚，幂等重试返回同一结果。get/create/update 返回定义及同一快照下的 fields。收紧约束仍使用 1000 文档同步校验上限。

Admin 定义页所有字段原位展开，支持在未保存定义里添加多个字段、改标签/必填/类型/列表/验证/描述/引用目标和调整顺序；已持久化字段身份保持锁定。新增、修改、移除及显示名称选择统一进入整页草稿，Save 一次提交，Discard 一次恢复；字段取消/折叠不发请求，失败保留完整草稿。

Files 的图片/文件编辑器只编辑名称与 alt 等文件信息，不挂载 metafield 编辑区或请求 Custom Data；file_reference 仍可用于其他资源和 metaobject 的字段。

## Context documents

`GET/PATCH /api/v1/custom-data/contexts/{owner_type}/{owner_id}` reads or updates
an independent sparse override document. GET query and PATCH body select `market`
and `locale` (empty market = global language; empty locale = market override;
at least one required). Bridge operations are `contexts/get` and `contexts/patch`.
Read returns revision, schema_revision, source_revision, values, effective,
fields and source_digests/outdated. A write supplies the ordinary idempotency,
schema and document revisions plus expected_source_revision and set/unset
operations. Source changes conflict before writing. Null/empty values remain
explicit values; unset restores inheritance. Definition and type capabilities
govern eligibility. Base → market → global language → market language is the
resolution order. Language digests use the effective market source; stale
translations remain visible with an outdated marker. Private references never
become public through an overlay. Context reference edges use their document ID.

## Smart collection conditions

A definition has no switch for this: a collection's conditions offer every product metafield of a type the engine compares (text, text list, integer, decimal, true/false, date). Rules: [custom-data-filters.md](custom-data-filters.md#smart-collection-conditions).

## 商品和变体发现设置

字段能力的 create_fields 和 update_fields 同时列出 `public`、`filterable`、`position`。更新可只传位置或筛选开关，沿用 schema 和字段修订检查。发现项状态按私有、未开启、已就绪依次为 `private`、`disabled`、`ready`，新增筛选必须已就绪。已配置的筛选后来变为私有、关闭或被删除时，允许原样保留或移除，不阻止保存其他设置。定义被删除后，已保存的键和标签仍在 `filters` 中，`available_filters` 不再包含该定义。移除后重新添加仍须已就绪。规格列表中的位置为 0–65535，未列入时响应为 `null`。创建时省略或传 `null` 均不列入。PATCH 省略位置保留原值，发送 `{"position":null}` 移出，发送 `{"position":0}` 设为第 0 位。发现设置另存启用顺序。Metaobject 字段的顺序仍由定义决定。
