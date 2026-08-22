# AIP 第一版 Alpha 验收记录

本记录说明 `aip-v1-native-integration` 在 2026-08-22 的实际完成边界。模型文字不是成功证据；冻结任务、GraphRunner、Harness、Checker、ClaimSet、运行收据和测试退出码共同构成机器权威。

## 当前判定

当前源码已经完成“单一运行时权威与动态方法图”重构，免费 Go 回归通过，但 **AIP 第一版尚未正式完成，也未生成 Final2 发布包**。

剩余发布门只有一项：使用当前源码完成一次全新的真实 MoE 复验，证明动态方法图能够进入 Builder，并在 Harness 发现 dependency/platform 故障后，不消耗第二次 Builder Attempt，最终生成准确的 L1 失败交付。四次已执行复验均诚实停止且未产生 false-ready，但每次都在到达该目标路径前暴露了一个新的方法图或验收缺陷。

旧的 `v1.19.5-aip-v1.20260813-final1` 构建仅作为历史版本保留。它不包含本记录所述的当前重构，不能代表 Final2。

## 产品与权力边界

AIP 是直接构建在 Reasonix Go 本体中的人-AI 协作编程运行时，不是新模型、新语言或独立 Agent 产品。

- 用户负责目标、价值取舍、权限和最终接受。
- L1 负责需求理解、任务冻结、全局仲裁和面向用户的证据化交付。
- L2 按任务复杂度生成受限 MethodGraph，并在失败后比较竞争解释和提出实质不同的恢复方法。
- L3 执行获批的写入型工作包。
- L1、L2、L3 使用同一模型配置，但拥有独立 Session、PromptContract、ContextView 和 transcript；它们共享已发布证据，不共享上下文或私有推理。
- Harness 独占环境事实、验证结果和 `verified` 信号；Checker 独立复核；模型不能自行声明成功。

## 当前实现

### 单一运行时权威

- GraphRunner 是流程、节点状态、循环、Builder Attempt 和终态的唯一权威。
- `RunSnapshot`、不可变 `NodeWrite`、原子 `RunCommit` 和 hash 链负责持久化与恢复。
- `AIPRunStatus`、Markdown、ExecutionResult 和 `graph-state.json` 是投影，不再反向控制运行。
- 生产代码中的旧 `ExecutionSession`、`LoopState`、`executionPhaseGate`、`graphExecutionAdapter` 和旧 `runtime.Execute` 循环已删除。
- 权威写入错误不得忽略；当前生产代码扫描未发现 `_ = WriteJSON`、`_ = Record` 或吞掉 Graph 提交错误的路径。

### 动态方法图

- 固定图只保留冻结、验收、Harness、Checker、交付和权限等治理外壳。
- A0 可由 Host 生成直接 L3 工作包；A2/A3 由 L2 生成受限 `MethodPlan`、`WorkPackage` 和依赖图。
- 工作包采用稳定拓扑排序；只读工作可以并行，写入型工作包必须串行。
- L2 不能创建或连接冻结、Harness、Checker、DeliverGate 或 `ready`。
- 终端的只读验证、报告和 Critic 工作包委托给外层 Harness/OutcomeCritic/L1 链；真实的 `write -> check -> write` 交错仍被拒绝。

### 失败恢复

- Builder CandidateCheckpoint 在后续修正中连续继承；重规划不能重置尝试账本。
- 相同 MethodFingerprint、Candidate hash 和证据集合的重试会被拒绝。
- Harness 同时发布脱敏 stdout、stderr、运行环境投影、文件生命周期和 Checkpoint 证据。
- OutcomeCritic 先区分 implementation、runtime-path、dependency、platform、acceptance、user-value 和 unknown，再由 L1 选择 inspect、research、ask、replan、retry 或 stop。
- 固有的冻结验收缺陷会停止在 acceptance/infrastructure 边界，不再错误归因给 Builder。
- 所有成功、失败、超时、预算停止和人工阻塞都必须生成 L1DeliveryReport。

### 记忆、能力与反馈边界

- 当前任务事实和用户确认的项目决定可按角色投影；历史 Episode 仅追加归档，用于审计，不进入 L1/L2/L3 上下文。
- 第一版已删除跨任务历史查询、重构和建议回灌路径；无论用户措辞如何，旧经历都不能改变当前任务的方法、权限或成功状态。
- 历史归档不产生当前 `ready`，也不构成第一版的自动学习能力。
- 取消经历自动晋升为 Skill、Loop、Graph、插件或全局能力。
- 第三方能力只允许以任务级 CapabilityLease 隔离使用，不能接管主图、Harness 或成功状态。
- 默认反馈捕获、自动分类和反馈 revision 队列已移出热路径。明确的输出详细度、组织方式和术语深度偏好只投影给 L1。

## 本轮代码检查点

当前代码基线为 `65934bb4`，其前连续修复包括：

| Revision | 内容 |
| --- | --- |
| `785cc4a9` | 固有验收测试缺陷停止，不归因给 Builder |
| `6188fbfb` | Worker 后 Critic 委托给外层失败处理链 |
| `28ee7bbe` | MethodPlan 改为稳定拓扑排序 |
| `de3e722b` | Worker 后只读 Host 活动委托给 Harness 链 |
| `65934bb4` | 删除旧的人类询问兼容路径 |

`Coordinator.Run` 已缩为应用服务门面。`RunSupervisor.Run` 仍然较大，是明确的维护债务；它不再拥有第二套流程状态，但后续应继续按 Intake、Freeze、Compile、Supervise 和 Finalize 边界拆分，避免重新长成新的巨型协调器。

## 免费验证

当前源码已经取得以下明确结果：

- `go test ./internal/aip/... ./internal/aipcli -count=1 -timeout 20m`：通过。
- `go test ./... -p 1 -count=1 -timeout 20m`：通过，包括 `internal/agent`、AIP runtime、CLI 和 Windows sandbox。
- `cd desktop && go test ./... -p 1 -count=1 -timeout 30m`：通过。
- `cd desktop/frontend && pnpm test:all && pnpm build`：通过；bundle budget 全部通过。
- `cd D:\AI编程项目\reasonix-lab && node scripts/check-all.mjs`：通过，包括 106 项 Node 测试、全部 PowerShell 合约、8 项 pytest 和 UTF-8 扫描。
- `go vet ./...`：通过。
- `git diff --check`：通过。
- 目标 graph、adapter 和 native 回归：通过。

## 真实 MoE 复验

四次复验均使用干净的 HOK worktree/profile。Codex 没有替 Reasonix 编写或修改 MoE 实验代码，源项目保持未修改，也没有任何一次进入 `ready`。

| Run ID | 调用/成本 | 结果与暴露问题 |
| --- | --- | --- |
| `20260821T183444.204Z-03c50fbc` | 16 calls / CNY 0.57406584 | 三个 Checkpoint 后因重复失败停止；同时暴露 Verifier 自身 NameError 和 `ModuleNotFoundError: hok` |
| `20260821T192129.890Z-4bd6327d` | 4 calls / CNY 0.07764396 | MethodGraph 因 post-write Critic 依赖停止 |
| `20260821T195226.747Z-cf0f9945` | 4 calls / CNY 0.06731660 | MethodGraph 因按 ID 排序破坏合法 L3 依赖停止 |
| `20260821T201821.320Z-e1144cf8` | 4 calls / CNY 0.08361188 | MethodGraph 因 L3 后只读验证包没有写入范围而停止 |

合计成本约 CNY 0.80263828。每个问题都已形成针对性代码修复和免费回归；第四次运行使用的是 `de3e722b` 之前的临时二进制，因此最新源码尚未由第五次真实运行证明。按照既定停止原则，本轮不为消耗余额继续启动付费实验。

## Final2 发布门

Final2 只能在一次新的真实 MoE 复验同时满足以下条件后构建：

1. MethodGraph 合法进入 Builder，源工程仍由 Reasonix 独立修改。
2. Harness 将真实 dependency/platform 故障发布为完整公开证据。
3. `code_change_required=false`，L1 选择询问用户、修订环境合同或诚实停止。
4. BuilderAttemptLedger 保持为 1，不创建 CandidateCheckpoint 2，不重复相同方法。
5. 生成完整 L1DeliveryReport，不进入 `ready`，不修改冻结内容或隐藏证据。

通过后才允许构建新的 CLI、Desktop、便携包和回滚包，写入对应 revision、SHA-256 与启动 smoke。当前不存在可被称为 Final2 的发布产物。

## 已知边界

- 第一版仍是个人日常 Alpha，不承诺公众无监督可靠性。
- 跨任务历史查询已从第一版删除；历史记录只保留为可审计归档，未来若重新引入必须作为独立设计和验证项。
- `RunSupervisor.Run` 仍较长，需要后续继续做纯结构拆分，但不得重新引入第二套状态机。
- 王者荣耀实验只用于验证复杂工程构建和故障恢复；完整训练受官方 SDK、平台和许可约束。
- 用户反馈学习、自动能力生成、Agent 自迭代、ANN 和脑机制模拟不属于第一版。

## 结论

当前代码已经完成这轮去屎山重构的主体，并通过核心和全仓 Go 回归。它能够诚实拒绝无效图、固有验收缺陷和重复失败，没有用 false-ready 掩盖问题。

但“代码修复存在”不等于“真实路径已经验证”。在新的真实 MoE 复验跨过动态 MethodGraph 并证明失败恢复证据门之前，AIP 第一版状态必须保持为：**源码候选已收束，正式 Final2 未完成。**
