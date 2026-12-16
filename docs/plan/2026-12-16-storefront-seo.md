# Storefront SEO 修改计划与验收

基线为 Merqa `f8482fb` 和 [a7s-builder 19f627d](https://github.com/A7s-AI/a7s-builder/tree/19f627ddc92e16dcdae5931015ba14c972ee005d)。目标是让搜索引擎发现的 URL、顾客能打开的页面和页面声明的规范地址一致。范围包括原生 PostgreSQL storefront、共享页面模型和 Base 2.18.15。

## 横向评估与取舍

| 议题 | 本地渲染发现 | Fable 5.2 独立评审 | 最终决定 |
|---|---|---|---|
| 商品可见性 | 只有私有变体的商品进入 sitemap，详情返回 404 | 市场目录也会导致同类错误，分页后过滤会破坏计数 | P0，先按市场和已发布变体筛选，再计数和分页 |
| 语言互链 | 法语 maillot 错误回链到英文 maillot，实际地址为 tee | 先筛市场，文章需同时翻译父博客 | P0，从资源的原始路径解析目标语言，核对双向链接 |
| 分页 | 第 2 页的语言标签指向第 1 页 | 不同市场的页数可能不同 | 保留分页 canonical，第 2 页及以后省略 head 中的 hreflang |
| 元数据 | 英文 SEO 标题覆盖法文商品名，商品有图却缺分享图 | 主题可以复用 canonical，需核查 page_image | P1，平台提供本地化文本与绝对图片地址，Base 统一输出分享卡片 |
| 异常和预览 | 404 页面带自指 canonical | 保留真实 404 并标记 noindex | P1，404 取消 canonical，预览不发布规范链接、语言链接或分享媒体 |
| 结构化数据 | 现有商品节点可用 | 保留商品节点，补充站点和内容语义 | P2，使用真实店名、文章及面包屑生成 JSON-LD，保留单一 Product |

参考 a7s 的 [语言路径测试](https://github.com/A7s-AI/a7s-builder/blob/19f627ddc92e16dcdae5931015ba14c972ee005d/scripts/locale-paths.test.mjs)、[SSR 验收](https://github.com/A7s-AI/a7s-builder/blob/19f627ddc92e16dcdae5931015ba14c972ee005d/modules/marketing/tests/marketing/ssr-contracts.mjs)、[head 元数据](https://github.com/A7s-AI/a7s-builder/blob/19f627ddc92e16dcdae5931015ba14c972ee005d/template/src/seo.ts)及[官网结构化数据](https://github.com/A7s-AI/a7s-builder/blob/19f627ddc92e16dcdae5931015ba14c972ee005d/website/generate.mjs)。保留 Merqa 的多域名索引、每页 500 条、lastmod、robots 和已验证域名机制。

## 实施顺序和验收

1. 用 PostgreSQL 样例与 Base 实际渲染复现错误。覆盖英法商品、集合、普通页面、博客和文章，验证每个语言版本的 canonical、og:url、自引用和回链。文章的父博客和文章 slug 使用同一次查表。
2. 在现有市场快照里解析目录并集。商品由任一有效目录准入即可。无已发布变体、全部变体被排除、缺少有效价格的简单商品均不列入。已发布但暂未定价的可见变体保留。以父子目录组合对照定价模块，另用 1,002 件商品中的 501 件入选商品验证分片为 500 和 1。
3. 按目标语言选择 SEO 覆盖值，缺失时回退到展示标题和正文摘要。验证 Unicode、HTML 实体、脚本、空值、显式翻译和默认图。确保跟踪和排序参数不会进入规范地址。
4. 由 Base 的 head 片段输出分享数据、首页 WebSite 与 Organization、文章 BlogPosting。面包屑使用主题已有导航。解析 JSON-LD，检查脚本结束符、唯一 Product、市场价格和币种。
5. 通过实际 HTTP 路由读取商品 sitemap，逐项请求样例 URL，检查 200 和唯一自指 canonical。验证 404、受保护预览、主题清单和版本摘要。

## 发布与回退

- 运行 storefront、catalogstock、共享 storefront 和 starter 的 Go 测试，以及 Base 主题检查。SQL 调整仅涉及查询和生成代码，无数据库迁移。
- 服务端更新会改变共享绑定与爬虫文件。已安装的旧主题需要合入 Base 对应的布局和片段，保留商家自定义内容。此分支不会修改线上主题。
- 发布后按市场抽查 Search Console 的 sitemap 报告和抓取结果。回退时恢复上一个服务版本和原主题版本，按商店刷新页面与 sitemap 缓存。

## 另行评估

- 完全没有翻译的页面是否独立收录，需要结合市场货币、配送及商家策略决定。当前保留可访问市场的语言版本。
- 元对象的公开读取权限无法证明当前主题存在对应模板。保留可渲染元对象的语言链接，暂不批量列入 sitemap。
- ProductGroup、商家配送和退货政策需要完整、可验证的商品及政策数据。llms.txt 和新增缓存留待明确需求后评估。

## 本地验收记录

在独立 PostgreSQL 18 测试实例上执行以下命令。使用本机协议 5 的开发版渲染器（build `3553433b55c11a87c048a40a4f9dd63b5a2db466`），与发布包的二进制一致性未验证。

```sh
go test -p 5 ./services/storefront/... ./packages/go/domain/commerce/catalogstock ./packages/go/domain/storefront/... ./packages/go/starter -count=1
go test ./packages/go/starter -run '^TestSharingImageFallback$' -count=1
(cd packages/go/starter/theme && merqa theme check --path . --json)
```

42 个包含测试的包全部通过。分享图单测验证了页面图优先、店铺默认图和无图三种情况。主题检查通过，共 261 个文件。基线上的受保护预览测试假定集合封面已启用，现由测试模板显式开启，保留对封面与富文本图片的原始断言。未进行线上发布、浏览器视觉验收或 Search Console 检查。
