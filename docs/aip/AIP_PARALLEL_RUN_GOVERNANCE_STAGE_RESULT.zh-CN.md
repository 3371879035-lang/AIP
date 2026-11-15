# AIP 并行 Run 治理阶段结果

日期：2026-09-04  
核心提交：`987bb514f`  
分支：`aip-clean-core-design`

## 结论

Clean Core 现在有了可重复的行为证据：两个独立 AIP Run 能够同时
进入真实 Execution Engine，即使它们从同一个源工作区启动，也只会
写入各自的 Candidate，不会改动或相互覆盖源目录。

这不是新增一个调度器。失败测试表明，Engine 并行、Candidate 隔离和
State 版本比较原本已经具备；唯一真实缺口是 `TurnHost` 会并发
调用外部注入的 ID 和 Clock。核心修改只把这两类短操作收进一个
资源临界区，模型、工具、文件复制、Harness 和不同 Run 均不持有该锁。

## 没有新增的并行层

测试初稿曾预期需要一份 per-Run 内存锁。实际失败测试表明，并发
继续同一个 blocked Run 时，现有 State 的认证版本链只会允许一个
`blocked -> running` 后继发布；另一个请求看到 Run 已不再 blocked 后停止。

因此本阶段删掉了原计划中的 per-Run 锁，没有建第二份并发裁决。
同一 Run 的状态冲突仍只由 AIP State 的 compare-before-publish 解决。

## 已证明行为

- 两个独立 Run 都必须进入 Engine 后才会解除测试屏障，实测最大
  同时 Engine 调用数为 2，不是串行队列。
- 两个 Run 从同一个源工作区启动，RunID 不同，Candidate 路径不同，
  两份修改均通过独立 Harness，源工作区哈希不变。
- 两个请求同时继续一个 blocked Run，只有一个 Attempt 进入 Engine；
  另一个收到已不再 blocked 的真实状态。
- Host 不再并发调用注入的 ID/Clock，但 Engine 重叠执行仍为 2。
- 上述并发 E2E 连续运行 10 轮通过，AIP 全包连续 3 轮通过。

## 所有权变化

新 Owner：

- `internal/aip/host`：负责自身 ID/Clock 资源的线程安全访问。

保留 Owner：

- `internal/aip/state`：继续独占同一 Run 后继状态的版本冲突裁决。
- `internal/aip/work`：继续生成每 Run/每 Attempt 隔离 Candidate。
- `internal/aip/execution`：继续执行单个 Attempt，不决定 Run 结果。

退出的旧责任：

- 产品入口不再需要为 `TurnHost` 的 ID/Clock 额外包线程安全层。
- 没有把旧 Controller 全局会话锁、队列或 Provider 锁迁入 Clean Core。

产品 Owner 数量不变；未新增 Run 状态、Attempt 状态、Authority 对象或
持久化格式。

## 代码增量

按核心提交 `987bb514f` 的 `numstat` 分类：

- 生产代码：新增 18 行，删除 8 行，净增 10 行。
- 测试代码：新增 347 行，删除 0 行。
- 计划文档修正：新增 17 行，删除 20 行。
- 默认模型调用：`+0`。
- 新依赖：`0`。

## 验证

通过：

```text
go test ./internal/aip/e2e -run 'TestParallelRuns|TestOneRun' -count=10
go test ./internal/aip/... -count=3
go vet ./internal/aip/...
go vet ./...
git diff --check
```

Go race detector 未运行：当前 Windows 工具链为 `CGO_ENABLED=0`，`go test
-race` 直接报告需要 cgo。这是未获得的额外证据，不写成通过。

全仓 `go test ./... -count=1` 中，AIP、Agent 和 Control 通过。未全绿项：

- 稳定既有失败：`internal/cli/TestModelSwitchRefreshesCustomStatusline`。
- Windows 当前账户无符号链接权限：`internal/installsource`、
  `internal/remote/workbench/files`、`internal/repair`相关测试。
- OpenSSH 环境：`internal/remote/TestSSHConfigAliasesIncludeImportedFiles`。
- 全仓高负载时：`internal/serve/TestConcurrentResumesKeepControllerAndLeaseAligned`
  超时，单独复跑 3 轮通过。
- `internal/provider/openai/TestStreamDoesNotReplayAfterOutput` 在 10 轮复跑中
  仍可复现时序失败，单轮复跑通过。本阶段未修改 Provider。

## 尚未完成

本阶段只关闭 Clean Core 的并行 Run 行为与资源安全子项。它不等于
已安装 Desktop 已支持多对话并行：当前 Desktop 仍然是尚未迁移的旧产品
入口。必须在后续把 Desktop/CLI/ACP 输入、附件和每会话运行句柄接入这份
`TurnHost`，并让旧全局 Controller 退出生产热路径。
