# Merqa CDN 缓存与整店失效

Merqa 托管店面默认使用 Merqa CDN，所有店铺均适用。自托管可独立运行。未配置 MERQA_HOST_PURGE_URL 时，内容提交不写失效记录。

| 店面响应 | Cache-Control |
|---|---|
| 匿名可缓存页面，含路径区分的市场和语言 | public, max-age=0, s-maxage=3600, stale-while-revalidate=60 |
| 已知价格切换时刻 | 缩短共享有效期到切换前，不延长 stale 窗口 |
| 密码店、预览、账户、购物车、结账、会话或市场 Cookie、个性化响应 | private, no-store |
| 待投递超过 30 秒、投递失败或 dead | public, max-age=0, s-maxage=0, must-revalidate |

边缘须在缓存查找（含 stale 命中）前区分私有请求。源站的旁路头只能约束到源的请求。Host 在已有命中上执行访问限制并在全域名清除后恢复共享缓存。

## 提交与投递

商品、变体及价格、合集、页面、主题发布、市场与语言、密码开关、暂停与解锁的内容事务持久化整店失效事件。回滚无事件，恢复隔离期间暂停外发。

向 MERQA_HOST_PURGE_URL（完整 HTTPS 地址，对应 POST /engine/{slug}/purges）发送 application/json。例：

    {"event":"product-42-v7","revision":"7","scope":"shop"}

event 是稳定的 1–180 字节事件 ID。revision 是单调递增修订号的十进制字符串，scope 固定为 shop。使用本店 MERQA_HOST_EDGE_TOKEN 作为 Bearer 凭据及 HMAC-SHA256 密钥。X-Merqa-Time 为 Unix 秒十进制，X-Merqa-Signature 为对“时间戳文本、ASCII 点号、实际发送的 JSON 字节”计算出的 HMAC 小写十六进制。Host 校验时钟偏差在五分钟内。禁止跟随重定向。

重试复用事件 ID、修订与范围，并以投递时刻重新签名。2xx 表示 Host 已持久接收。409 表示同一事件的修订冲突，记录冲突并转 dead。网络故障与 5xx 按指数退避，达到八次尝试后转 dead。Host 按店及事件幂等清除所有域名与资源。
