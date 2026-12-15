# 用 Metaobject 配置可复用的商品内容

商品说明、尺码表不是独立内置模块。商家自行定义内容结构，并在主题模板选择展示位置；平台不创建固定的 `custom.materials`、`custom.care` 或 `custom.size_chart` 等字段。

## 不需要商品字段的做法

1. Settings → Custom data → Metaobject definitions：添加自定义类型，例如 `fit_notes`，包含名称字段和富文本字段（例如 `copy`）；允许 storefront access，公开需要展示的字段。
2. Content → Metaobjects：添加条目，在富文本中写说明、标题和尺码表，设为 Active。
3. 主题编辑器选择 Product 模板，在 Product information 添加 **Text** 区块。
4. 在 Text 设置点击 **Connect dynamic source**，Source 选择 **Metaobject**，依次选择定义、条目和富文本字段。
5. 保存未发布主题并预览。使用同一模板的商品共享这份内容；编辑条目后所有引用它的页面读取新内容，无需逐个编辑商品。

这是商家明确选择的模板配置，不写入 Starter 默认模板。如果不同商品要选择不同条目，由商家创建一个 Metaobject reference 商品字段，再在主题动态来源中选择 Current product → 该引用 → 内容字段；字段命名没有固定约定。当前公开商品路由尚未读取商品的 alternate template 分配，不能把不同商品模板作为已实现的配置路径。

主题保存的绑定示例（ID 使用店铺真实条目 ID）：

```json
{
  "type": "text",
  "settings": {
    "text": {
      "kind": "custom_data",
      "version": 1,
      "root": { "kind": "metaobject", "id": "20" },
      "path": [{ "key": "copy" }],
      "fallback": ""
    }
  }
}
```

## 边界

- Metaobject 存储内容；主题决定排版。现有 Text 区块直接展示富文本及表格，不自动生成 Tab 或折叠行。要做这些布局，应在商家主题中实现，不恢复固定商品功能。
- 只有公开、Active 的条目可见。草稿、已删除、私有字段或撤销公开权限不会显示保存时的备用文字。
- 动态来源使用现有有限投影和 `no-store`；不把商品或内容复制到平台数据库。
- Atelier 1.7.0 撤销 1.6.0 的固定商品详情默认配置。已安装主题是独立快照，本次没有修改已发布主题；1.6.0 的历史发布标识保持不变。

## 验证

自动证明：`packages/go/starter/metaobject_content_test.go`。默认模板无 Custom Data 依赖；使用任意名称的 Metaobject 富文本字段，可经静态条目或商品引用绑定到现有 Text；表格与转义安全，撤回条目后不泄漏内容/备用文字。

真实 Woo 和主题编辑器验证记录见 `docs/plan/2026-10-23-metaobject-content.md`。
