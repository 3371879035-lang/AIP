# AIP 事实隔离失败诊断阶段结果

**记录时间：** 2026-09-04  
**实现起点：** `588397af0`  
**状态：** 连续同类失败后的反补丁治理子步骤通过；完整 AIP 产品融合仍未完成

## Scope

本阶段只替换一条生产责任：同一 Run 的前两次实现均以相同失败结束后，旧的
`blocked -> running -> Attempt N+1` 无条件续跑路径不再能够直接创建第三次写入。

没有迁入 Alpha.11 GraphRunner、Outcome Critic、Builder 上下文、共享记忆、旧
Controller、旧权限 Gate 或完整 Reasonix Runtime；也没有增加 Agent、图节点、
状态机、Sandbox、语言规则、命令白名单或新的用户权限解释。

## Owner Transfer

- `work.Governor` 仍是 Run/Attempt 转换的唯一 Owner。
- `TurnHost` 只在 Attempt 1 与 Attempt 2 的认证失败指纹相同时，于 Attempt 3
  创建前触发一次诊断；普通 Chat、首次执行、第二次尝试和不同失败不调用诊断。
- `diagnosis.ProviderDiagnoser` 直接复用 Provider 传输能力，但只接收已确认的
  Task Contract、两次失败、公开 diff、机械 PatchMetrics 和 Evidence ID。
- Worker 自我解释、方法理由、工具私有输出、隐藏验收、共享记忆和用户偏好
  不进入诊断上下文。
- `OutcomeGovernor` 把诊断记录为认证 Evidence；诊断模型不能创建或修改
  Authority、Run、Attempt、Acceptance、Delivery 或完成状态。
- 只有 `local` 允许唯一一次 Attempt 3，且沿用同一 Authority ID。其余五类
  结果保持同一 Run blocked，不创建 Attempt；格式错误也 fail-closed。
- 如果 Attempt 3 仍失败，AIP 不允许再次诊断后继续 Attempt 4，避免把诊断本身
  变成重复补丁的通行证。

## Behavior Evidence

| 命令 | 结果 | 说明 |
|---|---|---|
| `go test ./internal/aip/... ./cmd/aip -count=1` | exit 0 | AIP 全部包及组合根通过 |
| `go test ./internal/aip/... -count=10` | exit 0 | AIP 连续十轮通过 |
| `go vet ./internal/aip/... ./cmd/aip` | exit 0 | AIP 静态检查通过 |
| `go vet ./...` | exit 0 | 全仓静态检查通过 |
| `git diff --check` | exit 0 | 无空白错误 |
| `go test ./... -count=1` | exit 1 | 旧产品包和本机环境门禁仍未全绿 |

E2E 覆盖 `local / no-change / structural / non-code / semantic / unknown`、不同
失败、无效诊断、持久化诊断重放和 Attempt 4 拒绝。测试还证明诊断前后
Authority ID 不变，非局部结果不再调用 Execution Provider，已持久化诊断不会
因用户再次点击继续而重复调用模型。

全仓失败位于本阶段未修改的旧产品包：`internal/cli` 自定义状态栏刷新；
`internal/installsource`、`internal/remote/workbench/files`、`internal/repair` 的
Windows 符号链接权限；`internal/remote` 的本机 OpenSSH 配置。`internal/serve`
并发恢复测试在全仓负载下超时一次，随后独立连续三轮通过，记为时序波动。

## Code And Call Delta

相对 `588397af0` 的 Go 代码统计：

- 生产代码新增 669 行、删除 17 行，净增 652 行；
- 测试代码新增 493 行、删除 4 行，净增 489 行；
- 新增公开数据概念仅 `RepairScope` 与 `PatchMetrics`；其余请求和解码类型均在
  diagnosis 包内；
- Run/Attempt、Authority、Evidence、Acceptance、Delivery 的权威数量均未增加；
- 默认模型调用变化为 0；只有用户在两次同指纹失败后申请第三次继续时增加
  一次诊断调用；
- 被退出热路径的旧责任是“连续失败后仍无条件 ResumeRun”。

代码增量主要来自严格 Provider 协议、认证 Evidence wire、历史 Attempt Evidence
恢复以及正反 E2E，不是为具体语言、命令或样例增加的场景分支。

## Remaining Work

- 当前失败指纹采用大小写与空白归一后的精确匹配；相似但不相同的失败聚类尚未做。
- `structural` 的 L2 重规划、`non-code` 的环境恢复、`semantic` 的 Task Contract
  修订和 `unknown` 的一次只读补证尚未迁移，因此这些类别当前诚实保持 blocked。
- 进程在 Run 恢复后、Execution 启动前崩溃的持久化暂停与 Checkpoint payload
  恢复仍未完成。
- 通用附件、产品 Terminal、Desktop/CLI 接入、多 Run 并行调度和最终产品身份
  仍是后续所有权迁移项。

因此本阶段的最强准确声明是：**AIP 已经用事实隔离诊断接管第三次补丁尝试的
准入权，并能阻止诊断后的继续盲改；它还不是完整可安装的最终版 AIP。**
