# AIP v1.0.0-alpha.8 架构增量审计

日期：2026-08-29  
稳定基线：`f3c61be3`  
功能检查点：`a612105d`、`127a31c5`

## 结论

Alpha.8 没有新增 Agent、执行图节点、任务状态机、持久化权威或默认模型调用。两项功能都在现有 AIP 责任边界内替换旧行为：

- 理解对齐删除中英文任务短语触发，改为未解决问题、可观察要求、非目标、工作区状态、权限与风险等结构事实。
- 失败诊断复用 GraphRunner 的现有 Outcome Critic 路由；第一次代码失败仍由同一 Agent Loop 修正，第二次失败后才在隔离上下文中判断应停止、局部修正、结构性重规划、转人工前提或修订语义。

## 代码增量

从 Alpha.7 稳定基线 `f3c61be3` 到 Alpha.8 功能检查点：

| 类别 | 新增 | 删除 | 净变化 |
| --- | ---: | ---: | ---: |
| 生产代码 | 269 | 53 | +216 |
| 测试代码 | 160 | 36 | +124 |

新增运行时类型只有 `RepairScope` 和 `PatchMetrics`。`MethodSummary` 仅用于读取历史收据，新运行不再写入执行者的方法辩护。

## 权力与上下文

- GraphRunner 仍是 Attempt、Checkpoint 和任务终态的唯一权威。
- Harness 仍是环境事实和 `verified` 的唯一权威。
- 第二次失败诊断只读已确认任务、当前与历史公开 diff、`PatchMetrics`、失败指纹和 Harness 公开证据。
- 诊断不读 Builder 自我解释、旧方法理由、共享记忆、用户表达偏好、隐藏验收或私有推理。
- 第三次写入仍由现有 Host 与 GraphRunner 的 Attempt 和证据规则限制，Outcome Critic 无法扩大权限或宣布完成。

## 被替换的旧行为

- 删除基于“从零”“新项目”“训练”等字样的确认准入判断。
- 第一次普通代码失败不再额外调用 Critic 或强制进入 L2。
- 第二次失败不再仅凭“错误指纹相同”就认定结构性重规划，而是要求隔离的事实诊断。
- 诊断无法产生合法结构时 fail-closed 为 `unknown`，只允许一次 Host 只读检查，不能用通用文字输出获得最后写入权。

## 验证与证据缺口

以下免费验证已通过：AIP 定向 Go、全仓 Go、`go vet`、Desktop Go、前端 `test:all` 与生产构建、reasonix-lab 的 106 项 Node、5 组 PowerShell、8 项 pytest 以及 UTF-8 扫描。

真实 `deepseek-v4-flash` 试跑在获得首个模型响应前被 HTTP 401 阻断。评测收据正确归因为 `environment-blocked`；没有发生有效模型调用、代码写入或 Harness 验证。因此当前证据能证明结构与确定性行为，不能冒充 Alpha.8 的真实模型 3/3 稳定性证据。

原始评测收据位于：

`D:\AI编程项目\AIP-experiments\alpha8-real-20260829-understanding`
