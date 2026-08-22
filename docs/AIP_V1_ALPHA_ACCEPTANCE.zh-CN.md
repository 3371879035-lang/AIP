# AIP 第一版 Alpha 验收记录

本记录说明 `aip-v1-native-integration` 在 2026-08-22 的实际完成边界。模型文字不是成功证据；冻结任务、GraphRunner、Harness、Checker、ClaimSet、运行收据和测试退出码共同构成机器权威。

## 当前判定

当前源码已完成“单一运行时权威与动态方法图”重构，并完成免费回归、一次受限的真实 MoE 失败恢复复验、Windows 便携包、日常安装替换和回滚包验证。第一版 Alpha 按本记录的完成边界登记为：**`v1.19.5-aip-v1.20260821-final2` 已完成**。

Final2 源码 revision 为 `a9ef080984bb5bc14a4cf5771c418c4944931a71`。它包含事件 Burst、显式关闭的跨任务历史查询、候选连续性和失败恢复证据门。旧的 `v1.19.5-aip-v1.20260813-final1` 仅作为历史版本保留，不能代表 Final2。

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

当前代码基线为 `a9ef0809`，其前连续修复包括：

| Revision | 内容 |
| --- | --- |
| `785cc4a9` | 固有验收测试缺陷停止，不归因给 Builder |
| `6188fbfb` | Worker 后 Critic 委托给外层失败处理链 |
| `28ee7bbe` | MethodPlan 改为稳定拓扑排序 |
| `de3e722b` | Worker 后只读 Host 活动委托给 Harness 链 |
| `65934bb4` | 删除旧的人类询问兼容路径 |
| `a9ef0809` | 删除跨任务历史查询、重构和建议回灌路径；保留当前任务证据记忆与归档审计 |

`Coordinator.Run` 已缩为应用服务门面。`RunSupervisor.Run` 仍然较大，是非发布阻塞的维护债务；它不再拥有第二套流程状态。后续若重构，只能按 Intake、Freeze、Compile、Supervise 和 Finalize 边界拆分，不能重新引入第二套状态机。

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

全部复验均使用干净的 HOK worktree/profile。Codex 没有替 Reasonix 编写或修改 MoE 实验代码，源项目保持未修改，也没有任何一次进入 `ready`。

| Run ID | 调用/成本 | 结果与暴露问题 |
| --- | --- | --- |
| `20260821T183444.204Z-03c50fbc` | 16 calls / CNY 0.57406584 | 三个 Checkpoint 后因重复失败停止；同时暴露 Verifier 自身 NameError 和 `ModuleNotFoundError: hok` |
| `20260821T192129.890Z-4bd6327d` | 4 calls / CNY 0.07764396 | MethodGraph 因 post-write Critic 依赖停止 |
| `20260821T195226.747Z-cf0f9945` | 4 calls / CNY 0.06731660 | MethodGraph 因按 ID 排序破坏合法 L3 依赖停止 |
| `20260821T201821.320Z-e1144cf8` | 4 calls / CNY 0.08361188 | MethodGraph 因 L3 后只读验证包没有写入范围而停止 |
| `20260822T031338.072Z-f6abd2e1` | 15 calls / CNY 0.46997724 | Final2 真实依赖边界复验通过：Builder 创建受限 probe 候选后，Harness 同时发布公开 stdout/stderr；`ModuleNotFoundError: hok` 被最终 OutcomeCritic 判为 `dependency`，`code_change_required=false`；一次 Host `outcome-inspect` 不消耗 Builder Attempt，L1 进入 `ask_user`，无第二 Checkpoint、无 post-failure research、无 `ready` |

前四次探索性复验合计 CNY 0.80263828；Final2 受限复验另用 CNY 0.46997724，累计 CNY 1.27261552。Final2 运行的隔离证据目录为 `D:\AI编程项目\AIP-experiments\final2-historyless-replay-20260822\profile\aip-reasonix\aip-sessions\20260822T031338.072Z-f6abd2e1`。模型在第一次 OutcomeCritic 的结构化输出中触发了一次受控格式修复；Host 没有把它当成成功，最终仍以发布证据、第二次 Critic 和 L1 仲裁形成停止结论。

## Final2 发布门

Final2 真实复验已经满足以下条件：

1. MethodGraph 合法进入 Builder，源工程仍由 Reasonix 独立修改。
2. Harness 将真实 dependency/platform 故障发布为完整公开证据。
3. `code_change_required=false`，L1 选择询问用户、修订环境合同或诚实停止。
4. BuilderAttemptLedger 保持为 1，不创建 CandidateCheckpoint 2，不重复相同方法。
5. 生成完整 L1DeliveryReport，不进入 `ready`，不修改冻结内容或隐藏证据。

已构建、部署并验证以下本地 Alpha 产物：

| 产物 | 路径 | SHA-256 |
| --- | --- | --- |
| AIP CLI | `D:\AI编程项目\AIP-builds\aip-v1-20260821-final2\release-a9ef0809\aip-reasonix.exe` | `8EDEC82F4E123AF18E9FE962A6FF4786F6C3E5A12256B0D0F17ED0B1B356A0C4` |
| Reasonix CLI | `D:\AI编程项目\AIP-builds\aip-v1-20260821-final2\release-a9ef0809\reasonix-cli.exe` | `E991C0AFFFF1C82CA3E07DFD2043516132E55BE463EA3685251DDAA6FAB0C490` |
| Desktop | `D:\AI编程项目\AIP-builds\aip-v1-20260821-final2\release-a9ef0809\reasonix-desktop.exe` | `846F143FC671088E08C1BAC7AE1CD77FE47D418AE09013BE3F503B338D385826` |
| 便携包 | `D:\AI编程项目\AIP-builds\aip-v1-20260821-final2\release-a9ef0809\Reasonix-AIP-v1-windows-amd64-portable.zip` | `9AF68A0E28056EA51A7D74EFBE138A5490C420BB9FF51CE5FA5BD74725C918B0` |
| 回滚包 | `D:\AI编程项目\AIP-builds\aip-v1-20260821-final2\release-a9ef0809\Reasonix-before-final2-rollback.zip` | `C0BDA94DFBDDE5E8798DD87B5C1D69116FC7D72F5A3D10B399D4EFB632E011B8` |

`build-manifest.json`、`portable-verification.json`、`rollback-verification.json`、`installation-verification.json`、CLI smoke 和 Desktop smoke 均在同一 release 目录。三个 executable 是本地未签名 Alpha 构建，不应被误称为官方签名 Release。日常 `D:\AI编程项目\Reasonix-AIP-v1` 已在无运行中 Reasonix/AIP 进程时替换三个活动二进制文件，并再次通过隔离 CLI/桌面启动检查。

## 已知边界

- 第一版仍是个人日常 Alpha，不承诺公众无监督可靠性。
- 跨任务历史查询已从第一版删除；历史记录只保留为可审计归档，未来若重新引入必须作为独立设计和验证项。
- `RunSupervisor.Run` 仍较长，是后续维护债务；不影响本版的单一状态权威，但后续纯结构拆分不得重新引入第二套状态机。
- 王者荣耀实验只用于验证复杂工程构建和故障恢复；完整训练受官方 SDK、平台和许可约束。
- 小参数本地模型兼容性、强化学习实验、用户反馈学习、自动能力生成、Agent 自迭代、ANN 和脑机制模拟不属于第一版完成门槛。它们应以当前 Final2 为固定运行时基线，单独进行可区分的兼容性研究。

## 结论

当前代码已经完成这轮去屎山重构主体，并通过核心、全仓、Desktop、前端和实验室免费回归。真实 MoE 复验证明：当冻结运行时缺少依赖时，AIP 会先发布证据、区分依赖问题与代码问题、保留候选而不浪费第二次 Builder Attempt，并形成诚实的 L1 用户协商交付，而不是 false-ready。

因此第一版 Alpha 状态为：**Final2 已完成并已部署为本地 AIP-Reasonix 工作环境。** 这一结论只覆盖本记录所列的运行时、恢复和交付边界；它不声称小模型、强化学习或完整王者荣耀训练已经有效。
