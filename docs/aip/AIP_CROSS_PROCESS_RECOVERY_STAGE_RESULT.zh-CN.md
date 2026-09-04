# AIP 跨进程恢复阶段结果

日期：2026-09-04  
分支：`aip-clean-core-design`  
计划基线：`e87c8e1e6`

## 结论

本阶段解决了现有 AIP 状态只能在单个进程内认证、重启后无法可信恢复的问题。恢复仍由 AIP 的既有 Work、State、Host、Candidate 和 Outcome 边界共同完成，没有引入第二套 Run 状态机、恢复控制器、权限系统、Sandbox 或旧 Reasonix 生命周期。

已用端到端行为证明：

- 新进程可以从同一 AIP 状态根恢复 Work、Authority、Outcome 三个相互隔离的认证身份。
- 进程退出时仍在执行的 Attempt 被记为 `interrupted`，Run 被记为 `blocked`，不是实现失败。
- 恢复动作不会调用交互模型、执行模型、Diagnoser 或 Harness，也不会自动续跑。
- 用户显式继续后仍使用原 Run、原 Task Contract、原 Authority 和原 lineage，只增加下一 Attempt，并保留退出前 Candidate 内容。
- 第二次 Attempt 被进程中断时，不会被误判为第二次代码失败，不触发第三次补丁诊断或错误的修复上限。
- Candidate 已封存、Harness 尚未结束时退出，恢复后继续同一 Attempt 的验证，不重新调用 Worker。
- Candidate 创建成功之前，Run 不再发布为权威 `running` 状态，消除了“有 Run、无 Candidate”的首次启动窗口。
- 多个进程同时首次打开同一状态根时，原子创建会收敛到同一个 owner 身份。

## 所有权变化

删除的旧生产责任：

- `cmd/aip.Compose` 不再为每次进程启动随机创建 Work、Authority、Outcome Governor 身份。
- Host 不再把进程中断解释成 Worker 实现失败。
- Host 不再通过重新执行 Worker 来恢复已经封存的 Candidate。

保持不变的唯一权威：

- `work.Governor`：Run、Attempt 与恢复状态转移。
- `state.Store`：类型化记录、认证身份和原子发布。
- `host.TurnHost`：显式恢复协调，不拥有第二份状态。
- `CandidateFactory`：Candidate 创建、连续和 sealed Candidate 恢复校验。
- Harness / Outcome：验证与完成裁决。

没有新增模型调用。恢复执行中 Attempt 时为 0 次模型调用；恢复已封存 Candidate 时为 0 次 Worker 调用，只在用户明确继续后运行既有 Harness/Acceptance 流程。

## 代码增量

从计划前基线到本阶段实现（不含文档）：

- 生产 Go：新增 454 行，删除 31 行，净增 423 行。
- 测试 Go：新增 697 行，删除 2 行，净增 695 行。
- 新增的生产概念只有持久化 record owner、`AttemptInterrupted`、显式恢复操作和 sealed Candidate 恢复；没有新增 Agent、图节点、第二状态机或权限框架。

## 威胁边界

owner 文件位于受保护的 AIP 状态根，使用限制权限和原子不可变创建。它用于跨进程连续认证、拒绝不同状态根或不同 owner 的记录，并发现记录损坏。

它不声称抵御拥有同一操作系统账户权限、能够整体替换 AIP 状态根的恶意本地进程。本阶段没有为此引入 DPAPI、系统钥匙串、外部数据库或新的安全框架。

## 验证证据

通过：

- `go test ./internal/aip/... ./cmd/aip -count=1`
- `go test ./internal/aip/... -count=10`
- `go vet ./internal/aip/... ./cmd/aip`
- `go vet ./...`
- `git diff --check`

全仓 `go test ./... -count=1` 未全绿。AIP、Agent、Boot、Control、Serve 等相关包通过；失败仍来自旧模块或当前 Windows 环境：

- `internal/cli`: `TestModelSwitchRefreshesCustomStatusline`。
- `internal/installsource`: 当前账户没有创建符号链接所需权限。
- `internal/remote`: OpenSSH `ssh -G` include 解析失败。
- `internal/remote/workbench/files`: 当前账户没有创建符号链接所需权限。
- `internal/repair`: 多个符号链接测试因当前账户权限失败。

本阶段没有修改这些旧模块，也不把 AIP 局部通过描述成全仓绿色。

## 保留限制

- 当前 Clean Core 的 `cmd/aip` 仍是开发组装入口，不是已安装 Desktop/CLI 的正式启动器；正式产品接管要在后续能力迁移阶段完成。
- 已覆盖执行中和验证前后的恢复。本报告当时保留的“Run 已经写成 `completed`、但 Delivery candidate 尚未持久化”事务窗口，已由后续提交 `e6a0b54a6` 解决：Delivery 先持久化，Run 终态作为最后的提交记录，中断后重试不会重新执行 Worker。
- 本阶段保存的是 Candidate 文件状态和 AIP 工作链，不声称恢复底层模型流的私有上下文、未完成网络请求或终端进程。
