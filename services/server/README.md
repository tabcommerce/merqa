# services/server

`merqa-server` 是合流后的单店运行时：一个进程组装 API、Storefront、Jobs，并自启动支付子进程（独立数据库角色）。入口 `cmd/merqa-server`，组装在 `internal/bootstrap`。

```bash
merqa-server serve --role all|web|worker   # 默认 all；也可用 MERQA_ROLE
merqa-server healthcheck [--ready|--smoke] # 镜像的存活检查；--ready 要求 /readyz 200（Compose 用它）；--smoke 另查店面隔离
merqa-server migrate up                    # 内置迁移器
merqa-server store keys  # 输出新店的随机密钥，只运行一次，私密保存
merqa-server store init --id <uuid> [--name <店名>]
merqa-server store init --sample  # 新店初始化时导入一次内置样例；空店只安装主题用 --base
merqa-server store init [--name … --country …] [--owner-email <邮箱>] [--host-sso-public-key <base64 公钥>]  # 幂等设置；后两项只由 Merqa Host 使用
merqa-server store rekey --new-id <uuid>
merqa-server store export --out <archive.zip>
merqa-server store restore --in <archive.zip>
```

迁移后用能写身份表的 `POSTGRES_DSN` 运行 `store init`。启动时可用 `MERQA_STORE_ID` 校验数据库身份。运行与维护命令的退出码如下。

| 退出码 | 含义 |
|---|---|
| 0 | 命令成功或正常停服 |
| 1 | 一般运行或配置错误 |
| 2 | 身份或维护命令参数无效 |
| 3 | 店铺身份缺失或不匹配 |
| 4 | 恢复目标非空 |
| 5 | 迁移包损坏。成员被拒时错误指出成员、成员内行号与未通过的规则（如 `invalid exit bundle: member translations.zip (fields.ndjson) line 3: …`），不输出该行内容；导出阶段用同一套规则检查，源库含恢复会拒绝的值时导出即失败并给出该行的键 |
| 6 | 运行中的实例丢失租约。错误日志 `runtime lease lost, exiting` 的 `slot` 和 `epoch` 标识旧实例丢失的租约 |

Compose 对数据库与引擎均使用 `unless-stopped`。启动时遇到其他实例的有效租约会记录 `waiting for runtime lease`、slot 与 epoch，并按剩余 TTL 自动重试。待命时所有路由均返回 503；`MERQA_LEASE_DIR`（镜像内为 `/var/lib/merqa/run`）设置后，持有者在该目录对自己的见证文件持有 `flock`，并让支付子进程继承它；被杀进程无法释放租约时，同一内核上的后继进程拿到这把锁即证明旧实例的全部进程已退出，记录 `runtime lease holder exited, taking over` 并立即接管，不等 TTL（见 `packages/go/platform/fence/witness.go`）。重启主机、热恢复或换机器时无从证明，仍按 TTL 等待。镜像存活探针识别待命响应，严格的 smoke 检查则要求服务就绪。

拆分 web/worker 且 worker 的 `POSTGRES_DSN` 仅有 Jobs 权限时，给 worker 设置同一店铺库的 `WOO_IMPORT_POSTGRES_DSN`（API 数据库角色）。Woo 页任务提交或退出后即释放这条连接。默认组合实例复用 API 连接池。

停服后运行 `store rekey`。它在一个 PostgreSQL 事务内重算原生来源、更新身份、撤销旧支付绑定和外部凭据，并停用 Webhook。已有投递历史保留。保留停服状态和原有存储配置，使用未占用的新身份前缀。命令先将已配置桶内的旧身份对象复制并逐个核验大小和 SHA-256，本地原生媒体在同一文件系统内建立硬链接并核对 inode。数据库切换提交后才清理旧前缀。失败时用相同参数与存储配置续跑；未配置存储时只更新数据库。成功后将已配置的 `MERQA_STORE_ID` 改为新值再启动。

配置沿用各服务自己的环境变量（`services/api`、`services/storefront`、`services/jobs` 的 `.env.example`），从当前目录的 `.env` 读取。监听地址是 `LISTEN_ADDR`（默认 `PORT` 或 `:8080`）。`/healthz`、`/readyz` 不看 Host。

镜像一次构建并发布同目录的 `merqa-server` 和内部命令 `merqa-render`。自托管和 Merqa Host 使用同一镜像，升级时整体替换。Web 启动建池时检查协议并记录构建标识，渲染器缺失或协议不匹配时重新部署完整镜像。支付仍由主程序自启动。

源码开发用 `pnpm dev`。启动脚本取用锁定的后台产物，渲染池从锁定归档加载当前平台的渲染器。开发时可用 `ADMIN_DIST_DIR` 与 `MERQA_RENDER_BIN` 指向本地构建。用 `MERQA_ARTIFACTS_DIR` 指定归档目录可离线启动。

主题渲染池由 API 与 Storefront 共用。生产容器以普通用户和默认容器安全配置运行即可；引擎按 CPU 配额和可用内存设置渲染容量，见[渲染部署说明](../../docs/ops/theme-development.md)。

## 域名：店面与后台分源

主题 JS 在店面源上执行，所以后台不与店面同源（架构 §1.4，契约 [admin-host.md](../../packages/contracts/admin-host.md)）。运行时按请求的 `Host` 分面，每个 Host 只到一个面，其余返回 421。

| 变量 | 含义 |
|---|---|
| `MERQA_STOREFRONT_HOSTS` | 店面主机名，逗号分隔；`*.<域>` 匹配一级子域。店面 SSR、`/api/storefront/*`、结账 |
| `MERQA_ADMIN_HOSTS` | 后台主机名，逗号分隔，只接受精确主机名。后台 SPA（根路径）与全部 `/api/*`（`/api/v1`、公共 API、Apps 端点） |
| `MERQA_UGC_HOST` | 可选的评价媒体专属主机名。留空时商品页和店面 API 显示评价正文与评分，隐藏附件。 |
| `MERQA_ADMIN_LISTEN_ADDR` | 可选。给后台单独的监听地址（单域后备，见下） |
| `ADMIN_DIST_DIR` | 后台归档中的 `dist` 目录，含 `index.html` |

主题预览主机 `<token>.<PREVIEW_DOMAIN>` 与 feeds 主机（`FEEDS_PUBLIC_ORIGIN`）沿用原有配置，自动归入公开面。主机名不带协议、端口或路径；`APP_ENV=development` 以外缺少任一列表即启动失败。

**标准自托管：**两个子域指向同一个实例。

```bash
MERQA_STOREFRONT_HOSTS=shop.example.com
MERQA_ADMIN_HOSTS=admin.example.com
ADMIN_ORIGIN=https://admin.example.com          # 预览只允许它嵌入；员工邮件里的链接
PREVIEW_DOMAIN=preview.example.com              # 预览主机 <token>.preview.example.com
```

自托管如需展示评价图片和视频，设置 `MERQA_UGC_HOST=ugc.example.com`，为该域名配置 HTTPS 并转发到同一主监听。使用与 API 上传及 Jobs 验证相同的私有评价桶，设置 `REVIEW_R2_ENDPOINT`、`REVIEW_R2_BUCKET`、`REVIEW_R2_ACCESS_KEY_ID` 和 `REVIEW_R2_SECRET_ACCESS_KEY`。媒体域必须独立于店面（含通配及预览）、后台和 feeds 域。

第一方 App 的 `MERQA_ADMIN_ORIGIN`、`MERQA_API_ORIGIN` 与 `CUSTOMER_CODE_API_ORIGIN` 都是后台源。反向代理（Nginx、Caddy、1Panel 的站点）必须原样转发 `Host`（Nginx：`proxy_set_header Host $host;`）；运行时不读 `X-Forwarded-Host`。

**单域后备：**只有一个主机名时，让后台走独立端口，或在反向代理上给它一个独立的站点 / Host。

```bash
MERQA_STOREFRONT_HOSTS=example.com
MERQA_ADMIN_HOSTS=example.com
MERQA_ADMIN_LISTEN_ADDR=:8443                   # 主监听只服务店面，这个监听只服务后台
ADMIN_ORIGIN=https://example.com:8443
```

浏览器按主机名而不是端口隔离 cookie：这种部署里店面仍会收到后台 cookie（运行时在进入店面前剥掉），店面脚本也能为同一主机名写 cookie。保护靠的是服务端只认后台本源请求上的会话、拒绝跨源写入并且不开放 CORS。能分子域时用子域。

**官方托管：**每家店一个后台域 `<slug>.<后台专属域名>`，由控制面写入 `MERQA_ADMIN_HOSTS`。启用评价附件时为每家店分配独立的 HTTPS 媒体域，写入 `MERQA_UGC_HOST` 并按上述方式路由到该店实例，提供该店私有评价桶凭据。

## 本地开发

`APP_ENV=development` 的默认值：店面 `localhost`、`127.0.0.1`、`<店铺>.localhost`，后台 `admin.localhost`（浏览器把 `*.localhost` 解析到回环）。

```bash
pnpm dev:server                                  # 读 services/server/.env
# 店面  http://<店铺>.localhost:8080
# 后台  http://admin.localhost:8080
```

对应的源配置：`ADMIN_ORIGIN=http://admin.localhost:8080`、`STOREFRONT_ORIGIN=http://{handle}.localhost:8080`、`PREVIEW_ORIGIN=http://{token}.preview.localhost:8080`、`PREVIEW_DOMAIN=preview.localhost`。E2E 与烟测把后台源和店面源分开传入：`scripts/test/admin-browser-e2e.mjs --base-url http://admin.localhost:8080`、`scripts/test/admin-v2-smoke.mjs http://admin.localhost:8080 <store id>`。

`scripts/dev/env.sh up` 在后台启动同样的单店服务，`status` 查看进程，`down` 停止它。

Woo v3 连接器使用 `ADMIN_ORIGIN=https://<后台 authority>`。在承载后台的监听器上配对设置 `MERQA_ADMIN_TLS_CERT_FILE` 和 `MERQA_ADMIN_TLS_KEY_FILE`。使用后备端口时证书仅用于后台监听器。上游代理应通过 TLS 连接该监听器、保留原 Host 并在访问日志中屏蔽查询凭据。

## Merqa Host 一键进入后台

`store init --host-sso-public-key` 把控制面的 Ed25519 公钥存进店铺库，`--owner-email` 创建无密码的商家账户；之后后台主机应答 `POST /auth/host`（契约见 `packages/contracts/host-sso.md`）。库里没有公钥或实例没有 `ADMIN_ORIGIN` 时该路由返回 404，自托管默认如此。公钥只由本命令（数据库属主连接）写入，服务进程的数据库角色只读。

主题预览遵循 [admin-host.md](../../packages/contracts/admin-host.md)。自托管默认 `PREVIEW_ORIGIN=https://shop.example:9443` 与 `MERQA_PREVIEW_LISTEN_ADDR=:9443`，或单独配置精确子域。仅通配模式同时设置 `PREVIEW_DOMAIN` 和带 `{token}` 的模板。
