# Commerce v2：平台 Custom Data

> **Status (2026-12-10): transitional.** Not yet rewritten for the standalone single-store baseline. It still describes what the Wave 1 code does. Wherever it treats WooCommerce, the Bridge, Edge, regions, editions or platform billing as an authority or a dependency, [README.md](README.md) "Standalone baseline" overrides it, and references to retired contracts resolve on the `archive/woo-saas-v2` branch. Rewrite wave: README "Contract status".

P5 使用 [Custom Data 的产品语义](custom-data.md)，不与 Bridge v1 双读或双写。平台创建的定义、字段和 Metaobject entry 属于店铺，而非某次 Woo 连接。PG 用 `(store_id,id)` 和同店外键关联；只有指向 Woo 资源的 owner 或引用才需要来源 UUID。

管理写原子创建定义及其字段快照，创建条目或按条目和定义的预期 revision 局部 set/unset。active 条目的必填字段不得缺失。同店、同操作、同键的请求摘要绑定写入结果；相同请求重放不重复计额。定义、字段、条目和命令回执都是第三层店铺数据，不随 Woo 换源或镜像回收删除。

店面按店铺、类型和 handle 读取。数据库角色只读公开投影，不能读取原始 `values_json`。公开文本投影只选 `public_read` 定义的 active 条目，按同店同定义的公开字段白名单取值；未知键、私有字段、错误类型和未解析引用不进入结果。收回公开权限后下一次读取即不可见。

迁移 266 支持同店平台 Metaobject 引用，不用 Woo 数字 ID 或当前连接推断目标。`metaobject_reference` / `mixed_reference` 保存有序目标，每个目标条目的定义必须在字段声明中。公开读取每一跳检查条目、字段和目标；隐藏目标不占公开位置。自引用及环可保存，但只能按有限路径读取。其他条目仍引用的目标不能删除。删除条目清除出边、索引和正文，保留身份、删除时间与最终 revision。

`id` 在同店同字段内按字节唯一。单行文本的精确匹配只对显式 `filterable` 的字段开放。新定义或新可选键可以声明索引；暂不开放原有字段改索引、公开筛选 HTTP API、预览和依赖原生资源或目录可见性的引用。管理模块的 keyset 位置不是浏览器游标。

入组选 `COMMERCE_V2_STORE_IDS`，以 Admin 的认证店铺或 Storefront 解析的 host 决定，不接受请求体选择来源。基础字段定义和条目沿用原 HTTP 路径、字符串 ID、全店 schema revision、编辑版本和响应信封。新增定义推进全店 schema revision；数据写不推进它。写入、额度、原响应回执同一事务，重放先于版本检查。未接入的选项和操作明确拒绝，不转发 Woo。公开查询只经公开投影，未接市场、翻译或预览权限；不返回未选择的字段。

入组店的公开查询允许一跳单值 `metaobject_reference` 或 `mixed_reference` 后选择公开单行文本；已公开的 `mixed_reference` 选择必须在下一步以 `on_type` 指定目标类型。目标不公开时不返回引用或目标身份。根列表、可选总数与图在同一读取快照内。含引用的游标也绑定公开目标投影，已绑定的公开投影改变后须从首页重查；不展开列表或更深的路径。

`customer` 先支持单行文本字段。Admin 以十进制字符串提交真实 WP 注册用户 ID，通过已验证连接的签名身份查询确认非员工客户；字段文档只在 PG 读写，并绑定该店铺和 Woo 来源。定义的 `public` 表示仅该客户本人可见，可用字段 revision 修改，同时推进 schema revision；它不授予任何匿名访问。`GET account/fields` 在 Woo 身份复核后再次检查当前连接和同店、同源、未过期的 PG 会话，只返回当前允许且有合法标量值的字段。响应为私有且不缓存；无字段返回空数组，身份或连接不可用时不回退 Woo 字段值。退出包保留字段可见性与版本；按客户 ID 擦除只删除绑定到该来源和客户的字段文档与相应写入回执中的数据，并返还配额。

入组店铺的 Admin customer metafield GET 和 PATCH 成功结果返回 `edit_token`，绑定当前店铺、Woo 来源、客户和文档身份（或尚无文档）。PATCH 必须原样提交读取结果的 `edit_token` 与版本；缺失或过时返回 409，不能把旧草稿应用到新来源的同号客户或重建文档。相同命令仍可在擦除前重放原响应；擦除后保留拒绝重放的命令标记，沿用原回执的到期与清理规则，不保留结果、文档身份或原请求摘要。退出包只包含快照时间尚未到期的标记，恢复也只还原该标记。新命令可用新读取的编辑状态写入。其他 owner 和未入组店铺沿用原接口。

店面无权访问预览或全店导出。离线成员保存字段的允许目标与索引声明、完整条目及墓碑；恢复由这些事实重建有序引用、精确匹配索引和活条目的配额。见[退出清单](merchant-admin.md)。
