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

- `Compose` 能从显式低层端口构造真实 `TurnHost`，但调用者必须预先
  注入 Provider、Harness、Clock、ID 和状态目录。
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

### 2. 产品 Authority 编译尚不存在

Clean Core 接收一份明确 `authority.Scope`，但 Desktop 的
保护/自动/完全访问/自定义、CLI 参数和 ACP capability 还没有共同编译为
这同一份 Scope。任何 Shell 自己重新解释权限都会恢复第二份产品策略。

正确关闭方式：建立一个产品无关的 Authority 输入编译器；Shell 只提供
用户选择、工作区、显式附件和外部目标事实，编译结果仍是现有 Scope，
不新增 Grant、Gate 或权限状态机。

### 3. 真实 Composition Root 尚未形成

现有 `boot.Build` 把 Provider、Tools、Plugins、Session、审批、Goal、
Recovery 和 Controller 一次性装成旧产品。`cmd/aip.Compose` 又要求所有
低层依赖由测试/调用方直接注入。

正确关闭方式：从成熟 `boot.Build` 中按能力拆出配置读取、Provider
构造、Plugin Host 和工具发现，组合进 AIP 的 Interaction/Execution；
禁止把 `boot.Build` 或完整 Controller 放在新的 AIP Adapter 后面。

### 4. 通用验证 Harness 尚未产品化

Clean Core 的 Acceptance/Delivery 所有权已经成立，但生产 Compose 没有
可从 Task Contract 和项目事实形成验证 Finding 的通用 Harness。当前
Harness 主要由测试显式注入。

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
2. 建立唯一 Authority 输入编译，并用跨 Shell 契约测试固定语义。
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

第 1 项“非 Run Interaction”已经在 Clean Core 本地源码闭环。下一阶段只
处理第 2 项“唯一 Authority 输入编译”：把各产品 Shell 的用户权限选择、
工作区和显式输入事实编译成现有 `authority.Scope`。不得触碰 Sandbox、
新增 Grant/Gate，或让 Desktop、CLI、ACP 分别保留自己的权限解释。
