# AIP 显式 Authority 入口阶段结果

## 结论

本阶段删除了“Host 默认把工作区当成唯一读取和模型披露范围”的
生产路径。新 Run 必须由产品入口显式提供 `authority.Scope`，Authority
Governor 只负责把这份决定绑定到一个 Run 及其隔离 Candidate。

这不是 Word/PDF 特例，没有增加扩展名、语言、命令、Python 或
evidence path 规则。

## Owner Transfer

- 新 Owner：产品入口提供瞬时 `Scope`；`authority.Governor` 生成唯一、
  不可变、已认证的 Run Grant。
- 退出生产路径：`NewFirstSliceGrant(workspace)` 及其隐式 workspace-only
  产品策略；全仓 `internal/aip` 零引用。
- 保留实现：Grant 认证、Run lineage 绑定、路径规范化、符号链防逃逸、
  Candidate-only 写入与 Authority Gate。
- 权威数量：每个 Run 仍只有一份 Grant，未增加第二权限系统。

## 行为证据

- 新 Run 没有显式 Scope 时，在分配 Run ID、创建 Candidate 和发布状态之前停止。
- Scope 可以同时列出工作区和外部输入根；同一 Execution Engine 已真实
  读取外部文本并完成通过 Harness 的 Candidate。
- Governor 只在 Scope 已授予对应能力时，机械加入隔离 Candidate 根；
  不生成任何输入根或额外能力。
- `READ_LOCAL`、`DISCLOSE_TO_MODEL` 和 `WRITE_OR_DELETE` 仍是独立能力。
- 续跑不接收新 Scope；它恢复持久化 Grant，因此不能通过 Worker 请求或
  重试扩大 Authority。

## 验证

- `go test ./internal/aip/authority ./internal/aip/execution ./internal/aip/state ./internal/aip/host ./internal/aip/e2e -count=1`：PASS。
- `go test ./internal/aip/... -count=3`：PASS。
- `go vet ./internal/aip/...`：PASS。
- `go vet ./...`：PASS。
- `git diff --check`：PASS。
- `NewFirstSliceGrant` 生产与测试引用：0。

全仓 `go test ./... -count=1` 中，所有 `internal/aip/*` 包通过。未通过项位于
本阶段未修改的旧包：CLI 自定义状态栏刷新、Windows 符号链权限、
OpenSSH include 解析，以及一次 OpenAI 流重放时序测试失败。不将它们计为
本阶段通过，也没有为它们修改 AIP Authority。

## 代码与调用变化

- 生产代码：新增 72 行、删除 5 行，净增 67 行。
- 测试代码：新增 193 行、删除 25 行，净增 168 行。
- 默认模型调用变化：0。
- 新增 Agent、状态机、Sandbox、语言规则、命令白名单：0。

## 未完成边界

- Desktop、CLI、ACP 尚未把可见的权限模式编译成该 Scope。
- 附件还没有注册为精确输入 Artifact；本阶段只证明显式外部根可用。
- Word/PDF/图片解析、Terminal、Git、MCP/插件、并行 Run 调度与产品 Shell 仍未迁移。
- 因此不宣称用户当前安装的 AIP 已解决 Word/PDF 或并行任务问题。

本阶段的最强准确声明是：**AIP Clean Core 已接管新 Run 的输入 Authority
决定，Host 不再隐式将工作区解释为唯一输入范围。**
