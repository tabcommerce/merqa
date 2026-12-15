# packages/web

跨应用前端包。只有一个应用使用的代码留在该应用里。

- `starter-styles`：Base 样式源。
- `customer-account`：顾客账户中心，产物提交到 `packages/go/domain/storefront/account/dist/`。界面部件来自 `storefront-ui`。
- `storefront-ui`：买家页面的小组件库，只含账户页用到的部件、样式和设计变量，不依赖本仓库以外的源码。
- `i18n`：Admin 的界面翻译（英文原文即键，按语言的扁平 JSON 目录，全局翻译器启动时设置一次）；术语表 `i18n/GLOSSARY.md`

`app_form` 是已删除的 App 平台留下的设置类型。旧主题里存着的 `{app, collection, id}` 引用原样保留，编辑器只说明它已不可用；新主题用 `form` 设置选择内置表单。
