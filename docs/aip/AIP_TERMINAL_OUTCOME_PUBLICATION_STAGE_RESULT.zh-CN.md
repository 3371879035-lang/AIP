# AIP 终态结果原子发布阶段结果

日期：2026-09-04  
分支：`aip-clean-core-design`  
计划基线：`cbcdd3233`

## 结论

本阶段关闭了一个 AIP 所有权缺口：过去 Host 会先持久化 `completed` 或验证阻塞的 Run，再持久化 Delivery candidate。如果进程在两步之间中断，权威 Run 已终止，用户却没有可加载的交付记录。

现在由 `state.Store.PublishRunOutcome` 执行单一发布顺序：

1. 验证 Work 和 Outcome 所有者已经产生的 Run successor、Acceptance 与 Delivery。
2. 先持久化已认证的 Delivery candidate。
3. 最后持久化 Run successor，将它作为终态发布的提交记录。

因此，任何已可见的 completed 或 verification-blocked Run，都已经有可加载的 Acceptance 和 Delivery。中断可能留下尚未提交的 Delivery，但重试会复用内容完全一致的记录，不重新运行 Worker。

## 所有权变化

被删除的旧生产责任：

- Host 不再用 `SaveRun -> SaveDeliveryCandidate` 两步自行定义产品终态的可见顺序。
- 恢复逻辑不需要通过再跑 Worker 来补造缺失的交付。

保持不变的唯一权威：

- Work Governor 决定 Run 的终态或阻塞 successor。
- Outcome Governor 决定 Acceptance 与 Delivery 的语义。
- State Store 只按依赖顺序原子发布已决定的记录。
- Host 只协调现有所有者，不持有第二份 Delivery 或 Run 状态。

没有新增模型调用、Agent、图节点、权限规则、Sandbox 或运行时特例。

## 代码增量

从计划前基线到实现提交 `e6a0b54a6`（不含文档）：

- 生产 Go：新增 39 行，删除 5 行，净增 34 行。
- 测试 Go：新增 14 行，删除 1 行，净增 13 行。
- 默认模型调用变化：0。

## 行为证据

- State 故障注入测试先模拟“Delivery 已写入、Run 尚未提交”的中断状态，然后证明重试复用匹配 Delivery 并只提交 Run successor。
- 成功 E2E 在 `HandleTurn` 返回 completed Run 后，立即加载对应 Acceptance 和 verified Delivery。
- Worker 虚假完成 E2E 在 `HandleTurn` 返回 blocked Run 后，立即加载 unverified Delivery，且 Worker 声明不能改变 AIP 结果。
- Host 生产路径不再调用旧的两步终态发布。

## 验证证据

通过：

- `go test ./internal/aip/state ./internal/aip/host ./internal/aip/e2e -count=1`
- `go test ./internal/aip/... ./cmd/aip -count=1`
- `go test ./internal/aip/state ./internal/aip/host ./internal/aip/e2e -count=10`
- `go vet ./internal/aip/... ./cmd/aip`
- `go vet ./...`
- `git diff --check`

全仓 `go test ./... -count=1` 未全绿，但 `cmd/aip` 和全部 `internal/aip/*` 包通过。失败不在本阶段修改的生产路径中：

- `internal/cli`: `TestModelSwitchRefreshesCustomStatusline`。
- `internal/installsource`: 当前 Windows 账户没有创建符号链接所需权限。
- `internal/plugin`: Go 工具进程或悬起子进程恢复被 Windows 拒绝，另有一个慢启动超时。
- `internal/remote`: OpenSSH `ssh -G` include 解析失败。
- `internal/remote/workbench/files`: 符号链接权限失败。
- `internal/repair`: 多个符号链接测试因当前账户权限失败。
- `internal/serve`: `TestConcurrentResumesKeepControllerAndLeaseAligned` 等待并发 resume 超时。

## 保留限制

- 当前 Clean Core 仍是开发组装入口，未接管已安装 Desktop/CLI/ACP。
- 本阶段只收束 AIP 终态结果发布，不声称恢复底层模型请求或终端进程。
- 全仓旧模块失败仍存在，不把 AIP 局部通过描述为整个仓库全绿。
