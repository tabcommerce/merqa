# 外部应用：安装授权、令牌、应用数据与目录

[外部应用车道](../../docs/plan/2026-12-11-external-apps-lane-index.md)于 2026-12-12 开工。实施进度见各切片计划。

外部应用是跑在店外的服务。店主在本店后台同意后，应用拿到令牌，用它调用公共 API、接收事件、在店里保存少量属于自己的字段。引擎不执行应用的代码，不嵌入应用的页面，不为应用新增进程、连接池、定时器或任务注册项（保留期满的清除挂在已有的数据保留维护任务上，§7.3），也不判断应用是否付费。

本文只定引擎一侧。应用自己的服务、Merqa Host 控制面和应用目录的发布都在本仓库之外；控制面一侧的草案在附录 A。

## 1 模型与术语

| 名称 | 含义 |
|---|---|
| 应用 | 一个 HTTPS 服务。身份是它的 `client_id` |
| `client_id` | 应用说明文件的 HTTPS 地址。店铺凭它取说明文件，也凭它认应用。没有中央注册，没有逐店登记，没有 client secret |
| 说明文件 | 应用发布在 `client_id` 地址上的 JSON（§2） |
| 发行方 `iss` | 本店后台的源，例如 `https://admin.example.com`。每家店是自己的 OAuth 授权服务器 |
| 安装 | 店主的一次同意在店铺库里留下的记录：一行安装记录加一行应用类集成 |
| 应用令牌 | 访问令牌 `mq_at_…` 与刷新令牌 `mq_rt_…`（§5） |
| 目录 | Merqa 签名的一份静态清单（§10），只影响「已验证」标记与浏览页 |

**不变的规则。**

1. **店主是信任根。**每次安装、每次改变权限范围都由一位现任店主在本店后台同意。目录、说明文件和应用自己都不能替店主同意。
2. **安装跟店走。**安装的有效性不取决于安装人：店里还有店主，安装就有效。安装人只作审计记录。（店主自建的 `mq_api_` 钥匙仍跟创建它的店主走，[public-admin-api.md](public-admin-api.md) 不变。）
3. **一套准入。**应用令牌与店主钥匙走同一条公共 API 准入：同一份权限范围清单、同一套配额与并发上限、同一种请求回执与审计。没有只有官方应用才能拿到的权限。
4. **引擎不设门禁。**任何店都能安装任何应用。引擎里没有许可证、订阅或权益检查，也不向任何官方服务核对（基线规则 3、8）。
5. **只做服务器到服务器。**授权、令牌与公共 API 都不发 CORS 头、不接受 Cookie。浏览器里的应用前端拿不到也用不了令牌。
6. **不占空闲。**这里的每一步都由请求或已有的事件投递驱动。装着应用、没有请求也没有事件的店，数据库查询数与没装时相同。

**可达性。**应用的服务器必须能连到本店的后台 Host。后台公网可达的店完整可用。店在内网而应用在公网：不支持。店与应用都在内网：不支持（说明文件与 Webhook 都只走公网地址；自托管暂不提供放开私网的开关，决定 2026-12-11）。

## 2 应用说明文件

格式沿用 OAuth Client ID Metadata Document：应用把一份 JSON 放在 `client_id` 这个地址上。

### 2.1 `client_id` 的形状

- `https` 方案，默认端口，主机是小写的 DNS 名（不接受 IP 字面量）。
- 有非空路径（不能只是 `/`），没有查询串、片段、用户信息，没有 `.` 或 `..` 路径段。
- 整体不超过 2048 字节。比较时按字节精确比较，不做规范化。
- 仅当 `APP_ENV=development` 时另外接受回环地址上的 `http`，供本地开发与测试替身使用。

### 2.2 获取

店铺只在一位已登录店主打开同意页时取说明文件（§4.2），不在后台定期刷新。

- 走公网出站客户端（[application-events.md](application-events.md)「Network boundary」的同一个）：只连公网地址并固定解析结果，校验 TLS，不跟随重定向，不用代理。
- `GET`，`Accept: application/json`，不带 Cookie、`Authorization` 或任何店铺标识。
- 总时限 5 秒；只接受 `200` 且 `Content-Type` 为 `application/json`；正文不超过 32 KiB，超出即拒绝，不截断。
- 在任何数据库事务之外进行。
- 同一 `client_id` 的结果在进程内缓存 5 分钟（最多 32 项）；每店每分钟最多发起 10 次获取，超出返回 429。
- 取不到或校验不过：同意页显示原因，不回跳，不留任何记录。

### 2.3 字段

```json
{
  "client_id": "https://apps.example.com/hello/client.json",
  "client_name": "Hello World",
  "client_uri": "https://apps.example.com/hello",
  "redirect_uris": ["https://apps.example.com/hello/oauth/callback"],
  "grant_types": ["authorization_code", "refresh_token"],
  "response_types": ["code"],
  "token_endpoint_auth_method": "none",
  "scope": "orders.read products.read",
  "merqa": {
    "manifest_version": 1,
    "handle": "hello_world",
    "app_url": "https://apps.example.com/hello/open",
    "webhook_hosts": ["apps.example.com"]
  }
}
```

| 字段 | 规则 |
|---|---|
| `client_id` | 必填。必须与取它用的地址逐字节相等 |
| `client_name` | 必填。1–80 个字符，至少一个可见字符，拒绝 Cc、Cf、Zl、Zp，仅允许文字之间的 ZWJ、ZWNJ。目录中的应用名和发布方名遵循同一规则。按纯文本显示 |
| `client_uri` | 选填。HTTPS，主机与 `client_id` 相同 |
| `redirect_uris` | 必填。1–5 个 HTTPS 地址，无片段，主机与 `client_id` 相同 |
| `grant_types` | 选填。给出时必须恰为 `authorization_code` 与 `refresh_token` |
| `response_types` | 选填。给出时必须恰为 `code` |
| `token_endpoint_auth_method` | 选填。给出时必须是 `none` |
| `scope` | 必填。空格分隔、互不重复的权限范围，每个都在已发布清单里（§6），至少一个。这是应用可能申请的上限 |
| `merqa.manifest_version` | 必填，`1`。其他值拒绝 |
| `merqa.handle` | 选填。`^[a-z][a-z0-9_]{1,31}$`。应用的 metafield 命名空间是 `app_<handle>`（§9）。不给则应用没有命名空间 |
| `merqa.app_url` | 选填。HTTPS，主机与 `client_id` 相同。后台「打开」按钮的目标（§11） |
| `merqa.webhook_hosts` | 选填。0–5 个小写 DNS 主机名。应用的 Webhook 回调只能落在这些主机上（§8）。仅当 APP_ENV 恰为 development 且 client_id 本身为开发回环地址时，另可登记 localhost 或 127.0.0.1，可带端口 |

- 顶层与 `merqa` 里的未知成员一律忽略，也不保存。`jwks`、`jwks_uri` 留给以后的客户端认证，现在忽略。
- 顶层必须是对象。对象与数组合计最多嵌套 16 层（顶层算一层，含未知成员），拒绝重复键和非法 UTF-8。
- 应用自带的图标、描述与隐私链接不读取、不显示。未验证的应用在后台只显示名称与主机名；已验证应用的图标来自目录（§10）。

lookup、同意预览、同意提交发现说明文件不合法时返回 HTTP 422，`error.code` 为 `app_metadata_invalid`。`error.details[0].field` 是固定字段路径（如 `merqa.app_url`、`redirect_uris[0]`，下标从 0 开始），整份文档用 `$`。`message` 是供人阅读的原因，`details.reason` 是机器可读码。只返回首个问题，不回显远端键名、值或解析器原文。

- 文档错误用 `invalid_json`（含嵌套超限、重复键和非法 UTF-8）、`invalid_content_type`、`too_long`（含快照超限）或 `invalid_type`（顶层不是对象）。
- 字段错误用 `missing`、`invalid_type`、`too_long`、`invalid_format`、`mismatch`、`unsupported`、`duplicate` 或 `too_many`。
- 地址错误用 `invalid_url`、`not_https`、`host_mismatch` 或 `invalid_host`（Webhook 主机）。

### 2.4 快照

校验通过后，店铺保存规范化后的已知字段与原始字节的 SHA-256（`manifest_digest`）。同意页上显示的就是这份快照；店主同意时提交它的摘要，授权码绑定它。

**安装后的行为只依据已保存的快照**（回调主机、`app_url`、命名空间），不依据应用网站上此刻的文件。应用改了说明文件，要等下一次店主同意（§4.5）才生效。

## 3 发现文档

`GET /.well-known/oauth-authorization-server`，只在后台面应答（RFC 8414）。

```json
{
  "issuer": "https://admin.example.com",
  "authorization_endpoint": "https://admin.example.com/oauth/authorize",
  "token_endpoint": "https://admin.example.com/api/oauth/token",
  "revocation_endpoint": "https://admin.example.com/api/oauth/revoke",
  "response_types_supported": ["code"],
  "grant_types_supported": ["authorization_code", "refresh_token"],
  "code_challenge_methods_supported": ["S256"],
  "token_endpoint_auth_methods_supported": ["none"],
  "scopes_supported": ["…"],
  "client_id_metadata_document_supported": true,
  "authorization_response_iss_parameter_supported": true,
  "merqa": { "manifest_version": 1, "api_base": "https://admin.example.com/api/public/v1" }
}
```

- `issuer` 是后台的源（`ADMIN_ORIGIN`）。单域名加后备端口的部署里它带端口。
- 内容只来自配置与已发布的权限清单：**应答它不查数据库**，不带 Cookie，不含 `store_id` 或任何店铺数据。`Cache-Control: public, max-age=3600`。
- 店面 Host 对这条路径返回 404（[admin-host.md](admin-host.md)）。本方案不在店面 Host 上放任何指向后台的发现文件。

应用从哪里知道后台地址：店主从后台发起安装时，应用按 §11 验证后台传来的源；从应用网站发起时，店主输入自己的后台地址，应用取上面这份文档。

## 4 授权

授权码流程（RFC 6749 §4.1），强制 PKCE（RFC 7636，仅 `S256`），回跳带 `iss`（RFC 9207）。

### 4.1 授权请求

浏览器顶层导航到 `GET <iss>/oauth/authorize`，这是后台控制台的一个页面。

| 参数 | 规则 |
|---|---|
| `response_type` | 必须是 `code` |
| `client_id` | §2.1 |
| `redirect_uri` | 必填，必须与说明文件 `redirect_uris` 中的一项逐字节相等 |
| `scope` | 必填。空格分隔，至少一个，是说明文件 `scope` 的子集 |
| `state` | 必填。1–512 个可打印 ASCII 字符。原样带回 |
| `code_challenge` | 必填。43 个 base64url 字符 |
| `code_challenge_method` | 必须是 `S256` |

未登录时先登录，再回到同一地址（后台既有的站内回跳，只回本源的路径）。只有**店主**角色能继续；其他成员看到「需要店主操作」，不发起任何出站请求。

### 4.2 同意页

页面调用两个后台接口（`/api/v1`，店主会话，跨源写入照 [admin-host.md](admin-host.md) 一律拒绝）：

| 方法与路径 | 作用 |
|---|---|
| `POST /external-apps/authorizations/preview` | 提交 §4.1 的参数。校验、取说明文件，返回同意页要显示的内容与 `manifest_digest`。不写库 |
| `POST /external-apps/authorizations` | 提交同一组参数、`manifest_digest` 与 `decision`（`approve` / `deny`）。返回 `{redirect_to}`，控制台做顶层跳转 |

同意页显示：

- 应用名称，以及**应用主机名**（比名称更醒目：主机名才是身份，名称是应用自己写的）；
- 是否已验证与是否已被目录撤下（`consent.verified`、`consent.revoked`，§10.4）；未验证时不显示任何应用自带的图标；
- 所申请的每个权限范围的人话说明；重新授权时标出相对现有安装的增减；
- 会用到的回调主机与 metafield 命名空间；
- 回跳的主机名；
- 该应用若已安装，说明这是一次重新授权，以及会替换哪些权限。

页面可见并有焦点满 600 毫秒后才接受批准，键盘也一样。每次重新可见、重新获得焦点或换了一份说明文件都重新计时，提早的按键不起作用。这防的是双击劫持：别的网站把窗口盖在本页上请人双击，第一下关掉自己的窗口，第二下落在批准按钮上。拒绝不受限制。

`preview` 的校验失败分两类：

- **不回跳**（页面内报错）：`client_id` 形状不对、说明文件取不到或不合法、`redirect_uri` 不在登记范围、命名空间被占（§9.1）、已达安装上限。这时回跳地址不可信。
- **回跳报错**（`error`、`state`、`iss`）：`unsupported_response_type`、`invalid_scope`、缺少或不合法的 PKCE 与其他参数（`invalid_request`）。

`approve` 时，`manifest_digest` 必须等于服务端此刻持有的快照摘要，否则 409 `manifest_changed`，页面重新加载同意内容：店主同意的必须是他看到的那一份。

### 4.3 授权码与回跳

同意后，一个短事务写入授权码并回跳：

```
<redirect_uri>?code=<code>&state=<state>&iss=<iss>
```

拒绝时回跳 `error=access_denied&state=…&iss=…`，不写任何记录。

- 授权码是 256 位随机数，以无填充的 base64url 编码，只存 SHA-256。有效期 5 分钟，只能兑换一次。
- 它绑定：`client_id`、`redirect_uri`、`code_challenge`、同意的权限范围、同意的店主、说明文件快照与摘要。
- 一家店同时最多 20 个未过期的授权码。签发前先删掉已过期的码和同一 client_id 未兑换的码，减权限时也删除该应用未兑换的码；仍然满额返回 429 `authorization_busy`。没有清理任务。
- 已兑换的授权码保留到它原定的过期时间，标记为已兑换（§5.2 的重放检测要用）。
- 应用必须核对回跳里的 `iss` 等于它发起授权的那家店，并核对 `state`。一个应用对接很多家店，这是防「串店」的唯一办法。

### 4.4 安装

应用的服务器拿授权码到令牌端点兑换（§5.2）。兑换成功的那个事务完成安装：

- 该 `client_id` 在本店没有记录：建立安装记录与一行应用类集成，登记命名空间。
- 一家店最多 25 个已安装的应用。它们不计入店主「集成」的 50 个上限，也不出现在集成列表里；店主不能经集成的接口改名、轮换、撤销或删除它们（404）。
- 安装、重新授权、卸载、令牌被作废都写审计（`external_app.install`、`.reauthorize`、`.uninstall`、`.credentials_revoked`），记下 client_id 和操作前后的权限范围，不含任何令牌、哈希或说明文件正文以外的秘密。

### 4.5 重新授权、加减权限、重装

- **重新授权**（该 `client_id` 已安装）：新同意的权限范围**替换**原有范围，不是并集；说明文件快照换成新的；签发新令牌，旧的访问令牌与刷新令牌在提交时失效。应用想加权限，就让店主再走一次授权。
- **店主减权限**：在应用页去掉某些范围（§12）。从下一个请求起生效。被去掉的范围所覆盖的主题同时从该应用的订阅里去掉；一个订阅没有主题了就被移除。
- **重装**（已卸载、数据还在保留期内）：同一个 `client_id` 再授权，得到新的安装与新令牌，保留的 metafield 定义与值接回（§9.4）。原来的 Webhook 不恢复，应用自己重建。
- 说明文件里的 `handle` 与已有安装不同：拒绝（页面内报错）。命名空间一经登记不能改，换命名空间要先卸载并删除数据。

## 5 令牌端点

`POST <iss>/api/oauth/token` 与 `POST <iss>/api/oauth/revoke`，只在后台面应答。

- 请求体是 `application/x-www-form-urlencoded`，应答是 JSON，`Cache-Control: no-store`。
- 不读 Cookie，不发 CORS 头。带 `Origin` 头的请求照常处理但浏览器读不到应答。
- **错误格式是 RFC 6749 §5.2 的 `{"error": "...", "error_description": "..."}`**，不是 `openapi/response-format.md` 的信封：现成的 OAuth 客户端库要认它。这是本仓库 REST 外形的一处明示例外，只限这两个端点。
- 没有客户端认证（`none`）。`client_id` 是必填参数，必须与令牌或授权码所属的应用一致。

### 5.1 限流与准入顺序

两个端点匿名可达，所以先挡再查：

1. 形状检查（参数齐全、前缀与长度对）不过：400，不查库。
2. 进程内限流：每个来源地址每分钟 30 次、全店每分钟 120 次，超出 429 加 `Retry-After`，不查库。
3. 通过后才用哈希查库。

未知、过期、已用的凭据一律 `invalid_grant`，不区分原因。

### 5.2 兑换授权码

`grant_type=authorization_code`，参数 `code`、`redirect_uri`、`client_id`、`code_verifier`（43–128 个字符）。

一个事务内：按哈希锁定授权码，核对未过期、未兑换，`client_id` 与 `redirect_uri` 与签发时相等，`BASE64URL(SHA256(code_verifier))` 等于 `code_challenge`；标记已兑换；完成 §4.4 或 §4.5 的安装；签发令牌。任何一项不符：`invalid_grant`，不改变状态。

**授权码重放。**一个已兑换的授权码在有效期内带着正确的 `code_verifier` 再次出现：返回 `invalid_grant`，并作废那次兑换签发的凭据（§5.5）。验证码不对的重放只是 `invalid_grant`。重新授权后，旧授权码仍占用名额到原过期时间，重放不能作废新家族。

应答：

```json
{
  "access_token": "mq_at_…",
  "token_type": "Bearer",
  "expires_in": 3600,
  "refresh_token": "mq_rt_…",
  "scope": "orders.read products.read",
  "store_id": "5f0c…",
  "installation_id": "9b2e…",
  "api_base": "https://admin.example.com/api/public/v1"
}
```

`store_id` 是这家店的身份（`store_identity`），不是选择器。应用按 `(iss, store_id)` 区分店铺；它也是应用向控制面核对权益时用的键（附录 A）。

### 5.3 令牌

| | 访问令牌 | 刷新令牌 |
|---|---|---|
| 形状 | `mq_at_` 加 256 位随机数 | `mq_rt_` 加 128 位家族标识，再加 256 位随机数 |
| 存储 | 只存 SHA-256，放在应用类集成那一行的钥匙哈希位置 | 整个令牌与家族标识各存 SHA-256，放在安装记录上 |
| 寿命 | 1 小时 | 用一次即换；不用不失效，直到卸载或作废 |
| 用途 | `Authorization: Bearer`，调用公共 API | 只用于令牌端点 |

令牌前缀后的随机字节整体按无填充的 base64url 编码。明文只出现在令牌端点的应答里：不入日志、不入审计、不被任何读取接口返回。

访问令牌过期只停准入，不停事件投递（与店主钥匙到期的规则相同）。只收事件、偶尔回读的应用不需要为了保活而定时刷新，也不应这样做（§13）。

### 5.4 刷新与轮换

`grant_type=refresh_token`，参数 `refresh_token`、`client_id`。不接受 `scope` 参数：刷新不改变权限。

**令牌家族。**一次授权码兑换开出一个家族：这次兑换签发的访问令牌与刷新令牌，以及之后由它们轮换出来的每一对，都属于同一个家族。家族标识在兑换时随机生成，写在每一个刷新令牌里，安装记录只存它的哈希。一次安装同一时刻只有一个家族；重新授权开出新的家族，旧家族的令牌从此不被认识。

安装记录上有四样东西：家族标识的哈希、当前刷新令牌的哈希、上一个刷新令牌的哈希、「当前这一对已确认」标记。确认指当前访问令牌被公共 API 准入过一次，或当前刷新令牌被用过。

| 出示的刷新令牌 | 结果 |
|---|---|
| 当前的 | 轮换：签发新的一对，旧访问令牌在提交时失效；「上一个」记下刚用掉的，标记清为未确认 |
| 上一个的，且当前这一对未确认，且距那次轮换不到 60 秒 | 视为应答丢失后的重试：再签发新的一对，取代未确认的那一对 |
| 上一个的，其他情况 | **重用**：作废整条令牌家族（§5.5），返回 `invalid_grant` |
| 属于当前家族、但既不是当前的也不是上一个的（更早轮换掉的） | **重用**：同上 |
| 其他（家族不认识、格式不对、`client_id` 不符） | `invalid_grant`，不改变状态 |

每次轮换只允许重试一次。重试成功即清空上一个令牌的哈希，再次出示原令牌或被取代的令牌都按重用处理。只存哈希，所以重试得到的是新的一对，不是原来那一对的副本。轮换与公共 API 准入在同一把店铺锁上串行。

重用的判定不看是谁出示的：家族里任何一个已经用掉的刷新令牌再次出现，就说明有两方持有过这个家族的令牌，整条家族不再可信。第二行的重试是唯一的例外，它只在新的一对还没有被任何人用过时成立。

### 5.5 作废令牌家族

所有者 2026-12-11 裁定。刷新令牌重用或授权码重放时，作废这次安装的**整条令牌家族**：

- 当前访问令牌、当前与上一个刷新令牌、家族标识，在同一个事务里全部失效；这个家族签发过的任何令牌从此都被拒（公共 API 401，令牌端点 `invalid_grant`）。没有哪一个令牌能幸免，包括刚刚轮换出来、还没人用过的那一对；
- **不卸载应用。**安装记录、权限范围、订阅、命名空间与数据都原样保留。攻击者或一次网络故障不能借它删掉店主的应用数据，也不会启动数据保留的倒计时；
- 安装的凭据状态变为 `reauthorization_required`，后台应用页上这次安装显示「需要重新授权」；
- 写审计事件 `external_app.credentials_revoked`，记下原因（`refresh_token_reuse` 或 `authorization_code_replay`）与安装，不含任何令牌或哈希；
- 恢复办法只有一个：应用让店主重新走一遍授权（§4.5）。新的兑换开出新的家族，凭据状态回到正常。店铺一侧没有「恢复旧令牌」的操作。
- 它的订阅继续按原样投递：正文只有标识，订单事件也不附带折扣分摊，应用凭 `orders.read` 回读，签名密钥不随令牌泄露；应用在重新授权前读不到任何数据。

### 5.6 应用自行撤销

`POST /api/oauth/revoke`（RFC 7009），参数 `token`（访问令牌或刷新令牌）、`client_id`。令牌有效且属于该应用：执行卸载（§7），数据按保留处理。无论令牌是否有效都返回 200。

## 6 权限范围与准入

应用与店主自建集成用同一份已发布清单（[public-admin-api.md](public-admin-api.md)「Scopes」）：显式授予，没有通配，没有隐含。外部应用不新增权限范围；应用 metafield 也不设单独的范围（§9.2）。

应用令牌的准入与店主钥匙相同：同一种 Bearer 格式、同一套权限检查、每集成每分钟 120 次与 2 并发、全店每分钟 300 次与 4 并发、同一种请求回执与审计归属。不同之处只有三点：

- 不检查任何成员的成员资格；只要求店铺存在店主（单店实例恒成立）。
- `GET /identity` 另外返回 `installation_id` 与 `client_id`（店主钥匙为 null）。
- 少数路由只认应用令牌（§8、§9）：店主钥匙调用它们得到 403 `app_credential_required`。

401 `invalid_credential` 对未知、过期、轮换掉、已卸载、已作废的令牌给同一个应答。

## 7 安装生命周期与卸载

```
            同意 + 兑换                      卸载（店主或应用）
（无记录） ─────────────► installed ─────────────────────────► uninstalled ──► （清除后无记录）
                             │  ▲                                   │
              重放 / 重用     │  │ 重新授权                          │ 保留期内同一 client_id 重装
                             ▼  │                                   ▼
                      installed，凭据已作废                       installed
```

`installed` 有两种凭据状态：有效、已作废（§5.5）。`uninstalled` 的记录保留到数据清除完成。

### 7.1 卸载

两个入口，同一个事务：

- 店主：`POST /api/v1/external-apps/{id}/uninstall`，`{expected_revision, data}`，`data` 为 `retain`（默认）或 `delete`。版本号过期返回 409。
- 应用：§5.6，等同 `retain`。

事务内：

1. 撤销那行应用类集成：访问令牌从提交起被拒（已准入的请求可以跑完）。
2. 清除刷新令牌哈希与未兑换的授权码。
3. 移除该应用的全部订阅与封存的回调地址，取消它们排队中的投递，**一条卸载通知除外**（§7.2）。
4. 安装标记为 `uninstalled`，记下时间与数据去留：`retain` 时清除时间为 30 天后，`delete` 时为现在。
5. 写审计。

事务内不发任何网络请求。卸载是幂等的：对已卸载的安装再调一次，返回当前状态。

### 7.2 卸载通知

卸载时，如果应用有一个处于活动状态且有回调地址的订阅，取其中创建最早的一个，为它排一条主题为 `app.uninstalled` 的投递；这个订阅进入「只送这一条」的状态，不再接收任何其他事件。投递按普通规则签名、重试（最多 6 次、24 小时）。它一结束（成功、失败或到期），记录终态的同一个事务清除这个订阅与它封存的回调地址。

- 通知只是提速。**以应用下一次调用得到 401 为准**，通知不保证送达。
- 应用没有可用的订阅：不发通知。
- 通知使用已卸载安装下唯一主题为 `app.uninstalled` 的暂停订阅。重装撤掉尚未结束的旧通知，旧订阅不接回。投递队列和该临时地址均不进入整店包。
- 通知不阻塞卸载，也不延后令牌失效。

### 7.3 数据去留

- `retain`：定义与值保留 30 天，后台只读可见并标明「来自已卸载的应用」，进整店迁移包。保留期内别的 `client_id` 不能认领这个命名空间；同一个 `client_id` 重装即接回。
- `delete`，或保留期满：从卸载事务提交起（保留期满则从到期起），这些定义与值对后台、公共 API、迁移包一律不可见。物理删除按批进行，每批一个短事务，批与批之间不持锁。全部删完后命名空间释放，安装记录删除。
- **清除有保证的上限：到期后不超过 24 小时物理删除完。**（所有者 2026-12-11 裁定。）这里的到期指保留期满，或店主选择立即删除的那一刻。办法是懒触发加一个兜底：
  - 懒触发：卸载请求返回后、进程启动时、访问应用页或发起安装时，顺带推进清除；
  - 兜底：Jobs 里已有的数据保留维护任务（`data_retention`，每 6 小时随现有的维护唤醒运行一次）每次运行时顺带查一眼有没有到期未清完的应用数据，有就按批清。一家一直没人访问后台的店，也会在到期后的第一次或第二次维护运行里清完。
- **不新增轮询，不破坏空闲静默。**清除不注册新的任务、定时器或到期项，不改变任何现有任务的间隔，也不让进程比现在多醒一次。它在那次本来就要运行的维护里多做一条走索引的查询；没有待清除数据时到此为止，不写库。
- 单次维护运行里清除有时间与批数的上限，清不完的留给下一次；上限的取值要保证最大规模的命名空间在四次运行（24 小时）内清完，由 C1 的计划实测确定。清除失败记日志并在下一次运行重试；超过 24 小时仍未清完时记一条错误级日志，应用页上这条记录标为「清除延迟」。
- 「30 天」因此是下限，「30 天加 24 小时」是上限。不可见不依赖清除：到期的那一刻起数据就读不到了。

### 7.4 其他会终止安装的事

- 整店恢复到新身份：全部安装变为 `uninstalled`（`retain`），令牌作废；应用按 `(iss, store_id)` 认店，新身份是另一家店。保持原身份的恢复保留安装记录与令牌哈希，口径与 `integration_tokens` 相同。
- 店铺退出、实例销毁：随库一起消失，不发通知。

## 8 应用自管 Webhook

应用用访问令牌管理**自己的**订阅。投递协议、签名、重试、网络边界与记录保留全部沿用 [application-events.md](application-events.md)，这里只列不同之处。

公共 API（`/api/public/v1`，只认应用令牌）：

| 方法与路径 | 行为 |
|---|---|
| `GET /webhooks` | 本应用未移除的订阅 |
| `GET /webhooks/{webhook_id}` | 一个订阅；不返回回调地址与密钥 |
| `PUT /webhooks/{webhook_id}` | `{expected_revision, name, state, topics, callback_url, signing_secret}`；`expected_revision` 为 0 时以调用方选的 UUID 创建 |
| `POST /webhooks/{webhook_id}/pause`、`/resume`、`/remove` | `{expected_revision}` |
| `GET /webhooks/{webhook_id}/deliveries?cursor=` | 投递记录，新的在前 |
| `POST /webhooks/{webhook_id}/deliveries/{delivery_id}/retry` | 对失败或到期的投递开一轮新的 |

- **归属。**应用只能看到和操作自己安装名下的订阅；别的订阅（店主集成的、别的应用的）一律 404 `webhook_not_found`。
- **回调主机。**`callback_url` 的主机必须在已保存快照的 `merqa.webhook_hosts` 里，否则 422。其余规则不变：公网 HTTPS、默认端口，解析结果在发送时再判。 仅当 APP_ENV 恰为 development 且 client_id 本身为开发回环地址时，可使用登记的 localhost 或 127.0.0.1 的 HTTP 回调，主机和端口须与快照完全一致，投递时再次核对。
- **主题与权限。**订阅的每个主题所需的权限范围必须在安装的范围里，否则 422 `application_scope`。
- **签名密钥**由应用在建订阅时提供（32–256 个字符），与回调地址一起封存。没有另外的密钥下发通道。
- **上限。**每个安装最多 5 个未移除订阅，含保留期内已移除的共 20 个身份。卸载释放名额。各应用与店主分别计数，店主自建的上限仍为 50 个活动订阅与 200 个身份。
- **店主钥匙**（`mq_api_`）调用这些路由得到 403 `app_credential_required`；店主集成的订阅仍只在后台管理。
- 店主在应用页能看到应用的订阅与投递健康状况，只读（§12）。应用的订阅不出现在集成的管理接口里。
- `app.uninstalled` 不可订阅，按 §7.2 投递；正文与其他事件同形，`resource` 为 `{id: 0}`。

## 9 应用专属 metafield

### 9.1 命名空间归属

- 前缀 `app_` 保留给外部应用。应用的命名空间是 `app_<handle>`，安装时登记在安装记录上，与 `client_id` 绑定。
- 店主与其他应用不能在任何 `app_*` 命名空间下建定义。其余命名空间仍是店主的，应用碰不到。
- 一个命名空间在本店同一时间只属于一个 `client_id`：已安装的，或已卸载但数据还没清除完的。别的 `client_id` 认领它在同意页就被拒（`namespace_taken`），兑换时再核对一次。
- 先到先得是唯一有约束力的规则。目录可以展示某个句柄属于哪个已验证应用（§10），但店铺不依赖目录来裁决归属。

### 9.2 接口

公共 API（只认应用令牌，店主钥匙得到 403 `app_credential_required`）：

| 方法与路径 | 行为 |
|---|---|
| `GET /app-metafields/definitions` | 本应用命名空间下的定义 |
| `PUT /app-metafields/definitions/{owner_type}/{key}` | `{expected_revision, name, value_type, is_list, merchant_editable}`；`expected_revision` 为 0 时创建 |
| `DELETE /app-metafields/definitions/{owner_type}/{key}?expected_revision=` | 删除定义及其全部值 |
| `GET /app-metafields/{owner_type}/{owner_id}` | 该资源上本应用命名空间的值与文档版本 |
| `PATCH /app-metafields/{owner_type}/{owner_id}` | `{expected_revision, operations}`，`set` / `unset` 按 key；语义同 [custom-data.md](custom-data.md) §3 |

- 路径里没有命名空间：它由令牌决定，应用写不出自己的命名空间。
- **资源读权限。**读写某类资源上的值，安装必须已有该资源的读权限：`product`、`variant` 要 `products.read`；`customer` 要 `customers.read`；`order` 要 `orders.read`；`shop` 不需要。`page`、`article` 没有对应的公共权限范围，应用不能用。资源不存在返回 404。写入引用或引用列表还须有目标类型的读权限，product、variant 需要 `products.read`，不得引用 page、article。
- **类型。**限于 custom-data.md 对原生资源已实现的类型与基数。
- **上限。**每个应用最多 50 个定义；一个资源上一个应用的值合计不超过 32 KiB，并受整份文档 256 KiB 的上限约束。
- 版本号是资源文档的版本号，店主的编辑也会推进它；过期返回 409，应用重读再写。
- 应用 metafield 的写入不发布事件主题。

### 9.3 可见性

- **商家可见，默认只读。**数据在店主自己的库里，也在迁移包里；「对商家隐藏」只是假保密，不提供。定义上 `merchant_editable` 为真时店主可以在后台改值。要保密的东西（第三方令牌等）应用放自己那边。
- 店主不能改或删应用的定义。
- **店面不可见。**应用定义不能开启公开读取，不进入主题数据计划、Storefront API、搜索或筛选。
- 抹除某位客户、匿名化订单时，应用在该资源上的值与店主字段一同清除。
- 订单字段支持单行文本与 page、article、product、variant 引用及其引用列表。订单自身不能作为引用目标。移除订单客户关联或清空账单邮箱按匿名化处理。客户 ID 抹除按店铺身份和订单的原生客户 ID 定位，保留订单账目。按邮箱抹除时，对无客户关联且账单邮箱按去除首尾空格、转小写后完全相等的游客订单，一并清除应用和店主字段及回执中的值，保留订单账目。

### 9.4 卸载与导出

去留按 §7.3。整店迁移包带上保留中的应用定义与值，以及归属的 `client_id`（[merchant-admin.md](merchant-admin.md)）；恢复后同一应用重装能接回。正在清除的数据不进包。

## 10 应用与主题共用的签名目录

目录是 Merqa 发布的一份签名静态文件。它在本仓库之外发布；引擎只读它、验它。

### 10.1 文件格式

```json
{
  "payload": "<base64url，无填充>",
  "signatures": [
    { "key_id": "merqa-directory-2026a", "alg": "ed25519", "sig": "<base64url，无填充>" }
  ]
}
```

签名覆盖 `payload` 解码后的**原始字节**，所以不需要 JSON 规范化。`payload` 解码后是：

```json
{
  "version": 1,
  "sequence": 42,
  "issued_at": "2026-12-11T00:00:00Z",
  "expires_at": "2027-01-10T00:00:00Z",
  "entries": [
    {
      "client_id": "https://apps.example.com/hello/client.json",
      "handle": "hello_world",
      "name": "Hello World",
      "publisher": { "name": "Merqa", "url": "https://merqa.example" },
      "category": "utilities",
      "summary": { "en": "…", "zh-CN": "…" },
      "pricing_note": { "en": "Paid add-on", "zh-CN": "付费附加项" },
      "listing_url": "https://merqa.example/apps/hello-world",
      "icon": { "media_type": "image/png", "data": "<base64>" }
    }
  ],
  "revoked": ["https://apps.example.com/old/client.json"]
}
```

| 成员 | 规则 |
|---|---|
| `version` | `1`。其他值整份拒绝 |
| `sequence` | 正整数，每次发布递增 |
| `issued_at`、`expires_at` | RFC 3339 UTC。有效期不超过 45 天 |
| `entries` | 0–500 条。`client_id` 按 §2.1，互不重复；`handle` 互不重复 |
| `category` | 支持 `accounting`、`shipping`、`marketing`、`sales`、`inventory`、`customer_service`、`analytics`、`utilities`。其他值保留条目并向后台返回 `other` |
| `summary`、`pricing_note` | 语言到纯文本的映射，每条不超过 280 个字符。`pricing_note` 只是说明文字，引擎不解释价格 |
| `icon` | 选填。PNG 或 WebP，解码前不超过 32 KiB，边长不超过 256 像素 |
| `revoked` | 0–500 个被撤下的 `client_id` |

可选成员 `themes` 最多 200 条，缺省等同空数组。结构见 [主题目录](theme-catalog.md)。应用与主题共用签名、有效期、持久最高序号和一次获取的缓存。主题结构不合法时整份拒绝。离线工具 `sign-directory` 在签名前按签发时刻校验内容。

整份文件不超过 2 MiB。外层文件和验签后的 `payload` 分别最多嵌套 16 层（对象与数组合计，顶层算一层）。未知成员忽略，但仍检查深度和重复键。

### 10.2 验签

1. 结构合法，`signatures` 里至少有一项的 `key_id` 是二进制内置的公钥之一，且该项的 ed25519 签名对 `payload` 原始字节验证通过。`alg` 不是 `ed25519`、`key_id` 未知的项跳过；没有一项通过则整份拒绝。
2. `expires_at` 在现在之后，`issued_at` 不晚于现在 5 分钟以上。
3. `sequence` 不小于本店记下的最高值；通过后把最高值更新为它。最高值持久保存，重启后仍有效：被撤下的应用不能靠回放一份旧清单重新显示为已验证。

任何一步不过，这份文件当作不存在，应用后台不报错（§10.3），主题目录返回不可用。

#### 构建时指定目录公钥

构建镜像时，`packaging/docker/build.sh` 的第二个参数传给 Docker 构建参数 `MERQA_DIRECTORY_KEYS`，由 Go 链接器写入 `tabcommerce.io/api/internal/modules/externalapps.directoryKeyList`。

格式为 `key_id=标准Base64公钥,key_id=标准Base64公钥`，不含空白。每把公钥是 32 字节的 Ed25519 原始公钥，使用带填充的标准 Base64。ID 使用 ASCII 字母、数字、点、冒号、下划线或连字符，大小写与签发端 `HOST_DIRECTORY_KEY_ID` 完全一致。ID 为空或重复、公钥无效或列表格式错误会使构建或启动失败。省略或传空串时不信任任何目录。运行时环境变量和店铺配置都不能增删信任的公钥。

轮换时先发布同时信任新旧 ID 的镜像，再切换签名密钥，最后重新构建以移除旧公钥。私钥由签发端单独保管。下面的例子用临时测试密钥构建本地镜像，只有公钥进入构建参数。OpenSSL 输出的 Ed25519 公钥 DER 的末尾 32 字节是原始公钥。

```sh
(
  set -eu
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  openssl genpkey -algorithm ED25519 -out "$tmp/test.pem"
  openssl pkey -in "$tmp/test.pem" -pubout -outform DER -out "$tmp/test.der"
  pub=$(tail -c 32 "$tmp/test.der" | openssl base64 -A)
  sh packaging/docker/build.sh merqa:directory-test "merqa-directory-test=$pub"
)
```

### 10.3 获取

- 地址来自配置 `MERQA_APP_DIRECTORY_URL`；自托管与官方托管均默认为空，留空即关闭目录。
- **只在店主打开「浏览应用」、同意预览、应用列表或应用详情，或有主题权限的商家访问主题库、目录、安装或更新时按需获取**。先确认相应权限，再在事务外走公网出站客户端。并发请求共用一次获取，每个请求最多等待 5 秒。lookup、图标读取与修改权限不触发刷新。没有店主打开这些后台页面时不发请求，不轮询。
- 验签通过的清单在进程内缓存 1 小时；失败的结果缓存 5 分钟，避免对着一个坏地址反复请求。
- 取不到、验签不过、已过期：浏览页只显示「按地址安装」，列表与详情照常返回应用，同意页、列表与详情都显示未验证，不显示目录图标和撤下警告。不影响任何安装，也不影响已装应用运行。

### 10.4 「已验证」的含义

一个应用显示为已验证，当且仅当此刻持有一份有效清单，且其中有一条 `client_id` 与它逐字节相等。它只是展示信息：

- 不授予任何权限，不跳过同意页，不改变限流或上限。
- 已验证应用的图标取自清单：引擎解码后重新编码为 PNG 再从后台源输出，带 `X-Content-Type-Options: nosniff`；解码失败就不显示图标。应用自己提供的图标从不显示。
- 同意预览的 `consent.revoked` 与 lookup 的 `revoked` 必返布尔值。仅当当前有效签名清单的 `revoked` 含逐字节相同的 `client_id` 时为 true，同时 `verified` 为 false、`icon_url` 为 null。此时在安装前显示警告，仍允许店主同意。lookup 仅读缓存，没有有效清单时两项布尔值均为 false。
- 已安装的应用出现在 `revoked` 里：应用页显示警告，由店主决定是否卸载。引擎不自动卸载。
- 安装记录记下安装当时是否已验证，供审计；显示时以当前清单为准。

## 11 后台入口：只做跳转

目录与 Merqa Host 控制台只需知道说明文件地址。后台入口是 `/settings/apps?client_id=…`（按查询参数编码）。店主确认后，未安装应用通过 lookup 的 `open_url` 在新标签打开，即说明文件的 `app_url` 附加 `iss` 和 `store_id`，保留其他参数并覆盖同名提示。没有该字段则由店主从应用网站开始。后台不自动跳转，不替应用生成 state 或 PKCE。

- 应用页的「打开」在新标签页打开快照里的 `app_url`，只附两个查询参数：`iss` 与 `store_id`。链接带 `rel="noopener noreferrer"`。
- 不传 Cookie（后台 Cookie 是 `__Host-` 前缀、仅限后台主机），不传令牌，不建 `postMessage` 通道，不用 iframe。后台的 `frame-ancestors 'self'` 与不发 CORS 的规则不变。
- 应用用它自己的登录认人。`iss` 与 `store_id` 只是提示，不是凭据：应用不得仅凭这两个参数展示或修改任何店铺数据。
- 没有 `app_url` 的应用不显示「打开」。
- 单域名加后备端口的部署里流程照常可用，但后台与店面的隔离强度本来就弱于独立子域（admin-host.md），对外文档里重申。

## 12 后台接口

`/api/v1`，店主会话，修改权限和卸载带期望版本号：

| 方法与路径 | 行为 |
|---|---|
| `POST /external-apps/lookup` | 输入 `{client_id}`，返回 `client_id, name, host, verified, revoked, icon_url, installation_id, open_url`。仅店主，先认证，与 preview 共享获取限流与缓存，不写库。未安装时 installation_id 为 null。open_url 来自当前说明文件，无 app_url 时为 null；已安装时进入详情，打开仍用安装快照 |
| `GET /external-apps` | 已安装与保留中的应用：名称、主机名、是否已验证、权限范围、安装时间与安装人、最近调用时间、凭据状态、订阅健康摘要、数据清除时间 |
| `GET /external-apps/{id}` | 一个应用，另含它的订阅（不含回调地址）与最近的请求量 |
| `PUT /external-apps/{id}` | `{expected_revision, scopes}`；只能是现有范围的子集（§4.5） |
| `POST /external-apps/{id}/uninstall` | §7.1 |
| `GET /external-apps/directory` | 当前有效清单的条目；没有有效清单时返回空列表与 `available: false` |
| `GET /external-apps/directory/icons/{digest}` | 店主会话读取当前缓存中的 PNG，nosniff，未命中 404，不触发获取 |
| `POST /external-apps/authorizations/preview`、`POST /external-apps/authorizations` | §4.2 |

- 只有店主能调。任何应答都不含令牌、哈希、封存的回调地址或签名密钥。
- 列表先排已安装的，再按名称（不分大小写）和安装 id 排序。列表和详情都只从安装快照拼出 open_url，不取远端说明文件。卸载后 open_url 为 null，订阅为空。清除开始后隐藏，超过 24 小时未完成则重新显示并标记 purge_delayed。
- 订阅摘要统计未移除、暂停、异常的数量。仅活动订阅最近一次有结局的投递为 failed 时计为异常。详情按新到旧列出订阅，并从现有回执统计过去 24 小时和 7 天的请求量。全店 1,000 条回执已满且最早的仍在 7 天内时，truncated 为 true，两个计数均是下限。
- 减权限只接受非空、不重复的子集，返回更新后的详情。卸载缺省保留数据，重复卸载返回已有状态且不改变去留。
- 路径用 `/api/v1/external-apps`，表名用 `external_apps`、`external_app_codes`，Go 包用 `externalapps` / `externalapp`：`scripts/ci/check-no-app-platform.mjs` 拦截的 `app_*` 表、`/api/v1/apps` 与 `/api/apps` 路由、`packages/go/platform/app*` 目录继续被拦，规则不放松。

## 13 应用的行为准则

写进开发者文档，并作为自营应用的上线验收：

- 首次收到陌生 `iss` 时，先让用户核对目标店铺的后台源。任何人都能构造打开链接，不能据此自动向任意地址发请求。仅接受合法的公网 HTTPS 源，按 §2.2 的出站保护取该源 §3 发现文档，核对 issuer 逐字节相同、端点同源且路径符合 §3。失败即停止，不能向未经确认的源发送凭据或授权请求。验证后由应用自己生成并绑定本次会话的 state、PKCE 与目标源，发起授权并核对回跳 iss 和兑换返回的店铺身份。iss 和 store_id 始终只是提示，不能作为身份或访问凭据。
- 事件驱动。收到事件后回读；对账式的全量拉取不超过每天一次。**店铺没有事件时，应用不发请求**：勤快的轮询会让店铺永远进不了空闲。
- 令牌按需刷新，不为保活而刷新。
- 首次历史回填按页慢拉，尊重 429 的 `Retry-After`。
- 按 `(iss, store_id)` 区分店铺；回跳时核对 `iss` 与 `state`；Webhook 先验签与时间戳，再按事件 ID 去重。
- 令牌封存保存，不进日志，不下发到浏览器。
- 收到 401：停止调用，等店主重新授权；不重试。

应用页向店主显示每个应用的最近调用时间与近期请求量，让吵闹的应用看得见。

## 14 存储

一店一库，没有店铺键。只追加迁移；DDL 由 A2的计划给出意图，集成车道落库。

| 表 | 用途 | 要点 |
|---|---|---|
| `external_apps`（新） | 每个安装一行 | `client_id`（未清除完的记录里唯一）、名称、说明文件快照（≤ 32 KiB）与摘要、命名空间（未清除完的记录里唯一）、权限范围、状态、对应的集成行、令牌家族标识的哈希、当前与上一个刷新令牌哈希、确认标记与轮换时间、凭据状态（正常 / `reauthorization_required`）、安装人（可空，仅审计）、安装时是否已验证、卸载时间、数据清除时间、版本号 |
| `external_app_codes`（新） | 待兑换与刚兑换的授权码 | 哈希、`client_id`、`redirect_uri`、`code_challenge`、权限范围、同意人、快照与摘要、过期时间、兑换时间与所属安装 |
| `integration_tokens`（改） | 加 `kind`（`owner` / `app`，默认 `owner`） | 应用行不依赖任何成员；成员被移除时不得级联删除或拒绝应用行 |
| `native_field_definitions`（改） | 加归属的安装（可空）与「商家可编辑」标记 | `app_` 前缀的定义必须有归属，其余不得有；应用定义不得公开读取 |
| metafield 两张表（改） | `owner_type` 加 `order` | C2 |
| 目录高水位（新，D3） | 已接受的最高 `sequence` | 一行 |

`external_apps` 在数据清除时间上有一个只覆盖「已卸载、未清除完」记录的部分索引，维护任务的那条查询走它；没有这类记录时索引是空的。

约束拒绝的非法状态至少包括：凭据状态为 `reauthorization_required` 的安装仍持有家族标识或刷新令牌哈希；已卸载的安装仍持有刷新令牌哈希或指向未撤销的集成行；同一 `client_id` 或同一命名空间有两条未清除完的记录；应用行出现在店主集成的上限计数里。

迁移包登记见 [merchant-admin.md](merchant-admin.md)：安装记录进 `integrations.json`（不含刷新令牌哈希以外的任何秘密，口径与 `integration_tokens` 一致）；授权码与目录高水位排除。

## 15 威胁清单

每一项都要在对应切片的计划里落成不变式与负向验收用例。

| 编号 | 威胁 | 对策 | 切片 |
|---|---|---|---|
| T1 | 借说明文件或目录的获取打内网（SSRF） | 公网出站客户端：只连公网地址并固定解析结果、不跟重定向、限时限大小；`client_id` 不接受 IP 字面量 | A3、D3 |
| T2 | 未登录者让店铺替他发请求或反复唤醒数据库 | 出站获取只在店主会话内发生；令牌端点先做形状检查与进程内限流再查库；发现文档不查库 | A3、A4、A5 |
| T3 | 开放重定向，把授权码送到攻击者手里 | 回跳地址与说明文件登记的逐字节相等，且与 `client_id` 同主机；`client_id` 或回跳不可信时不回跳 | A3、A4 |
| T4 | 授权码被截获后兑换 | PKCE 强制 S256，没有 `plain`；授权码 5 分钟、一次性、绑定 `client_id` 与 `redirect_uri` | A4、A5 |
| T5 | 授权码重放 | 已兑换的码保留到过期；带正确验证码的重放作废那次签发的凭据 | A5 |
| T6 | 串店：把 A 店的授权码塞进 B 店的会话 | 回跳带 `iss`；令牌应答带 `store_id`；应用按 `(iss, store_id)` 记账（准则与替身应用里验证） | A4、A5、E1 |
| T7 | 对同意页的点击劫持与跨站提交 | 同意页是后台自己的页面：`frame-ancestors 'self'`；页面在店主面前满 600 毫秒才接受批准，挡住双击劫持（§4.2）；同意是后台源发出的 POST，跨源写入一律拒绝；会话只在后台源与顶层导航上有效 | A4、D2 |
| T8 | 仿冒：应用取一个像官方的名字或图标 | 同意页以主机名为身份并突出显示；未验证应用不显示自带图标；已验证只来自签名清单 | D2、D3 |
| T9 | 说明文件在店主同意之后被换掉 | 同意提交快照摘要，授权码绑定快照；安装后只依据快照 | A4、A5 |
| T10 | 刷新令牌被盗 | 用一次即换；家族里任何已用掉的令牌再出现即作废整条令牌家族；只存哈希 | A5 |
| T11 | 借重用检测或自行撤销毁掉店主的数据 | 作废不是卸载；应用自行撤销只能 `retain`；立即删除只有店主能选 | A5、A6 |
| T12 | 应用越权：超出授予的范围，或读写别人的订阅与字段 | 同一条准入与权限检查；订阅与字段按安装归属过滤，路径里不带命名空间；应用 metafield 另要资源读权限 | A5、B1、C1 |
| T13 | 把事件引到别处 | 回调主机限于快照登记的主机；只投公网地址；重新配置取消排队中的投递 | B1 |
| T14 | 冒名接手遗留数据 | 命名空间在数据清除完之前只属于原 `client_id` | C1 |
| T15 | 抢注命名空间挡住正版应用 | 先到先得，同意页显示将占用的命名空间；店主卸载并删除数据即可释放。已知的残余风险 | C1 |
| T16 | 篡改或回放目录清单 | ed25519 验签、有效期、持久的 `sequence` 高水位；任何失败都退化为未验证 | D3 |
| T17 | 恶意图标（脚本化格式、解析漏洞） | 只收位图，解码后重新编码，`nosniff`；应用自带图标从不显示 | D3 |
| T18 | 从后台泄露会话或令牌给应用 | 只有新标签页跳转，`noopener noreferrer`，只带 `iss` 与 `store_id`；后台 Cookie 仅限后台主机 | D2 |
| T19 | 安装人离开后安装被悬空或被接管 | 安装跟店走；安装人只作审计；减权限与卸载只有现任店主能做 | A2、A5、D1 |
| T20 | 吵闹的应用耗尽准入或吵醒空闲的店 | 每集成与全店的配额、并发上限；应用页显示请求量；行为准则 | A5、D1、E1 |
| T21 | 卸载后令牌或订阅残留 | 卸载一个事务：令牌即拒、订阅全清、排队取消；约束拒绝已卸载却持有令牌的状态 | A2、A6 |
| T22 | 在引擎里绕过收费 | 引擎里没有可绕过的东西：收费检查只在应用自己的服务端 | 附录 A |
| T23 | 自托管实例冒充一家已付费的店（伪造 `store_id`） | 权益按 `(store_id, 发行方)` 绑定，应用核对自己完成授权的发行方与权益记录一致 | 附录 A |
| T24 | 事务内的外部调用拖住锁 | 说明文件、目录、投递都在事务外；卸载事务内零网络调用 | A3、A6、D3 |

## 16 与其他契约的关系

| 契约 | 各切片要并入的内容 |
|---|---|
| [public-admin-api.md](public-admin-api.md) | 应用令牌的准入、`/identity` 的两个字段、只认应用令牌的路由 |
| [application-events.md](application-events.md) | 应用自管订阅、`app.uninstalled` |
| [custom-data.md](custom-data.md) | `app_` 保留前缀、归属、卸载去留、`order` 类型 |
| [admin-host.md](admin-host.md) | 后台面新增的发现文档、同意页与两个令牌端点 |
| [merchant-admin.md](merchant-admin.md) | 迁移包登记新表 |

各切片按上表更新对应契约，扩展边界以 README 规则 9 为准。

---

## 附录 A　控制面侧契约草案：附加项权益

> **地位。**草案，供 Merqa Host 控制面（私库）与应用服务对齐。它不约束本仓库的任何代码：引擎不知道权益的存在。正式文本在控制面私库落定后，以那边为准，本附录改为指向它。

### A.1 边界

```
应用目录条目 ──► 控制面定价 ──► Host 店主在控制台加购 ──► 权益记录
                                                           ▲
店主在本店后台安装（§4）──► 应用服务拿到 (iss, store_id) ──┘ 应用服务查询
```

- 引擎：安装、令牌、API。不参与收费。
- 控制面：价格、订阅条目、权益记录、给应用服务的查询接口。
- 应用服务：每次干活前自查权益；没权益就自己停，并在自己的界面里说明。

安装与付费互不为前提：没付费也能装（应用会提示需要订阅），付了费还没装就什么也不发生。

### A.2 附加项权益表

`addon_entitlements`，每个 `(store_id, app)` 一行：

| 列 | 含义 |
|---|---|
| `store_id` | 店铺身份（引擎的 `store_identity`），与令牌应答里的相同 |
| `app` | 应用句柄，与目录条目的 `handle` 相同，例如 `hello_world` |
| `issuer` | 这家店的后台源。Host 店由控制面在开店时写入，不接受外部输入 |
| `account_id` | 付费账户 |
| `status` | `active`、`past_due`、`canceled` |
| `current_period_end` | 本期到期时间 |
| `grace_until` | 欠费宽限截止；`past_due` 期间在此之前仍算有权益 |
| `stripe_subscription_id`、`stripe_subscription_item_id`、`price_id` | 来源 |
| `revision`、`created_at`、`updated_at` | |

- 唯一键 `(store_id, app)`。没有行即没有权益。
- **有权益** = `status` 为 `active`，或为 `past_due` 且现在早于 `grace_until`。
- 这张表只由 Stripe 事件驱动：先验签，再向 Stripe 回查订阅条目的权威状态，按回查结果在一个事务里写表；不直接信任事件正文。重复与乱序的事件得到相同结果。
- 店被销毁或订阅整体取消：该店所有行置为 `canceled`，保留用于对账。

另有一张定价表 `addon_prices`：`app`、Stripe 价格、币种、周期、是否在售。目录条目里的 `pricing_note` 只是给店主看的说明，真实价格以这张表为准。

### A.3 给应用服务的内部查询接口

`GET /internal/v1/entitlements?store_id=<uuid>&app=<handle>`

```json
{
  "store_id": "5f0c…",
  "app": "hello_world",
  "issuer": "https://admin.example.com",
  "entitled": true,
  "status": "active",
  "current_period_end": "2027-01-11T00:00:00Z",
  "grace_until": null,
  "checked_at": "2026-12-11T08:00:00Z"
}
```

- 没有行：200，`entitled: false`，`status: "none"`，`issuer: null`。不用 404，调用方不必区分「没买」与「查错了」。
- **调用方认证。**每个应用服务一份服务凭据，只在私网可达。凭据绑定它可以查询的 `app`：hello world 的服务只能查 `app=hello_world`，查别的返回 403。
- **不能枚举。**必须同时给出 `store_id` 与 `app`；没有列表接口，没有按账户或邮箱的查询。应答不含账户、邮箱、价格或支付信息。
- **只读。**这个接口不改变任何状态。
- 限流按调用方计。

**应用服务的用法。**

1. 每次同步或对外动作之前查一次，结果按 `(store_id, app)` 缓存：有权益的最多 1 小时，没权益的最多 5 分钟（刚加购的店不该等一小时）。
2. **核对发行方。**应答里的 `issuer` 必须等于应用完成授权时对着的那个 `iss`。不等就当作没有权益。这一条挡住的是：一台被改过的自托管实例在令牌应答里谎报一家已付费 Host 店的 `store_id`。应用的服务器是对着真实的 `iss` 完成兑换的，冒充者改不了这一点。
3. 控制面查不通：沿用最近一次成功的结果，最长 24 小时；之后按没有权益处理。
4. 没有权益：停止同步与对外动作，保留安装与自己的配置 14 天，在自己的界面里说明如何恢复；不卸载，不调用撤销端点。

### A.4 流程：目录条目 → 定价 → Host 店在控制台加购

1. **上架。**Merqa 在目录清单里加一条（`client_id`、`handle`、名称、`pricing_note`），签名发布（§10）。同时在控制面 `addon_prices` 里为这个 `handle` 配好 Stripe 价格。两者以 `handle` 对应。
2. **加购。**Host 店主在控制台的「附加项」里看到这个应用与价格，点加购。控制面在这家店**已有的** Stripe 订阅上加一个价格条目（按比例计费），不另开订阅。
3. **生效。**Stripe 事件到达，控制面验签、回查、写入权益行，`issuer` 取自这家店的开店记录。
4. **安装。**控制台给出「去后台安装」的链接，指向这家店后台的 `/settings/apps?client_id=…`。后台按 §11 打开未安装应用的 app_url，应用按 §13 核对发现文档并自己发起授权。店主仍要在本店的同意页上亲自同意：控制面不能替店主安装，也拿不到任何令牌。
5. **使用。**应用兑换到令牌后拿 `(store_id, app)` 查权益，核对发行方，开始服务。
6. **续费。**条目随主订阅续期，事件更新 `current_period_end`。
7. **欠费。**主订阅扣款失败：`past_due`，`grace_until` 为 7 天后；宽限期内应用照常，过期后应用自停。
8. **取消。**店主在控制台移除附加项：条目在本期末结束，届时 `canceled`。安装不受影响，店主想清掉应用就在后台卸载。
9. **先装后买**也成立：应用发现没有权益，在自己的界面里给出控制台加购页的链接。

### A.5 自托管店

权益的键是 `(store_id, issuer)`，对自托管店同样成立，但第一版不提供自托管店的购买入口。以后要做时：商家在 Merqa 账户门户买一份独立订阅，再走一遍 §4 的授权把 `(store_id, iss)` 绑到这份订阅上，一份订阅绑一家店。引擎一侧不需要任何改动。

### A.6 控制面一侧的验收（H1）

- Stripe 沙箱里走通加购、续费、欠费、宽限到期、取消，每一步权益表与查询接口的结果一致。
- 重复与乱序的 Stripe 事件不产生错误状态。
- 没买的 `store_id` 得到 `entitled: false`；服务凭据查不属于它的 `app` 得到 403；没有任何接口能列出店铺。
- 一个 `(store_id, app)` 只有一行；同一家店重复加购不产生第二个条目。
- 发行方不符的查询结果被应用当作无权益（与 hello world 应用联调）。

### A.7 付费 hello world 应用

第一个自营应用，用来把整条链打通，本身不解决业务问题。它在仓库外（与以后的连接器同一私库）。

- 说明文件：`handle` 为 `hello_world`，申请 `orders.read`，登记一个回调主机与 `app_url`。
- 安装后：订阅 `order.created`；收到事件后回读订单，在订单上写一个 `app_hello_world.greeting`；`app_url` 页面显示「Hello，<店铺名>」与最近一次事件的时间。
- 每次动作前查权益。没有权益时页面显示「需要订阅」与加购链接，不读不写。
- 遵守 §13：店铺没有事件时零请求。

它的验收就是全链验收：目录里看得到并显示已验证 → 控制台加购 → 后台同意安装 → 收到签名事件 → 回读并写入应用 metafield → 刷新令牌 → 取消附加项后自停 → 卸载后 401 且收到 `app.uninstalled`。
