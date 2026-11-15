# AIP 终端能力重组阶段结果

日期：2026-09-04  
核心提交：`2f9855900`  
分支：`aip-clean-core-design`

## 结论

前台终端执行不再需要把完整旧 Runtime、Controller、permission Gate 或
sandbox escape approver 接回 AIP。成熟的 `bash`、shell 解析、进程生命周期、
输出捕获和现有 Seatbelt/bubblewrap 实现现在作为底层能力，由 AIP
Execution Engine 直接组合，并且只消费同一份 AIP Authority。

这不是给命令增加新的白名单。AIP 不检查命令使用哪种语言、解释器、
版本或参数，只判断两项通用能力：是否允许启动本地进程，以及在当前
OS 没有可用硬沙箱时是否明确允许宿主进程运行。

## 所有权变化

替代的旧责任：

- 旧产品路径决定终端是否可用，以及是否批准绕过沙箱运行。

唯一新 Owner：

- AIP Authority 决定 `EXECUTE_LOCAL_PROCESS` 和
  `UNCONFINED_HOST_PROCESS`。
- AIP Execution Engine 组合终端并注册执行事实。
- 现有 Sandbox 只负责实际可用的硬 enforcement，不产生产品权限。

保留的实现能力：

- `builtin.Workspace` 的 `bash` 工具、shell 解析、前台进程运行和输出捕获。
- 现有 Seatbelt/bubblewrap 后端及其真实可用性判断。
- 现有 Agent Loop 和 Tool protocol；没有新增 Agent 或模型调用。

退出证明：

- AIP 生产代码没有导入 `internal/control`、`internal/permission` 或
  `internal/recovery`。
- Engine 直接注册 `bash`，不存在包住整个旧 Runtime 的终端 Adapter。
- Authority 拒绝后不会产生“进程已启动”的虚假事实。
- Worker 请求扩大权限只会形成 Capability Request，不会修改 Grant。

## 行为证明

- 没有进程能力时，`bash` 被拒绝并记录所需通用能力。
- 当前 Windows 宿主没有普通 shell 硬沙箱时，仅有进程能力仍被拒绝；
  必须同时持有显式 unconfined 能力。
- 显式授权后，通用 `echo` 命令由成熟 shell 工具执行，并记录真实
  `host / uncontrolled` 边界，不谎称 write-root 或 network enforcement。
- 有现有沙箱后端时，Engine 会传入 Authority 的写根与网络能力，事实
  记录为 `sandbox`。
- 进程事实在 Authority Gate 通过之后、真正执行之前产生；被拒绝的
  dispatch 不会伪装成已执行。
- 命令、工具输出、错误、diff、权限请求理由和 WorkerMessage 在进入
  AIP 持久事实边界时统一脱敏；执行器和模型循环仍获得原始运行内容。
- 通用执行提示没有新增 Python、Node、Go、PowerShell、框架、算法或
  固定验证命令。

## 代码增量

核心提交 `2f9855900`：

- 生产代码：新增 190 行，删除 36 行，净增 154 行。
- 测试代码：新增 249 行，删除 3 行。
- 默认模型调用：`+0`。
- 新第三方依赖、新状态机、新 Agent、第二份权限对象：`0`。
- 新沙箱、命令白名单、语言/运行时专用策略：`0`。

## 验证

通过：

```text
go test ./internal/aip/authority ./internal/aip/execution -count=3
go test ./internal/aip/... -count=1
go vet ./internal/aip/...
go vet ./...
git diff --check
go test ./internal/remote/workbench/runtime -count=3
```

全仓 `go test ./... -count=1` 没有全绿。本阶段涉及的 AIP、Agent、
Authority、Execution、Sandbox 和 Secrets 均通过。未通过项是：旧 CLI
自定义状态栏刷新测试；当前 Windows 账户没有创建符号链接权限导致的
installsource、remote/workbench/files 和 repair 测试；OpenSSH include
环境测试。另有一次 remote workbench runtime 测试进程启动返回
`Access is denied`，随后该包独立复跑 3 次全部通过。CLI 状态栏用例独立
复跑 10 次仍失败，确认是未修改的旧产品路径缺陷，不写成本阶段通过，
也没有用 AIP 终端代码掩盖。

## 未完成边界

- Desktop、CLI 和 ACP 仍未路由到 Clean Core；当前安装版不包含本层行为。
- 后台任务尚未迁入。它必须与 AIP Run/Checkpoint 生命周期一同设计，
  不能借回旧 jobs 产品状态。
- 产品界面的保护/自动/完全访问/自定义尚未编译为这些 AIP capabilities。
- Git、MCP/plugin 及其他外部副作用能力仍未迁移。
- 本阶段没有宣称 AIP 与旧产品的整体所有权融合已经完成。
