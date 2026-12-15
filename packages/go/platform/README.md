# packages/go/platform

可复用的技术能力（不含业务规则）。一个 Go module，按能力分包：

| 包 | 职责 |
|---|---|
| `config` | `.env` 加载（真实环境变量优先）、环境变量读取 |
| `observability` | 进程级 `slog` JSON logger |
| `http` | REST 响应外形 `{data}` / `{error}`、Huma 错误外形、请求日志中间件、Huma 请求的客户端限流键（`ClientKey`） |
| `appclient` | **已决定删除（随 App 平台，待实施）。**独立部署的 App 与平台的往来：一次 HTTP 交换（区分“未发出”与“已发出无回应”、读 `Retry-After`）、令牌续期结果分类（`Renewal`：续上、结束、暂停、未消耗、未知）、429 的有界重试、默认回环监听与等在途请求结束的优雅关停；只用标准库 |
| `clientip` | 受信反代后的客户端地址与限流键（`TRUSTED_PROXIES` 默认回环，`CLIENT_IP_HEADER` 默认 `X-Forwarded-For`，从右向左跳过受信跳，IPv6 按 /64）；只用标准库，独立部署的 App 也可引用 |
| `db` | PostgreSQL 连接池 |
| `sealedbox` | NaCl 匿名封存：写方只需读方公钥，密钥只能由持有私钥的服务打开（架构 §3） |
| `renderworker` | 单店共用渲染子进程池，按 CPU 与内存容量排队；Linux 进程资源上限、受限环境、墙钟与输入输出预算，同一快照可复用空闲子进程 |
| `fsync` | 把写入的文件或目录刷到稳定存储；测试二进制里跳过（临时目录不需要落盘，macOS 的 `F_FULLFSYNC` 每个文件要几毫秒） |
| `assetstore` | 主题 asset 按 sha256 存放；目前只有本地目录实现（ponytail：R2） |
| `publichttp` | 调用不可信公网源站的 HTTPS 客户端：拨号时校验并固定解析出的地址、不走环境代理、不跟随跳转；商家站点客户端带连接池与按主机舱壁（`PerHost`，超出立即返回 `ErrHostBusy`）；`PinnedTransport` 按固定 IP 访问原地接入的源站并保留原 Host/SNI 与证书校验，这类请求经舱壁的 `RoundTripVia` 同样计数。迁入源页请求由只读迁入模块构造 |
| `riverqueue` | River 驱动与迁移入口，API 与 Jobs 共用 |
| `eventbus` | 在现有 pgx 连接池上接 Watermill SQL：平台事件日志、消费组与清理 |
| `pgroles` | 迁移器在每次迁移后按 `db/roles/*.sql` 重置各服务登录角色的权限（先收回再授权），并清理被中断的并发重建索引留下的无效索引 |
| `pgtest` | 数据库测试入口：只连本机 `projectw_test`，库不可达或结构落后时失败（`docs/ai/test-harness.md`） |
| `bytecache` | 按字节数限界的进程内 LRU |
| `csvdata` | 有界的 CSV 解析与防公式注入的单元格转义 |
| `totp` | RFC 6238 一次性口令（Ops 登录） |
| `email` | 发信提供商传输；不持有模板与队列 |
| `fxrates` | 读取公共每日汇率观测并做精确交叉换算；不给商品定价 |
| `cfbrowser` | Cloudflare Browser Rendering 的截图接口 |
| `noderelease` | 按摘要固定的二进制安装与可恢复的安装回执（区域节点） |
| `reviewtoken` | 有范围、会过期的购买凭证（加密、不透明：链接里看不出店铺、订单与 binding；同一凭证内容得到同一 token）；不存数据 |
| `appdata` | **已决定删除（随 App Data，待实施）。**App 数据集合声明的解析、规范化与兼容比较（`packages/contracts/app-data.md`），唯一实现 |
| `appevents` | App 与自建回调应用收到的事件的构造与签名。App 一侧随 App 平台删除；自建回调应用（自定义 Webhook）一侧保留 |
| `appsession` | **已决定删除（随 App 外壳，待实施）。**Admin 发给已安装 App 界面的会话令牌的签名与校验 |
| `appthemeext` | **已决定删除（随 Theme App Extensions，待实施）。**Theme App Extension 声明、路径与文件的定义与校验 |

规则：

- 只放两个以上服务确实在用的东西；只有一个服务用的留在该服务的 `internal/`。
- 不建 `utils`、`common` 这类杂物包，按能力命名。
- 业务规则不放这里；需要跨服务复用的业务规则放 `packages/go/domain/<name>`（出现第一个真实复用时再建）。
