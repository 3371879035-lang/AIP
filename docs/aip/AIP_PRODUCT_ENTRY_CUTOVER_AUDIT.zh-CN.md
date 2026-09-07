# AIP 产品入口切换前审计

日期：2026-09-04  
分支：`aip-clean-core-design`  
审计基线：`974c9daa8`

## 结论

当前不能把 Desktop、CLI 或 ACP 的提交函数直接改成调用
`AIP TurnHost`。这样会保留旧 `control.Controller` 的会话、审批、Goal、
恢复、完成和交付状态，同时另建一份 AIP Run，形成双生命周期和新的
套壳。

Clean Core 已经具备 Task Contract、Run/Attempt、Authority、Candidate、
前台文件/文档/终端执行、事实隔离诊断、Evidence、Acceptance、Delivery、
Presentation、恢复与独立 Run 并发。但正式产品切换仍有六项结构性缺口，
必须按 Owner 逐项关闭，不能由产品 Shell 临时猜测或补齐。

## 当前旧热路径

### Desktop

- `WorkspaceTab.Ctrl` 仍是完整 `control.SessionAPI`。
- `SubmitToTab`、`SubmitDisplayToTab`、附件/Invocation、编辑重发和 Goal
  首轮最终都调用旧 Controller 的 `Submit*`。
- 标签页启动与模型/配置重建仍调用 `boot.Build`，它会构造完整旧
  Controller、旧 permission gate、旧 task/goal/recovery/delivery 语义。
- 每个标签页虽然有独立 Controller，但 UI 的任务意义、权限按钮、完成
  状态和恢复仍由旧产品状态解释。

### CLI

- 交互 TUI 通过 `SendWithRaw` 或 `SubmitDisplay` 启动旧 Controller turn。
- 非交互命令也通过 `boot.Build` 得到完整旧 Controller。

### ACP 与 Remote Workbench

- ACP 的顶层输入调用 `ctrl.RunTurn`。
- Remote Workbench 的 `session/submit` 协议仍驱动旧会话生命周期。

### `cmd/aip`

- `Compose` 能从明确模型配置或显式低层 Provider 构造真实 `TurnHost`；
  已有默认独立检查 Harness；调用者仍需注入 Clock、ID 和状态目录。
- `main` 仍明确是开发切片，只提供 help/version，不是产品启动器。

## 产品切换阻塞项

### 1. 非 Run Interaction 本地源码闭环已完成，产品入口尚未切换

2026-09-05 的本地切片已经让 `TurnHost` 处理 `chat / explore / clarify /
run`。Interaction 可以使用同一 Governor 签发的临时只读 Grant，通过
现有 `read_file`、`ls` 和 `inspect_artifact` 在模型提交 disposition 前读取
获准项目与精确附件；普通 chat 仍保持一次模型调用并且不创建持久工作。

详细证据见 `docs/aip/AIP_LOCAL_INTERACTION_STAGE_RESULT.zh-CN.md`。这只关闭
Clean Core 本地源码能力：Desktop、CLI、ACP 仍未调用该入口，父会话也尚未
跨进程持久化，因此产品切换状态仍为未完成。

后续不得重新在 Shell 里实现附件路径、读权限或 disposition 路由。

### 2. Authority 共同编译已落入本地 Host，产品选择器尚未接入

2026-09-07 本地 Host 已改为接收 `authority.Selection`，在模型调用和输入
登记以前，通过唯一 `CompileSelection` 得到 Scope。旧的 Host 直接接收
Scope 的生产签名已经移除；恢复请求继续使用原 Run 的持久 Grant，不接受
夹带的新权限选择。Authority 同时修正只读 Run 不应强制需要写权限的前提。

文件工具的四档位行为、明确外部写入、精确 Word 输入与恢复授权不变已经有
本地 E2E 证据，详见 `AIP_AUTHORITY_SELECTION_STAGE_RESULT.zh-CN.md`。
Desktop、CLI、ACP 选择器仍未迁移，因此这不是跨产品入口验证完成。
它们后续只提供用户选择、工作区、显式附件和外部目标事实，不能重新解释
权限。没有新增 Grant、Gate、Sandbox 或权限状态机。

2026-09-08 权限实现进一步复用现有 `internal/permission.Policy`，不再为
标准模式逐项列出普通读取文件。任务、父会话和恢复消费同一份签名策略；
自定义显式范围仍然保留。已有文件写入边界、Sandbox、工具执行器不替换。
本机执行与网络选项分离，缺少硬隔离时诚实报告 host/uncontrolled，而非
阻止已授权普通工作。独立验收只看到候选与显式输入，不能读取执行者叙事。
详见 `AIP_PERMISSION_REUSE_STAGE_RESULT.zh-CN.md`；以上仍不是安装版入口切换。

### 3. 模型配置组合已迁入，完整 Composition Root 尚未形成

现有 `boot.Build` 把 Provider、Tools、Plugins、Session、审批、Goal、
Recovery 和 Controller 一次性装成旧产品。2026-09-07 已将配置到 Provider
的构造能力迁入 AIP，并删除旧构造实现。`cmd/aip.Compose` 不再要求
调用方预先构造模型连接，且不依赖 boot/control/recovery。配置默认值、
凭据来源和旧模型重定向有针对性回归，详见
`AIP_CONFIGURED_MODEL_COMPOSITION_STAGE_RESULT.zh-CN.md`。

同日又将内置工具工作区组装迁入唯一 `toolset.AddBuiltins`，删除旧
`boot.addBuiltins` 和 cwd 备用路径。Compose 可显式选择已接入的执行工具，
可用性不改变 Authority，尚不是所有工具或插件的产品化。插件里配置来源
授权、启动批准持久化、默认 host 进程与 Controller 生命周期的混合责任
已列入 `AIP_BUILTIN_COMPOSITION_STAGE_RESULT.zh-CN.md`。

2026-09-07 的插件切片进一步复用了现有 MCP Host、传输与工具发现，
显式组合到 AIP Execution Engine，配置映射退出 boot 的重复实现。
授权仍由当前 Grant 决定；每次执行独立连接并关闭，不携带旧产品批准记录。
详见 `AIP_PLUGIN_COMPOSITION_STAGE_RESULT.zh-CN.md`。当前不透明插件只接受
相应显式能力，不能证明窄路径隔离；不是产品设置或全部插件生态迁移完成。

剩余关闭方式：插件产品选择与 Interaction 接入、通用 Harness 产品化，
以及后续产品事件和动作接线。
禁止把 `boot.Build` 或完整 Controller 放在新的 AIP Adapter 后面。

### 4. 通用验证 Harness 尚未产品化

Clean Core 的 Acceptance/Delivery 所有权已经成立。2026-09-07 已接入
默认独立检查 Harness：从新上下文中读取当前授权候选和输入，以实际工具
观察支持 Finding，再交给现有 Outcome Governor 裁决。生产 Compose
不再必须注入测试 Harness；显式测试注入与默认实现互斥，不做错误回退。

这关闭的是独立文件/附件检查入口，不是完整通用验证执行。独立模型仍可能
判断错误；真实进程检查需要隔离验证工作区，不能拿源文件检查冒充运行证明。
过程外解析器尚未纳入这个检查器，需进程的 PDF 提取明确不可用；这不是全产品
禁用 PDF。详见 `AIP_INDEPENDENT_INSPECTION_STAGE_RESULT.zh-CN.md`。

2026-09-07 在接入通用 Harness 前的行为审计发现并修正了两个先决缺陷：
Acceptance 原来只统计返回的必需检查，未要求覆盖已确认目标与边界；
验证恢复原来把历史 Harness 结果与本轮混合。现在由现有 Outcome Governor
从契约决定覆盖范围，Host 只给本轮裁决传入新检查批次，历史证据不删除。
附加必需检查的冲突观察也按整批汇总，不受返回顺序影响。
以上契约覆盖修正与后续独立检查接入都不追溯修改历史签名验收声明。

正确关闭方式：迁入成熟的命令执行和机械检查能力，由 Harness 报告
pass/fail/unavailable；它不能决定 Run 或 Delivery，也不能写死语言、
命令或框架。

### 5. Shell 事件与会话投影尚未迁移

Desktop/CLI 现在消费旧 event stream、transcript、approval shelf、Goal、
checkpoint 和 status。AIP Receipt/Presentation 尚未成为这些视图的唯一
来源，父会话也尚未跨进程持久化。

正确关闭方式：产品 Shell 只渲染 AIP Interaction、Run、Authority 请求、
Evidence、Verification 和 Delivery 投影；技术事件进入详情。旧消息格式
可以只读导入，但不得继续产生旧任务裁决。

### 6. 控制动作尚未归属 AIP

取消、继续、编辑重发、恢复、Goal 续跑和同一 Run 的后续 Attempt 仍使用
旧 Controller 方法。只迁移首次提交会让后续动作绕回旧生命周期。

正确关闭方式：这些动作全部成为 AIP 顶层输入或 Run 命令，并复用同一
State/Work Governor。一个 Attempt 失败不得自动结束 Run；崩溃恢复不得
自动恢复写权限。

## 禁止的快捷方式

- 不新增一个实现完整 `control.SessionAPI` 的 AIP Wrapper。
- 不让 Desktop 同时持有旧 Controller task state 和 AIP Run state。
- 不把旧 `boot.Build` 返回的 Controller 塞进 `ExecutionAdapter`。
- 不在 Desktop、CLI、ACP 分别实现三份 Authority 映射。
- 不用固定附件目录、命令、语言、运行时或测试场景弥补入口缺口。
- 不先改 UI 名称、按钮文字或状态文案来假装产品热路径已经切换。

## 建议切换顺序

1. 保持已闭环的 AIP 非 Run Interaction，不在产品 Shell 建兼容副本。
2. 使用已实现的唯一 Authority 输入编译；产品入口迁移时补齐跨 Shell
   契约测试，不建立第二份映射。
3. 从 `boot.Build` 拆出 Provider、Plugin/Tool 和配置能力的非 Controller
   组合入口。
4. 产品化通用 Harness，保持 Verification 与 Delivery 独立。
5. 建立 AIP 产品会话的事件、取消、继续和持久化端口。
6. 先切一个最小 CLI 黑盒入口，删除该入口的旧 Run/Authority/Delivery
   路径。
7. 切 ACP 与 Remote Workbench，并删除对应 `ctrl.RunTurn` 热路径。
8. 切 Desktop 每标签页会话；同一改动移除所有 `Submit*` 的旧 turn
   路径和旧权限/完成投影。
9. 所有反套壳 E2E 通过后，才迁移产品身份和安装包。

## 下一阶段边界

第 1 项“非 Run Interaction”和第 2 项“唯一 Authority 输入编译”已经在
Clean Core 本地源码闭环，仍不能替代完整产品验收。下一阶段处理真实
Composition Root：配置与 Provider 构造已完成本地迁入，下一步是
插件配置/启动/生命周期及其余工具迁入；内置组装已闭环。
不能创建包装完整 Controller 的启动器。通用 Harness、
会话控制和实际产品入口依次迁移；当前不会替换安装版或 Sandbox。
