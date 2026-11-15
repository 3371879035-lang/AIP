# AIP Capability Recomposition Stage 1 Result

**记录时间：** 2026-09-04  
**实现起点：** `a953023a54fd3f4463169d8c05b623da904a62c5`  
**状态：** 直接执行所有权迁移通过；全仓全绿门禁未完成

## Scope

本阶段只迁移直接执行组合。Terminal、Git、MCP/插件、通用附件处理、并行
Run、Desktop 和产品身份尚未迁移。本阶段没有增加或替换 Sandbox、权限
框架、语言规则或固定运行时规则。

## Owner Transfer

以下旧生产责任已退出热路径并从源码删除：

- `execution.Runtime`；
- `execution/reasonix.Runtime` 及整个
  `internal/aip/execution/reasonix` 包；
- `host.Dependencies.Runtime`；
- 允许测试注入完整执行 Runtime 的 mock 边界。

新的唯一直接执行组合 Owner 是 `execution.Engine`。`cmd/aip.Compose` 分别
接收 Interaction Provider 和 Execution Provider，构造一个 Engine；
`host.TurnHost` 只持有并调用该具体 Engine。

保留并直接组合的成熟实现包括 Provider、Agent Session、低层 Agent Loop、
Tool Registry、read/write/edit 文件工具、AIP Authority Gate 与事件 Sink。
这些实现只执行和报告事实，不拥有 Run、Verification、Acceptance、Delivery
或用户可见语义。

实现提交：

- `0e4738234` `feat(aip): compose direct execution engine`
- `51309e806` `refactor(aip): transfer execution ownership to engine`
- `31501e6df` `refactor(aip): remove transitional runtime owner`

## Behavior Evidence

| 命令 | 结果 | 说明 |
|---|---|---|
| `go test ./internal/aip/... ./cmd/aip -count=1` | exit 0 | 10 个 AIP 包和 `cmd/aip` 全部通过 |
| `go test ./internal/aip/... -count=10` | exit 0 | 10 个 AIP 包连续十轮通过 |
| `go test ./internal/aip/execution ./internal/aip/host ./internal/aip/e2e ./cmd/aip -count=1` | exit 0 | Engine、Host、A-H 所有权场景和组合根通过 |
| `go vet ./internal/aip/... ./cmd/aip` | exit 0 | AIP 定向静态检查通过 |
| `go vet ./...` | exit 0 | 全仓静态检查通过 |
| `git diff --check` | exit 0 | 无空白错误 |
| `go test ./... -count=1` | exit 1 | 全仓全绿门禁未完成，详见下文 |

全仓测试失败均位于本阶段未改动的旧产品包：

- `internal/cli`: `TestModelSwitchRefreshesCustomStatusline`；
- `internal/installsource`: Windows 创建符号链接缺少权限；
- `internal/remote`: OpenSSH `ssh -G` 无法解析测试配置；
- `internal/remote/workbench/files`: Windows 创建符号链接缺少权限；
- `internal/repair`: 多个符号链接测试缺少 Windows 权限。

其中 CLI 状态栏测试使用同一 Go 工具链在实现起点 `a953023a5` 的临时导出
副本上再次失败，并在当前提交连续三次失败，因此不是此次迁移引入。其余
失败直接报告 Windows symlink privilege 或 OpenSSH 环境错误。没有修改 AIP
生产代码来掩盖这些失败。

## Dependency Evidence

- 排除反回归测试自身后，搜索
  `execution/reasonix|reasonixruntime|execution.Runtime|type Runtime interface|Runtime:`
  为零匹配；反回归测试保留两处禁止旧路径重新出现的字符串。
- `go list -deps ./cmd/aip` 成功，共 301 个依赖；不含
  `internal/aip/execution/reasonix`、`internal/control`、Recovery、CLI、Serve、
  Bot、旧 Workbench Runtime 或 Desktop 产品生命周期包。
- 生产构造路径只有一条：`cmd/aip.Compose -> execution.NewEngine ->
  host.Dependencies.Engine -> Engine.Execute`。
- Scenario H 同时检查旧目录不存在、`execution` 包不再声明 `Runtime` 类型。

## Real-Model Evidence

模型：`deepseek-v4-flash`

- 结果：`passed`，归因：`none`；
- Run：`completed`；
- Verification：`verified`；
- Delivery：`candidate`；
- 模型调用：14；
- Prompt tokens：119,166；Completion tokens：10,066；总计：129,232；
- 延迟：72,522 ms；
- 报告费用：`$0.0041704432`；
- Execution Facts：103；Harness Findings：5；
- 外部收据：
  `C:\Users\huani\AppData\Local\Temp\aip-clean-core-smoke-20260904T060012Z.json`。

收据不包含 API Key。该烟测证明当前真实模型能经 AIP Engine 产生候选，并由
AIP 的 Harness、Acceptance 和 Delivery 裁决；它不证明后续未迁移能力。

## Code Delta

相对实现起点 `a953023a5`，按 `--no-renames` 统计：

- 生产代码：新增 279 行、删除 268 行，净增 11 行；
- 测试代码：新增 378 行、删除 658 行，净删 280 行；
- 直接执行组合的可达生产 Owner：1 个，即 `execution.Engine`；
- 默认模型调用变化：结构上为 0。迁移前后均为一个低层 Agent Loop，没有
  新增规划、适配或验证模型调用；确定性执行脚本仍是 3 次 Provider 请求。

真实模型调用次数受模型工具行为影响。本次为 14 次；没有同任务、同模型、
同配置的迁移前收据，因此不把它伪称为统计意义上的调用次数对比。

## Remaining Work

- Terminal、Sandbox 消费和 Git 重组尚未开始。
- MCP/插件尚未开始。
- 连续 Run、失败诊断、通用附件、并行调度、产品 Shell 和身份仍是后续账本项。
- 全仓测试仍有上述旧 CLI 与 Windows/OpenSSH 环境失败，因此“全仓全绿”门禁
  未完成；本记录不把整个 Stage 1 宣称为无条件完成，也不关闭全部迁移账本。
