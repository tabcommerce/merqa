# services/jobs

Jobs 从 PostgreSQL 的店铺主档生成商品 Feed、投递通知、处理支付出站事件，并运行媒体、主题和数据保留任务。

任务在 `internal/bootstrap/jobs.go` 注册，River 使用同一 PostgreSQL 实例。作业只读写本实例的店铺库。外部事件与支付请求中的店铺身份通过 `public.store_identity` 核对。

```bash
cp .env.example .env          # SEALING_KEY 用 services/api/.env 里同一把
GOFLAGS=-trimpath go run ./cmd/worker
```

Jobs 的 PostgreSQL 池默认 4 条连接。`POSTGRES_STATEMENT_TIMEOUT` 默认 12 分钟，覆盖 Feed 遍历前的全店选择，以及审计和数据保留期的 10 分钟任务预算。事件清理单次最多 1,000 条、任务上限 30 秒，主题 GC 自身限制 20 秒。`POSTGRES_LOCK_TIMEOUT` 默认 10 秒，`POSTGRES_IDLE_IN_TRANSACTION_TIMEOUT` 默认 60 秒。三项均接受 Go duration，传 0 沿用服务端设置，DSN 中同名设置优先。事务外的发布锁和 LISTEN 属于会话，可以跨过事务空闲超时。文件 GC 在事务外删除字节，复用写方的 advisory lock 保护引用。Jobs 将数据库锁超时、空闲事务终止和语句取消记录为平台日志，保留原店铺健康状态。逐事务审计与回退步骤见 [S3 计划](../../docs/plan/2026-12-03-event-consumer-isolation.md)。

## 周期任务（计划 M1f）

- **调度**（`internal/modules/schedule`）：River 0.51.1 的周期任务与唯一活动作业，全部复用平台 PostgreSQL。旧 `job_schedules` 调度实现与未使用的运维提前唤醒 `Wake` 已删除；平台 API 侧仅通知邮件（`services/api/internal/modules/notifications/service.go`）插入 River；作业执行、重试、救援和清理由 River 负责。每个周期任务在自身 `Timeout` 内运行并向 River 上报 `Timeout + 1m`，River 的 `RescueStuckJobsAfter` 固定为 2 分钟常量，因此崩溃后任务在 `max(2m, Timeout + 1m)` 后即被救援，不被最长任务拖累。
- **通知**。Watermill 消费组把通知事件与 River 作业在同一事务落库。Worker 读取原生订单及行项目，渲染模板，并使用店铺已验证的 SMTP 或 Resend 配置投递。无法确认的投递记录为 `unknown`。
- **事件维护**。定期清理 Watermill 中所有消费者已确认且超过 7 天的消息，每次最多 1,000 条。
- **事件消费者与隔离表**（`internal/modules/eventquarantine`）：消费组共用一个订阅循环，每次调用 `Consume` 受 45 秒 `HandleTimeout` 约束（低于 `platformdb.DefaultIdleInTransactionTimeout` 60 秒），超时按瞬时失败重试而不隔离。消费组的日志是有序的，一条不确认的事件会挡住后面所有店铺的事件，所以永远处理不了的事件（载荷解码失败，由消费者用 `eventquarantine.Malformed` 标明；本组写入被 PostgreSQL 以数据异常 22 或完整性约束 23 拒绝）写进 `event_quarantine`（消费组、事件 ID、店铺、类别、截断的错误、载荷 SHA-256，不存载荷）后确认，同一事件只记一次；其他错误（连接、超时、序列化、关停、未分类）不确认、按 Watermill 的 1 秒间隔重试。Watermill SQL v4.1.5 默认 30 秒的 AckDeadline 覆盖本轮全部重发，到期后结束事务、从已确认的游标再读。其他组读取后发事件可能延迟一轮。连续 10 次隔离之间没有成功时，本进程停止隔离、改回重试（日志字段 `quarantine_suspended=true`）。每次隔离记一条 `level=ERROR msg="event quarantined"`；`event_quarantine_retention` 每小时删除 30 天前的行，并按消费组记 `level=WARN msg="event quarantine"`（`consumer`、`count`）。重放（`replay.go`，运营在 Ops 控制台发起，计划 `docs/plan/2026-11-27-app-endpoint-limit-quarantine-replay.md`）：API 插入 River 任务 `event_replay`（队列 `event_replay`，每进程 2 个 worker，按消费组加事件 ID 唯一）；`Replayer` 以 `FOR UPDATE SKIP LOCKED` 锁住隔离行，从事件日志读回原消息（`eventbus.Messages`），不在日志里（`not_in_log`）或摘要不符（`digest_mismatch`）就不运行；`notifications` 已处理过同一资源更新的邮件事件时拒绝（`superseded`）；否则在同一进程里运行该消费组的 `Consume`：成功删除隔离行，确定性失败保留并写入新的类别与错误（`failed`），其他失败记 `retry_later`。每次重放记一条 `level=INFO msg="event replayed"`（`consumer`、`event_id`、`scope`、`outcome`、`staff_id`）。
- **App 事件投递的公平性**（`internal/modules/appdelivery/sweep.go`）：`application_events` 与 `app_events` 按 (店铺, App) 对的键序轮流认领，每对每轮最多 2 条（`PerPair`），一批最多 `2 × 并发` 条；游标在进程内跨任务保留。一次任务在 45 秒内（`Budget`）循环认领与发送，直到没有到期投递，所以一家店的积压或一个挂起的端点每轮最多占 2 个位置、最多拖慢其他对一次发送子超时（生产客户端 5–10 秒，上限 15 秒）。结果在不受任务期限影响的上下文里写入；预算小于第一次重试的 1 分钟和 2 分钟租约，同一次任务不会再认领自己认领过的行。认领语句在加锁那一层重复到期条件，两个副本同时认领也不会重复发送。端点主机的上限（计划 `docs/plan/2026-11-27-app-endpoint-limit-quarantine-replay.md`）：一次发送在超时内没有应答（`Outcome.TimedOut`），本次任务就不再向这个主机发送：本批里还没开始的、属于它的投递原样交还（状态、租约与尝试次数恢复到认领前，本批结束后一条 `ReleaseAppDeliveries`），它的 App（目标）不再参与本次任务后面的认领，下一次任务重新试。所以一个装在很多店铺的 App 端点挂起时，每次任务只花一次发送超时，被跳过的投递不计尝试。认领按对内从旧到新返回，并跳过有投递正在发送（租约未到期）的对；跳过以目标为单位，一个对里较新的投递不会在较旧的被跳过时发出。任务期限到时已认领未开始的行也原样交还。

- **店铺遍历**。`storejobs` 为本地作业提供限流、独立超时、失败退避和状态记录。退出流程中的店铺停止接收新遍历。

## 商家媒体的私有暂存

Jobs 的 `merchant_media_publish` 每 5 秒认领一个上传，校验 PDF 或重新编码位图，并批量确认暂存对象的回收。为每个 `MEDIA_R2_STAGING_` 和 `MEDIA_R2_PUBLIC_` 前缀分别提供 `ENDPOINT`、`BUCKET`、`ACCESS_KEY_ID`、`SECRET_ACCESS_KEY`。`MEDIA_PDF_VALIDATOR` 指向 qpdf 12.4.2，`MEDIA_RASTER_TOOL` 指向支持 JPEG、PNG、WebP、GIF 和 AVIF 编解码的 ImageMagick 7.1.2-36，两者均使用绝对路径。暂存桶的 S3 端点须与 API 签发使用的配置一致。所有变量均为空时关闭任务。部分配置、桶名相同、工具版本或编解码能力不匹配时拒绝启动。

暂存桶保持私有并给 Jobs 读取、列表和删除权限。Jobs 可以写入、列表和删除公共桶的对象，使用独立媒体域名提供只读下载。ImageMagick 使用 Jobs 提供的独立安全策略，安装包不能有额外生效的策略文件。生产运行器应直接 `exec` 工具，并为解析进程限制地址空间和 CPU 时间。用与 Jobs 相同的工具运行 `go test ./internal/modules/mediapublish`，验证格式、资源限制与回收。部署验收进度见 [L3a 实施计划](../../docs/plan/2026-11-20-launch-l3a-private-media-staging.md)。

`merchant_media_control` 初始化店铺媒体状态和容量台账。发布成功后，同一事务登记 `commerce.media_files` 并结算预留容量。

## Meta Conversions API

`metaconversions` 投递商家自己的 Meta Conversions API 事件（购买与浏览、购物事件），用商家的数据集令牌，可选 `META_GRAPH_VERSION`；见 [customer-events.md](../../packages/contracts/customer-events.md)。

Google 与 Meta 推送渠道（`merchant_sync`、`meta_catalog_sync`）已删除（`docs/plan/2026-11-30-product-feeds-1-push-removal.md`）；部署里遗留的 `GOOGLE_OAUTH_CLIENT_ID`、`GOOGLE_OAUTH_CLIENT_SECRET`、`JOB_MERCHANT_SYNC_INTERVAL`、`META_APP_ID`、`META_APP_SECRET`、`JOB_META_SYNC_INTERVAL` 被忽略，可以删除。

## Markets（E2）

Markets 使用店铺自己的市场配置和汇率文档。

### 平台自动汇率

`market_fx` 按小时读取采用自动汇率的市场，获取 Frankfurter USD 日报价并按文档版本写回 PostgreSQL。失败保留旧汇率及失败原因。超过七天、未来日期、缺少币种或既有汇率跳变超过 20% 的报价被拒绝。

## Store exit reconciliation

Store exit completes the pending request, clears session buffers and records the audit event in one transaction. Explicit archive requests use the native export and restore path.

`merqa-server store export --out store.zip` 将 v14 离线逻辑成员与媒体分卷写入新文件。清单保存店铺身份、成员大小和 SHA-256，`manifest.mac` 使用当前 `SEALING_KEY` 验证清单。`merqa-server store restore --in store.zip` 读取同一把密钥，使用维护角色的 `POSTGRES_DSN`，并校验已设置的 `MERQA_STORE_ID`。恢复目标是完成迁移的空库。恢复的私有对象写入输入包旁的新目录 `store.zip.objects/`。

## 自有统计投递

`session_delivery` 将已结算的 session_buffer 数据写入 PostgreSQL 统计桶，持久化投递结果后释放缓冲。

## Review invitations

The hourly review sweep reads completed native orders, excludes refunded quantities and reviewed products, and checks the installed Reviews app and invitation policy. Up to five pages of 50 orders are processed per store. The worker signs order-bound links and uses the store’s verified email provider.

A store-scoped claim reserves each operation before sending. An existing one-click opt-out suppresses the invitation. A temporary pre-acceptance failure may retry. An ambiguous send remains unknown.

## Theme development cleanup

Core `theme_gc` runs every minute under the existing PostgreSQL scheduler, with a 30-second lease and 20-second run deadline. Set `ASSETS_DIR` to the same shared directory as API/Storefront; without it, metadata expires but bytes and staging remain pending. Batches handle at most 100 metadata identities, 100 legacy asset deletions, 1,000 asset directory entries and 100 staging traversal steps. Streaming cursors close at worker shutdown and restart safely. Grace starts at the first observation without a reference and resets when any writer attaches that hash; deletion waits 48 hours. The global body advisory lock serializes reference changes against collection. Private content generations are claimed in pages until the deadline or an empty page. A failed deletion remains retiring and is skipped for the rest of the run. Errors retain candidates and retry next minute. Logs contain only operational identifiers and error classes, never theme or Woo content.

History retains the latest 50 revisions plus live, preview, active upload and current/previous publication holders. Operation receipts remain 30 days. See [theme operations](../../docs/ops/theme-development.md) for activation, shutdown and recovery. `TestThemeDevelopmentGarbageCollection` covers real PostgreSQL retention and injected object failures.

## Scheduled theme publication

Scheduled theme publication checks the saved intent under the store lock, swaps publication pins, writes a receipt and finishes the schedule atomically.

## App platform tasks

> **Decided for removal (2026-12-10), not yet implemented.** The app platform is being removed ([decision record](../../docs/product/2026-12-10-ghost-form-architecture-decision.md)). Only event delivery to owner-configured custom webhooks stays, as part of the integrations base (roadmap §7A, G1 and G8). This README still describes the running code; do not add features, tests or compatibility shims here.

Contract: `packages/contracts/apps.md`. The API changes an installation in the owner's transaction and returns; two periodic tasks (`internal/modules/apps`, registered in `internal/bootstrap/apps.go`, every 15 seconds) finish the rest in bounded rounds. Neither holds a lock or a lease across an outside call, and every outcome is written only if the installation or delivery is still at the revision, state and attempt that was taken, so a worker that dies and a command that became stale change nothing.

- `app_reconcile`:
  - An installation nobody authorized within 30 minutes becomes `install_failed`. If an earlier revision may have left a subscription in Woo (the owner installed again over an unfinished cleanup), its removal is scheduled.
  - About once a minute it looks at every installation: an installation belongs to the store, not to the owner who installed it, so it outlives that owner; one whose store is leaving is ended the way the API ends one at uninstall, with reason `store_exit`, the app told with `app.grant_revoked` and the end recorded in the store's activity; an installed one registered for another release than its app's current one becomes due; finished deliveries (31 days) and ended grants (90 days) are pruned.
  - Granted installations are reconciled against the release and local collection registry.
  - An `uninstalling` installation, and a failed one that may have left a subscription, has it removed, reading first (`/admin/applications/get`): what Woo does not have, or has already removed, needs no write. A connection whose key is being repaired (not verified) is a failure to retry, not a store without Woo. A store that left and was disconnected goes to `cleanup_failed` at once (nothing can be reached) and comes back when the API verifies its connection again; only a store with no connection is skipped. The removal is written at its own revision also over an older removal, so that an earlier registration still on its way is refused by Woo; "Woo has no such subscription" is accepted only 30 seconds after the installation last changed.
  - Each attempt is counted when the row is taken and the next one pushed out (15 s doubling to 10 min). After 6 attempts a registration becomes `install_failed` at a new revision (its grant and access tokens end, after the row lock the API issues tokens under, and a later round removes what may have reached Woo); a removal becomes `cleanup_failed`, which an operator sends back from the ops console; an installed store that could not be brought to the current release stays installed on what it has and is tried again once an hour.
  - What a store's site answers is cleaned before it is stored, and a problem with one installation does not stop the round for the others.
  - Collection declarations and their revision are reconciled against the native registry.
- `app_events` delivers `app.uninstalled` and `app.grant_revoked` to the app's event endpoint: identity only, signed with the secret of the revision the app was granted (`packages/go/platform/appevents`), public HTTPS without redirects (`publichttp`; loopback HTTP only in development). 2xx accepts; no answer, 408, 429 and 5xx retry after 1 min, 5 min, 30 min, 2 h, 6 h; anything else, the sixth attempt and the 24-hour deadline end it as `failed`. A send whose worker died is found again when its 2-minute lease is over. An announcement about an earlier revision is cancelled, not sent, once the app is granted again.

Deliveries are claimed in turns over (store, app) pairs, at most two per pair per turn, repeating turns for up to 45 seconds a run; an endpoint host that does not answer in time is left for the next run without counting attempts (see "App 事件投递的公平性" above).

Run `GOFLAGS=-trimpath go test ./internal/modules/apps` for the PostgreSQL and application endpoint integration tests.

### Product feeds

`product_feeds` runs under a 12-minute sweep timeout (`feeds.SweepTimeout`, 10 minutes per store), listing due stores least-recently-visited first via `store_job_status` so an interrupted sweep resumes with unvisited stores next tick. API and Jobs must use the same private THEME_OBJECT_R2_* bucket, or mount the same private THEME_OBJECT_DIR on both processes in directory deployments. Grant access to feeds/. Set FEEDS_PUBLIC_ORIGIN on API to the HTTPS origin of the dedicated feeds host. Its vhost forwards only /f/ to API and redacts path and query from access and error logs. See [the feed contract](../../packages/contracts/product-feeds.md).

### Sweep cadence

Each store visit has its own timeout. Slow visits are deferred behind ready peers during subsequent batches.

The Feed sweep retries failed stores after 2, 4, 8, then 15 minutes from completion. One success clears the delay. A single transient failure may therefore wait less than three minutes for a retry on a healthy one-minute scheduler. Busy copy slots, platform staging/object-storage failures and PostgreSQL session timeouts do not increment the streak. When an already-running sweep or a backlog outlasts a tick, the next available run supplies the retry.

The P4 outbox sends internal refund rechecks to `JOBS_PAYMENTS_ADDRESS` (numeric loopback and port, default `127.0.0.1:8094`). Set it to the payments listener; do not expose the path in a reverse proxy. Jobs needs no payment sealing key, permanent bearer or provider credential. A missed reply retries the original committed fact; a successful HTTP reply without the payment process's durable result also retries.

After correcting the cause of a `payment outbox fact quarantined` alert, an operator can run `payment-outbox-redrive STORE_UUID EVENT_UUID SHA256` (`cmd/payment-outbox-redrive`) with the Jobs role's `POSTGRES_DSN` in the environment. Use `store_id`, `event_id` and `digest` from that alert. It makes just that quarantined fact due for normal dispatch; it does not edit the fact, deliver it or call payments. A different reference or an already re-driven fact reports `no matching quarantined fact`. If the cause remains, the worker quarantines it again.

### Native Meta Purchase delivery

The producer commits a private row in `commerce.order_operation_receipts` for the
paid order and emits `order.conversion`. The event contains only its UUID, store
UUID, time and an order resource with the decimal order ID. The receipt uses
the same store and order, the event UUID as `intent_key`, action
`order.conversion` and status `completed`. Its JSON response carries the
checkout snapshot: boolean `marketing_consent`, canonical `event_source_url`
and `user_data` with the shopper's real `client_user_agent` and at least one
allowed matching field. Supply normalized SHA-256 digests for hashed contact
fields. Jobs reads payment time, value and currency from `commerce.orders`
and reads product, variant, quantity and unit price from `commerce.order_lines`.
Missing consent or matching context skips the delivery. Keep shopper data out
of event envelopes and delivery rows.

Storefront is the producer (`modules/cart/order.go`). Consent is evaluated once,
at placement: with the shopper's marketing consent, a browser user agent of at
most 512 bytes, conversions enabled and one valid matching field it writes the
receipt in the order's transaction; otherwise it writes nothing, so nothing can
be sent later. An order paid as it is placed gets status `completed` and its
event in that same transaction. An order paid later gets status `pending` and
no event: the code that records the order's first paid transition sets that
receipt to `completed` (`WHERE status='pending'`, so it happens once) and, in
the same transaction, publishes `order.conversion` with the receipt's
`intent_key` as the event UUID. A `pending` receipt is never delivered.

### Payment executor contract

Payments gives Jobs a one-use loopback permit bound to the exact checkout request,
store, command UUID and active lease. The native executor must commit the order,
stock effects and a single `commerce.order_operation_receipts` row together.
Use the command UUID as `intent_key`, the native order ID as `order_id`,
`checkout.<operation>` as `action`, `completed` as `status`, and the serialized
`CheckoutWitness` as `response`. Its command, order and version identify the
committed transition. The order's checkout UUID must match the checkout command.
Prepare and renew need the actual reservation, expiry and native line IDs.
Settlement needs the actual paid or accepted state and stock deduction. Release
and failed settlement need the committed reservation release. Replays use the
same identity without repeating any inventory movement.

The relay returns 200 with the recorded witness, 503 for absent or stale proof,
403 for an invalid or expired permit and 400 for malformed input. The executor,
including stock reservation and settlement, belongs to the native checkout and
payment-ledger integration.

Refund and dispute work must supply the original checkout ID, funds reference
and expected native version under an active event/digest/wake lease. Jobs verifies
the order version, applies each operation once and persists the resulting
witness and timeline in PostgreSQL. Payments authorizes each new hold write and
rotates the wake credential. The ledger must allocate and attest native versions
independently of Woo credentials. Native fulfillment publication must replace
the pairing checks in `checkout_fulfillment_source` and
`record_checkout_fulfillment` with store, checkout, order, capture, lease and
native completion evidence before publishing an idempotent fulfillment event.

## 评价媒体

评价照片限 5 MiB、单边 8192 像素、总计 16 Mi 像素。JPEG 和 PNG 由 Go 重新编码。静态 WebP 去掉附加块后，使用支持 WebP 的 ImageMagick 7 `magick` 或 ImageMagick 6 `convert` 重新编码并清除元数据。编码限时 20 秒，像素缓存限 256 MiB，禁用内存映射和磁盘缓存。Linux 还必须有 `prlimit`，将整个编码进程的地址空间限制为 1 GiB。macOS 直接调用 ImageMagick，没有这层进程地址空间上限。

视频限 20 MiB、60 秒，只允许一个视频轨和至多一个音频轨。Go 在 20 秒预算内检查容器、轨道、帧头和时间表，保留原始字节，不做完整解码或转码。支持单个媒体数据区的非分片 MP4（H.264 avc1，单个常速剪辑或无剪辑）与 WebM（VP8 / VP9，Opus 或 Vorbis 音频）。无法核验的结构（例如外部引用、参数集切换、WebM 分帧打包、VP9 多帧索引）按无效媒体拒绝。校验通过不保证每一帧都可播放。

主题预览遵循 [admin-host.md](../../packages/contracts/admin-host.md)。自托管默认 `PREVIEW_ORIGIN=https://shop.example:9443` 与 `MERQA_PREVIEW_LISTEN_ADDR=:9443`，或单独配置精确子域。仅通配模式同时设置 `PREVIEW_DOMAIN` 和带 `{token}` 的模板。
