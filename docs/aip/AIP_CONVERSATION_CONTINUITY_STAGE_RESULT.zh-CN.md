# AIP 父会话连续性阶段结果

日期：2026-09-04  
核心提交：`aa2abd24c`  
分支：`aip-clean-core-design`

## 结论

AIP Interaction 不再把每个用户输入当成完全无关的单轮请求。普通对话、
只读探索、理解确认和任务准入现在共用同一个 AIP 父会话；用户对
上一轮的回答或纠正可以继续使用已经验证的任务含义，无需重新猜测
整个背景。

这不是在旧会话外再加一份 AIP 记忆。一个 `ProviderDecider` 就是一个
AIP 对话的 Interaction owner；它只复用 `agent.Session` 的线程安全消息
存储能力，不构建旧 Controller，也不把 Run、Authority、Acceptance 或
Delivery 放回会话容器里。

## 所有权变化

替代的旧责任：

- `ProviderDecider` 每轮只发送“系统契约 + 当前用户输入”的无状态路径。

唯一新 Owner：

- AIP Interaction 决定哪些已完成轮次的语义可以进入父会话。

保留的实现能力：

- `agent.Session` 仅提供消息快照与线程安全追加。
- Provider 仍然每个顶层 Turn 调用一次。
- Run/Attempt 状态仍由 Work 治理，不从对话历史推导。

## 行为证明

- 第二轮请求同时包含第一轮用户输入和已验证的 AIP 结果。
- 结构错误或语义非法的 Turn 不会进入后续上下文。
- 上一轮 `clarify` 中的目标、约束和待决定项会进入用户纠正轮。
- 两个独立 `ProviderDecider` 互不可见，没有全局会话锁。
- 同一会话的“快照、模型调用、通过后提交”被顺序化，避免两轮并发
  覆盖父会话含义。
- 原有 AIP 并发 Run 测试独立连续运行 10 次全部通过。

## 代码增量

核心提交 `aa2abd24c`：

- 生产代码：新增 25 行，删除 6 行，净增 19 行。
- 测试代码：新增 118 行。
- 默认模型调用：`+0`。
- 新依赖：`0`。
- 新状态机、新 Agent 或第二份任务状态：`0`。

## 验证

通过：

```text
go test ./internal/aip/interaction -count=3
go test ./internal/aip/... -count=1
go test ./internal/aip/e2e -run TestOneRunSerializesConcurrentContinuations -count=10 -v
go vet ./internal/aip/...
go vet ./...
git diff --check
```

`go test -race ./internal/aip/interaction` 未运行：当前 Go 环境没有启用 CGO，
`-race` 在该配置下不可用。这不记为通过。

全仓 `go test ./... -count=1` 中，本次新增的父会话测试通过。一项
AIP 并发用例在全仓高负载下超过 8 秒测试时限；它与本次改动不共享
`ProviderDecider`，随后独立连续运行 10 次，单次均为 0.62–0.67 秒且
全部通过，因此没有为该负载抖动修改生产并发逻辑或放宽测试门限。

其余未全绿项仍为基线的 CLI 自定义状态栏刷新、OpenSSH include，以及
当前 Windows 账户没有创建符号链接权限导致的相关测试失败。

## 未完成边界

- 父会话尚未持久化，进程重启后不会自动恢复这份 Interaction 上下文。
- Desktop、CLI 和 ACP 仍未路由到 Clean Core；当前安装版不包含本层行为。
- 本次没有迁移 Terminal、Sandbox、Git、MCP/plugin 或新增通用 Harness。
- 没有宣称 AIP 与旧产品的整体所有权迁移已完成。
