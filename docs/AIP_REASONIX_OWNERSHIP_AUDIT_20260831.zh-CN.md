# AIP / Reasonix 所有权审计

状态：生产代码重构前的决策点映射
日期：2026-08-31
基线分支：`aip-v1-native-integration`
基线 HEAD：`5590d917f9e503224fc54f285dc74d121fd2a148`
既有暂存补丁：`11994678f9dbe16f2e024e5b12c29dcc4d9aae9a`

本审计依据 [AIP / Reasonix 所有权契约](AIP_REASONIX_OWNERSHIP_CONTRACT.zh-CN.md)。本文件只映射当前生产路径，不因为发现重复规则就立即删除代码。

## 分类定义

| 分类 | 含义 | 处理原则 |
|---|---|---|
| `HARD_ENFORCEMENT` | 操作系统或现有 Sandbox 对文件、进程、网络的机械强制 | 保留；只消费 AIP 编译后的有效边界，不产生产品语义 |
| `AIP_POLICY` | AIP 对 Run、Authority、风险、Acceptance、Delivery 和用户语义的唯一产品裁决 | 保留或修正为唯一权威 |
| `EXECUTION_FACT` | Reasonix、Tool、Terminal、Worker、Harness 或 Checker 报告的事实或建议 | 保留；不得直接升级为 AIP 终态或权限 |
| `LEGACY_DUPLICATE_POLICY` | 在 AIP 产品路径上仍独立裁决同一事项的旧产品规则 | 后续按所有权顺序收束；新权威接管时同步停用旧生产分支 |

## 组合根与顶层入口

| 决策点 | 当前路径 | 分类 | 审计结论 |
|---|---|---|---|
| Desktop/CLI Controller 装配 AIP Host | `internal/boot/boot.go:1825-1854` | `AIP_POLICY` | 每个 Controller 装配一个 native Coordinator；不是进程级全局 Coordinator |
| 顶层 Turn 路由 | `internal/control/controller.go:908-940`、`internal/control/aip_coordinator.go:315-364` | `AIP_POLICY` | 装配 Host 后顶层输入先进入 AIP；未装配时仍有 Reasonix 兼容路径 |
| chat/explore/execute 事实分类 | `internal/aip/native/coordinator.go:146-210` | `AIP_POLICY` | AIP Host 形成 Turn disposition；Worker 不应重新分类用户任务 |
| Parent Agent 调用 | `internal/control/aip_parent_agent.go:41-105` | `EXECUTION_FACT` | Reasonix Agent 被作为模型与工具执行器使用；这一职责本身正确 |
| Controller 本地 `AIPTurnClaim` | `internal/control/aip_coordinator.go:152-292` | `AIP_POLICY` | 能防止一个顶层 Turn 重入，但 Claim 在 Turn 结束即销毁，当前不能代表持续 Run Authority |

顶层入口已经部分翻转，但持续 Run、恢复、权限和交付仍由多条旧语义共同裁决，不能据此宣称完成融合。

## Authority 与工具权限

| 决策点 | 当前路径 | 分类 | 审计结论 |
|---|---|---|---|
| AIP 目录级 Authority | `internal/aip/native/authority_envelope.go:25-71` | `AIP_POLICY` | 这是应保留的唯一产品 Authority 入口，但默认拒绝 `.aip`，且只表示项目相对路径，无法表达用户显式提供的项目外输入 |
| Authority 路径归一化与边界检查 | `internal/aip/native/authority_envelope.go:94-148` | `AIP_POLICY` | 防路径逃逸机制可保留；绝对路径一律拒绝不能承担显式外部输入授权 |
| 模型 MethodScope 转成精确文件范围 | `internal/aip/native/authority_envelope.go:288-364` | `AIP_POLICY` | 模型只能提议 HOW，不能扩大 envelope；关系正确，但现有 envelope 表达能力不足 |
| Controller AIP permission gate | `internal/control/aip.go:37-218` | `LEGACY_DUPLICATE_POLICY` | 在 Authority 之后又独立拒绝 web、shell、read、write 和固定工具，并再次叠加 Reasonix permission gate |
| 固定 shell 命令语法 | `internal/control/aip.go:221-259` | `LEGACY_DUPLICATE_POLICY` | 依据命令形式、可执行名和手写禁词裁决通用任务，违反冻结原则 |
| Parent Agent 固定读权限 | `internal/control/aip_parent_agent.go:58-67` | `LEGACY_DUPLICATE_POLICY` | 固定 `ReadRoots:[.]` 且 `DeniedRoots:[.aip,.git]`；直接拒绝产品自己保存的附件 |
| Reasonix permission policy 与 gate | `internal/permission/permission.go:190-306`、`internal/permission/permission.go:696-778` | `LEGACY_DUPLICATE_POLICY` | 对独立 Reasonix 产品仍合理；在 AIP Worker 路径上不能再形成第二份用户权限解释 |
| Ask/Auto/YOLO approval manager | `internal/control/controller.go:5385-5449`、`internal/control/controller.go:5597-6008` | `LEGACY_DUPLICATE_POLICY` | UI 模式当前控制 Reasonix approval，AIP gate 又不消费同一配置，造成显示权限与实际权限可能不一致 |
| Worker 权限请求 | Controller approval 事件与 Tool gate | `EXECUTION_FACT` | Worker 可以报告所需行动或权限；不得因为它自己请求就扩大 AIP Authority |
| Sandbox spec | `internal/sandbox/sandbox.go:26-54` | `HARD_ENFORCEMENT` | 保留现有 write/read/network enforcement |
| Seatbelt / bubblewrap | `internal/sandbox/seatbelt_darwin.go:41-75`、`internal/sandbox/seatbelt_other.go:39-129` | `HARD_ENFORCEMENT` | 保留，不替换 |
| Windows Sandbox helper | `internal/sandbox/seatbelt_windows.go:23-123`、`internal/winsandbox/sandbox_windows.go` | `HARD_ENFORCEMENT` | 保留 AppContainer、restricted token、ACL、Job Object 等执行强制 |

### 已证实的附件冲突

1. `internal/control/attachments.go:30-38` 把桌面附件保存到 `.aip/attachments`。
2. `internal/control/attachments.go:172-220` 对用户指定文件做本地读取和复制。
3. `internal/control/aip_parent_agent.go:58-67` 又把整个 `.aip` 加入 Parent Agent 的拒绝根。
4. `internal/aip/native/authority_envelope.go:35-49` 同样默认把 `.aip` 加入 Authority 拒绝根。

这不是 Word 解析器缺失，而是产品输入生命周期与权限策略互相矛盾。后续修复必须让“用户显式输入”成为 AIP Authority 的一等对象，不能新增 `.docx` 白名单或附件路径特例来掩盖。

## 本地读取、模型披露与联网

| 决策点 | 当前路径 | 分类 | 审计结论 |
|---|---|---|---|
| `@file` 检测与本地读取 | `internal/control/refs.go:501-543`、`internal/control/refs.go:845-891` | `EXECUTION_FACT` | Controller 发现路径并读取内容 |
| 读取结果拼入模型上下文 | `internal/control/refs.go:871-891` | `LEGACY_DUPLICATE_POLICY` | 本地读取后直接构造 `<file>` context block，未独立表达 `DISCLOSE_TO_MODEL` |
| 图片转 data URL | `internal/control/refs.go:552-625` | `LEGACY_DUPLICATE_POLICY` | 本地读取与向远程模型发送图片字节在同一路径中连续发生，缺少独立能力裁决 |
| MCP resource 读取并拼入上下文 | `internal/control/refs.go:857-865` | `LEGACY_DUPLICATE_POLICY` | 网络或外部资源读取与披露含义未由统一 AIP Authority 表达 |
| `READ_LOCAL` | 当前没有独立产品状态 | `AIP_POLICY` 缺口 | 需要由同一 Authority 表达，不新增平行权限框架 |
| `DISCLOSE_TO_MODEL` | 当前没有独立产品状态 | `AIP_POLICY` 缺口 | 不能继续默认等同于本地可读 |
| `SEND_TO_NETWORK` | 当前主要由 tool/web gate 与 Sandbox network flag 表达 | `AIP_POLICY` 缺口 | 产品裁决与硬 enforcement 必须分层；不能由 Worker 自行推导 |

## Run、Attempt、Block 与恢复

| 决策点 | 当前路径 | 分类 | 审计结论 |
|---|---|---|---|
| GraphRunner 节点、Attempt、Checkpoint | `internal/aip/graph/runtime.go:22-88`、`internal/aip/graph/execution_state.go:45-192` | `AIP_POLICY` | 已有 Host-owned durable state，应继续作为唯一任务状态事实源 |
| Worker TaskSpan 结果 | `internal/control/aip_parent_agent.go:180-190`、`internal/control/aip_parent_agent.go:245-303` | `EXECUTION_FACT` | Tool、TurnDone、输出只是执行事实，不应直接决定 Run 终态 |
| 图节点失败 | `internal/aip/graph/runtime.go:219-330` | `EXECUTION_FACT` | 节点/Attempt 失败应进入 AIP 治理，不应自动等于 Run failed |
| 图级错误映射 | `internal/aip/native/graph_run_finalize.go:14-30` | `LEGACY_DUPLICATE_POLICY` | 任一图错误直接变成 NeedsHumanReview/NeedsInput，丢失可继续的 blocked/attempt 语义 |
| Run finalizer | `internal/aip/native/run_finalizer.go:110-152` | `LEGACY_DUPLICATE_POLICY` | 非 Ready 或任何 RunError 都写终止交付并调用 `stop`，把 Attempt/节点失败升级为 Run 终止 |
| `Coordinator.stop` | `internal/aip/native/coordinator.go:1888-1935` | `LEGACY_DUPLICATE_POLICY` | 统一生成 `AIP stopped`、持久化终止并返回 error；当前承担了过多不同状态的含义 |
| Desktop/Controller Resume | `internal/control/aip_coordinator.go:367-408` | `LEGACY_DUPLICATE_POLICY` | 以公开 workbench goal 创建新 Execute Turn，不恢复原图节点、Run Authority 与 Evidence 关系 |
| 同一 Run 环境恢复 | 当前没有完整生产路径 | `AIP_POLICY` 缺口 | 环境缺失应 blocked；恢复后继续原 Run，而不是新任务或仅重放聊天 |

## Verification、Acceptance 与 Delivery

| 决策点 | 当前路径 | 分类 | 审计结论 |
|---|---|---|---|
| Activity phase outcome | `internal/aip/runtime/activity_runner.go:22-30` | `EXECUTION_FACT` | 已明确不能宣告 ready，职责正确 |
| Harness 机械发现 | `internal/aip/runtime/semantic_runtime.go:262` 附近 | `EXECUTION_FACT` | 验证事实属于 Harness；当前却依赖单一 `StateReady`，存在循环耦合 |
| Worker delivery preparation | `internal/aip/runtime/activity_runner.go:199-223` | `LEGACY_DUPLICATE_POLICY` | postcheck 后直接写 `State=ready` 和 verification receipt，混合验证、Run 与交付 |
| Native delivery 节点 | `internal/aip/native/runtime_node_handlers.go:184-201` | `LEGACY_DUPLICATE_POLICY` | 将 StateReady、Harness、Checker 和 `ready=true` 绑定为单一状态 |
| Delivery session acceptance | `internal/aip/runtime/delivery_session.go:18-55` | `LEGACY_DUPLICATE_POLICY` | 接受/交付继续依赖 Ready/NeedsHumanReview 单轴状态 |
| Worker `done` | `internal/aip/native/worker_manifest.go:46` 及 TaskSpan sink | `EXECUTION_FACT` | 可作为候选完成信号；不得覆盖 Harness/Checker finding |

当前实现还不能表达以下合法组合：

```text
Run completed + Delivery candidate + Verification partially_verified
Run blocked   + Delivery candidate + Verification unverified
Run running   + Delivery none      + Verification unverified
```

因此后续必须拆分 Run、Delivery、Verification 三条状态轴，但不得另建第二套 Run 状态机；应迁移现有 GraphRunner/receipt 的权威含义。

## 用户展示

| 决策点 | 当前路径 | 分类 | 审计结论 |
|---|---|---|---|
| Terminal report 生成 | `internal/aip/native/graph_run_finalize.go:67-125`、`internal/aip/native/graph_run_finalize.go:268-333` | `LEGACY_DUPLICATE_POLICY` | 默认把 Host、候选、内部原因和审计叙事写入用户交付 |
| L1 delivery notice | `internal/aip/native/l1_delivery_notice.go:78-180`、`internal/aip/native/l1_delivery_notice.go:230-250` | `LEGACY_DUPLICATE_POLICY` | 把模块、文件、决策、风险、预测、声明、回滚全部序列化进聊天消息 |
| Compact formatter | `internal/aip/native/l1_delivery_notice.go:183-211` | `AIP_POLICY` 候选 | 已有简洁投影，但触发条件过窄，不能作为失败/阻塞的默认 AIP Presentation |
| Workbench 投影 | `internal/aip/native/workbench.go` | `AIP_POLICY` | 可作为用户视图的数据源，需保持公开事实与技术详情分层 |
| Desktop 状态推断 | `desktop/frontend/src/components/AIPWorkbenchOverview.tsx:10-15` | `LEGACY_DUPLICATE_POLICY` | UI 通过字符串正则重新推断 verified/stopped，形成另一份状态解释 |
| Desktop 默认详情 | `desktop/frontend/src/components/AIPWorkbenchOverview.tsx:43-180` | `LEGACY_DUPLICATE_POLICY` | 内部 evidence ID 和技术输出默认进入主面板；应改为显式技术详情 |

## 风险事实

| 决策点 | 当前路径 | 分类 | 审计结论 |
|---|---|---|---|
| `ScopeProposal` 数量阈值 | `internal/aip/scope/scope.go:200-213` | `AIP_POLICY` | 目前主要按写路径数量判 high risk，不能替代影响范围、可逆性与外部副作用事实 |
| 目录授权降低 8 文件阈值 | `internal/aip/native/authority_envelope.go:165-186` | `AIP_POLICY` | 是对旧阈值的局部修正，说明风险数据源过窄；后续应被统一机械 RiskFacts 取代，而非继续增加例外 |
| 自然语言风险词表 | `internal/aip/native/task_assurance.go:258-300` | `LEGACY_DUPLICATE_POLICY` | 可作为意图提醒信号，但不能作为实际操作的风险事实或批准依据 |
| Worker 风险说明 | L1/Reflection/Delivery 模型输出 | `EXECUTION_FACT` | 只能翻译 Host/Sandbox 已产生事实，不得自批 |
| 机械风险事实 | 当前分散在路径、workspace、git、sandbox 和 approval 代码中 | `AIP_POLICY` 缺口 | 需聚合已有事实：目标、数量、版本控制、可逆性、持久性、网络目的地、披露、凭据、费用、外部副作用 |

## 并发与工作区隔离

| 决策点 | 当前路径 | 分类 | 审计结论 |
|---|---|---|---|
| 每标签页 Turn admission | `desktop/app.go:1056-1102` | `AIP_POLICY` | `turnStartMu` 与 `RuntimeStatus().Running` 都是 per-tab，不是 app-global turn lock |
| 每标签页 Controller | `desktop/tabs.go:3592-3645`、`desktop/tabs.go:4009-4024` | `AIP_POLICY` | 每个标签页独立 Build 并保存自己的 Controller |
| 共享 Plugin Host | `desktop/shared_host.go`、`internal/boot/boot.go:224-228` | `EXECUTION_FACT` | 同工作区共享插件连接，不应等同于共享 Run 权威 |
| Workspace writer lease | `internal/workspacelease/lease.go`、`internal/agent/workspace_lease_test.go` | `HARD_ENFORCEMENT` | 只应串行同工作区冲突写入；不同工作区和只读工作应可并发 |
| “多个对话只能运行一个” | 尚无确定调用证据 | 证据缺口 | 代码结构未显示全局 Turn 锁；必须用两个真实独立 Run 和同工作区写冲突 E2E 复现后再修，禁止先加全局并发开关 |

## 按用户要求逐项归类

| 必须审计的事项 | 当前权威/冲突 | 分类结论 |
|---|---|---|
| 文件是否允许读取 | AIP envelope + AIP gate + Reasonix gate + Sandbox + refs 直读 | 存在 `LEGACY_DUPLICATE_POLICY` |
| 文件是否允许写入 | AIP envelope/scope + AIP gate + Reasonix gate + Sandbox | 存在 `LEGACY_DUPLICATE_POLICY`；Sandbox 是 `HARD_ENFORCEMENT` |
| 命令是否允许执行 | MethodScope command + 固定 AIP grammar + Reasonix approval + Sandbox | 存在 `LEGACY_DUPLICATE_POLICY` |
| Run 是否结束 | Graph error finalizer + `Coordinator.stop` | 存在 `LEGACY_DUPLICATE_POLICY` |
| Attempt 是否失败 | GraphRunner ledger/node result | `AIP_POLICY`/`EXECUTION_FACT` 基础存在，但被 Run finalizer 错误放大 |
| 是否创建新任务 | ResumeAIP 新 Execute Turn 与终止文案 | 存在 `LEGACY_DUPLICATE_POLICY` |
| 是否 Ready/Completed | Worker postcheck + Harness + Checker + StateReady + UI regex | 存在 `LEGACY_DUPLICATE_POLICY` |
| 是否允许交付 | Run finalizer + delivery node/session | 存在 `LEGACY_DUPLICATE_POLICY` |
| 用户最终看到什么 | terminal report + L1 notice + workbench + UI regex | 存在 `LEGACY_DUPLICATE_POLICY` |
| Reasonix approval/sandbox/evidence gate | permission gate、approval manager、Parent AIP gate | Sandbox 保留；产品策略重复部分后续收束 |
| AIP Authority/Delivery/Harness gate | envelope、scope、semantic runtime、delivery node | AIP 权威基础存在，但状态和职责仍互相耦合 |

## 生产重构前必须先建立的反套壳 E2E

测试必须使用产品行为，不以函数名或固定模型文本为 oracle：

1. 显式项目外 Word 成为当前 Run 的只读输入；本地读取与模型披露分别受 Authority 控制。
2. `保护 / 自动 / 完全访问 / 自定义` 的显示与 Worker/Sandbox 实际有效权限一致。
3. 环境缺失使同一个 Run blocked；环境恢复后从 AIP Checkpoint 继续。
4. 一个 Attempt 失败不自动使 Run failed。
5. 两次同类实现失败后，第三次写入前必须产生隔离事实诊断。
6. 用户纠正理解后旧 interpretation/task freeze 不再可执行。
7. Mock Worker 返回 `done` 而 Harness/Checker 未通过时，不显示完全完成。
8. Worker 请求扩大权限不会自动改变 Authority。
9. `READ_LOCAL / DISCLOSE_TO_MODEL / SEND_TO_NETWORK` 是独立能力。
10. 默认 AIP Presentation 不泄漏 Host/Harness/Candidate/Checker/internal reason；技术详情仍可审计。
11. Checkpoint 恢复 AIP Run、Attempt、Authority 和 Evidence 关系，不只恢复聊天。
12. 两个独立 Run 可并发；同工作区写入通过既有 lease 避免覆盖。
13. Reasonix 替换成 Mock Worker 后，Run/Authority/Evidence/Delivery/UI 语义仍成立。

至少以下测试预计会在当前基线真实失败：1、2、3、4、9、10、11。第 12 项必须先复现真实并发行为，不能预设失败原因。

当前基线的可执行结果及测试名记录于 [反套壳 E2E 矩阵](AIP_REASONIX_ANTI_SHELL_E2E_MATRIX_20260831.zh-CN.md)。所有权测试已确认九类主路径缺陷；既有第三次写入诊断、理解纠正、证据约束和 workspace lease 局部测试同时通过。

## 后续收束顺序

只有在反套壳 E2E 先落地并记录当前失败后，才按以下顺序修改生产代码：

```text
Run ownership
  -> Authority ownership
  -> Block / Resume semantics
  -> Attempt / Checkpoint semantics
  -> Verification / Delivery separation
  -> AIP Presentation
  -> legacy Reasonix UI / policy cleanup
```

本审计没有建议替换 Sandbox、建立新权限框架、重写 Reasonix Agent Loop，或为 Word、Python、Node、Go 增加专属规则。

## 所有权迁移结果（2026-09-01）

生产迁移没有替换 Sandbox、模型调用、Context、Tool、Terminal、Plugin 或 Agent Loop。审计中标记的产品级重复裁决已按所有权顺序收束：

| 所有权 | 当前唯一产品裁决 | Reasonix / Sandbox 剩余职责 |
|---|---|---|
| Run / Attempt / Checkpoint | GraphRunner、Run store 与 AIP Host | Worker 报告调用、工具和错误事实 |
| Authority | `AuthorityEnvelope` 与 Host 具体行动决策端口 | Tool/Plugin 消费权限；Sandbox 强制路径、进程和网络上限 |
| Block / Resume | AIP 持久 Run 和新 Turn 恢复入口 | Worker 只报告环境或执行 blocker |
| Verification | Harness / Checker finding，由 AIP 登记 | Worker `done` 只是候选完成事实 |
| Delivery | AIP finalizer 与用户交付决策 | Reasonix 不再把 Agent Turn 结束投影为产品完成 |
| User meaning | AIP Understanding、Presentation 与 Workbench 投影 | 内部 Host/Harness/Checker 信息只进技术详情 |

Verifier、Checker、Reflector 等 AIP 内部角色仍保留精确只读证据投影。这些投影由 AIP Host 生成，不是 Reasonix 的第二份用户权限；将其扩成项目级 Authority 反而会破坏检查隔离。

迁移后的可执行证据名单见 [反套壳 E2E 矩阵](AIP_REASONIX_ANTI_SHELL_E2E_MATRIX_20260831.zh-CN.md)。
