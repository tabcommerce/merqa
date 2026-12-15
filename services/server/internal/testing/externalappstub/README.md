# 示例外部应用

跑在店外的最小应用：发布说明文件、从 `app_url` 进入、发起授权、兑换与刷新令牌、登记 Webhook、验签去重、回读、读写自己的元字段。开发者文档 [external-apps.md](../../../../../docs/api/external-apps.md) 的代码片段取自这里，端到端测试用它当应用一侧。状态只在内存里，重启后要重新授权。

```bash
APP_ENV=development go run -trimpath ./services/server/internal/testing/externalappstub/cmd/external-app-stub
```

- `client_id` 是 `http://localhost:4450/client.json`，页面在 `https://localhost:4451`（自签证书）。店铺也要以 `APP_ENV=development` 运行。两个进程都只绑回环；不设 `APP_ENV=development` 时只接受公网 HTTPS，并且必须给 `-public-url`。
- **换权限范围：**首页「Change permissions」列出上限内的每个范围，勾选后重新走一遍授权，同意页会标出增减。上限用 `-scopes` 改，改完重启。
- **刷新令牌重用：**首页「Simulate refresh token reuse」。店铺作废整条令牌家族，应用显示 `reauthorization_required`。
- **元字段：**首页「Open note」读写应用自己的一个字段 `note`（命名空间 `app_<handle>`），店主也可以在后台改。读到之后店铺里的值变了，应用不覆盖，提示重新核对。能选的资源类型随已授予的范围变化；店铺本身的 ID 是 0。
- **事件：**默认登记 `http://localhost:4450/webhooks/<id>`。店铺只在 `APP_ENV=development` 且 `client_id` 在回环地址上时接受它（契约 §2.3、§8），其余情况要用 `-public-url` 或 `-webhook-url` 给出公网 HTTPS。
- 测试里直接用 `New(Config{…})`、`Handler()`、`Run(ctx)`，再用 `Stores()`、`Get`、`Refresh`、`SimulateReuse`、`Note`、`SaveNote`、`Revoke` 驱动。
