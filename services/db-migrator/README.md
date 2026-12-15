# services/db-migrator

把 `db/migrations` 应用到 `POSTGRES_DSN`（golang-migrate，pgx v5 驱动）。

```bash
cp .env.example .env
go run ./cmd up
go run ./cmd roles
go run ./cmd down 1
go run ./cmd force 97
go run ./cmd version
go run ./cmd check-down 1
```

`check-down` 只读地报告回滚若干步是否丢数据（每个迁移的结论写在 `internal/bootstrap/reversibility.json`，随迁移手写，不从 SQL 推断），输出与退出码见 `db/README.md`「Rolling a version back」。新增迁移时在该文件里补一条。

`MIGRATIONS_DIR` 默认 `../../db/migrations`（相对本目录）。

## 服务角色的授权（`DB_ROLES`）

线上各服务用非属主的登录角色连接，权限写在 `db/roles/*.sql`。授权按表和列写，迁移新增的表、列、触发器写到的表和序列在重新授权之前对运行中的服务是拒绝的，所以授权由迁移器负责：`DB_ROLES` 写“授权文件名=角色名”，例如 `storefront=pw_storefront,api=pw_api,jobs=pw_jobs`；`up` 在迁移、事件日志与 River 的表都就绪之后，对每个角色在一个事务里先收回它在本 schema 的表、视图、序列上的全部权限，再执行它的授权文件。线上权限因此始终等于文件：新对象随迁移一起授权，文件里删掉的授权也会从库里收回。`roles` 只做授权这一步（新建角色或改了授权文件之后用）。

- 角色必须已存在（建登录角色、设口令是运维的事），并且确实是最小权限角色：有 SUPERUSER、CREATEDB、CREATEROLE、REPLICATION、BYPASSRLS 之一，是别的角色的成员，或拥有表、函数、schema、库的，迁移器拒绝授权并报错。
- `DB_ROLES` 未设置（开发环境，服务用属主连接）时不碰任何角色。写错格式在迁移开始之前就报错。
- `ROLES_DIR` 默认是 `MIGRATIONS_DIR` 旁边的 `roles`。发布时要把 `db/roles` 与 `db/migrations` 一起放到主机上。
- 同一步还会删除被中断的 `REINDEX INDEX CONCURRENTLY` 留下的无效 `_ccnew` 索引（River 每天给 `river_job` 重建索引，重建途中停掉 Jobs 就会留下；Jobs 的角色不是属主，删不掉也绕不过去）。库里有正在执行的 REINDEX 时这一步什么都不删，留给下一次。

## 测试库（`cmd/testdb`）

`pnpm test:db`（即 `go run ./services/db-migrator/cmd/testdb [up|status|down]`，在仓库或 worktree 根目录运行）管理本工作区的内嵌 PostgreSQL 18：`up` 在它没运行时启动（`github.com/fergusstrange/embedded-postgres`，二进制每台机器下载一次，缓存在 `~/.embedded-postgres-go`），数据放在被忽略的 `tmp/pgtest/data`，端口是回环上的空闲端口（下次优先沿用），关闭 fsync 与 full-page writes；然后用本迁移器迁移 `projectw_test`，把连接串写进 `tmp/pgtest/dsn` 并打印。服务器跑完不停，`pgtest` 的 schema 槽位保持预热；`down` 停止，数据留到下次 `up`。同一工作区的命令用 `tmp/pgtest/lock` 串行。`pnpm verify` 与 `pnpm db:migrate`（未设 `PROJECTW_TEST_DSN` 时）都先执行 `up`。日志在 `tmp/pgtest/postgres.log`。

`up` 只有在测试库的迁移版本和当前 `db/migrations` 一致、未标记为 dirty、且库内记录的 up 迁移摘要（文件名和内容）也一致时才复用它。否则仅重新创建内嵌 `projectw_test`（其中的测试数据和 schema 槽位会清空），迁移成功后记录摘要；旧版未记录摘要的库也会重建一次。切换提交后运行一次 `pnpm test:db` 即可，无需手动回滚或清理 `tmp/pgtest`。显式 `PROJECTW_TEST_DSN` 不由 `testdb` 管理。

以 root 调用时，`testdb` 在启动、迁移和停止前降权：新建的 `tmp/pgtest` 交给 `nobody`，已有非 root 属主时沿用该账户。二进制缓存改用 `tmp/pgtest/cache`，新建的 `tmp/pgtest/dsn` 保持可读。工作区路径须允许该账户遍历，迁移文件须可读。旧版失败若留下非空的 root 所有目录，先移走 `tmp/pgtest` 再重跑；命令不会递归改属主。

每条迁移语句等表锁最多 `MIGRATE_LOCK_TIMEOUT`（默认 `10s`，DSN 自带 `lock_timeout` 时以 DSN 为准），超时即失败，不会排在长查询后面挡住线上读写。`CREATE INDEX CONCURRENTLY` 要等更早的事务结束，同样受这个上限约束；库里有长事务时临时调大再跑。

非 `testdb` 管理的库在迁移失败后版本是 dirty：先按失败语句手工修好结构（并发建索引失败会留下 `INVALID` 索引，先 `DROP INDEX CONCURRENTLY` 它），再 `force <结构现在对应的版本>`，然后重跑 `up`。并发建索引的迁移每个文件只有一条语句：迁移器把单条语句放在事务外执行，多条语句会进同一个隐式事务。

已发布迁移的哈希冻结在 `db/migrations.sum`，`pnpm verify` 的 `scripts/ci/check-migrations.mjs` 拒绝修改已发布迁移、在冻结头之下补号或跳号；首次把新迁移应用到线上的发布里运行 `node scripts/ci/check-migrations.mjs --freeze` 冻结它们。
