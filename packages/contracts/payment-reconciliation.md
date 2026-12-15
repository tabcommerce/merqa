# 支付对账

支付进程按商户账户、模式和提供方读取最近七天的捕获、退款和暂扣记录。时间窗左闭右开，Stripe 留一小时，PayPal 留三小时。Stripe 捕获使用 PaymentIntent ID，退款使用退款 ID。比较最小货币单位的总额、币种和资金状态。分页不完整或响应无法解析时整次读取失败。

流水独有、账本独有、金额、币种、状态差异分别记作 missing_in_ledger、missing_at_provider、amount、currency、status。差异首次出现时通知店主并计入 merqa_payment_reconciliation_findings。店主可以确认差异，重跑时在同一时间窗内已经消失的差异自动关闭。告警不包含支付密钥或原始流水。中断后以持久化窗口重试，对账只读交易账本。

店主后台通过 `POST /api/v1/payment-reconciliation/runs` 将已配置账户加入待执行队列，`GET /api/v1/payment-reconciliation/findings?after=<id>` 按 ID 升序每页取 100 条，`POST /api/v1/payment-reconciliation/findings/{id}/acknowledge` 确认。支付与 Jobs 进程各自在启动和到期定时器巡检时读取已提交的任务。默认关闭的[引擎内部监听口](engine-metrics.md) 的 `GET /metrics` 输出累计差异记录数，Host 可以对增量告警。Jobs 通过商家已验证的邮件配置发给当前店主。

Stripe 的比较金额取展开的原始支付或退款对象，以交易币种计价。PayPal 从 transaction search 取卖方收款和退款，从 disputes API 取对应账本的争议案件 ID。捕获和退款比较金额、币种和状态。账本中的暂扣只存案件 ID 和决议，按这两个事实核对；仅在账本出现的案件沿用原捕获的记录时间。对账失败不结算本次窗口中的差异。

账户凭据需具备 Stripe 的余额交易及原始对象读取权限，或 PayPal 的交易搜索与卖方争议读取权限。超过分页预算、页游标不前进或参考号有歧义时将本次运行记为失败。运行记录同时保留可供诊断的标准原因，日志只给出提供方、运行 ID 和计数。

同一时间窗内，提供方重复引用记为一条 duplicate_at_provider，其他引用继续比对。每次失败记为一条 run_failed，触发店主通知并计入同一指标。连续失败按 1、2、4、8、16、24 小时退避，上限 24 小时，成功后恢复每日对账。
