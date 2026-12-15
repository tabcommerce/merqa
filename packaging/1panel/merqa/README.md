## 产品介绍

Merqa 在一个实例内运行一家店铺，使用私有 PostgreSQL 18 和商家自己的支付账户。先将本版本的镜像装入本地 Docker 并标记为 `merqa:local`。安装钩子需要宿主机 Node.js 和 Docker Compose。反向代理使用 HTTPS 并保留 Host，请代理到表单中填写的回环端口。首次创建店主需要安装目录 `private/.env` 中的 `ADMIN_SETUP_TOKEN`。备份时一并保存这个文件和资产卷。

Add an HTTPS site on the shop name at port 9443 and reverse proxy it to the preview loopback port (9080 by default), preserving Host including :9443. Disable caching and URL logging on this site.
