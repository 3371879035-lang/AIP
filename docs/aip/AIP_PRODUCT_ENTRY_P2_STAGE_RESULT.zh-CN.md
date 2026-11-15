# AIP Product Entry P2 阶段结果

> 状态：P2 产品门禁已通过；全仓 4 个旧基础设施包受当前 Windows 环境阻塞  
> P1 稳定基线：`496a9aa3ec6eaba5818c9a502994128b39b3ed3c`  
> 范围：执行、动态验证、候选交付、显式应用和环境阻塞恢复；不包含 CLI/Desktop/ACP/Remote 旧入口迁移。

## 所有权结果

P2 没有引入第二套 Run、权限或交付状态机，生产决定仍由三个已有权威来源承担：

| 决定 | 唯一权威 | P2 变化 |
|---|---|---|
| Run / Attempt / Checkpoint | AIP Work Governor | 环境前提阻塞不计为实现失败，恢复后继续同一 Run |
| 产品权限 | AIP Authority Governor | 持久 Grant 保留交付应用权；Execution Engine 只消费排除源项目写入的同一 Grant 投影 |
| Evidence / Acceptance / Delivery | AIP Outcome Governor | Delivery 内增加逐文件应用事实，不新建独立交付状态机 |
| 用户可见含义 | AIP Presentation | 仍只投影 Run、Verification 和 Delivery 事实 |

Reasonix 来源实现只作为低层能力复用：Provider、Agent Loop、Tool Registry、Terminal/Bash、Plugin、Sandbox 和 `workspacelease`。它们不能直接确认 Delivery，不能把 Worker 的 `done` 转换成 AIP 完成，也不能扩大 Authority。

## 迁入与退出

| 能力 | P2 新 Owner | 被替代的责任 | 保留的成熟实现 |
|---|---|---|---|
| 密封候选验证 | Outcome `VerificationWorkspaceFactory` + `InspectionHarness` | 调用者自建验证目录、在候选上直接运行检查 | 已有 Candidate 安全遍历、Tool/Terminal/Sandbox |
| 候选变更集 | Work `CandidateChanges` | 调用者自行 diff/copy 候选树 | 已有认证基线与 Candidate seal |
| 源项目应用 | Outcome `ApplyManager` | 外部脚本或 UI 直接覆盖源项目并猜测“已交付” | `workspacelease`、`os.Root`、原子文件发布 |
| 环境前提 | Execution Fact + Work 恢复 | 任意 Provider/启动失败都消耗实现 Attempt | 已有 Engine 事件与 Run 连续性 |
| Windows 并行租约 | 已有 SessionLease 实现 | delete-pending 窗口被误报为权限错误 | 原有 Windows 文件锁，仅修正系统错误语义 |

P2 审计未发现 `cmd/aip` 或 `internal/aip` 依赖旧 Controller、Recovery Owner、CLI/Desktop 产品状态或整体 Reasonix Runtime。生产代码中唯一 `ConfirmDelivery` 调用者是 `ApplyManager`；其他出现仅为 Governor 定义和单元测试。P3 之前，旧 CLI/Desktop 还没有成为该产品主链的入口，因此不在本阶段声明为已退出。

## 关键行为

- Worker 在独立 Candidate 中工作；即使 `Auto` 或 `FullAccess` 的产品 Grant 允许 AIP 最终应用，Worker 仍不能用绝对路径直改源项目。
- 动态验证只在密封 Candidate 的一次性副本中运行，成功与不可用命令都保留真实 Tool/Process Boundary 事实，不改变 Candidate hash。
- Verification 不可用时，密封候选仍可作为带限制的 Delivery candidate；不会被冒充为 `verified`，也不会仅因验证器缺席就把 Run 改成实现失败。
- `apply_delivery` 必须指向同一 Conversation/Run 的当前 Delivery，依次检查认证基线、冲突、Authority、备份和逐项日志，全部成功后才确认 `delivered`。
- 同一源工作区的多个 Run 可并行产生 Candidate，仅在应用阶段串行；竞争的后一个 Delivery 记录冲突并保留源项目。
- Provider/执行器在任何 Tool Action、File Change 或 Worker Output 之前失败，被记录为环境前提；已经发生实际行动后的失败才进入实现失败和两次失败诊断路由。

## 默认模型调用变化

- Worker 执行没有新增固定模型调用。
- 既有独立 Inspection Harness 获得了动态 Tool/Terminal 能力；它可因实际验证步骤产生额外的同一验证会话 turn，但 AIP 不新增默认 Agent 或固定第二模型。
- Delivery 计划、冲突检查、备份、应用和恢复全部为本地确定性操作，模型调用增量为 0。
- 环境前提归类使用事件顺序，不增加语义分类模型调用。

## 代码增量

在 P1 基线到 P2 验证前工作树之间：

- 生产代码：新增 2,121 行，删除 107 行，净增 2,014 行。
- 测试代码：新增 2,010 行，删除 29 行，净增 1,981 行。
- 状态权威数量：仍为 3（Work、Authority、Outcome）。`ApplicationState` 是 Delivery 内部事实，不是新 Governor 或独立状态库。

这个增量主要来自认证基线快照、语言无关变更集、一次性验证工作区、逐文件交付日志及其恢复/冲突测试。P2 没有引入语言、框架、命令或文件名白名单。

## 验证记录

- 聚焦回归：`go test ./internal/aip/... ./cmd/aip -count=3` 通过，包括并发 Candidate、崩溃恢复、动态验证隔离、审批关联和应用冲突。
- 规定门禁：`go test ./internal/permission ./internal/aip/... ./cmd/aip -count=1` 通过。
- 静态门禁：`go vet ./...` 和 `git diff --check` 通过。
- 独立审查：`artifacts/aip-p2-independent-review-20260920-r13.md`，SHA-256 `AD116E742AA81F2F5BF9F01187F2C0DC632E2452305CA70B726A1B64A463B055`。审查复现了两个 P2 缺陷：Execution Grant 可通过过宽根目录写认证基线；文件替换为目录时的日志中断无法恢复。两项均先有失败回归，再修正 Authority 投影和 Delivery 恢复顺序；相关包连续 3 次通过。
- 全仓测试：Windows 上的聚合 `go test -json ./...` 和 `-p 1` 均在已结束子进程后进入 Go 驱动单核自旋，未伪造终态；改为 123 个包独立调用后，119 个通过，4 个失败。可审计收据为 `artifacts/aip-p2-full-test-20260920-r16-per-package.jsonl`，SHA-256 `0CB796C08DC37D2D29A1D8E185D83097E8975BB4546ECBBA4909891E674ECF9B`。
- 4 个失败包均不在 P2 生产路径：`internal/installsource`、`internal/remote/workbench/files` 和 `internal/repair` 因当前非提权 Windows 进程无法创建符号链接；`internal/remote` 因本机 OpenSSH `ssh -G` 未读取测试构造的 include 配置。AIP、CLI、agent、control 和 serve 包在逐包新鲜运行中通过。

P2 因此只声明“执行—验证—候选交付—显式应用闭环完成”；不声明 CLI/Desktop/ACP/Remote 已迁移，也不声明当前 Windows 环境下全仓全绿。
