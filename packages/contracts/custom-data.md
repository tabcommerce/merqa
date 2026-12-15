# Custom Data：Metafield 与 Metaobject 目标契约

> **口径（2026-12-11）：** 本文尚未整体重写。§0「单店基线口径」逐项说明文中 WordPress / Woo / Bridge / Edge 的表述在单店引擎里的含义、今天的实现范围，以及外部应用 metafield 的已批准方向。先读 §0。

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

状态：2026-10-19 完整目标方案；Bridge 数据库、类型校验及签名读写切片已实现，范围/限制见 Bridge v1（`custom-data-bridge.md`，已退役，见 `archive/woo-saas-v2` 分支）。产品范围见 [PRD FR-17](../../Project_W_PRD.md#fr-17-custom-data-metafield-与-metaobject)，存储与执行边界见[架构 §13](../../Project_W_ARCHITECTURE.md#13-custom-data-存储与执行)。本文是完整目标语义契约；未列入 Bridge v1 交付清单的能力仍待实现。

项目尚未上线：直接替换现有六类型商品字段实现，不设计旧接口、旧存储、旧 Liquid 路径的兼容层、双写、双读或自动迁移。实现前先更新手写 Bridge/Storefront OpenAPI；Admin OpenAPI 仍由 Huma DTO 导出，不手改生成文件。已实现 Bridge 与 Admin 管理；店面有限投影、类型化 Liquid 值和编辑器动态来源见 [公开渲染 v1](./custom-data-storefront.md)。本文的完整查询、索引、翻译与页面能力仍是后续目标，不等于本切片全部交付。

## 0. 单店基线口径（2026-12-11）

本文其余部分仍是 2026-10-19 写下的完整目标语义，行文里的权威与执行位置是当时的形态。在它整体重写之前，按下面的对照来读；两处冲突时以本节和 [README.md](README.md) 的基线为准。本节只改口径，不改任何语义、类型或预算。

### 0.1 权威与执行位置

| 文中的说法 | 单店基线下的含义 |
|---|---|
| 「商家 WordPress 数据库」「商家端表」「商家 DB」 | 店铺自己的 PostgreSQL。定义、条目、原生资源的字段文档、索引与引用边都在引擎库里，与商品、订单同库同事务 |
| 「平台只保存主题、绑定/查询声明……」 | 没有「平台」与「商家」两个库之分。只有一个库，属于这一家店 |
| 「Bridge」「签名 Bridge 请求」「Bridge v1」「`/admin/custom-data/*`」「`/storefront/page-data`」 | 不存在。后台接口由 `services/api` 的 `customdata` 模块直接读写 PostgreSQL；店面渲染在进程内读同一个库的公开投影，没有跨进程的页面数据请求 |
| 「Woo 商品/变体 ID」「WP page/post ID」「WP 注册用户」「Woo 订单 ID」 | 引擎原生的商品、变体、页面、文章、客户、订单主键 |
| 「WP attachment」「WP 媒体库」 | 原生媒体库的文件（[merchant-media.md](merchant-media.md)） |
| 「Woo category」「Woo 商品价」「Woo CRUD」「HPOS」「WP hooks」 | 不适用。分类已并入合集；没有「外部系统绕过引擎改数据」这一类入口，§4 关于 hooks 与定期修复的句子没有对象。原生资源删除时字段文档的清理规则仍是 §4 的目标语义，逐类资源的现状没有在本节核对 |
| 「已验证 store_id」「跨店引用」「store 不从引用体输入」 | 一库一店，没有店铺键与店铺选择。引用只能指向本库的资源 |
| 「Edge」「Edge HTML」「平台拉取兜底」 | 引擎内没有 Edge。共享缓存与失效见 [cdn-cache.md](cdn-cache.md) |
| 「PHP 请求」「PHP 峰值内存」「真实 WP/Woo 集成测试」「另跑 PHP/真实 Woo 测试」 | 不适用。验收是真实 PostgreSQL 上的 Go 测试，随 `pnpm verify` 运行 |
| §9 表里的 Bridge 两行、`custom_data_contract_version` | 删除。没有需要核对版本的对端 |
| §10 的实施顺序 | 历史记录。现状见 0.2 |

### 0.2 今天的实现范围

目标语义比已实现的大。下面是代码与 schema 的现状（`services/api/internal/modules/customdata`，`db/schema.sql`）：

- **存储。**Metaobject：`commerce.metaobject_definitions`、`commerce.custom_field_definitions`、`commerce.metaobject_entries`。原生资源的 metafield：定义在 `commerce.native_field_definitions`（`owner_type + namespace + key` 唯一），值在 `commerce.native_metafield_documents`（每个资源一行 JSON，§3 的两层结构）。幂等回执在 `commerce.custom_data_commands`。公开投影是可重建的派生表。
- **原生资源类型。**`shop`、`page`、`article`、`product`、`variant`、`customer`、`order`。**没有 `collection`、`file`。**
- **原生 metafield 的值类型。**单行文本，以及 `page`、`article`、`product`、`variant` 四种引用。商品与变体另支持布尔、整数、小数和单行文本列表，商品还支持日期。引用可使用列表。§2 的其余类型对原生资源尚未开放。
- **原生筛选。**商品和变体定义支持可选的 `position`（0–65535 或 null）和 `filterable`（默认 false）。详情和列表总是返回 `position`，null 表示不进规格列表，0 是有效位置。创建时省略或传 null 均不进列表。更新时省略保留原值，传 null 移出列表，传整数设置位置。Metaobject 字段仍按定义顺序返回从 0 开始的整数。发现筛选限公开的单行文本及其列表、整数、十进制和布尔标量。启用后在定义事务内同步生成索引，关闭公开访问同步关闭筛选。显式要求私有且可筛选的组合会被拒绝。更新省略项保持原值。日期仅用于商品，引用和日期不能筛选。
- **命名空间与 key。**各自满足 `^[a-z][a-z0-9_]{0,63}$`。`app_` 前缀按第 0.3 节绑定应用安装，其余命名空间由店主管理。
- **公开读取。**商品与变体定义可开启公开读取。顾客字段只支持单值单行文本，开启后只在该顾客自己的账户中心显示。Metaobject 按定义的 `storefront_access` 与字段的公开标记投影。
- **接口。**后台 Admin API：`/api/v1/custom-data/types`、`/api/v1/custom-data/references`、`/api/v1/custom-data/contexts/{owner_type}/{owner_id}`、`/api/v1/metaobject-definitions[/{id}]`、`/api/v1/metafield-definitions[/{id}]`（含 `/reindex`）、`/api/v1/metaobjects[/{id}]`、`/api/v1/metafields/{owner_type}/{owner_id}`。公共 API（`/api/public/v1`）通过 `/app-metafields` 读写本应用的定义和值，见 external-apps.md 第 9 节。
- **导出。**上述表都登记在整店迁移包的 `custom-data.json`（[merchant-admin.md](merchant-admin.md)）。

存储细节、公开投影与引用规则另见 [commerce-v2-custom-data.md](commerce-v2-custom-data.md)，后台表单见 [custom-data-admin.md](custom-data-admin.md)，店面渲染见 [custom-data-storefront.md](custom-data-storefront.md)；它们同样是过渡契约，按同一张对照表读。

### 0.3 外部应用的 metafield

归属、资源权限与可见性按 [external-apps.md](external-apps.md) §9。应用定义不允许位置、翻译、筛选、规格展示或合集条件。订单字段支持单行文本与上述四种引用（含引用列表），不得公开、筛选、排序或翻译。

1. **`app_` 保留前缀。**以 `app_` 开头的命名空间保留给外部应用。应用在说明文件里声明句柄，命名空间是 `app_<句柄>`。店主与其他应用不能在 `app_*` 下建定义；其余命名空间仍是店主的。迁移 35 遇到已有保留前缀的定义时拒绝升级。
2. **归属。**命名空间在安装时登记并与应用的 `client_id` 绑定，一个命名空间同一时间只属于一个应用。只有归属应用能经公共 API 写（`/api/public/v1/app-metafields…`，只认应用令牌），并且要有所在资源的读权限。商家可见，默认只读；定义声明「商家可编辑」时店主可以改值。应用定义不能公开读取，不进主题与 Storefront API。
3. **卸载去留。**卸载时店主选保留 30 天（默认）或立即删除。保留期内数据在后台只读可见、进迁移包，别的应用不能认领该命名空间，同一应用重装即接回。立即删除或保留期满后，数据立刻不可见、不进迁移包，随后分批物理删除，删完释放命名空间。物理删除保证在到期后 24 小时内完成：懒触发之外，由已有的数据保留维护任务兜底，不新增任务或定时器（external-apps.md §7.3）。
4. **`order` 类型。**原生资源类型增加 `order`（定义与文档两张表）。订单上的字段始终仅后台与公共 API 可见；删除订单、移除客户关联或清空账单邮箱时清除订单文档、作废回执并退还用量。客户删除及按本店客户 ID 抹除时同步清理关联订单的字段。

## 1. 模型与边界

- Metafield：附着在商品、变体等现有资源上的类型化字段，以 `owner_type + owner_id + namespace + key` 定位。
- Metaobject definition：自定义对象类型，声明字段、校验、显示名称字段、公开权限及网页能力。
- Metaobject entry：某类型的一条独立内容，有稳定 ID、handle、草稿/启用状态、版本及一份字段 JSON。对象即使尚无字段值也可作为草稿存在。
- 两者共用字段定义、类型编解码、校验、编辑器和引用解析规则；物理上按对象聚合存值，不逐字段存权威值记录。
- 权威定义、内容、翻译、索引及引用关系都在商家 WordPress 数据库；平台只保存主题、绑定/查询声明及不含正文的操作审计。
- 图片/文件值保存 attachment 引用，字节仍在 WP 媒体库；不把商品、客户、订单等原生对象复制到 Custom Data 表。

### 1.1 原生资源适配范围

| 资源 | owner/引用适配 | 公开规则 |
|---|---|---|
| product、variant | Woo 商品/变体 ID | 商品发布状态、市场目录与原生可访问性全部满足 |
| collection | Project W 独立集合 ID | 必须已发布；不把 Woo category 当 collection |
| page、article | WP page/post ID | 已发布；文章沿用所属 Blog 的路由 |
| file | WP attachment ID；owner 使用 file | 仅允许公开交付的附件；格式另受字段验证约束 |
| customer、order | WP 注册用户/Woo 订单 ID | 不进入匿名店面图、计数、筛选或搜索。customer 字段开启“店面可见”（`public`）时只在该顾客自己的账户中心显示（标量类型，经 Bridge `/storefront/customers/fields` 按会话读取，customer-account-pages.md）；order 字段与 customer/order 引用始终仅后台 |
| shop | 当前已连接 WP 站点，owner_id 固定为 `0` | 按字段公开权限 |
| metaobject | 自定义条目 ID | 定义公开、条目 active、字段公开三个条件同时满足 |

访客客户聚合目前以 email 标识，不能充当稳定 customer 引用；只适配实际 WP 用户 ID。订单必须经 Woo CRUD，不能假定订单在 wp_posts，须覆盖 HPOS。上述后台适配已在 Bridge v1 完成。商品与规格字段的店面渲染见[公开渲染 v1](./custom-data-storefront.md)「Native product and variant fields」，店面与开发者页面数据共用的 Custom Data 图见同文「Standalone Custom Data graph」；其余原生资源（合集、页面、文章、店铺）的公开字段仍待实现。

`company_reference`、`product_taxonomy_value_reference` 列入外部类型对照，但本项目尚无对应 Company/标准商品分类值领域模型；在模型、数据来源和适配器验收前，类型能力接口必须返回 unsupported，不允许写入孤立 ID。普通分类/标签不能冒充标准分类值。其他插件的私有 meta 不自动纳入读写范围。

## 2. 类型与值编码

定义使用 `value_type + is_list`，API 展示的 `type` 派生为基础类型或 `list.<基础类型>`。类型能力目录是 Admin、Bridge、Go 和主题编辑器的共同契约；各语言实现通过同一组合法/非法值 fixtures 验证，禁止前后端各自猜测。

写入使用原生 JSON 值，禁止二次 JSON 字符串化。ID 和精确十进制数使用字符串；布尔使用 JSON boolean。商品的 number_integer、number_decimal 写入时也接受 JSON 数字（`180`、`2.5`）：按数字原文存为同一个十进制字符串，不经浮点，校验与字符串相同（指数写法、整数带小数点、超范围都拒绝）；读出总是字符串。此编码是 Project W 契约，不宣称与 Shopify GraphQL wire format 完全兼容。

### 2.1 常规类型

| value_type | 值形状 | 列表 | 校验与展示 |
|---|---|---|---|
| single_line_text_field | string | 是 | 禁换行，字符数/枚举；按文本转义 |
| multi_line_text_field | string | 否 | 字符数；保留换行，不作为 HTML |
| rich_text_field | 结构化文档 JSON | 否 | 使用 loom RichTextEditor 的受支持文档 schema；输出前转安全 HTML |
| number_integer | 十进制整数字符串 | 是 | 有符号 64 位范围；精确比较，不经 JS Number |
| number_decimal | 十进制字符串 | 是 | 最多 26 位整数、12 位小数，拒绝非有限值/超精度；不静默取整 |
| boolean | boolean | 否 | false 是有效值 |
| date | YYYY-MM-DD | 是 | 实际有效的日历日期；不转换时区 |
| date_time | RFC3339 string | 是 | 必须有时区，规范化为 UTC；按查看者时区展示 |
| color | #rrggbb string | 是 | 接收 #rgb 后规范化；不执行 CSS 表达式 |
| url | string | 是 | https/http/mailto/tel/sms；按协议和输出上下文校验 |
| link | {text,url} | 是 | text 为文本，url 同上；站内资源链接另经资源路由解析 |
| money | {amount,currency_code} | 否 | amount 为十进制字符串，按币种精度校验；不是商品价格覆盖 |
| rating | {value,scale_min,scale_max} | 是 | 三者为十进制字符串；值在定义规定的量表内 |
| id | string | 否 | 单行、最长 255 字符；同字段定义内唯一，二进制比较 |
| json | 任意合法 JSON | 否 | 允许 JSON null；无自动资源解析、HTML 渲染或路径索引 |
| language | locale string | 否 | 必须来自店铺支持的语言目录 |

一般文本默认最大 64 KiB；single_line/id 最大 255 字符，URL 最大 2048 字节；rich_text/json 单字段最大 128 KiB，文档总量见 §8。定义可以收紧限制，不能超过系统上限。字符限制按 Unicode 码点、体积按 UTF-8 字节计算。JSON 对象键去重、拒绝重复键和非标准数值；规范化序列化用于摘要与幂等，不改变列表顺序。

富文本以结构化文档为权威，节点/marks/属性白名单与现有 loom 编辑器共同维护；不存第二份可独立修改的 HTML。Bridge 转换后继续经 Normalize 的安全边界，不执行 Liquid、短代码、脚本或任意嵌入。外部 Shopify 富文本导入须显式转换文档树，不能直接当 HTML。JSON 中外观类似引用的字符串保持普通数据。

### 2.2 带单位的类型

以下类型统一编码为 `{ "value": "2.5", "unit": "kilograms" }`，全部允许列表。数值精度同 number_decimal。每个类型有独立且封闭的单位目录、规范单位和换算规则；客户端只能提交能力接口返回的单位，不能用自由文本拼接单位。

| 类型组 | 完整基础类型名 |
|---|---|
| 几何与时间 | area、dimension、distance、duration、volume |
| 质量与流动 | weight、mass_flow_rate、volumetric_flow_rate |
| 运动与环境 | speed、rotational_speed、temperature、pressure、concentration |
| 电学 | voltage、electric_current、electrical_resistance、capacitance、inductance |
| 能量与功率 | energy、power、thermal_power、battery_charge_capacity、battery_energy_capacity |
| 光与声 | illuminance、luminous_flux、sound_level |
| 信号与数字设备 | antenna_gain、frequency、data_storage_capacity、data_transfer_rate、display_density、resolution |

类型注册表必须为每个类型给出单位枚举及合法值 fixtures；首个实现提交即应固定该版本的完整目录，升级新增单位不重新解释旧值。常用 weight 的 grams/kilograms/ounces/pounds、dimension 的 millimeters/centimeters/meters/inches/feet/yards 必须覆盖。存储保留输入单位；用于范围筛选的派生索引转换为规范单位。月份/年份等缺少上下文就不能确定换算的单位，以及不同基准的对数量，不强行跨单位比较：查询须指定同一单位，否则 422。金额必须同币种比较，不混用单位换算和市场价格换算。

### 2.3 引用类型

| value_type | 目标 | 额外约束 |
|---|---|---|
| product_reference | product | 原生资源适配器验证 |
| variant_reference | variant | 验证变体及所属商品 |
| collection_reference | collection | 独立集合 |
| page_reference、article_reference | page、article | 验证真实内容类型 |
| file_reference | file | 文件类别/MIME 白名单；图片不是任意 URL |
| customer_reference、order_reference | customer、order | 强制后台私有，公开定义不能借此导出数据 |
| metaobject_reference | metaobject | 恰好一个允许的 definition |
| mixed_reference | metaobject | 1–16 个允许的 definitions；不是混合商品/文件/订单引用 |
| company_reference、product_taxonomy_value_reference | 未适配领域 | 当前 unsupported，见 §1.1 |

所有已支持的引用类型都有列表形式。单值编码 `{ "kind": "metaobject", "id": "201" }`；列表为有序引用数组。kind 必须与字段类型一致，store 不从引用体输入；definition 由服务端读取目标验证，不信任客户端声明。禁止跨店引用；同一列表不允许重复目标。

Metaobject 内部可引用 Metaobject，支持自引用、互相引用和多个来源共享目标。存储允许有环图；读取沿有限选择树展开，不默认递归展开整个连通图，见 §6。mixed_reference 的字段选择必须提供按目标 definition 分支的 on_type，不能假设不同类型有同名同类型字段。

### 2.4 类型能力与定义变更

每个类型明确声明：list_allowed、validation_keys、editor、liquid_value、filter_operators、sortable、translatable、market_localizable、reference_kind、supported。定义只能在这些能力范围内配置；不支持的选项返回字段级错误。

- key、namespace、owner scope、type 标识及字段基础类型/基数创建后不可直接改；显示名称、描述、排序可以改。
- 新增可选字段不重写所有 JSON；缺失 key 即未设置。
- 收紧约束、增加必填、减少引用目标集合，要先验证存量；有不符合条目则拒绝激活新定义，返回可分页的受影响条目。大数据量使用商家端分批验证，期间定义显示 validating；仅验证通过的 revision 可激活。
- 删除字段必须先清除其值、索引、引用、译文与绑定影响；不做“删除定义但继续把未知 JSON 字段输出”的静默残留。
- 定义被字段引用目标使用或仍有条目时禁止删除。字段与对象定义版本参与保存及查询计划校验。
- `id` 唯一约束由专用可重建唯一值索引强制执行，不能先 SELECT 再无锁写入。索引未就绪时拒绝写入该类型。

## 3. 权威文档与部分更新

Metaobject 的 `values_json` 直接存在 entry 行，按字段 key 组织。原生资源的 metafields 存在 `merqa_metafield_documents`，每个 owner 一行，按 namespace/key 两层组织：

```json
{
  "custom": {
    "formula": {"kind":"metaobject","id":"100"},
    "weight_note": {"value":"2.5","unit":"kilograms"}
  }
}
```

配方 entry 100 的 values_json：

```json
{
  "name": "舒缓配方",
  "ingredients": [
    {"kind":"metaobject","id":"201"},
    {"kind":"metaobject","id":"202"}
  ]
}
```

成分 201/202 的 supplier 字段都引用 entry 301。供应商名称/地址只存 entry 301；引用 JSON 不嵌入目标正文。不建逐字段的 `merqa_field_values` 权威表。

PATCH 使用显式操作列表：`set` 带 namespace/key/value，`unset` 仅带 namespace/key。Metaobject 内部 namespace 固定为空。省略字段保留，unset 移除 key；空字符串、false、0、[]、json 类型的 null 都是可验证的实际值。拒绝未知字段、重复操作、保留字段及类型不匹配。

每个 PATCH 带 expected_revision 与读取时的 definition revisions；服务端锁文档、检查版本、合并指定字段、校验合并后完整文档，再一次写回 JSON。不能直接保存客户端过时的整份 JSON 覆盖其他字段。冲突返回 409，不自动用最后写入覆盖。

原生 owner 尚无文档时 revision 为 0；首次写入在唯一 owner 键保护下创建。清空后保留空文档与递增 revision，避免“删除再创建”导致旧版本重新有效。Metaobject 草稿允许缺必填，但已填写的值必须合法；启用时校验全部必填，active 条目的保存不能制造不合法状态。active 保存即时生效，不隐含独立的线上/草稿双版本。

## 4. 访问控制、删除与使用位置

- Admin：会话 membership → 当前店铺 → admin 签名 Bridge → 连接用户 WP 能力。无客户端指定 store；所有 DB 查询显式带已验证 store_id。
- 公开：按 owner 可见性、定义 storefront_access、字段 public、目标可见性逐跳检查。仅从请求选择的公开字段提取后续引用；整份 values_json 永远不能直接穿透给公开调用者。
- customer/order 字段不出现在公开 schema、查询候选、计数、错误路径或对象图中；公开对象引用它们也不提升权限。唯一例外是上表所述：开启 `public` 的 customer 字段只对本人、在账户中心可见。媒体引用遵循媒体公开策略。
- 单条不存在/不可见统一 404；图内单值不可见为 null，列表过滤不可见目标并保留其余相对顺序；公开计数按过滤后数据计算。后台诊断可区分 missing/private/draft，不能把该细节泄露给匿名请求。
- 默认阻止删除被其他存活对象引用的 entry。要删除须显式解除引用或在单一事务内提交解除引用与删除；自引用不阻止删除自身。只读使用位置查询不等于删除锁，删除事务必须重新检查引用边。
- 主题直接引用、动态绑定的定义依赖由平台扫描主题文档补充；Bridge 统计只覆盖商家数据，响应分别标记覆盖范围。删除前平台给出主题使用位置；并发删除产生的残留主题引用必须稳定解析为空并提示配置诊断，不声称跨平台/商家 DB 的分布式原子性。
- 商家在原生 WP/Woo 删除资源时，Bridge hooks 清理该 owner 文档/索引，并标记入站引用失效；外部直接 SQL 绕过 hooks 由定期检查/重建修复。读取始终复核目标存在性，不能依赖索引保证存在，也不能级联删除引用它的 Metaobject。
- 软删除保留 tombstone、原 ID 和版本直到保留期结束；不复用 ID。所有删除触发公开缓存硬失效。

## 5. 搜索、筛选与分页

### 5.1 明确区分三种能力

1. 后台条目检索：指定 definition，按 display_name/handle 搜索，按状态过滤，按 ID、更新时间、显示名称排序。
2. 字段过滤：只有显式启用 filterable、且索引 ready 的字段可用于过滤。类型决定可用操作，不提供任意 JSONPath 或 SQL。
3. 店面公开查询：自有同域 API，仅能查询公开类型/字段；不继承 Admin 的权限和全部查询能力。不自动把所有 Metaobject 加进全站商品搜索。

Shopify 的 Admin 支持 display_name/handle 及已启用过滤的字段查询，不能据此推断其 Storefront 同样开放任意字段搜索。Project W 的公开查询是本节自行定义的受限能力。

### 5.2 查询形状与语义

```json
{
  "definition_id": "20",
  "filters": {
    "all": [
      {"field":"supplier","operator":"contains_ref","value":{"kind":"metaobject","id":"301"}}
    ]
  },
  "sort": {"key":"display_name","direction":"asc"},
  "first": 24,
  "select": {"fields":["name"]}
}
```

- 定义固定一次查询的字段 scope；商品查询使用 `namespace.key`，Metaobject 查询使用 key。不同定义的字段不能混作同一列。
- 引用过滤、exists、排序、计数均针对当前调用者可见的有效投影。公开来源指向 private/draft 目标时，该引用在查询中视为不可见；不能通过过滤一个已知私有 ID 推断引用关系。混合引用每个分支均检查权限。
- 单值文本/id/color/language：eq/in；单值数值、日期、日期时间：eq/in/gt/gte/lt/lte；布尔：eq；引用：单值 eq_ref、列表 contains_ref/contains_any_ref/contains_all_ref。
- 标量列表支持 contains_any/contains_all；数值/日期列表的范围必须同一列表元素同时满足全部上下界，不能将不同元素分别匹配成一次命中。空条件数组拒绝；存在性统一 exists，不将未设置等同空串/0/false。
- money/rating/测量值范围使用类型化标量索引；币种/单位规则见 §2。rich_text/json 不支持结构路径筛选或排序；富文本允许提取纯文本参与明确开启的关键词检索。
- 过滤树最多 4 层、20 叶节点，all/any 明确 AND/OR；不接收原始 Shopify 搜索语法。按 owner 去重后分页；多值字段索引不得造成重复对象或错误 total。
- 首版默认名称/handle 前缀匹配，使用归一化派生列与 B-tree，不能宣称支持任意子串或中文分词全文搜索。原始显示值不改写；归一化规则为 Unicode NFC + case-fold，按前缀查找。排序采用同一归一化值和 ID 作 tie-breaker。
- 可选正文关键词搜索需要单独的搜索能力与语言策略验收；不能用 `LIKE '%...%'` 扫描所有 JSON 来冒充可扩展搜索。未启用时返回 unsupported，而非偷偷忽略 q。
- 普通字段过滤默认不跟随引用。`配方 → 成分 → 供应商所在国家` 这种跨跳条件只允许后台登记的查询声明，最多 2 跳，每跳字段须可过滤且可见；编译为边索引 + 目标索引上的 EXISTS/半连接，过滤完成后再分页，禁止先取一页再过滤。无法在预算内执行则明确拒绝；任意深度 join 不在目标内。
- 列表默认不返回完整正文/全部 values_json；客户端显式 select 要展示的字段，详情才按权限返回全部可管理字段。
- 游标包含排序值、ID、过滤摘要、定义/索引版本及上下文摘要，由服务端签名。修改查询或版本不匹配返回 cursor_invalid，重新从首页查询。并发内容变更不承诺跨请求数据库快照；同次响应的 nodes/count 必须一致。
- first 默认 24、最大 50；精确 total 为显式 include_total，超过查询预算返回错误，不返回估计数冒充精确值。公开查询不允许枚举私有定义。

### 5.3 按需索引

内容始终是对象 JSON。字段索引仅覆盖显式开启的 filterable/sortable/unique 字段；引用边仅覆盖真实引用。打开索引能力先进入 building，按 owner 分批构建；构建期间相关查询返回 503 index_not_ready，不返回半份结果。重建期间继续读完整旧 generation 或拒绝查询，绝不混读新旧 generation。

普通保存同一事务写 JSON、派生名称、受影响字段索引和引用边。索引行数约为“开启索引的字段值/列表元素数”，引用边数约为“实际引用次数”；不能承诺使用 JSON 后所有辅助表也只有每对象一行。不为每个商家字段动态 ALTER TABLE 加生成列。

## 6. 查询计划、嵌套引用与渲染

### 6.1 三类数据根

- 静态根：主题保存稳定 `{kind,id}`，可以选择单个/多个条目。
- 上下文根：当前 product/collection/page/article/metaobject 的字段路径，例如 `product.metafields.custom.formula → ingredients → supplier → name`。
- 查询根：主题保存经过校验的类型查询声明，有固定字段选择、排序、最大条目数及允许的参数；运行时参数只能来自列明的路径/查询白名单，重新按 schema 校验。

绑定是结构化 AST，明确 root、namespace/key、引用层、列表遍历及 on_type 分支。编辑器只展示目标控件兼容的字段；列表必须绑定列表区块/循环，不能隐式拼接成字符串。解除绑定恢复静态输入。定义失效显示配置问题。

### 6.2 一次 page-data 执行

1. Go 根据模板及候选内容模板，收集资源引用、绑定 AST、查询声明和字段选择，合并重复依赖；404 模板也计入同一个预算。
2. 将有限计划放入一次签名 Bridge page-data 请求；市场/语言/预览授权属于服务端可信上下文。
3. Bridge 校验权限与预算，解析路由和实际内容模板，在同一 PHP 请求内先查询根对象，再按选择树逐层批量查 IDs。按层、目标资源类型分组；每个资源类型使用批量适配，不逐对象发 HTTP 或查 SQL。
4. 每个节点只输出选择且可见的字段。适用翻译/市场覆盖后再提取引用和判断目标；同层合并同一目标的字段需求。
5. 响应以 roots、nodes（按 kind/id 键控）和带游标的引用 connections 表达图；不把共享目标反复嵌成大树。包含全部已读取/尝试读取资源与定义依赖、查询列表依赖和 cache policy。
6. Go 将图投影为 Liquid drops；渲染、section 预览和保存校验使用同样的类型/预算。引擎不发网络请求。

“一次请求”是一次 Go → Bridge 页面数据 HTTP 请求，不是整个页面只能执行一条 SQL。市场元信息的既有缓存获取独立于这条内容读取链路。

### 6.3 环、共享节点与分页

存储支持 A→B→A；执行状态以 `(资源身份, 选择树位置, 上下文)` 判重，不能仅用 ID visited 导致第二条路径需要的字段丢失。节点缓存合并选择，但不把其他分支未获授权的字段混入返回。有限路径走完就停止，不隐式跟随剩余引用。超预算整体返回 query_budget_exceeded，不能伪装成目标不存在。

每个列表选择必须有 first（默认 24、最大 50）；返回 has_next_page/end_cursor。列表原始 JSON 可包含更多引用，但渲染只展开所选窗口；游标绑定来源文档 revision、字段、权限与语言/市场上下文。下一页按可见目标计数，扫描隐藏目标也计预算。没有显式分页时不静默丢弃列表尾部，编辑器须显示分页配置/限制。

### 6.4 Liquid 外形与动态读取边界

```liquid
{% assign formula = product.metafields.custom.formula.value %}
{% if formula %}
  <h2>{{ formula.name.value | escape }}</h2>
  {% for ingredient in formula.ingredients.value %}
    {{ ingredient.name.value | escape }}
    {{ ingredient.supplier.value.name.value | escape }}
  {% endfor %}
{% endif %}
```

上述模板必须有相应数据声明；例子中的列表为声明选取的窗口。Metafield drop 提供 type/list?/value；Metaobject drop 使用字段 key 访问，系统属性集中在 system（id/type/handle/url），避免与商家字段冲突。富文本仅通过受控 metafield_tag 输出安全 HTML；普通文本默认按输出上下文转义。json filter 只序列化当前公开投影，不遍历内部引用图，不泄露私有字段或预览凭据。

静态 `metaobjects.type.handle` 可以编译成 handle lookup；任意运行时拼接 handle/字段名的全局读取必须在数据声明中预先限定候选与选择，否则保存校验拒绝。不能把全店内容装入内存，也不能在 Liquid getter 中补发 HTTP。需要运行时搜索的组件调用同域公开查询 API，按新请求预算返回数据。完整 Shopify 动态 Liquid/GraphQL 兼容不在承诺范围内。

## 7. 翻译、市场、网页与缓存

### 7.1 内容覆盖

定义可开启翻译；可翻译类型为文本、富文本、link/url、json 及 file_reference（支持按语言替换图片），其允许的列表形式同样按整个字段值覆盖。其他引用不因翻译创建目标副本，沿引用读取目标自身译文。JSON 翻译需编辑完整合法 JSON，不自动提取任意内部键。

按 `(owner_type,owner_id,locale)` 保存一份稀疏译文 JSON，按字段记录 source_digest；不逐字段拆权威译文行。清除覆盖恢复原文，空值不等于缺译文。原文变化标记过期，保留译文并在后台提示，公开仍使用合法的已有译文。译文同样通过类型/引用权限校验。

市场覆盖与语言译文分开，按 `(owner_type,owner_id,market_id)` 保存稀疏字段 JSON。只允许明确开启 market_localizable 的 money 和公开内容引用字段；不自动改变 Woo 商品价。覆盖顺序为基础值 → 市场覆盖 → 语言覆盖；同字段若同时允许两者，译文摘要基于有效市场原文，并以 market_id+locale 定位。目标文件/对象替换涉及的引用边、索引和缓存依赖都带 context scope。没有覆盖按上述链路回退，不静默跨币种解释 money。

### 7.2 独立网页

定义可开启 online_store，entry 保存 template_suffix、SEO 覆盖与 handle。路径保留 `/pages/<type>/<handle>`，应用现有市场前缀；启用时检查与已有页面/系统路径冲突。Bridge 解析路径和返回实际模板身份，Go 提前收集该类型候选模板的数据声明。缺模板是配置错误，不回退 WP 前台。

只有 active 且公开的网页进入 sitemap、canonical、hreflang；未启用网页能力的条目仍可被区块引用，system.url 为空。handle 变更保留商家端重定向记录，禁止复用仍受重定向保护的旧路径；下架返回 404 并失效旧页面及 sitemap。SEO/路径译文按 entry 的上下文文档保存，路由别名建立唯一索引，不从整个译文 JSON 扫描查找。

### 7.3 缓存与预览

当前 Edge/Changes 完整链路未实现。首个交付对可能读取 Custom Data 的页面与查询跳过进程页数据缓存，输出 no-store；依据请求依赖计划判定，不能因为当前引用为空或全部 draft 就允许缓存。替换部署清理旧字段页面缓存。

启用缓存前必须实现商家端资源变更记录、通知与平台拉取兜底。依赖覆盖 store、definition、entry/native owner、引用目标、语言/市场及查询类型列表；新增条目也要使列表失效。修改普通内容可刷新，取消公开/下架/删除必须同时硬失效进程数据和 Edge HTML，禁止 stale-while-revalidate 继续服务已撤下内容。未确认权限撤回能生效前保留 no-store，不把目标架构当现有保证。

草稿预览使用绑定 store/theme/有效期/允许资源范围的短期授权，平台验证后通过专用签名预览 scope 传给 Bridge；普通 storefront 密钥不能因请求体 include_drafts=true 提权。预览全部 no-store/noindex，与公开缓存和去重键隔离；预览链接不携带后台密钥。

## 8. 初始预算与错误

以下为 Project W 初始工程限制，不是 Shopify 限额；经共享主机压测后只能显式修订，不能悄悄截断。

| 项 | 初始上限 |
|---|---:|
| 一个定义的字段 | 100 |
| 单个列表保存元素 | 100 |
| 一个 entry/原生 owner JSON 文档 | 256 KiB |
| 一次字段 PATCH | 100 个操作、256 KiB |
| 每个列表查询页 | 50 |
| 单次计划引用跳数 | 5 |
| 单次计划唯一资源节点/选择字段 | 500 / 2000 |
| 单次计划查询根 | 8 |
| 单次计划响应正文 | 2 MiB |
| Bridge 内容计划执行时间 | 2 秒；还须受整体 HTTP deadline 限制 |

典型错误：400 invalid_query；401/403 身份或权限失败；404 not_found；409 edit_conflict/schema_changed/reference_in_use/cursor_invalid；422 invalid_field/unsupported_type/unsupported_operation/query_budget_exceeded；503 index_not_ready；504 source_timeout。上游不可用不返回空集合假装成功。公开错误不包含不可见对象标识或正文。

## 9. API 族与契约落地

以下是整体资源路径；Bridge v1 已实现的路径详见 切片契约（`custom-data-bridge.md`，已退役，见 `archive/woo-saas-v2` 分支），Admin 管理与店面有限投影见各切片契约；下表的通用公开查询端点仍待实现。所有列表采用 response-format 的 nodes/page_info，具体 DTO 先落手写 Bridge/Storefront OpenAPI；本表不能替代可生成类型的 schema。

| 层 | 路径/操作 | 语义 |
|---|---|---|
| Admin | GET `/api/v1/custom-data/types` | 版本化能力目录、单位/控件/操作符与 supported 状态 |
| Admin | `/api/v1/metaobject-definitions[/{id}]` | 定义 CRUD、revision、字段定义与引用目标集合 |
| Admin | `/api/v1/metafield-definitions[/{id}]` | 原生 owner 的字段定义 CRUD |
| Admin | `/api/v1/metaobjects[/{id}]`、POST `/api/v1/metaobjects/query` | 条目 CRUD、选择字段、受限结构化查询 |
| Admin | GET/PATCH `/api/v1/metafields/{owner_type}/{owner_id}` | 原生 owner 聚合文档及显式字段操作 |
| Admin | GET `/api/v1/metaobjects/{id}/references` | 商家引用分页 + 平台主题影响及覆盖范围 |
| Bridge | `/admin/custom-data/*` | admin 签名、WP 权限、最终校验和商家数据库事务 |
| Bridge | `/storefront/page-data` 扩展 data_plan | 有限批量计划，保持一次页面数据 HTTP 请求 |
| Storefront | POST `/api/storefront/v1/metaobjects/query` | 公开受限查询；host 确定 store，只读但有预算/限流 |
| Storefront | GET `/api/storefront/v1/metaobjects/{type}/{handle}` | 公开条目，选择投影仍受定义权限 |

创建带 idempotency_key；同店/操作/键必须绑定请求摘要，相同键不同内容 409。未知写入结果重试原键，不能重新生成键创建副本。更新/删除携带 expected_revision；entry 更新还检查定义 revision；原生文档更新携带涉及的字段定义 revisions。API 审计仅记录资源 ID、字段名、结果、版本和请求 ID，不复制 values_json、搜索词或译文正文。

Bridge 状态接口须声明 custom_data_contract_version，主题数据声明也记录所需版本；API/Storefront 在接入与主题发布时核对。版本不满足明确返回 capability_unavailable，不能把旧 Bridge 的 404 当成“没有字段”，也不回退旧字段接口。替换发布同步更新 Bridge、Go、Admin、starter/seed 与手写契约；本地数据重建在显式隔离环境执行，不在文档变更时操作数据库。

## 10. 实施与验收

1. 定稿本契约与数据库规格；更新 Bridge/Storefront OpenAPI、Admin Huma DTO、类型 fixtures。不存在的类型适配不得显示为可用。
2. 商家端表、类型校验、聚合 JSON 条件写入、引用边/按需索引、幂等及权限；先失败的真实 WP/Woo 集成测试，再实现。
3. Admin 定义/条目/原生 metafield 表单，复用 loom、IndexTable、Files；上线基础类型及引用时，必须同时验收单值/列表/mixed/多层，不把嵌套推迟成事后补丁。
4. 数据计划、批量图读取、Liquid drops、动态绑定和 starter 示例；以商品→配方→成分→供应商验证共享、环、权限、分页及一次回源。
5. 翻译/市场覆盖、独立网页和相应索引；在依赖传播/权限撤回通过后再开启缓存。各阶段完成状态单独记录，不能把文档方案算功能完成。

必要用例：所有类型合法/非法/边界值；false/0/[]/null 与 unset；整数/小数精度；单位与日期；未知字段/错误目标定义；跨店/私有对象泄露；draft→active；共享引用与有环有限读取；同节点不同投影合并；mixed 分支；分页前过滤与去重；索引重建；并发 JSON PATCH/空文档 ABA/定义变更；幂等；删除和原生外部删除；翻译更换目标；缓存撤回；HTML 注入；公开 json filter；SQL 查询数按批次增长而非节点数。

容量验收至少覆盖 10 万 entry × 20 个标量字段，以及少量/全部开启索引、长列表、共享节点和深度 5 的场景。记录主表/索引/引用实际行数及字节数、p50/p95、SQL 数、PHP 峰值内存和写放大；不能仅凭 JSON 行数少就宣称性能达标。首个商家主机性能 Gate 未通过不得开放大目录承诺。完成实现运行 `pnpm verify` 并另跑 PHP/真实 Woo 测试；verify 当前不替代后者。

## 11. 参考与差异

2026-10-19 核对：Shopify 的字段类型由 Metafield 与 Metaobject 共用，支持 Metaobject 单引用、列表及混合定义引用。Project W 采用自有 JSON 编码、精度与执行预算，不承诺原样兼容外部 API、所有类型的领域适配或任意动态 Liquid。[类型表](https://shopify.dev/docs/apps/build/metafields/list-of-data-types)、[建模说明](https://shopify.dev/docs/apps/build/metaobjects/data-modeling-with-metafields-and-metaobjects)。

Shopify Admin 可按名称/handle 及已启用过滤的字段查询；Storefront metaobjects 列表接口没有同样的 query 参数。这说明后台检索、公开查询和全站搜索必须分开设计，不能推断 Shopify 的底层数据库实现。[Admin 查询](https://shopify.dev/docs/api/admin-graphql/2026-04/queries/metaobjects)、[Storefront 查询](https://shopify.dev/docs/api/storefront/latest/queries/metaobjects)、[后台条目搜索](https://help.shopify.com/en/manual/custom-data/metaobjects/creating-entries)。
