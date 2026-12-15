# 计划验证契约

移植自 tab-promo `packages/contracts/verification`，脚本与语义保持一致；仓库路径改为本仓库（计划在 `docs/plan/`）。

`plan-gates.json` 是"改动路径 → 变更类 → 可执行验证门禁"的唯一来源。`verify:change` 对没有登记变更类的路径直接失败；新增顶层目录时先在这里登记。

登记的门禁都只读本检出：`repo-fast`、`plan-harness`、`openapi`。单店转向（2026-12）之前登记的外部 Woo 矩阵、线上演示与 v1/v2 影子比对门禁已删除；历史计划仍按其证据提交里的登记表校验，所以登记表仍接受 `sites` 字段，但不再预留任何站点。

## 计划契约

可执行的多任务计划内嵌一个 ```` ```json plan-contract ```` 代码块，记录：

- 发现改动用的 Git 基线（`base_ref`）；
- 计划拥有的源码路径（`scope_paths`）和变更类；
- 拥有的资源，以及所有已知入口（读写方、webhook、定时任务、重试、人工恢复）；
- 安全、正确性、活性不变式；
- 证明这些不变式的自动与人工验收用例；
- 每个自动用例绑定真实测试声明：Go `func TestX(`、Node `test('x'`，以及 Bridge 验收脚本里的 `$check('x', …)`（只认字面量名称）；
- 每个活性不变式的状态/解析器模型；
- 必需门禁、风险、收尾评审状态与证据路径。

`idle` 计划只校验结构；从 `implementing` 起才按 diff 检查范围、排除项和声明的变更类（本仓库对 tab-promo 版本的修正：tab-promo 没有登记过 `idle` 的契约计划，模板要求的 `idle` 状态在原校验器下必然失败）。范围内已经出现改动时，即使仍是 `idle`，推出的变更类和门禁也必须已声明。

相对不可变基线的每个改动文件都必须落在 `scope_paths` 里。共享脏工作区可以声明 `excluded_paths`，每项要有有界路径与理由，会写进证据，被排除的文件集合一变证据即失效。计划文件、证据文件与 UI 豁免清单是隐式排除的验证元数据。

新建或修改的计划包含手写前端时，在契约中声明 `"ui_plan": true`。`scope_paths` 直接声明 UI 目录 glob 仍算 UI 范围，不展开 glob；实际改动只认渲染文件（`.tsx`、`.jsx`、`.svelte`、`.vue`、`.css`、`.scss`）和应用的 `src/locales`、`web/src/locales` 或 `internal/app/ui/locales` 文案。普通 `.ts`、`.js` 契约接线不因在 web 包中而算 UI；导出的 API 类型和已登记的生成样式不计入。改动规则看 `base..landed_commit`，未落地时看范围内实际改动。

未修改的历史完成计划不追溯；其他既有计划只按 [一次性迁移清单](ui-plan-exemptions.json) 中的路径和契约指纹豁免。相对 `origin/main` 修改豁免计划后，如果它仍包含手写前端，同次变更必须明示 `ui_plan` 并删除其豁免；清单条目只可删除，不可新增或改写指纹。

计划的实现已经合入集成分支时，可以声明 `landed_commit`（完整 SHA）。范围审计总是使用冻结区间 `base..landed_commit`。新计划合入时加上 `"evidence_binding": "landed_tree"`：证据的 `git_head` 必须等于 `landed_commit`，源码指纹和验收测试从落地树读取，之后范围内的改动只作提示。没有此字段的计划按原来的来源核验：直接核验用工作区，批量历史核验用其选定的历史快照。两个 SHA 偶然相等也不改变旧证据的语义。

契约用嵌在 Markdown 里的 JSON，工具能直接解析，不需要第二套 YAML 或隐藏元数据文件。

## "已声明验证完成"契约

`completed` 表示计划声明的每项验证义务都有新鲜证据和收尾评审；不证明实现没有未声明的缺陷，也不证明状态与策略分组在语义上穷尽。

`origin/main` 上同一计划已 `completed` 或 `closure_review.status` 已 `passed` 时，冻结 `scope_paths` 和 `acceptance_cases`；确需修改时，把执行状态改回 `implementing`、收尾评审改回 `pending`，并在 `closure_review.notes` 说明重开的原因。重开必须先进入 `origin/main`，再继续验收或移除原契约。

`completed` 的计划必须：

1. 每个不变式至少有一个验收用例；
2. 每个自动用例的门禁、以及由范围内改动文件推出的每个门禁，都在 `required_gates` 里；
3. 没有未关闭的风险或待完成的人工验收；
4. 收尾评审已通过，写明评审人、说明和所评审的源码指纹；
5. 新鲜的 JSON 证据包含每个必需门禁的成功结果和用例到测试的精确绑定；
6. 源码指纹与每个范围内改动文件及自动验收测试文件一致。

证据把 `base_ref` 解析成不可变的 `base_commit`，之后分支移动不会悄悄扩大或缩小已验证的 diff。被删除的范围内文件以删除墓碑计入指纹。计划文档与生成的证据文件不计入指纹，更新状态或重新生成证据不会让源码证明失效。

## 验收与批准的归属

`manual` 只表示验收不在自动门禁里，不等于必须由用户执行或批准。agent 可以执行已授权的浏览器或其他人工检查，把实际步骤、结果和执行者写进用例的 `evidence`；用例保持 `manual`，工具辅助执行不把它变成自动门禁。需求点名了人工批准人或独立评审时，仍需要那个角色。

除非明确要求独立评审，实施的 agent 可以根据最终 diff 做收尾评审：在 `closure_review.reviewer` 写实际身份，在 `notes` 写评审范围与局限；不得把自评写成独立评审。

agent 实施并验证了缓解措施后，可以把风险标为 `mitigated`。残余风险只有在用户或指定的风险负责人授权后才能标为 `accepted`（含事先覆盖该风险的授权），并在 `mitigation` 字段写明授权来源、范围和残余风险。不得为了关闭计划而接受风险。接受风险不豁免必需门禁、验收用例或批准。

在规划相应验收用例时就写明需要的人工批准或独立评审（写在用例描述或收尾评审说明里）。不要仅因为用例是人工的、或 schema 要求填评审人，就额外加人工签字要求。

## 本仓库的门禁

| 门禁 | 命令 | 说明 |
|---|---|---|
| `repo-fast` | `pnpm verify` | 总是需要。含 harness 自测、Go 静态检查、Go vet/测试（平台库 Postgres 经 pgtest）、OpenAPI 漂移、前端测试/类型检查/构建 |
| `plan-harness` | `node --test scripts/ci/plan-harness.test.mjs` | 改了工作流、技能、CI 脚本时 |
| `openapi` | `pnpm openapi:check` | 改了 REST 契约或 `internal/http` |

## 命令

```bash
pnpm verify:change -- --base main
pnpm verify:change -- --base main --run
pnpm verify:plan -- docs/plan/<plan>.md
pnpm verify:plan -- docs/plan/<plan>.md --run
pnpm verify:plan -- docs/plan/<plan>.md --run --no-reuse   # 或 PLAN_GATES_NO_REUSE=1
```

正式门禁要求干净检出时，在尚未声明落地的计划上用 `--run --no-reuse --bind-head`。它用当前提交执行相同的 `landed_tree` 核验，运行前后包括计划元数据在内均须干净。它只生成证据，不修改计划或分支；只有该候选实际落地，才能将证据的 `landed_commit` 和 `evidence_binding: landed_tree` 写入收尾计划。

`verify:change` 默认只报告推出的门禁，`--run` 执行自动门禁。`verify:plan --run` 只在计划处于 `verification_complete` 时接受，执行门禁后写出计划配置的证据文件。门禁在工作区执行；声明 `landed_tree` 时，`HEAD` 必须是 `landed_commit`，计划范围和自动验收测试文件在运行前后都必须与落地树一致。人工用例不会被悄悄自动化，完成前必须在契约里带明确的通过状态和证据。

`verify:plan --run` 和 `verify:change --run` 只复用同一道门禁在相同输入下取得的完整通过记录。源码指纹取 Git 已跟踪文件的工作区内容；未跟踪的新源码不能取得或复用收据。依赖、工具版本、失效时间及计划元数据重查规则见[门禁结果复用](../../../docs/ai/test-harness.md#门禁结果复用)。已提交的历史完成证据仍用证据提交的登记表校验。证据里复用的门禁带 `reused: true`、`reuse_key`、`reused_at` 与 `reused_from`（原计划、调用命令、`git_head`、开始与结束时间），完成校验接受它，缺这些记录则拒绝。`--no-reuse` 或 `PLAN_GATES_NO_REUSE=1` 总是重跑。

每个登记的门禁都声明 `evidence_paths`；自动用例的测试文件必须匹配，命名的测试声明在 `implementation_complete` 之前必须存在。含活性不变式的计划必须声明 `state_models`：每个过渡或阻塞状态都要有解析器入口与验收证据，每个模型声明带证据的状态转移，每个非终态都要有与其解析模式匹配的出边，并且在图上能到达终态。`pnpm verify` 会发现并校验所有登记了契约的计划。

## 历史计划的发现

仓库级发现门禁按已提交的快照校验干净、已提交的计划：有证据时用证据提交，否则用计划的最后一次提交，这样不会把后来不相关的改动算到未完成的历史计划头上。它不会把未完成的计划标为完成，也不证明当前源码的验收。未跟踪或有改动的计划/证据元数据使用当前工作区并传播校验失败。直接 `verify:plan` 和每次 `--run` 都校验当前源码。
