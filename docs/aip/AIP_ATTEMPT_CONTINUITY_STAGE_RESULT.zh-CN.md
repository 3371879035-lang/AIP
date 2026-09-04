# AIP Attempt Continuity Owner Transfer Result

**记录时间：** 2026-09-04  
**实现起点：** `ce952de36`  
**状态：** 执行失败与同 Run 续跑子步骤通过；完整连续性迁移仍未完成

## Scope

本阶段只迁移两项产品责任：执行失败如何改变 Attempt/Run，以及用户如何在
同一 Run 内继续。没有新增 Agent、Controller、Sandbox、权限系统、语言规则、
命令白名单、额外模型调用或第二个顶层续跑入口。

Terminal 迁移主动暂停：保留的 Windows Bash 路径在
`internal/sandbox/seatbelt_windows.go` 中明确不可用，直接接入会让当前
Authority 声明与实际硬隔离不一致；恢复旧 `permission.Gate` 则会恢复第二个
产品权限 Owner。两种做法都违反 Stop Conditions，因此没有用局部规则补上。

## Owner Transfer

- `execution.Engine` 的 Provider/Loop 错误现在只作为 `execution_error` 事实上报，
  不再绕过 AIP 状态持久化直接逃出 `TurnHost`。
- `work.Governor` 是 Attempt 失败、Run 阻塞、Run 恢复和 Attempt N+1 的唯一
  状态 Owner。
- `TurnHost.HandleTurn` 仍是唯一顶层入口；结构化 `ContinueRunID` 只负责按序
  恢复已认证的 Contract、Authority、Run 和最新 Attempt，不重跑 Interaction
  Decider，不创建新 Run。
- `state.Store` 用最新 Run 版本作为提交点。中断后只能复用字节完全一致的
  Attempt/候选记录；孤立、篡改或未被最新 Run 链接的记录不能被加载。
- `CandidateFactory.Continue` 把失败 Attempt 的隔离候选复制到 Attempt N+1，
  保留上次工作，但不共用可变目录，也不修改源项目。

失败 Attempt 只生成 Evidence，不调用 Harness，不创建 Acceptance 或 Delivery，
也不能把 Run 直接判定为 failed/completed。

## Behavior Evidence

| 命令 | 结果 | 说明 |
|---|---|---|
| `go test ./internal/aip/... ./cmd/aip -count=1` | exit 0 | AIP 包与组合根全部通过 |
| `go test ./internal/aip/... -count=10` | exit 0 | AIP 包连续十轮通过 |
| `go vet ./internal/aip/... ./cmd/aip` | exit 0 | AIP 定向静态检查通过 |
| `go vet ./...` | exit 0 | 全仓静态检查通过 |
| `git diff --check` | exit 0 | 无空白错误 |
| `go test ./... -count=1` | exit 1 | 旧产品包/本机环境门禁仍未全绿 |

核心 E2E 证明：Attempt 1 在写入部分候选后遇到 Provider 错误，被记为
failed，同一 Run 进入 blocked；Attempt 2 能读到 Attempt 1 的候选字节，并在
同一 Run 中经 Harness/Acceptance 达到 completed。全过程只调用一次
Interaction Decider，源项目哈希不变。已 completed Run 的再次续跑会在进入
Interaction/Execution 前被拒绝；被篡改的中断候选也不能伪装成合法恢复。

全仓失败位于本阶段未修改的包：`internal/cli` 状态栏测试稳定失败；
`internal/installsource`、`internal/remote/workbench/files` 和 `internal/repair` 需要
Windows 符号链接权限；`internal/remote` 受 OpenSSH 配置解析环境影响。
`internal/provider/openai` 在全仓运行中出现一次重连时序失败，同一
测试随后独立连续三轮通过；CLI 状态栏测试独立连续三轮仍失败。

## Code Delta

相对 `ce952de36`，按 Go 文件 `--numstat` 统计：

- 生产代码：新增 379 行、删除 18 行，净增 361 行；
- 测试代码：新增 395 行；
- 状态权威数量未增加：Run/Attempt 仍只由一个 `work.Governor` 裁决；
- 默认模型调用变化：结构上为 0。单个 Attempt 仍只有原低层 Agent Loop，
  续跑时才为 Attempt N+1 执行同一 Loop，没有新增 Planner/Critic 调用。

实现提交为 `2d2853695` 至 `54c3f1989`。本阶段未做付费真实模型实验；
它改变的是确定性产品状态与恢复边界，不用模型的偶然成功代替状态证明。

## Remaining Work

- 程序在 `SaveResumption` 之后、真正开始 Execution 之前崩溃时，新 Attempt 仍会
  保持 running；启动扫描、暂停转换与 Checkpoint payload 恢复未完成。
- 上下文取消、用户取消与进程中断还没有各自的持久化语义。
- 连续两次同类失败后的隔离事实诊断尚未迁移，因此反补丁机制未完成。
- Desktop/CLI 的“继续”交互、多 Run 并行调度、通用附件和产品 Shell 仍是开放账本项。
- Terminal 的 Windows 硬隔离与 Authority 映射需要单独设计决定；本阶段没有用恢复
  旧权限 Owner 的方式绕过。

因此本阶段的最强准确声明是：**AIP 已接管一次执行失败与同 Run 续跑的
状态意义；完整 Checkpoint/恢复、失败诊断、并行和产品接入仍未完成。**
